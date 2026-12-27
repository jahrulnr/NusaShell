package toolexec

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// fakeChild is a child whose whole lifecycle the test drives: Kill and
// ForceKill end it with a signal exit unless failKill is set, in which
// case the signal fails and the process stays alive — the stop-error
// case. finish() ends it without a signal, the natural-exit stand-in.
// killGate, when set, makes Kill land the exit first and then hold
// before reporting success — the window between a delivered signal and
// a returned call the exit watcher must not classify through.
type fakeChild struct {
	done        chan struct{}
	failKill    atomic.Bool
	killGate    chan struct{}
	killEntered chan struct{}
	ended       sync.Once
	// exit is what Wait reports; tests set it before the end lands —
	// the write happens-before done's close, so Wait always sees it.
	exit dservice.ProcessExit
}

func newFakeChild() *fakeChild {
	return &fakeChild{done: make(chan struct{}), exit: dservice.ProcessExit{Signal: "signal: killed"}}
}

func (c *fakeChild) Read(b []byte) (int, error) {
	<-c.done
	return 0, io.EOF
}
func (c *fakeChild) Write(b []byte) (int, error) { return len(b), nil }
func (c *fakeChild) Interrupt() error            { return nil }
func (c *fakeChild) Wait() dservice.ProcessExit {
	<-c.done
	return c.exit
}
func (c *fakeChild) Kill() error {
	if c.failKill.Load() {
		return errors.New("signal refused")
	}
	c.finish()
	if c.killGate != nil {
		if c.killEntered != nil {
			select {
			case c.killEntered <- struct{}{}:
			default:
			}
		}
		<-c.killGate
	}
	return nil
}

// ForceKill mirrors the real reaper: a refused signal still releases
// the stream, but the process itself stays alive — done stays open and
// there is no exit to wait for.
func (c *fakeChild) ForceKill() error { return c.Kill() }

func (c *fakeChild) finish() { c.ended.Do(func() { close(c.done) }) }

// openFake registers a session on a fake child through the store's own
// open path — the same seam remote sessions use.
func openFake(t *testing.T, store *SessionStore, convID string, req dservice.TerminalOpenRequest) (*terminalSession, *fakeChild) {
	t.Helper()
	fc := newFakeChild()
	sess, err := store.open(context.Background(), convID, req, func() (child, error) { return fc, nil })
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return sess.(*terminalSession), fc
}

func liveIDs(items []dservice.LiveExecSession) map[int]dservice.LiveExecSession {
	out := make(map[int]dservice.LiveExecSession, len(items))
	for _, it := range items {
		out[it.ID] = it
	}
	return out
}

