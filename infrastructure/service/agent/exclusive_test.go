package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// shrinkExclusive shortens the quiet window and the poll an Exclusive
// wait uses, restoring both when the test ends.
func shrinkExclusive(t *testing.T, quiet, poll time.Duration) {
	t.Helper()
	oldQuiet, oldPoll := exclusiveQuiet, exclusivePoll
	exclusiveQuiet, exclusivePoll = quiet, poll
	t.Cleanup(func() { exclusiveQuiet, exclusivePoll = oldQuiet, oldPoll })
}

// exePath resolves the real path launches of command are keyed by.
func exePath(t *testing.T, command string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(command)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// exclusiveRoom binds a fresh room to a new agent on command.
func exclusiveRoom(t *testing.T, id, command string) dservice.AgentPrompt {
	t.Helper()
	a, err := aggregate.NewAgent(id, id, command, nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(a.ID()); err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "hello")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	return dservice.AgentPrompt{Agent: &a, Conversation: conv, Workspace: t.TempDir(), Inputs: []entity.Message{user}}
}

// With nothing launched there is nothing to wait for: fn runs at once.
func TestExclusiveRunsFnAtOnce(t *testing.T) {
	rt, _ := setup(t, "hello")
	ctx := timeout(t)
	exe := exePath(t, buildFake(t))
	ran := make(chan struct{})
	if err := rt.Exclusive(ctx, exe, func(context.Context) error {
		close(ran)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("fn did not run")
	}
}

// A turn in flight keeps its process: fn waits, the turn finishes whole,
// and the process fn finds registered is not the turn's.
func TestExclusiveWaitsForATurnInFlight(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	rt, in := setup(t, "please inspect")
	ctx := timeout(t)

	approveStarted := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	approve := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		once.Do(func() { close(approveStarted) })
		<-release
		opt, _ := req.Option("allow-once")
		return opt.ID, nil
	}
	promptErr := make(chan error, 1)
	go func() { promptErr <- rt.Prompt(ctx, in, nil, approve) }()
	<-approveStarted // the turn is parked on the permission ask

	old := procOf(t, rt, in.Agent.ID())
	exe := exePath(t, buildFake(t))
	fnRan := make(chan struct{})
	var sawProc *proc
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, exe, func(context.Context) error {
			close(fnRan)
			rt.mu.Lock()
			sawProc = rt.procs[in.Agent.ID()]
			rt.mu.Unlock()
			return nil
		})
	}()

	select {
	case <-fnRan:
		t.Fatal("fn ran while a turn was in flight")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-promptErr; err != nil {
		t.Fatalf("the turn did not finish: %v", err)
	}
	last := in.Conversation.Last()
	if last.Role() != enum.RoleAssistant || last.FinishReason() != enum.FinishReasonStop || last.Content() == "" {
		t.Fatalf("the turn's answer is incomplete: %v %s %q", last.Role(), last.FinishReason(), last.Content())
	}
	select {
	case <-fnRan:
	case <-time.After(10 * time.Second):
		t.Fatal("fn never ran after the turn finished")
	}
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
	if sawProc != nil {
		t.Fatal("a process was still registered when fn ran")
	}
	if old.client.Alive() {
		t.Fatal("the turn's process is still alive")
	}
}

// A running agent terminal holds its process: fn waits for the terminal
// to end, then stops the process.
func TestExclusiveWaitsForARunningTerminal(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	p := procOf(t, rt, in.Agent.ID())
	t.Cleanup(func() { rt.terms.CloseFor(p, "") })

	cwd := t.TempDir()
	res, rpcErr := rt.terms.Handle(ctx, p, "terminal/create", terminalCreateRaw(t, "acp-s1", cwd), []string{cwd}, nil)
	if rpcErr != nil {
		t.Fatalf("terminal/create: %v", rpcErr)
	}
	term := termByID(t, rt.terms, res.(acp.TerminalCreateResponse).TerminalID)
	if !termRunning(term) {
		t.Fatal("the terminal is not running")
	}

	exe := exePath(t, buildFake(t))
	fnRan := make(chan struct{})
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, exe, func(context.Context) error {
			close(fnRan)
			return nil
		})
	}()
	select {
	case <-fnRan:
		t.Fatal("fn ran while the agent's terminal was running")
	case <-time.After(300 * time.Millisecond):
	}
	rt.terms.CloseFor(p, "")
	waitFor(t, "the terminal to end", func() bool { return !termRunning(term) })
	select {
	case <-fnRan:
	case <-time.After(10 * time.Second):
		t.Fatal("fn never ran after the terminal ended")
	}
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
}

