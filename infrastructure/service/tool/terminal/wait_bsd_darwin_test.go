//go:build darwin

package toolexec

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// awaitProbe polls probeExit until want or the deadline — a child needs
// a moment to actually exit after Start returns.
func awaitProbe(t *testing.T, pid int, want exitProbe) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := probeExit(pid)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("probeExit(%d) = %v, want %v", pid, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// probeExit must read the kernel's process state: SZOMB for our own
// unreaped child, never for a live one. This is the observation xnu's
// edge-triggered NOTE_EXIT knote cannot deliver after the fact.
func TestProbeExitReadsZombieState(t *testing.T) {
	zombie := exec.Command("true")
	if err := zombie.Start(); err != nil {
		t.Fatal(err)
	}
	defer zombie.Wait() // reap whatever state the probe left
	awaitProbe(t, zombie.Process.Pid, probeExited)

	live := exec.Command("sleep", "30")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	defer live.Process.Kill()
	defer live.Wait()
	if got := probeExit(live.Process.Pid); got != probeRunning {
		t.Fatalf("probeExit on a live process = %v, want probeRunning", got)
	}
}

// A leader that is already a zombie before the kqueue registration —
// the late-registration case xnu cannot report — must still count as
// an observed exit, so the group kill stays safe.
func TestWaitExitObservesPreZombieLeader(t *testing.T) {
	cmd := exec.Command("true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	awaitProbe(t, pid, probeExited)

	if !waitExit(&procGate{}, pid) {
		t.Fatal("waitExit did not confirm the already-zombie leader")
	}
	_ = cmd.Wait()
}
