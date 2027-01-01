//go:build !windows

package toolexec

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// waitFile reads the number a test command wrote, once it has.
func waitFile(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return n
			}
		}
	}
	t.Fatalf("%s was never written", path)
	return 0
}

// waitDead fails when pid still runs after a moment. A zombie is dead.
func waitDead(t *testing.T, pid int, what string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if system.ProcessStart(pid) == "" {
			return
		}
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("%s (pid %d) still runs", what, pid)
}

// stop_session ends the process, returns what was not read yet, and says who
// ended it; the room hears nothing more about an end its agent asked for.
func TestStopSessionTool(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	store.OnExit(func(_ string, c dservice.Completion) { t.Errorf("reported %+v", c) })
	tool, err := NewStopSessionTool(store)
	if err != nil {
		t.Fatal(err)
	}
	// Ctrl-C does not end this one.
	sess, err := store.Open(t.Context(), "c1", dservice.TerminalOpenRequest{Command: "trap '' INT; echo ready; while :; do sleep 0.1; done", Wake: true})
	if err != nil {
		t.Fatal(err)
	}
	for !strings.Contains(peek(sess.(*terminalSession)), "ready") {
		time.Sleep(10 * time.Millisecond)
	}
	if err := sess.Interrupt(); err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(testContext(), mustCall(t, "s1", fmt.Sprintf(`{"session_id":%d}`, sess.ID()), 0), nil)
	if err != nil || !strings.HasPrefix(res.Text, "Process exited (stopped by agent)\n") || !strings.Contains(res.Text, "ready") {
		t.Fatalf("stop = %q, %v", res.Text, err)
	}
	// An id that names nothing answers what does run.
	other, _ := openFake(t, store, "c1", dservice.TerminalOpenRequest{Command: "sleep 60", Description: "Serve the docs"})
	_, err = tool.Execute(testContext(), mustCall(t, "s2", `{"session_id":7}`, 0), nil)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("running in this thread: %d (Serve the docs)", other.id)) {
		t.Fatalf("unknown id = %v", err)
	}
	time.Sleep(4 * postExitDrainWait) // the watcher had its chance to report
}

// skipUnlessLinux guards what only the Linux process table can prove here: a
// pty, setsid(1), and another process's environment.
func skipUnlessLinux(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("needs Linux")
	}
}

// peek reads a session's undrained output without taking it.
func peek(s *terminalSession) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.pending)
}

// The owner's stop reads as theirs on the agent's next poll, whether or not
// the session asked to wake the room, and a crash never does.
func TestPollNamesTheOwnersStop(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	tool, err := NewWriteStdinTool(store)
	if err != nil {
		t.Fatal(err)
	}
	poll := func(id int) string {
		res, err := tool.Execute(testContext(), mustCall(t, "p", fmt.Sprintf(`{"session_id":%d}`, id), 0), nil)
		if err != nil {
			t.Fatal(err)
		}
		return res.Text
	}
	stopped, _ := openFake(t, store, "c1", dservice.TerminalOpenRequest{Command: "sleep 60"})
	if err := store.Stop("c1", stopped.id, dservice.StoppedByUser); err != nil {
		t.Fatal(err)
	}
	if got := poll(stopped.id); !strings.HasPrefix(got, "Process exited (stopped by user)\n") {
		t.Fatalf("poll after the owner's stop = %q", got)
	}
	crashed, child := openFake(t, store, "c1", dservice.TerminalOpenRequest{Command: "sleep 60"})
	child.finish()
	if got := poll(crashed.id); !strings.HasPrefix(got, "Process exited (signal: killed)\n") {
		t.Fatalf("poll after a crash = %q", got)
	}
}