// An agent-started run nobody claimed holds the process: fn waits until a
// Follow takes it.
func TestExclusiveWaitsForAnUnclaimedRun(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	send(heldChunk("agent working alone"))
	if got := heldCount(s); got != 1 {
		t.Fatalf("held runs = %d, want 1", got)
	}
	exe := exePath(t, buildFake(t))
	fnRan := make(chan struct{})
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, exe, func(context.Context) error {
			close(fnRan)
			return nil
		})
	}()
	select {
	case <-fnRan:
		t.Fatal("fn ran while an unclaimed run was held")
	case <-time.After(300 * time.Millisecond):
	}
	send(heldOrigin)
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fnRan:
	case <-time.After(10 * time.Second):
		t.Fatal("fn never ran after the run was followed")
	}
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
}

// A background task inside its ceiling holds the process the same way:
// fn waits until the last task-notification retires it.
func TestExclusiveWaitsForABackgroundTask(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	s, _, send := heldFixture(t, ctx, rt, in)

	bgUpdate := func(taskID string) string {
		return `{"sessionUpdate":"tool_call_update","toolCallId":"tc-` + taskID + `","status":"completed","_meta":{"claudeCode":{"toolResponse":{"backgroundTaskId":"` + taskID + `"}}}}`
	}
	send(bgUpdate("task-1"))
	send(bgUpdate("task-2"))

	exe := exePath(t, buildFake(t))
	fnRan := make(chan struct{})
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, exe, func(context.Context) error {
			close(fnRan)
			return nil
		})
	}()
	select {
	case <-fnRan:
		t.Fatal("fn ran while background tasks were open")
	case <-time.After(300 * time.Millisecond):
	}
	// One notification retires the oldest task; the held run the updates
	// opened is claimed so only the task set decides from here.
	send(heldOrigin)
	if err := rt.Follow(ctx, followOf(in), nil, nil); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	open := len(s.bgTasks)
	s.mu.Unlock()
	if open != 1 {
		t.Fatalf("open background tasks = %d, want 1", open)
	}
	select {
	case <-fnRan:
		t.Fatal("fn ran with a background task still open")
	case <-time.After(300 * time.Millisecond):
	}
	send(heldOrigin)
	select {
	case <-fnRan:
	case <-time.After(10 * time.Second):
		t.Fatal("fn never ran after the last task finished")
	}
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
}

// A message heard while Exclusive waits restarts the quiet window: fn
// runs a full quiet period after the last sign of life.
func TestExclusiveQuietWindowRestartsOnAgentMessages(t *testing.T) {
	shrinkExclusive(t, 800*time.Millisecond, 15*time.Millisecond)
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	p := procOf(t, rt, in.Agent.ID())
	exe := exePath(t, buildFake(t))

	start := time.Now()
	fnAt := make(chan time.Duration, 1)
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, exe, func(context.Context) error {
			fnAt <- time.Since(start)
			return nil
		})
	}()
	// Without the notification fn would run at about +800ms; one at +300ms
	// restarts the window, so fn is due near +1.1s.
	time.Sleep(300 * time.Millisecond)
	h := &handler{runtime: rt, proc: p}
	h.OnNotification("session/update", "unregistered", json.RawMessage(`{"sessionUpdate":"usage_update","used":1}`), 1)
	time.Sleep(500 * time.Millisecond) // now ≈ +800ms: the stale deadline
	select {
	case <-fnAt:
		t.Fatal("fn ran on the stale quiet window")
	default:
	}
	select {
	case at := <-fnAt:
		if at < 950*time.Millisecond {
			t.Fatalf("fn ran %v after start — the notification did not restart the window", at)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fn never ran")
	}
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
}