// The owner's list shows live work only, labelled by the agent's
// description or — absent one — its command.
func TestLiveListsLabelsAndHidesExited(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	openFake(t, store, "c_live", dservice.TerminalOpenRequest{Command: "sleep 60", Description: "  Run the control tests  ", Wake: true})
	openFake(t, store, "c_live", dservice.TerminalOpenRequest{Command: "sleep 61"})

	items := store.Live("c_live")
	if len(items) != 2 {
		t.Fatalf("live = %+v", items)
	}
	byLabel := map[string]dservice.LiveExecSession{}
	for _, it := range items {
		byLabel[it.Label] = it
		if it.StartedAt.IsZero() {
			t.Fatalf("startedAt missing: %+v", it)
		}
	}
	if got := byLabel["Run the control tests"]; got.ID == 0 {
		t.Fatalf("description did not become the label: %+v", items)
	}
	if got := byLabel["sleep 61"]; got.ID == 0 {
		t.Fatalf("command did not fall back as the label: %+v", items)
	}
	if !byLabel["Run the control tests"].Wake || byLabel["sleep 61"].Wake {
		t.Fatalf("live rows must carry each session's own wake opt-in: %+v", items)
	}
	// Oldest first — ties on the clock fall back to id, so the order is
	// non-decreasing either way.
	if items[1].StartedAt.Before(items[0].StartedAt) {
		t.Fatalf("live not oldest-first: %+v", items)
	}

	// An exited session leaves the list but stays collectible.
	if _, err := store.Open(context.Background(), "c_live", dservice.TerminalOpenRequest{Command: "true"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		live := store.Live("c_live")
		if len(live) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("exited session still listed: %+v", live)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Stop answers the same gone error for a missing id, another room's
// session, and one that already exited.
func TestStopAnswersGone(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	sess, _ := openFake(t, store, "c_stop", dservice.TerminalOpenRequest{Command: "sleep 60"})

	if err := store.Stop("c_stop", sess.id+1); !errors.Is(err, dservice.ErrTerminalSessionGone) {
		t.Fatalf("missing id stop = %v", err)
	}
	if err := store.Stop("c_other", sess.id); !errors.Is(err, dservice.ErrTerminalSessionGone) {
		t.Fatalf("wrong-room stop = %v", err)
	}

	// A naturally exited session is gone to Stop but still collectible.
	quick, err := store.Open(context.Background(), "c_stop", dservice.TerminalOpenRequest{Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if exited, _ := quick.Exited(); exited {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the quick session never exited")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := store.Stop("c_stop", quick.ID()); !errors.Is(err, dservice.ErrTerminalSessionGone) {
		t.Fatalf("exited stop = %v", err)
	}
	// The final Collect still answers — collect-after-natural-exit.
	err = store.Interact(context.Background(), "c_stop", quick.ID(), func(s dservice.TerminalSession) error {
		poll := s.Collect(context.Background(), time.Second, nil)
		if poll.Running {
			t.Error("collect on exited session reported running")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("collect after exit: %v", err)
	}
}

// A kill that fails propagates and leaves the session live; the retry
// after the fault clears ends it.
func TestStopKillErrorLeavesSessionLive(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	sess, fc := openFake(t, store, "c_killerr", dservice.TerminalOpenRequest{Command: "sleep 60"})

	fc.failKill.Store(true)
	if err := store.Stop("c_killerr", sess.id); err == nil || !strings.Contains(err.Error(), "signal refused") {
		t.Fatalf("failed kill = %v", err)
	}
	if live := liveIDs(store.Live("c_killerr")); live[sess.id].ID == 0 {
		t.Fatal("failed stop dropped the session from the live list")
	}

	fc.failKill.Store(false)
	if err := store.Stop("c_killerr", sess.id); err != nil {
		t.Fatalf("retry stop = %v", err)
	}
	if live := store.Live("c_killerr"); len(live) != 0 {
		t.Fatalf("live after stop = %+v", live)
	}
}

// The owner's stop reaches the whole process tree: a backgrounded child
// that would have outlived its leader never gets to write its marker.
func TestStopKillsTheProcessTree(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	dir := t.TempDir()
	marker := filepath.Join(dir, "survived")
	// The backgrounded job touches the marker half a second in; only a
	// leader-only kill lets it get there.
	command := "(sleep 0.4; touch " + marker + ") & wait"
	sess, err := store.Open(context.Background(), "c_tree", dservice.TerminalOpenRequest{Command: command})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Stop("c_tree", sess.ID()); err != nil {
		t.Fatalf("stop = %v", err)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a process-tree member survived the owner's stop")
	}
}

// changes collects the roster notices the store emits.
type changes struct {
	mu   sync.Mutex
	ids  []string
	seen chan struct{}
}

func (c *changes) fn(convID string) {
	c.mu.Lock()
	c.ids = append(c.ids, convID)
	c.mu.Unlock()
	select {
	case c.seen <- struct{}{}:
	default:
	}
}

func (c *changes) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.ids)
}

func (c *changes) waitFor(t *testing.T, want int, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for c.count() < want {
		if time.Now().After(deadline) {
			t.Fatalf("%s: got %d notices, want >= %d", what, c.count(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// OnChanged hears registration and exit for opted-in and default
// sessions alike — the live list's refresh signal.
func TestOnChangedNoticesRegisterAndExit(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	ch := &changes{seen: make(chan struct{}, 16)}
	store.OnChanged(ch.fn)

	// Registration fires for a session that never opted in.
	openFake(t, store, "c_note", dservice.TerminalOpenRequest{Command: "sleep 60"})
	ch.waitFor(t, 1, "the registration notice")

	// Exit fires too — the live row is gone.
	if _, err := store.Open(context.Background(), "c_note", dservice.TerminalOpenRequest{Command: "true"}); err != nil {
		t.Fatal(err)
	}
	ch.waitFor(t, 3, "register + exit notices")
}

// Roster loss notifies as well: opening past the room cap evicts the
// oldest session, and its death is a roster change like any other.
func TestOnChangedNoticesEviction(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	ch := &changes{seen: make(chan struct{}, 128)}
	store.OnChanged(ch.fn)

	for range maxSessionsPerRoom + 1 {
		openFake(t, store, "c_evict", dservice.TerminalOpenRequest{Command: "sleep 60"})
	}
	// 64 registrations + the 65th open's own notice, then the evicted
	// session's exit notice lands asynchronously.
	ch.waitFor(t, maxSessionsPerRoom+2, "the eviction notice")
}

// A successful owner stop on a wake:true session reports exactly one
// completion — stopped by owner, same session id — and nothing more.
func TestStopWakeSessionReportsStoppedOnce(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	var mu sync.Mutex
	var got []dservice.Completion
	seen := make(chan struct{}, 4)
	store.OnExit(func(_ string, c dservice.Completion) {
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
		seen <- struct{}{}
	})
	sess, _ := openFake(t, store, "c_wake", dservice.TerminalOpenRequest{Command: "sleep 60", Wake: true})

	if err := store.Stop("c_wake", sess.id); err != nil {
		t.Fatalf("stop = %v", err)
	}
	select {
	case <-seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the stopped session's exit was never reported")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("completions = %+v, want exactly one", got)
	}
	c := got[0]
	if c.Source != "session" || c.ID != strconv.Itoa(sess.id) || c.Status != "stopped" {
		t.Fatalf("completion = %+v", c)
	}
	if !strings.Contains(c.Detail, "stopped by owner") {
		t.Fatalf("detail = %q", c.Detail)
	}
	// And no second report follows.
	select {
	case <-seen:
		t.Fatalf("a second completion arrived: %+v", got)
	case <-time.After(400 * time.Millisecond):
	}
}

// A session that finished cleanly before the owner's kill landed keeps
// its natural outcome — exit zero is the completed result, not a stop.
func TestStopLandingOnCleanExitStillReportsExited(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	var mu sync.Mutex
	var got []dservice.Completion
	seen := make(chan struct{}, 4)
	store.OnExit(func(_ string, c dservice.Completion) {
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
		seen <- struct{}{}
	})
	sess, fc := openFake(t, store, "c_clean", dservice.TerminalOpenRequest{Command: "make", Wake: true})
	fc.exit = dservice.ProcessExit{Code: 0}

	if err := store.Stop("c_clean", sess.id); err != nil {
		t.Fatalf("stop = %v", err)
	}
	select {
	case <-seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the exit was never reported")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].Status != "exited" {
		t.Fatalf("completions = %+v, want one exited", got)
	}
}

// A stop whose signal fails claims nothing: when the process then
// dies on its own the exit reads as it naturally was — never a stop
// the owner did not land.
func TestFailedStopKeepsNaturalExitClassification(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	var mu sync.Mutex
	var got []dservice.Completion
	seen := make(chan struct{}, 4)
	store.OnExit(func(_ string, c dservice.Completion) {
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
		seen <- struct{}{}
	})
	sess, fc := openFake(t, store, "c_failstop", dservice.TerminalOpenRequest{Command: "sleep 60", Wake: true})

	fc.failKill.Store(true)
	if err := store.Stop("c_failstop", sess.id); err == nil {
		t.Fatal("a refused kill reported success")
	}
	// The process dies by itself afterwards — a signal death the owner
	// did not cause.
	fc.exit = dservice.ProcessExit{Signal: "signal: killed"}
	fc.finish()
	select {
	case <-seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the natural exit was never reported")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].Status != "failed" || strings.Contains(got[0].Detail, "stopped by owner") {
		t.Fatalf("completions = %+v, want the natural failure", got)
	}
}

// A stop whose signal lands before Kill returns still claims the end:
// the process is already dead and the watcher is already awake while the
// call is parked, so the claim must settle under the stop lock before
// the exit is classified — one stopped event, never a failed one.
func TestStopSignalBeforeReturnReportsStoppedOnce(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	var mu sync.Mutex
	var got []dservice.Completion
	seen := make(chan struct{}, 4)
	store.OnExit(func(_ string, c dservice.Completion) {
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
		seen <- struct{}{}
	})
	sess, fc := openFake(t, store, "c_slowkill", dservice.TerminalOpenRequest{Command: "sleep 60", Wake: true})

	gate := make(chan struct{}, 1)
	fc.killGate = gate
	fc.killEntered = make(chan struct{}, 1)
	// A parked Kill must never hold TerminateAll hostage on a failure.
	defer func() {
		select {
		case gate <- struct{}{}:
		default:
		}
	}()
	stopped := make(chan error, 1)
	go func() { stopped <- store.Stop("c_slowkill", sess.id) }()

	// Kill has ended the process and is parked before reporting — the
	// window where the watcher used to read an unclaimed ownerStop.
	select {
	case <-fc.killEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("Kill was never entered")
	}
	// Give the watcher room to reach the claim check mid-stop.
	time.Sleep(200 * time.Millisecond)

	gate <- struct{}{}
	if err := <-stopped; err != nil {
		t.Fatalf("stop = %v", err)
	}
	select {
	case <-seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the stopped session's exit was never reported")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].Status != "stopped" {
		t.Fatalf("completions = %+v, want exactly one stopped", got)
	}
}

// Stop and the reaper serialize on the session's stop lock: whichever
// arrives second sees the end the first landed — a gone answer or a
// clean reap, never a hang or a double claim.
func TestStopRacesTerminate(t *testing.T) {
	for i := range 20 {
		store := NewSessionStore(nil, nil)
		sess, _ := openFake(t, store, "c_race", dservice.TerminalOpenRequest{Command: "sleep 60"})
		var wg sync.WaitGroup
		var stopErr error
		wg.Add(2)
		go func() { defer wg.Done(); stopErr = store.Stop("c_race", sess.id) }()
		go func() { defer wg.Done(); store.Terminate("c_race", sess.id) }()
		wg.Wait()
		store.TerminateAll()
		if stopErr != nil && !errors.Is(stopErr, dservice.ErrTerminalSessionGone) {
			t.Fatalf("iteration %d: stop = %v", i, stopErr)
		}
	}
}

// The reaper cannot hang on a signal that failed: with no exit to
// wait for it returns after the bounded reader reap, and the session
// still reaps once the process ends on its own.
func TestReapDoesNotHangOnFailedKill(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	sess, fc := openFake(t, store, "c_reapfail", dservice.TerminalOpenRequest{Command: "sleep 60"})
	fc.failKill.Store(true)

	done := make(chan struct{})
	go func() {
		sess.Terminate()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(waitDelay + 3*time.Second):
		t.Fatal("Terminate waited on an exit that a failed kill can never produce")
	}
	// The process is still live work until it ends on its own.
	fc.failKill.Store(false)
	fc.exit = dservice.ProcessExit{Code: 0}
	fc.finish()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if exited, _ := sess.Exited(); exited {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the session never reaped after its natural exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Without the opt-in a stop ends the session silently — the roster
// notice still fires, the completion sink hears nothing.
func TestStopWithoutWakeReportsNoCompletion(t *testing.T) {
	store := NewSessionStore(nil, nil)
	defer store.TerminateAll()
	var mu sync.Mutex
	var got []dservice.Completion
	seen := make(chan struct{}, 4)
	store.OnExit(func(_ string, c dservice.Completion) {
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
		seen <- struct{}{}
	})
	sess, _ := openFake(t, store, "c_nowake", dservice.TerminalOpenRequest{Command: "sleep 60"})

	if err := store.Stop("c_nowake", sess.id); err != nil {
		t.Fatalf("stop = %v", err)
	}
	select {
	case <-seen:
		t.Fatalf("an unopted session reported: %+v", got)
	case <-time.After(400 * time.Millisecond):
	}
}
