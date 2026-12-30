//go:build !windows

package toolexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestSessionSurvivesCallContext(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	sess := open(t, store, dservice.TerminalOpenRequest{Command: "sleep 0.3; echo done"})
	ctx, cancel := context.WithCancel(context.Background())
	pollDone := make(chan dservice.TerminalPoll, 1)
	go func() { pollDone <- sess.Collect(ctx, 10*time.Second, nil) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	poll := <-pollDone
	if !poll.Running {
		t.Fatal("cancel must not kill the session")
	}
	final := collectUntil(t, sess, "done", 5*time.Second)
	if final.Running || !strings.Contains(final.Output, "done") {
		t.Fatalf("session did not finish after cancel: %+v", final)
	}
}

// TestSessionPipesStdinClosed pins codex's stdin_open=false contract: a
// pipes child reads EOF immediately (a blocked read can never be fed),
// and Write reports ErrTerminalStdinClosed — only the interrupt path
// remains.
func TestSessionPipesStdinClosed(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	fed := open(t, store, dservice.TerminalOpenRequest{Command: "read line; echo eof"})
	poll := collectUntil(t, fed, "eof", 5*time.Second)
	if !strings.Contains(poll.Output, "eof") {
		t.Fatalf("read did not hit closed stdin EOF: %q", poll.Output)
	}
	sess := open(t, store, dservice.TerminalOpenRequest{Command: "sleep 60"})
	if err := sess.Write([]byte("x\n")); !errors.Is(err, dservice.ErrTerminalStdinClosed) {
		t.Fatalf("write on pipes = %v, want ErrTerminalStdinClosed", err)
	}
}

func TestSessionInterruptBySignal(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	// exec keeps the command a single process: a bare "sleep 60" leaves
	// a shell that can fork its child in the same instant the group
	// signal lands — a child born after the kill's member snapshot is
	// never signaled and the shell defers its own exit waiting for it,
	// an inherent property of process-group signals, not of Interrupt.
	sess := open(t, store, dservice.TerminalOpenRequest{Command: "exec sleep 60"})
	if err := sess.Interrupt(); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	// Wait through the product primitive, not a hand-rolled poll: a poll
	// loop exits on the deadline compare right after its last Exited
	// probe and can miss an exit that already landed in the final sleep.
	// Collect re-checks exit state when it returns, so the same 5s bound
	// has no miss window.
	poll := sess.Collect(context.Background(), 5*time.Second, nil)
	if poll.Running {
		t.Fatal("session still alive after SIGINT")
	}
}

// TestExecSessionDeliversRunningID exercises the tool contract: a
// long-lived command yields the session-id header the model keys on.
func TestExecSessionDeliversRunningID(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	tool, err := NewExecSessionTool(store)
	if err != nil {
		t.Fatal(err)
	}
	ctx := dservice.WithConversationID(context.Background(), testConv)
	call := mustCall(t, "c1", `{"command":"sleep 60"}`, 1<<20)
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "Process running with session ID") {
		t.Fatalf("output = %q", res.Text)
	}
}

// TestExecSessionReportsOriginalBytes pins the pre-truncation count —
// the model must see the scale of what was collected before windowing.
func TestExecSessionReportsOriginalBytes(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	tool, err := NewExecSessionTool(store)
	if err != nil {
		t.Fatal(err)
	}
	ctx := dservice.WithConversationID(context.Background(), testConv)
	call := mustCall(t, "c1", `{"command":"printf hi"}`, 1<<20)
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "Original output: 2 bytes") {
		t.Fatalf("output = %q", res.Text)
	}
}

// TestExecSessionUndeliveredIDKills covers the orphan guard: a canceled
// ctx before the response lands must not leave a live session behind —
// the id never reached the model, so nothing could reap it later.
func TestExecSessionUndeliveredIDKills(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	tool, err := NewExecSessionTool(store)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(dservice.WithConversationID(context.Background(), testConv))
	call := mustCall(t, "c1", `{"command":"sleep 60","yield_time_ms":30000}`, 1<<20)
	done := make(chan error, 1)
	go func() {
		_, err := tool.Execute(ctx, call, nil)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("expected ctx error")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if n := len(store.rooms[testConv]); n != 0 {
		t.Fatalf("%d orphan sessions survived a canceled open", n)
	}
}

// TestWriteStdinCtrlC exercises the \x03 → interrupt mapping on pipes.
func TestWriteStdinCtrlC(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	// exec: single process — see TestSessionInterruptBySignal.
	sess := open(t, store, dservice.TerminalOpenRequest{Command: "exec sleep 60"})
	tool, err := NewWriteStdinTool(store)
	if err != nil {
		t.Fatal(err)
	}
	ctx := dservice.WithConversationID(context.Background(), testConv)
	call := mustCall(t, "c2", `{"session_id":`+itoa(sess.ID())+`,"chars":"\u0003"}`, 1<<20)
	if _, err := tool.Execute(ctx, call, nil); err != nil {
		t.Fatal(err)
	}
	poll := sess.Collect(context.Background(), 5*time.Second, nil)
	if poll.Running {
		t.Fatal("session survived Ctrl-C")
	}
}

// A session needs no workload supervisor: the store has no lease to
// fail, so a host without systemd, cgroup, or Job Object support runs
// commands exactly the same.
func TestSessionNeedsNoWorkloadBoundary(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	sess := open(t, store, dservice.TerminalOpenRequest{Command: "echo free"})
	poll := collectUntil(t, sess, "free", 5*time.Second)
	if poll.Running || poll.ExitCode != 0 || !strings.Contains(poll.Output, "free") {
		t.Fatalf("session = %+v", poll)
	}
}

// The leader's exit cleans the process group while its pid still pins
// the group id: a descendant whose stdio is redirected away from the
// session stream holds nothing the reader waits on, so only the group
// kill after the exit observation can reach it.
func TestSessionLeaderExitKillsRedirectedGroupMember(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "survived")
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	sess := open(t, store, dservice.TerminalOpenRequest{
		Command: "(sleep 2; touch " + marker + ") >/dev/null 2>&1 & echo done",
		Dir:     dir,
	})
	poll := collectUntil(t, sess, "done", 5*time.Second)
	if poll.Running || poll.ExitCode != 0 {
		t.Fatalf("session = %+v", poll)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a redirected group member survived the leader's exit")
	}
}

// Terminate and Interrupt racing a natural exit serialize on the gate:
// the session always publishes its exit, and no group signal can land
// after the reap recycled the id.
func TestSessionStopAndInterruptRaceExit(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	for i := 0; i < 30; i++ {
		sess := open(t, store, dservice.TerminalOpenRequest{Command: "sleep 0.05; exit 0"})
		go sess.Terminate()
		if i%2 == 0 {
			_ = sess.Interrupt()
		}
		poll := sess.Collect(context.Background(), 3*time.Second, nil)
		if poll.Running {
			t.Fatalf("iter %d: the session never published its exit", i)
		}
	}
}

// An explicit kill reaches the same redirected descendant through the
// process group while the leader is still alive.
func TestSessionKillKillsRedirectedGroupMember(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "survived")
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	sess := open(t, store, dservice.TerminalOpenRequest{
		Command: "(sleep 2; touch " + marker + ") >/dev/null 2>&1 & sleep 30",
		Dir:     dir,
	})
	time.Sleep(100 * time.Millisecond)
	sess.Terminate()
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a redirected group member survived the kill")
	}
}
