//go:build !windows

package toolexec

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestSessionSurvivesCallContext(t *testing.T) {
	store := NewSessionStore(nil, nil)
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
	store := NewSessionStore(nil, nil)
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
	store := NewSessionStore(nil, nil)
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
	store := NewSessionStore(nil, nil)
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
	store := NewSessionStore(nil, nil)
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
	store := NewSessionStore(nil, nil)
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
	store := NewSessionStore(nil, nil)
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
