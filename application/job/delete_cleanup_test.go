package job

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// stubDeleteConversations answers only what Delete.Execute reads: the
// room's info, its generation, and the delete itself.
type stubDeleteConversations struct {
	drepo.Conversation
	info        drepo.ConversationInfo
	infoErr     error
	generation  string
	genErr      error
	deleteErr   error
	deletedWith atomic.Bool
}

func (s *stubDeleteConversations) Info(context.Context, string) (drepo.ConversationInfo, error) {
	return s.info, s.infoErr
}

func (s *stubDeleteConversations) RoomGeneration(context.Context, string) (string, error) {
	return s.generation, s.genErr
}

func (s *stubDeleteConversations) Delete(context.Context, string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deletedWith.Store(true)
	return nil
}

// stubInputQueue records every PurgeRoom call and can be told to honor
// ctx cancellation, so a detached cleanup is observable.
type stubInputQueue struct {
	drepo.InputQueue
	mu       sync.Mutex
	purged   []string
	purgeErr error
	honorCtx bool
}

func (s *stubInputQueue) PurgeRoom(ctx context.Context, roomID, generation string) error {
	if s.honorCtx {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.purged = append(s.purged, roomID+"@"+generation)
	s.mu.Unlock()
	return s.purgeErr
}

func (s *stubInputQueue) calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.purged...)
}

// recordingAgentRuntime records the teardown calls CleanupRemovedRoom makes.
type recordingAgentRuntime struct {
	dservice.AgentRuntime
	mu          sync.Mutex
	released    []string
	deletedCmds []string
	discarded   []string
	releaseGate chan struct{}
	gateEntered chan struct{}
	gateClosed  atomic.Bool
}

func (s *recordingAgentRuntime) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *recordingAgentRuntime) Release(_ context.Context, convID string) {
	if s.gateEntered != nil && s.gateClosed.CompareAndSwap(false, true) {
		close(s.gateEntered)
	}
	if s.releaseGate != nil {
		<-s.releaseGate
	}
	s.mu.Lock()
	s.released = append(s.released, convID)
	s.mu.Unlock()
}

func (s *recordingAgentRuntime) DeleteCommands(_ context.Context, convID string) {
	s.mu.Lock()
	s.deletedCmds = append(s.deletedCmds, convID)
	s.mu.Unlock()
}

func (s *recordingAgentRuntime) Discard(_ context.Context, _ *aggregate.Agent, convID, _ string) {
	s.mu.Lock()
	s.discarded = append(s.discarded, convID)
	s.mu.Unlock()
}

func (s *recordingAgentRuntime) snapshot() (released, cmds, discarded []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.released...),
		append([]string(nil), s.deletedCmds...),
		append([]string(nil), s.discarded...)
}

func runDelete(t *testing.T, d Deps) {
	t.Helper()
	j := &Delete{Deps: d}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	if err := j.Execute(context.Background()); err != nil && !errors.Is(err, worker.ErrTerminate) {
		t.Fatalf("Execute: %v", err)
	}
	select {
	case err := <-j.Result:
		if err != nil {
			t.Fatalf("job reply: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("job never replied")
	}
}

// A successful delete purges only the captured generation's durable
// records, terminates sessions, discards the agent session detached, and
// fires OnDeleted once.
func TestDeleteCleanupRunsAfterSuccessfulDelete(t *testing.T) {
	convs := &stubDeleteConversations{
		info:       drepo.ConversationInfo{AgentID: "a1", AgentSession: "sess1"},
		generation: "g_old",
	}
	inputs := &stubInputQueue{}
	terms := &recordingTerminals{}
	agent := &recordingAgentRuntime{}
	var deleted atomic.Int32
	var notified atomic.Int32
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs: convs, Inputs: inputs, Terminals: terms, AgentRuntime: agent,
		OnDeleted:         func(string) { deleted.Add(1) },
		InputQueueChanged: func(string) { notified.Add(1) },
	}
	runDelete(t, d)

	if got := inputs.calls(); len(got) != 1 || got[0] != "room@g_old" {
		t.Fatalf("purge calls = %v, want [room@g_old]", got)
	}
	if !terms.terminated.Load() {
		t.Fatal("terminal sessions not terminated")
	}
	if deleted.Load() != 1 {
		t.Fatalf("OnDeleted calls = %d, want 1", deleted.Load())
	}
	if notified.Load() != 1 {
		t.Fatalf("InputQueueChanged calls = %d, want 1", notified.Load())
	}
	// Agent cleanup is detached: it lands asynchronously.
	deadline := time.Now().Add(2 * time.Second)
	for {
		released, cmds, _ := agent.snapshot()
		if len(released) == 1 && len(cmds) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("detached agent cleanup never ran: released=%v cmds=%v", released, cmds)
		}
		time.Sleep(time.Millisecond)
	}
}

