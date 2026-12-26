package toolexec

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
)

const (
	// maxSessionsPerRoom caps the registry the way codex caps
	// MAX_UNIFIED_EXEC_PROCESSES — past it, the least-recently-touched
	// sessions are killed, protecting the newest protectedSessions.
	maxSessionsPerRoom = 64
	protectedSessions  = 8
	sessionIDMin       = 1000
	sessionIDSpan      = 100_000 - sessionIDMin
)

// SessionStore is the TerminalSessions registry: rooms map conversation id
// to its live sessions. Session goroutines are detached from any caller
// ctx — the store, not a job, owns their lifetime.
type SessionStore struct {
	mu          sync.Mutex
	rooms       map[string]map[int]*terminalSession
	epoch       map[string]uint64 // bumped when a room is reaped
	globalEpoch uint64            // bumped by TerminateAll
	environment dservice.CommandEnvironment
	// workloads supervises each session's memory boundary; nil runs
	// sessions unwrapped — the pre-boundary behavior.
	workloads *workload.Supervisor
	// onExit hears every opted-in session's exit.
	onExit dservice.CompletionSink
}

func NewSessionStore(environment dservice.CommandEnvironment, workloads *workload.Supervisor) *SessionStore {
	return &SessionStore{
		rooms:       map[string]map[int]*terminalSession{},
		epoch:       map[string]uint64{},
		environment: environment,
		workloads:   workloads,
	}
}

var errOpenReaped = errors.New("conversation terminated during session open")

// OnExit registers the sink an opted-in session reports its exit to. The store
// only says the session ended and how; whether the room is woken belongs to the
// receiver.
func (s *SessionStore) OnExit(fn dservice.CompletionSink) {
	s.mu.Lock()
	s.onExit = fn
	s.mu.Unlock()
}

// Open spawns and registers the session before returning — the entry must
// exist in the map before the caller's first Collect so a racing
// TerminateConversation already sees it.
func (s *SessionStore) Open(ctx context.Context, convID string, req dservice.TerminalOpenRequest) (dservice.TerminalSession, error) {
	return s.open(ctx, convID, req, func() (child, error) {
		var env []string
		if s.environment != nil {
			env = s.environment.Environ()
		}
		return startLocal(req, env, s.workloads)
	})
}

func (s *SessionStore) open(ctx context.Context, convID string, req dservice.TerminalOpenRequest, start func() (child, error)) (dservice.TerminalSession, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Capture the reap generation before spawn. TerminateConversation can
	// run in the window start occupies; registering afterwards
	// would plant the child in a room the reap already finished.
	s.mu.Lock()
	gen, global := s.epoch[convID], s.globalEpoch
	s.mu.Unlock()
	c, err := start()
	if err != nil {
		return nil, err
	}
	sess := startSession(req, c)
	s.mu.Lock()
	if s.epoch[convID] != gen || s.globalEpoch != global {
		s.mu.Unlock()
		sess.Terminate()
		return nil, errOpenReaped
	}
	room := s.rooms[convID]
	if room == nil {
		room = map[int]*terminalSession{}
		s.rooms[convID] = room
	}
	sess.id = s.allocID(room)
	room[sess.id] = sess
	evicted := s.pruneLocked(room)
	s.mu.Unlock()
	for _, dead := range evicted {
		dead.Terminate()
	}
	if req.Wake {
		// Opt-in only, and off the caller's path: a session that did not ask wakes
		// nothing, and an exit never waits on the sink.
		go s.watchExit(convID, gen, global, sess)
	}
	return sess, nil
}

// completionTail bounds the output a session exit carries: enough to read what
// happened, never the whole stream.
const completionTail = 2000

// watchExit reports one opted-in session's exit. A room reaped while the session
// ran — TerminateConversation bumps its epoch — takes the callback with it, so a
// deleted room never leaves an orphan record.
func (s *SessionStore) watchExit(convID string, gen, global uint64, sess *terminalSession) {
	<-sess.done
	select {
	case <-sess.readerEOF:
	case <-time.After(postExitDrainWait):
	}
	s.mu.Lock()
	reaped := s.epoch[convID] != gen || s.globalEpoch != global
	fn := s.onExit
	s.mu.Unlock()
	if reaped || fn == nil {
		return
	}
	sess.mu.Lock()
	tail := string(sess.pending)
	code, signal, oom := sess.exitCode, sess.signal, sess.oomKilled
	sess.mu.Unlock()
	if len(tail) > completionTail {
		tail = tail[len(tail)-completionTail:]
	}
	status, detail := "exited", fmt.Sprintf("exit %d", code)
	switch {
	case signal != "" && oom:
		status, detail = "failed", "killed: out of memory"
	case signal != "":
		status, detail = "failed", "killed: "+signal
	case code != 0:
		status = "failed"
	}
	if trimmed := strings.TrimSpace(tail); trimmed != "" {
		detail += "\n" + trimmed
	}
	fn(convID, dservice.Completion{
		Source: "session", ID: strconv.Itoa(sess.id), Status: status, Detail: detail,
	})
}