// A launch held while its command link is swapped resolves again once fn
// returns instead of reporting the gap as a failure.
func TestExclusiveWaitsOutALinkSwap(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	dir := t.TempDir()
	link := filepath.Join(dir, "fakeagent")
	if err := os.Symlink(buildFake(t), link); err != nil {
		t.Fatal(err)
	}
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	in := exclusiveRoom(t, "fake", link)
	ctx := timeout(t)
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	exe := exePath(t, link)

	removed := make(chan struct{})
	restored := make(chan struct{})
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, exe, func(context.Context) error {
			if err := os.Remove(link); err != nil {
				return err
			}
			close(removed)
			<-restored
			return os.Symlink(buildFake(t), link)
		})
	}()
	<-removed
	warmErr := make(chan error, 1)
	go func() { warmErr <- rt.Warm(ctx, in.Agent) }()
	// The link is gone and the hold is up: the launch must wait, not fail.
	select {
	case err := <-warmErr:
		t.Fatalf("Warm returned while the link was swapped: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if procRegistered(rt, in.Agent.ID()) {
		t.Fatal("the old process is still registered during fn")
	}
	close(restored)
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
	if err := <-warmErr; err != nil {
		t.Fatalf("Warm after the swap: %v", err)
	}
	if !procRegistered(rt, in.Agent.ID()) {
		t.Fatal("no process after the held Warm")
	}
}

// Processes are keyed by the real executable: two agents on one binary
// are both stopped, while an agent on another keeps running and working.
func TestExclusiveStopsEveryProcessOfTheExecutable(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	fake := buildFake(t)
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	ctx := timeout(t)

	in1 := exclusiveRoom(t, "a1", fake)
	in2 := exclusiveRoom(t, "a2", fake)
	other := filepath.Join(t.TempDir(), "fake-other")
	data, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, data, 0o755); err != nil {
		t.Fatal(err)
	}
	in3 := exclusiveRoom(t, "a3", other)
	next(t, &in3, "still here?")

	for _, in := range []dservice.AgentPrompt{in1, in2, in3} {
		if err := rt.Warm(ctx, in.Agent); err != nil {
			t.Fatal(err)
		}
	}
	p1, p2, p3 := procOf(t, rt, "a1"), procOf(t, rt, "a2"), procOf(t, rt, "a3")
	pid3 := p3.client.PID()

	exe := exePath(t, fake)
	var sawOther *proc
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(ctx, exe, func(ctx context.Context) error {
			rt.mu.Lock()
			_, has1 := rt.procs["a1"]
			_, has2 := rt.procs["a2"]
			sawOther = rt.procs["a3"]
			rt.mu.Unlock()
			if has1 || has2 {
				return errors.New("a process of the held executable is still registered")
			}
			if sawOther == nil || sawOther.client.PID() != pid3 {
				return errors.New("the other executable's process was disturbed")
			}
			// It can still take a prompt while fn runs.
			return rt.Prompt(ctx, in3, nil, allowFirst)
		})
	}()
	if err := <-exErr; err != nil {
		t.Fatal(err)
	}
	if p1.client.Alive() || p2.client.Alive() {
		t.Fatal("a stopped process is still alive")
	}
	if !p3.client.Alive() || procOf(t, rt, "a3").client.PID() != pid3 {
		t.Fatal("the other executable's process did not survive")
	}
}

