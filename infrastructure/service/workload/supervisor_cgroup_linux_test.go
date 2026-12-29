//go:build linux

package workload

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// newRealCgroupSupervisor builds a supervisor on the own-cgroup backend
// against the host's real cgroupfs, under a unique instance directory the
// shared nusashellworkloads holds. It is opt-in — NSWORK_REAL_CGROUP=1 —
// and skips unless the own-cgroup preflight already passes: run it
// inside a delegated cgroup (a `systemd-run --user --scope -p
// Delegate=yes` unit carrying the user.delegate mark, or a container that
// allows cgroup writes).
func newRealCgroupSupervisor(t *testing.T, memoryMax int64) (*Supervisor, *cgroupBackend) {
	t.Helper()
	if os.Getenv("NSWORK_REAL_CGROUP") == "" {
		t.Skip("set NSWORK_REAL_CGROUP=1 inside a delegated cgroup to run the real cgroup test")
	}
	b := &cgroupBackend{
		wc:       system.NewWorkloadCgroup(),
		instance: "nsworktest" + strings.ReplaceAll(newUnitName(), "-", ""),
	}
	if err := b.wc.Preflight(); err != nil {
		t.Skipf("own-cgroup preflight does not pass here: %v", err)
	}
	sup := newSupervisor(b, memoryMax, nil)
	t.Cleanup(sup.Close)
	if sup.Mode() != dservice.WorkloadHard {
		t.Skipf("own-cgroup boundary unavailable on this host: %v", sup.probeErr)
	}
	return sup, b
}

// TestSupervisorRealCgroup runs the whole lease lifecycle against
// NusaShell's own cgroup v2 backend: a hog under the total cap dies as a
// whole-workload OOM and Finish confirms it, a survives lease keeps its
// main process while only the child dies, and Close removes the
// instance's cgroup tree.
func TestSupervisorRealCgroup(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH — cannot run the allocator fixture")
	}
	sup, b := newRealCgroupSupervisor(t, 300<<20)

	hog, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("hog lease: %v", err)
	}
	hogCmd := exec.Command("python3", "-c", "x=[]\nwhile True:\n    x.append(bytearray(64*1024*1024))\n")
	var stderr bytes.Buffer
	hogCmd.Stderr = &stderr
	if err := hog.Start(hogCmd); err != nil {
		hog.Finish(nil)
		t.Fatalf("hog start: %v", err)
	}
	hogDir := filepath.Join(b.leaseRoot, hog.unit)
	if raw, err := os.ReadFile(filepath.Join(hogDir, "memory.oom.group")); err != nil || strings.TrimSpace(string(raw)) != "1" {
		_ = hogCmd.Process.Kill()
		hog.Finish(nil)
		t.Fatalf("lease memory.oom.group = %q (%v), want 1 for an ends-whole lease", raw, err)
	}
	done := make(chan error, 1)
	go func() { done <- hogCmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-done:
		if waitErr == nil {
			t.Fatalf("allocator exited cleanly — the total cap did not bound it (stderr: %s)", stderr.String())
		}
		t.Logf("allocator ended: %v", waitErr)
	case <-time.After(60 * time.Second):
		_ = hogCmd.Process.Kill()
		t.Fatalf("allocator outlived 60s under a 300MiB cap — memory.max not enforced")
	}
	if !hog.Finish(waitErr) {
		t.Fatalf("own-cgroup OOM kill not confirmed by memory.events (stderr: %s)", stderr.String())
	}
	if _, err := os.Stat(hogDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lease cgroup %s still exists after Finish: %v", hogDir, err)
	}

	// Survives: only the child allocating without bound dies — the shell
	// prints its line after it and exits 0, and Finish reports no lease
	// kill.
	surv, err := sup.Lease(dservice.WorkloadSurvives)
	if err != nil {
		t.Fatalf("survives lease: %v", err)
	}
	shell := exec.Command("sh", "-c", `python3 -c 'x=[]
while True:
    x.append(bytearray(64*1024*1024))
'
echo SURVIVES-OK
`)
	var out bytes.Buffer
	shell.Stdout, shell.Stderr = &out, &out
	if err := surv.Start(shell); err != nil {
		surv.Finish(nil)
		t.Fatalf("survives start: %v", err)
	}
	waitErr = shell.Wait()
	if waitErr != nil {
		t.Fatalf("survives shell did not exit cleanly: %v (output: %s)", waitErr, out.String())
	}
	if !strings.Contains(out.String(), "SURVIVES-OK") {
		t.Fatalf("shell did not print after the child died: %q", out.String())
	}
	if surv.Finish(waitErr) {
		t.Fatal("a survives lease must not report the lease kill when only the child died")
	}

	// Close releases the instance cgroup: the tree and the now-empty
	// shared workloads cgroup are gone.
	instanceDir := b.leaseRoot
	workloadsDir := filepath.Dir(instanceDir)
	sup.Close()
	if _, err := os.Stat(instanceDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("instance cgroup %s still exists after Close: %v", instanceDir, err)
	}
	if _, err := os.Stat(workloadsDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the empty shared workloads cgroup %s still exists after Close: %v", workloadsDir, err)
	}
}
