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
	// onRead acknowledges the exit completions a tool result already returned to
	// the model, so the room is not woken to hear them again.
	onRead func(convID string, completions []dservice.Completion)
	// onChanged hears the room id whenever its live-session roster
	// changes — a session registered, exited, or was reaped by eviction.
	onChanged func(convID string)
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

// OnRead registers the acknowledgement an exit makes once a tool result has
// returned it: the completion that would report it is marked read, whether
// it was parked already or is still on its way to the room.
func (s *SessionStore) OnRead(fn func(convID string, completions []dservice.Completion)) {
	s.mu.Lock()
	s.onRead = fn
	s.mu.Unlock()
}

// OnChanged registers the roster listener: it hears the room id whenever
// its live exec-session set changes — a session registered, exited, or
// was reaped by eviction — for opted-in and default sessions alike. It
// runs on the store's own goroutines and must not block.
func (s *SessionStore) OnChanged(fn func(convID string)) {
	s.mu.Lock()
	s.onChanged = fn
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
	id := sess.id
	sess.onExitRead = func() { s.acknowledgeExit(convID, id) }
	room[sess.id] = sess
	evicted := s.pruneLocked(room)
	changed := s.onChanged
	s.mu.Unlock()
	for _, dead := range evicted {
		dead.Terminate()
	}
	if changed != nil {
		changed(convID)
	}
	// Every session is watched: the exit feeds the roster notice, and an
	// opted-in one additionally reports its completion — off the caller's
	// path, so an exit never waits on the sink.
	go s.watchExit(convID, gen, global, sess)
	return sess, nil
}

// completionTail bounds the output a session exit carries: enough to read what
// happened, never the whole stream.
const completionTail = 2000

// watchExit reports one session's exit: the roster notice for every
// session, and — for an opted-in one — the completion the room reads. A
// room reaped while the session ran — TerminateConversation bumps its
// epoch — takes both with it, so a deleted room never leaves an orphan
// record or a stale live row.
func (s *SessionStore) watchExit(convID string, gen, global uint64, sess *terminalSession) {
	<-sess.done
	s.mu.Lock()
	reaped := s.epoch[convID] != gen || s.globalEpoch != global
	fn := s.onExit
	changed := s.onChanged
	s.mu.Unlock()
	if reaped {
		return
	}
	if changed != nil {
		changed(convID)
	}
	if !sess.wake || fn == nil {
		return
	}
	select {
	case <-sess.readerEOF:
	case <-time.After(postExitDrainWait):
	}
	// ownerStop settles under stopMu — the lock Stop and Terminate hold for
	// their whole signal-and-wait — so by the time this read runs, a
	// delivered stop is already claimed and a failed one already abandoned.
	// Neither side can deadlock the other: this watcher only waits on done
	// and readerEOF, which stop() never holds stopMu against.
	sess.stopMu.Lock()
	sess.mu.Lock()
	tail := string(sess.pending)
	code, signal, oom := sess.exitCode, sess.signal, sess.oomKilled
	stopped := sess.ownerStop
	read := sess.exitRead
	sess.mu.Unlock()
	sess.stopMu.Unlock()
	if read {
		// A tool result already returned this exit to the model: reporting it
		// again would only wake the room to repeat it.
		return
	}
	if len(tail) > completionTail {
		tail = tail[len(tail)-completionTail:]
	}
	status, detail := "exited", fmt.Sprintf("exit %d", code)
	switch {
	case stopped && (signal != "" || code != 0):
		// The owner claimed this end. A clean exit 0 still reads as the
		// completed outcome it was — only a killed or failed end is a stop.
		status, detail = "stopped", "stopped by owner"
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

// acknowledgeExit marks one session's exit completion read in its room, through
// the registered OnRead hook.
func (s *SessionStore) acknowledgeExit(convID string, id int) {
	s.mu.Lock()
	read := s.onRead
	s.mu.Unlock()
	if read != nil {
		read(convID, []dservice.Completion{{Source: "session", ID: strconv.Itoa(id)}})
	}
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

// Live lists the room's sessions still running, oldest first. Exited
// sessions stay in the registry for a final Collect but are not live
// work — they never list.
func (s *SessionStore) Live(convID string) []dservice.LiveExecSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[convID]
	out := make([]dservice.LiveExecSession, 0, len(room))
	for _, sess := range room {
		if sess.exited.Load() {
			continue
		}
		out = append(out, dservice.LiveExecSession{
			ID:        sess.id,
			Label:     sess.label,
			StartedAt: sess.startedAt,
			Wake:      sess.wake,
		})
	}
	slices.SortFunc(out, func(a, b dservice.LiveExecSession) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Stop ends one live session for its owner: unlike Terminate the kill
// reports failure, and a session that could not be signaled stays live.
// The lookup and the kill are not one critical section — a session that
// exits, is evicted, or whose room is reaped in between still answers
// through stop's own exited check.
func (s *SessionStore) Stop(convID string, id int) error {
	s.mu.Lock()
	sess, ok := s.rooms[convID][id]
	s.mu.Unlock()
	if !ok {
		return dservice.ErrTerminalSessionGone
	}
	return sess.stop()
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