// A cancelled wait returns the context's error and leaves the process
// running: nothing was stopped, nothing is held.
func TestExclusiveCancelWhileWaiting(t *testing.T) {
	shrinkExclusive(t, 600*time.Millisecond, 10*time.Millisecond)
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	procOf(t, rt, in.Agent.ID())
	exe := exePath(t, buildFake(t))

	waitCtx, cancel := context.WithCancel(ctx)
	fnRan := make(chan struct{})
	exErr := make(chan error, 1)
	go func() {
		exErr <- rt.Exclusive(waitCtx, exe, func(context.Context) error {
			close(fnRan)
			return nil
		})
	}()
	time.Sleep(150 * time.Millisecond) // inside the quiet window: still waiting
	cancel()
	err := <-exErr
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Exclusive returned %v, want context.Canceled", err)
	}
	select {
	case <-fnRan:
		t.Fatal("fn ran after the wait was cancelled")
	default:
	}
	if !procRegistered(rt, in.Agent.ID()) {
		t.Fatal("the process was stopped by a cancelled Exclusive")
	}
	next(t, &in, "still alive?")
	if err := rt.Prompt(ctx, in, nil, allowFirst); err != nil {
		t.Fatalf("prompt after the cancelled Exclusive: %v", err)
	}
}

// fn's error is returned as is, the hold still releases, and the next
// launch works.
func TestExclusiveReturnsFnError(t *testing.T) {
	shrinkExclusive(t, 0, 10*time.Millisecond)
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	exe := exePath(t, buildFake(t))
	want := errors.New("installer failed")
	if err := rt.Exclusive(ctx, exe, func(context.Context) error { return want }); err != want {
		t.Fatalf("Exclusive returned %v, want %v", err, want)
	}
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatalf("Warm after fn's error: %v", err)
	}
	if !procRegistered(rt, in.Agent.ID()) {
		t.Fatal("no process after the held Warm")
	}
}

// Calls for one executable run one at a time: fn bodies never overlap.
func TestExclusiveCallsForOneExecutableSerialize(t *testing.T) {
	shrinkExclusive(t, 0, 5*time.Millisecond)
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	if err := rt.Warm(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	exe := exePath(t, buildFake(t))
	var inside atomic.Int32
	var overlapped atomic.Bool
	fn := func(context.Context) error {
		if inside.Add(1) != 1 {
			overlapped.Store(true)
		}
		defer inside.Add(-1)
		time.Sleep(30 * time.Millisecond)
		return nil
	}
	for i := 0; i < 10; i++ {
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- rt.Exclusive(ctx, exe, fn)
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if overlapped.Load() {
		t.Fatal("two fn bodies overlapped")
	}
}

// Race stress: a Warm and an Exclusive started together, two hundred
// times — fn never sees a live registered process of that executable.
func TestExclusiveRaceWithLaunches(t *testing.T) {
	shrinkExclusive(t, 0, time.Millisecond)
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	exe := exePath(t, buildFake(t))
	for i := 0; i < 200; i++ {
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			errs <- rt.Warm(ctx, in.Agent)
		}()
		go func() {
			defer wg.Done()
			errs <- rt.Exclusive(ctx, exe, func(context.Context) error {
				rt.mu.Lock()
				defer rt.mu.Unlock()
				for _, p := range rt.procs {
					if p.executable == exe && !p.isDead() {
						return errors.New("fn observed a live registered process")
					}
				}
				return nil
			})
		}()
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
	}
}

// The operation acquireProc counts under the lock is what the reaper
// sees: called right after, before the caller does anything, the process
// is not idle.
func TestExclusiveCountedOperationSurvivesReapIdle(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx := timeout(t)
	p, end, err := rt.acquireProc(ctx, in.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if p == nil || end == nil {
		t.Fatal("acquireProc returned no counted operation")
	}
	rt.ReapIdle(0)
	if got := rt.procs[in.Agent.ID()]; got != p {
		t.Fatal("the reaper stopped a process whose operation was just counted")
	}
	end()
	rt.ReapIdle(0)
	if rt.procs[in.Agent.ID()] != nil {
		t.Fatal("the reaper kept the process after its operation ended")
	}
}
