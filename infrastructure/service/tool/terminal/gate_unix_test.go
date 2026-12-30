//go:build linux || darwin || freebsd || netbsd || openbsd

package toolexec

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The gate is the fix for the pgid-reuse hazard: once wait seals it,
// every signal path — the group kill, exec Cancel, the session
// interrupt — is refused, so nothing can signal a process group whose
// leader was already reaped. The seal must land before cmd.Wait: only
// then is the leader still unreaped and its pid still pinning the
// group id the final kill targets.
func TestProcGateRefusesSignalsAfterSeal(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	g := &procGate{}

	// A signal while the gate is open reaches the group.
	if err := g.signal(cmd, syscall.SIGTERM); err != nil {
		t.Fatalf("signal before seal = %v", err)
	}
	// Seal while the leader is still unreaped — the only ordering the
	// design allows — then let cmd.Wait do the reap.
	g.seal(pid, true)
	if err := cmd.Wait(); err == nil {
		t.Fatal("SIGTERM did not reap the sleeper")
	}

	// Every signal path is now refused: the group id may be recycled.
	if err := g.signal(cmd, syscall.SIGKILL); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("signal after seal = %v, want ErrProcessDone", err)
	}
	if err := g.cancel(cmd); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("cancel after seal = %v, want ErrProcessDone", err)
	}
	child := &localChild{cmd: cmd, handle: &procHandle{gate: g}}
	if err := child.interruptGroup(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("interruptGroup after seal = %v, want ErrProcessDone", err)
	}
}

// wait seals the gate before it returns: a signal attempted after the
// reap is refused, which is what keeps a recycled pgid safe.
func TestWaitSealsGateBeforeReturning(t *testing.T) {
	cmd := exec.Command(shProgram(), "-c", "exit 3")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	h := &procHandle{gate: &procGate{}}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := wait(cmd, h); err == nil {
		t.Fatal("wait reported no exit error for exit 3")
	}
	if err := h.gate.signal(cmd, syscall.SIGKILL); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("signal after wait = %v, want ErrProcessDone — the gate was still open", err)
	}
}

// A cancel that lands after the exit was observed must report
// process-done: exec reads os.ErrProcessDone as "already finished" and
// surfaces the command's real exit status, while a nil would inject a
// spurious context.Canceled over a clean exit.
func TestCancelAfterObservedExitReportsProcessDone(t *testing.T) {
	cmd := exec.Command(shProgram(), "-c", "exit 0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	h := &procHandle{gate: &procGate{}}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := wait(cmd, h); err != nil {
		t.Fatalf("wait = %v, want a clean exit 0", err)
	}
	if err := h.gate.cancel(cmd); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("cancel after observed exit = %v, want ErrProcessDone", err)
	}
}

// When the exit observer fails, the gate seals unconfirmed: the group
// id is off-limits but the leader's own pid is still pinned while
// unreaped, so a later signal must still be able to stop the command —
// by pid alone, never by group.
func TestUnconfirmedSealFallsBackToLeaderKill(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "descendant-ready")
	marker := filepath.Join(dir, "descendant-survived")
	// The backgrounded subshell announces itself, then writes the marker
	// a second later; only a leader-only kill lets it live long enough
	// to prove the fallback never signaled the group.
	cmd := exec.Command(shProgram(), "-c", "(touch "+ready+"; sleep 1; touch "+marker+") & wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	// Wait until the descendant exists before signaling, so the kill
	// cannot land before the subshell forks.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the backgrounded descendant never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	g := &procGate{}
	// The observer-failure seal: closed, exit unconfirmed, no group kill.
	g.seal(pid, false)

	if err := g.signal(cmd, syscall.SIGKILL); err != nil {
		t.Fatalf("fallback signal = %v", err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("the leader survived the fallback kill")
	}
	deadline = time.Now().Add(4 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			return // descendant survived: the fallback was leader-only
		}
		if time.Now().After(deadline) {
			t.Fatal("the descendant died too — the fallback signaled the group")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitExit blocks outside the gate mutex, so a signal can always land
// while the observer waits — a mutex held across the wait would hang
// every stop path behind a sleeping command.
func TestSignalDuringBlockedObservation(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &procHandle{gate: &procGate{}}
	waited := make(chan error, 1)
	go func() { waited <- wait(cmd, h) }()
	// Give waitExit a beat to block inside the observer.
	time.Sleep(100 * time.Millisecond)

	signaled := make(chan error, 1)
	go func() { signaled <- h.gate.signal(cmd, syscall.SIGKILL) }()
	select {
	case err := <-signaled:
		if err != nil {
			t.Fatalf("signal during observation = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("signal blocked behind the exit observer — the gate mutex is held during wait")
	}
	if err := <-waited; err == nil {
		t.Fatal("wait reported no error after the SIGKILL")
	}
}