// Without opt-in, the owner's stop still reaches the room — quietly, for its
// next turn — and any other end stays unreported.
func TestOwnerStopReachesARoomThatDidNotOptIn(t *testing.T) {
	store := NewSessionStore(nil)
	defer store.TerminateAll()
	got := make(chan dservice.Completion, 4)
	store.OnExit(func(_ string, c dservice.Completion) { got <- c })
	_, crashed := openFake(t, store, "c1", dservice.TerminalOpenRequest{Command: "sleep 60"})
	crashed.finish()
	sess, _ := openFake(t, store, "c1", dservice.TerminalOpenRequest{Command: "sleep 60"})
	if err := store.Stop("c1", sess.id, dservice.StoppedByUser); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-got:
		if c.ID != strconv.Itoa(sess.id) || c.Status != "stopped" || c.Detail != "stopped by owner" || !c.Quiet {
			t.Fatalf("completion = %+v", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stop was never reported")
	}
	select {
	case c := <-got:
		t.Fatalf("also reported %+v", c)
	case <-time.After(4 * postExitDrainWait):
	}
}

// A stop ends what left the process group too: a shell with job control gives
// every background job a group of its own, and setsid leaves the session.
func TestStopReachesOtherProcessGroups(t *testing.T) {
	for name, req := range map[string]dservice.TerminalOpenRequest{
		"job control": {TTY: true, Command: `set -m; sleep 300 & echo $! > "$OUT"; wait`},
		"own session": {Command: `setsid sh -c 'echo $$ > "$OUT"; exec sleep 300' & wait`},
	} {
		t.Run(name, func(t *testing.T) {
			skipUnlessLinux(t)
			out := filepath.Join(t.TempDir(), "pid")
			req.Command = "OUT=" + out + "; export OUT; " + req.Command
			store := NewSessionStore(nil)
			defer store.TerminateAll()
			sess, err := store.Open(t.Context(), "c1", req)
			if err != nil {
				t.Fatal(err)
			}
			pid := waitFile(t, out)
			if pgid, err := syscall.Getpgid(pid); err != nil || pgid == sess.(*terminalSession).child.(*localChild).cmd.Process.Pid {
				t.Fatalf("the test process must have left the group: pgid %d, %v", pgid, err)
			}
			if err := store.Stop("c1", sess.ID(), dservice.StoppedByUser); err != nil {
				t.Fatal(err)
			}
			waitDead(t, pid, "the background process")
		})
	}
}

// The same holds for a command the 4-minute limit or the owner ends.
func TestExecTimeoutReachesOtherProcessGroups(t *testing.T) {
	skipUnlessLinux(t)
	out := filepath.Join(t.TempDir(), "pid")
	if _, err := newTool(t).Execute(testContext(), mustCall(t, "tree",
		fmt.Sprintf(`{"command":"setsid sh -c 'echo $$ > %s; exec sleep 300' & wait","timeout_ms":1000}`, out), 0), nil); err != nil {
		t.Fatal(err)
	}
	waitDead(t, waitFile(t, out), "the background process")
}

// memoryRecords is the ledger in memory: it outlives a store the way the
// database outlives a server.
type memoryRecords struct {
	mu   sync.Mutex
	rows []drepo.ExecSession
}

func (m *memoryRecords) Put(_ context.Context, s drepo.ExecSession) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = append(m.rows, s)
	return nil
}

func (m *memoryRecords) Delete(_ context.Context, convID string, id int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range m.rows {
		if s.ConversationID == convID && s.SessionID == id {
			m.rows = append(m.rows[:i:i], m.rows[i+1:]...)
			return nil
		}
	}
	return nil
}

func (m *memoryRecords) List(context.Context) ([]drepo.ExecSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]drepo.ExecSession(nil), m.rows...), nil
}

// A session that ends while its server runs leaves no record, however it ends.
func TestEndedSessionsLeaveNoRecord(t *testing.T) {
	store, records := NewSessionStore(nil), &memoryRecords{}
	defer store.TerminateAll()
	store.Record(records)
	_, exits := openFake(t, store, "c1", dservice.TerminalOpenRequest{Command: "a"})
	stopped, _ := openFake(t, store, "c1", dservice.TerminalOpenRequest{Command: "b"})
	openFake(t, store, "c2", dservice.TerminalOpenRequest{Command: "c"})
	if rows, _ := records.List(t.Context()); len(rows) != 3 {
		t.Fatalf("records while running = %+v", rows)
	}
	exits.finish()
	if err := store.Stop("c1", stopped.id, dservice.StoppedByAgent); err != nil {
		t.Fatal(err)
	}
	store.TerminateConversation("c2")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		rows, _ := records.List(t.Context())
		if len(rows) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("records left behind = %+v", rows)
		}
	}
}