// Interact serializes one write/poll interaction against the session —
// concurrent calls on one session share the draining output buffer, so
// they queue on its interaction semaphore (codex's interaction_lock)
// instead of racing. After the semaphore lands, the registry entry is
// re-validated by identity: an id reaped, evicted, or reused while the
// call queued reports ErrTerminalSessionGone and fn never runs.
func (s *SessionStore) Interact(ctx context.Context, convID string, id int, fn func(dservice.TerminalSession) error) error {
	s.mu.Lock()
	sess, ok := s.rooms[convID][id]
	s.mu.Unlock()
	if !ok {
		return dservice.ErrTerminalSessionGone
	}
	select {
	case sess.interaction <- struct{}{}:
		defer func() { <-sess.interaction }()
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	current, ok := s.rooms[convID][id]
	s.mu.Unlock()
	if !ok || current != sess {
		return dservice.ErrTerminalSessionGone
	}
	// Touch after the wait, not before it — a call parked behind a long
	// poll must not hold a stale LRU stamp while its fn runs.
	sess.touch()
	return fn(sess)
}

// Terminate kills one session. The session is removed from the registry
// first so a concurrent Get can never return a dead session under a
// recycled id.
func (s *SessionStore) Terminate(convID string, id int) bool {
	s.mu.Lock()
	sess, ok := s.rooms[convID][id]
	if ok {
		delete(s.rooms[convID], id)
	}
	s.mu.Unlock()
	if !ok {
		return false
	}
	sess.Terminate()
	return true
}

func (s *SessionStore) TerminateConversation(convID string) {
	s.mu.Lock()
	room := s.rooms[convID]
	delete(s.rooms, convID)
	s.epoch[convID]++
	s.mu.Unlock()
	for _, sess := range room {
		sess.Terminate()
	}
}

func (s *SessionStore) TerminateAll() {
	s.mu.Lock()
	rooms := s.rooms
	s.rooms = map[string]map[int]*terminalSession{}
	s.globalEpoch++
	s.mu.Unlock()
	// Side by side: ending one on an unreachable machine takes seconds.
	var wg sync.WaitGroup
	for _, room := range rooms {
		for _, sess := range room {
			wg.Go(sess.Terminate)
		}
	}
	wg.Wait()
}

// allocID picks an unused per-room id in [1000, 100000) — codex's range.
// Random (not sequential) so a recycled id cannot be guessed; the room map
// itself is the reserved set.
func (s *SessionStore) allocID(room map[int]*terminalSession) int {
	for {
		id := sessionIDMin + rand.IntN(sessionIDSpan)
		if _, taken := room[id]; !taken {
			return id
		}
	}
}

// pruneLocked enforces the room cap: the protectedSessions most recently
// touched entries are untouchable; among the rest, exited sessions go
// first, then oldest. Eviction returns sessions to kill — Terminate runs
// outside the store lock because it joins goroutines.
func (s *SessionStore) pruneLocked(room map[int]*terminalSession) []*terminalSession {
	if len(room) <= maxSessionsPerRoom {
		return nil
	}
	sessions := make([]*terminalSession, 0, len(room))
	for _, sess := range room {
		sessions = append(sessions, sess)
	}
	// Eviction order mirrors codex: already-exited entries go first,
	// then least-recently-touched — a live process outranks a zombie.
	slices.SortFunc(sessions, func(a, b *terminalSession) int {
		if a.exited.Load() != b.exited.Load() {
			if a.exited.Load() {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.lastUsed.Load(), b.lastUsed.Load())
	})
	var evicted []*terminalSession
	for i, sess := range sessions {
		if len(room)-len(evicted) <= maxSessionsPerRoom {
			break
		}
		if len(sessions)-i <= protectedSessions {
			break
		}
		// Codex skips processes whose interaction lock is held — a
		// write/poll in flight must not be SIGKILLed mid-collect.
		if !sess.tryInteraction() {
			continue
		}
		evicted = append(evicted, sess)
		delete(room, sess.id)
	}
	return evicted
}

// Compile-time check the registry satisfies the domain port.
var _ dservice.TerminalSessions = (*SessionStore)(nil)