// A failed repository delete reaches none of the post-removal cleanup:
// the room still exists, so its queue records, sessions, and callbacks
// must all survive for the retry.
func TestDeleteFailureRunsNoPostRemovalCleanup(t *testing.T) {
	convs := &stubDeleteConversations{
		info:      drepo.ConversationInfo{AgentID: "a1"},
		deleteErr: errors.New("disk full"),
	}
	inputs := &stubInputQueue{}
	terms := &recordingTerminals{}
	agent := &recordingAgentRuntime{}
	var deleted atomic.Int32
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs: convs, Inputs: inputs, Terminals: terms, AgentRuntime: agent,
		OnDeleted: func(string) { deleted.Add(1) },
	}
	j := &Delete{Deps: d}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(context.Background())
	<-j.Result

	if got := inputs.calls(); len(got) != 0 {
		t.Fatalf("purge ran despite failed delete: %v", got)
	}
	if terms.terminated.Load() {
		t.Fatal("terminals reaped despite failed delete")
	}
	if deleted.Load() != 0 {
		t.Fatal("OnDeleted fired despite failed delete")
	}
	released, cmds, _ := agent.snapshot()
	if len(released) != 0 || len(cmds) != 0 {
		t.Fatal("agent cleanup ran despite failed delete")
	}
}

// An empty generation purges nothing — records under another generation
// of a reused id are not this room's.
func TestDeleteEmptyGenerationSkipsPurge(t *testing.T) {
	convs := &stubDeleteConversations{generation: "", genErr: errors.New("no generation")}
	inputs := &stubInputQueue{}
	terms := &recordingTerminals{}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Convs: convs, Inputs: inputs, Terminals: terms}
	runDelete(t, d)

	if got := inputs.calls(); len(got) != 0 {
		t.Fatalf("purge ran without a generation: %v", got)
	}
	if !terms.terminated.Load() {
		t.Fatal("terminals not terminated")
	}
}

// CleanupRemovedRoom detaches the caller's cancellation: the removal
// already succeeded, so a canceled ctx must not strand the cleanup.
func TestCleanupRemovedRoomIgnoresCanceledContext(t *testing.T) {
	inputs := &stubInputQueue{honorCtx: true}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Inputs: inputs}.CleanupRemovedRoom(ctx, "room", "g1", "", "", false)

	if got := inputs.calls(); len(got) != 1 || got[0] != "room@g1" {
		t.Fatalf("purge under canceled ctx = %v", got)
	}
}

// waitAgent runs the same agent teardown synchronously under its 30s
// bound — the import reservation's barrier against a reused id opening a
// new session early.
func TestCleanupRemovedRoomWaitAgentIsSynchronous(t *testing.T) {
	agent := &recordingAgentRuntime{releaseGate: make(chan struct{})}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), AgentRuntime: agent}

	done := make(chan struct{})
	go func() {
		d.CleanupRemovedRoom(context.Background(), "room", "", "", "", true)
		close(done)
	}()

	// Release is gated: while the synchronous cleanup is inside it,
	// CleanupRemovedRoom must not have returned.
	select {
	case <-done:
		t.Fatal("waitAgent cleanup returned while agent teardown was still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(agent.releaseGate)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("waitAgent cleanup never returned")
	}
	released, cmds, _ := agent.snapshot()
	if len(released) != 1 || len(cmds) != 1 {
		t.Fatalf("waitAgent teardown = released %v cmds %v", released, cmds)
	}
}

// waitAgent=false keeps the detached behavior ordinary delete relies on:
// the teardown lands on its own goroutine and CleanupRemovedRoom returns
// without waiting for it.
func TestCleanupRemovedRoomDetachedByDefault(t *testing.T) {
	agent := &recordingAgentRuntime{
		releaseGate: make(chan struct{}),
		gateEntered: make(chan struct{}),
	}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), AgentRuntime: agent}

	d.CleanupRemovedRoom(context.Background(), "room", "", "", "", false)
	// The detached goroutine parks inside the gated Release; once it has
	// arrived there the caller has demonstrably not waited for it.
	select {
	case <-agent.gateEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("detached agent cleanup never started")
	}
	close(agent.releaseGate)
	deadline := time.Now().Add(2 * time.Second)
	for {
		released, cmds, _ := agent.snapshot()
		if len(released) == 1 && len(cmds) == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("detached teardown never ran: %v %v", released, cmds)
		}
		time.Sleep(time.Millisecond)
	}
}
