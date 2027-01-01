package toolexec

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const (
	// maxSessionsPerRoom caps what a room keeps. Past it, exited sessions
	// are dropped, the least recently touched first; a running one is never
	// ended for another, so a room running this many is refused the next.
	maxSessionsPerRoom = 64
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
	// onExit hears every opted-in session's exit.
	onExit dservice.CompletionSink
	// onRead acknowledges the exit completions a tool result already returned to
	// the model, so the room is not woken to hear them again.
	onRead func(convID string, completions []dservice.Completion)
	// onChanged hears the room id whenever its live-session roster
	// changes — a session registered or exited.
	onChanged func(convID string)
	// records keeps what runs, so the next server can account for what this
	// one left behind. Nil records nothing.
	records drepo.ExecSessions
}

func NewSessionStore(environment dservice.CommandEnvironment) *SessionStore {
	return &SessionStore{
		rooms:       map[string]map[int]*terminalSession{},
		epoch:       map[string]uint64{},
		environment: environment,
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
// its live exec-session set changes — a session registered or exited — for
// opted-in and default sessions alike. It runs on the store's own goroutines
// and must not block.
func (s *SessionStore) OnChanged(fn func(convID string)) {
	s.mu.Lock()
	s.onChanged = fn
	s.mu.Unlock()
}

// Open spawns and registers the session before returning — the entry must
// exist in the map before the caller's first Collect so a racing
// TerminateConversation already sees it.
func (s *SessionStore) Open(ctx context.Context, convID string, req dservice.TerminalOpenRequest) (dservice.TerminalSession, error) {
	return s.open(ctx, convID, req, false, func() (child, error) {
		var env []string
		if s.environment != nil {
			env = s.environment.Environ()
		}
		return startLocal(req, env, convID)
	})
}

func (s *SessionStore) open(ctx context.Context, convID string, req dservice.TerminalOpenRequest, remote bool, start func() (child, error)) (dservice.TerminalSession, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Capture the reap generation before spawn. TerminateConversation can
	// run in the window start occupies; registering afterwards
	// would plant the child in a room the reap already finished.
	s.mu.Lock()
	gen, global := s.epoch[convID], s.globalEpoch
	full := liveCount(s.rooms[convID]) >= maxSessionsPerRoom
	s.mu.Unlock()
	if full {
		return nil, dservice.ErrTerminalSessionsFull
	}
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
	// Asked again: another open may have taken the last place meanwhile.
	if liveCount(room) >= maxSessionsPerRoom {
		s.mu.Unlock()
		sess.Terminate()
		return nil, dservice.ErrTerminalSessionsFull
	}
	if room == nil {
		room = map[int]*terminalSession{}
		s.rooms[convID] = room
	}
	sess.id = s.allocID(room)
	id := sess.id
	sess.onExitRead = func() { s.acknowledgeExit(convID, id) }
	room[sess.id] = sess
	dropped := s.pruneLocked(room)
	changed, records := s.onChanged, s.records
	s.mu.Unlock()
	for _, exited := range dropped {
		exited.Terminate()
	}
	if records != nil {
		rec := drepo.ExecSession{
			ConversationID: convID, SessionID: id, Label: sess.label,
			Wake: sess.wake, Remote: remote, StartedAt: sess.startedAt,
		}
		if local, ok := c.(*localChild); ok {
			rec.PID = local.cmd.Process.Pid
			rec.ProcessStart = system.ProcessStart(rec.PID)
		}
		// The process runs either way; without its record only a crash of
		// this server could lose track of it.
		if err := records.Put(context.WithoutCancel(ctx), rec); err != nil {
			slog.Warn("exec session not recorded", "conversation", convID, "session", id, "error", err)
		}
	}
	if changed != nil {
		changed(convID)
	}
	// Every session is watched: the exit feeds the roster notice, clears the
	// record, and may report a completion — off the caller's path, so an exit
	// never waits on the sink.
	go s.watchExit(convID, gen, global, sess)
	return sess, nil
}

// completionSource names exec sessions in the room's completion records.
const completionSource = "session"

// completionTail bounds the output a session exit carries: enough to read what
// happened, never the whole stream.
const completionTail = 2000

// watchExit settles one session's exit: the roster notice, the completion the
// room reads, and the end of its record. Two exits become a completion: any
// exit of an opted-in session, and the owner's stop of any session — the agent
// must learn that its process is gone, though without opt-in that waits
// quietly for the room's next turn. A room reaped while the session ran —
// TerminateConversation bumps its epoch — reports nothing, so a deleted room
// never leaves an orphan record or a stale live row. A server shutting down
// keeps the record: the next one tells the room what ended (SettleCut).
func (s *SessionStore) watchExit(convID string, gen, global uint64, sess *terminalSession) {
	<-sess.done
	s.mu.Lock()
	shutdown := s.globalEpoch != global
	reaped := s.epoch[convID] != gen
	fn, changed, records := s.onExit, s.onChanged, s.records
	s.mu.Unlock()
	if shutdown {
		return
	}
	if records != nil {
		// Last, so a server that dies in between reports the exit again under
		// the same key instead of never.
		defer func() {
			if err := records.Delete(context.Background(), convID, sess.id); err != nil {
				slog.Warn("exec session record not cleared", "conversation", convID, "session", sess.id, "error", err)
			}
		}()
	}
	if reaped {
		return
	}
	if changed != nil {
		changed(convID)
	}
	if fn == nil {
		return
	}
	by := sess.stopActor()
	if !sess.wake && by != dservice.StoppedByUser {
		return
	}
	select {
	case <-sess.readerEOF:
	case <-time.After(postExitDrainWait):
	}
	sess.mu.Lock()
	tail := string(sess.pending)
	code, signal, oom := sess.exitCode, sess.signal, sess.oomKilled
	read := sess.exitRead
	sess.mu.Unlock()
	// The agent that stopped it reads the end in its own tool result.
	if read || by == dservice.StoppedByAgent {
		return
	}
	if len(tail) > completionTail {
		tail = tail[len(tail)-completionTail:]
	}
	status, detail := "exited", fmt.Sprintf("exit %d", code)
	switch {
	case by == dservice.StoppedByUser:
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
		Source: completionSource, ID: strconv.Itoa(sess.id), Status: status, Detail: detail,
		Quiet: !sess.wake,
	})
}

// acknowledgeExit marks one session's exit completion read in its room, through
// the registered OnRead hook.
func (s *SessionStore) acknowledgeExit(convID string, id int) {
	s.mu.Lock()
	read := s.onRead
	s.mu.Unlock()
	if read != nil {
		read(convID, []dservice.Completion{{Source: completionSource, ID: strconv.Itoa(id)}})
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

// Stop ends one live session on purpose: unlike Terminate the kill
// reports failure, and a session that could not be signaled stays live.
// The lookup and the kill are not one critical section — a session that
// exits or whose room is reaped in between still answers through stop's own
// exited check.
func (s *SessionStore) Stop(convID string, id int, by dservice.StopActor) error {
	s.mu.Lock()
	sess, ok := s.rooms[convID][id]
	s.mu.Unlock()
	if !ok {
		return dservice.ErrTerminalSessionGone
	}
	return sess.stop(by)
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

// liveCount is how many of a room's sessions still run.
func liveCount(room map[int]*terminalSession) int {
	n := 0
	for _, sess := range room {
		if !sess.exited.Load() {
			n++
		}
	}
	return n
}

// pruneLocked keeps a room within its cap by dropping exited sessions, the
// least recently touched first. One a call is reading right now stays. The
// dropped sessions are returned for Terminate, which runs outside the store
// lock because it joins goroutines.
func (s *SessionStore) pruneLocked(room map[int]*terminalSession) []*terminalSession {
	if len(room) <= maxSessionsPerRoom {
		return nil
	}
	var exited []*terminalSession
	for _, sess := range room {
		if sess.exited.Load() {
			exited = append(exited, sess)
		}
	}
	slices.SortFunc(exited, func(a, b *terminalSession) int {
		return cmp.Compare(a.lastUsed.Load(), b.lastUsed.Load())
	})
	var dropped []*terminalSession
	for _, sess := range exited {
		if len(room) <= maxSessionsPerRoom {
			break
		}
		if !sess.tryInteraction() {
			continue
		}
		dropped = append(dropped, sess)
		delete(room, sess.id)
	}
	return dropped
}

// Compile-time check the registry satisfies the domain port.
var _ dservice.TerminalSessions = (*SessionStore)(nil)