// A server that died leaves its sessions running and recorded. The next one
// ends them — also when the session's own shell is gone — and tells each room.
func TestNextServerEndsAndReportsLeftovers(t *testing.T) {
	skipUnlessLinux(t)
	dir := t.TempDir()
	records := &memoryRecords{}
	dead := NewSessionStore(nil) // never shut down: this server was killed
	dead.Record(records)
	open := func(name string, wake bool) (*terminalSession, int) {
		out := filepath.Join(dir, name)
		sess, err := dead.Open(t.Context(), "c1", dservice.TerminalOpenRequest{
			Command: "sleep 300 & echo $! > '" + out + "'; wait", Description: name, Wake: wake,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sess.(*terminalSession), waitFile(t, out)
	}
	whole, wholeChild := open("Serve the docs", false)
	headless, _ := open("Train the model", true)
	rows, _ := records.List(t.Context())
	// The second shell ended while no server was there to end its group: only
	// the group's id and the mark still say whose the child is.
	stray, strayPID := strayMember(t, "c1")
	rows[1].PID, rows[1].ProcessStart = stray.PID, stray.ProcessStart
	// A pid another process owns by now must not be touched.
	bystander, _ := open("Unrelated", false)
	recycled := drepo.ExecSession{ConversationID: "c1", SessionID: 1, Label: "Gone long ago", PID: bystander.child.(*localChild).cmd.Process.Pid, ProcessStart: rows[0].ProcessStart + "0"}

	next := NewSessionStore(nil)
	next.Record(&memoryRecords{rows: append(rows, recycled)})
	var got []dservice.Completion
	next.OnExit(func(convID string, c dservice.Completion) {
		if convID != "c1" {
			t.Errorf("reported to %s", convID)
		}
		got = append(got, c)
	})
	cut, err := next.EndLeftovers(t.Context())
	if err != nil || len(cut) != 3 {
		t.Fatalf("cut = %+v, %v", cut, err)
	}
	waitDead(t, wholeChild, "a leftover session's child")
	waitDead(t, strayPID, "a leftover whose shell had ended")
	if system.ProcessStart(bystander.child.(*localChild).cmd.Process.Pid) == "" {
		t.Fatal("a process that reuses a recorded pid was killed")
	}
	next.SettleCut(t.Context(), cut)
	if len(got) != 3 || got[0].ID != strconv.Itoa(whole.id) || !got[0].Quiet || got[1].ID != strconv.Itoa(headless.id) || got[1].Quiet ||
		got[1].Status != "stopped" || got[1].Detail != "ended by a nusashell restart\nIt ran: Train the model" {
		t.Fatalf("reported = %+v", got)
	}
	if again, err := next.EndLeftovers(t.Context()); err != nil || len(again) != 0 {
		t.Fatalf("records after settling = %+v, %v", again, err)
	}
	dead.TerminateAll()
}

// strayMember starts a process group whose leader ends and whose member lives
// on, marked as a session of convID.
func strayMember(t *testing.T, convID string) (leader drepo.ExecSession, pid int) {
	t.Helper()
	out, gate := filepath.Join(t.TempDir(), "pid"), filepath.Join(t.TempDir(), "gate")
	cmd, _ := sessionCommand("sleep 300 & echo $! > " + out + "; until [ -e " + gate + " ]; do sleep 0.01; done")
	cmd.Env = sessionEnv(os.Environ(), convID)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid = waitFile(t, out)
	leader = drepo.ExecSession{PID: cmd.Process.Pid, ProcessStart: system.ProcessStart(cmd.Process.Pid)}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	return leader, pid
}

// A clean shutdown keeps the records, so the rooms hear about it at the next
// start, and leaves no process.
func TestShutdownKeepsTheRecords(t *testing.T) {
	store, records := NewSessionStore(nil), &memoryRecords{}
	store.Record(records)
	store.OnExit(func(_ string, c dservice.Completion) { t.Errorf("reported %+v", c) })
	sess, err := store.Open(t.Context(), "c1", dservice.TerminalOpenRequest{Command: "sleep 300", Wake: true})
	if err != nil {
		t.Fatal(err)
	}
	pid := sess.(*terminalSession).child.(*localChild).cmd.Process.Pid
	store.TerminateAll()
	waitDead(t, pid, "the session")
	time.Sleep(4 * postExitDrainWait)
	if rows, _ := records.List(t.Context()); len(rows) != 1 || rows[0].SessionID != sess.ID() || !rows[0].Wake {
		t.Fatalf("records = %+v", rows)
	}
}
