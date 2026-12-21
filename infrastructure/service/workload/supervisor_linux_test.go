//go:build linux

package workload

import (
	"bytes"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// newRealScopeSupervisor builds a supervisor on a unique scratch slice so
// the real-scope tests never touch the production workload slice. It
// pre-seeds an operator CPU quota when asked, then skips when the host
// cannot run scopes.
func newRealScopeSupervisor(t *testing.T, capBytes int64, existingQuota string) (*Supervisor, string) {
	t.Helper()
	slice := strings.ReplaceAll(newUnitName(), "-", "") + ".slice"
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "--user", "stop", slice).Run()
		_ = exec.Command("systemctl", "--user", "revert", slice).Run()
	})
	if existingQuota != "" {
		if out, err := exec.Command("systemctl", "--user", "set-property", "--runtime", slice, "CPUQuota="+existingQuota).CombinedOutput(); err != nil {
			t.Skipf("test slice unavailable: %v (%s)", err, out)
		}
	}
	sup := newSupervisor(linuxBackend{slice: slice}, capBytes, 10, nil)
	t.Cleanup(sup.Close)
	if sup.Mode() != dservice.WorkloadHard {
		t.Skipf("workload scopes unavailable on this host: %v", sup.probeErr)
	}
	return sup, slice
}

// TestSupervisorRealScope runs the whole lease lifecycle against the
// host's real systemd --user manager and reads the kernel cgroup limits
// from inside the scope. It skips — loudly — when scopes cannot be
// created here.
func TestSupervisorRealScope(t *testing.T) {
	sup, slice := newRealScopeSupervisor(t, 64<<20, "25%")
	lease, err := sup.Lease()
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	var out bytes.Buffer
	cmd := exec.Command("sh", "-c", `
IFS=: read -r hierarchy controllers cgroup < /proc/self/cgroup || exit 1
parent=${cgroup%/*}
grandparent=${parent%/*}
printf '%s\n' "${parent##*/}"
cat "/sys/fs/cgroup$grandparent/cpu.max"
cat "/sys/fs/cgroup$cgroup/memory.max"
`)
	cmd.Stdout = &out
	if err := lease.Start(cmd); err != nil {
		lease.Finish()
		t.Fatalf("start: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if lease.Finish() {
		t.Fatal("clean exit reported a memory-limit kill")
	}
	fields := strings.Fields(out.String())
	// The scope's parent is the lease's own slice — a direct child of the
	// scratch slice, which is also where the operator CPU quota lives.
	childPrefix := strings.TrimSuffix(slice, ".slice") + "-"
	if len(fields) != 4 || !strings.HasPrefix(fields[0], childPrefix) ||
		!strings.HasSuffix(fields[0], ".slice") || fields[3] != "67108864" {
		t.Fatalf("workload cgroup limits = %q; want a child slice of %s and memory.max 67108864", out.String(), slice)
	}
	quota, quotaErr := strconv.Atoi(fields[1])
	period, periodErr := strconv.Atoi(fields[2])
	if quotaErr != nil || periodErr != nil || quota <= 0 || 4*quota != period {
		t.Fatalf("cpu.max = %q; want operator quota of 25%%", fields[1:3])
	}
}

// TestSupervisorRealOOMKill proves the full detection path: a workload
// that exceeds its per-job memory is killed by the kernel OOM killer and
// the lease confirms it through the lease slice's memory.events — the
// slice outlives the scope, so the read is not a race — not from the
// bare signal.
func TestSupervisorRealOOMKill(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH — cannot run the allocator fixture")
	}
	sup, _ := newRealScopeSupervisor(t, 48<<20, "")
	lease, err := sup.Lease()
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	// Touch pages as fast as the allocator can — 64 MiB chunks, no
	// sleep — until the 48 MiB scope limit kills it. Swap is disabled
	// inside the scope, so reclaim cannot postpone the kill.
	cmd := exec.Command("python3", "-c",
		"x=[]\nwhile True:\n    x.append(bytearray(64*1024*1024))\n")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := lease.Start(cmd); err != nil {
		lease.Finish()
		t.Fatalf("start: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("allocator exited cleanly — the scope did not bound it (stderr: %s)", stderr.String())
		}
		t.Logf("allocator ended: %v (stderr: %s)", err, stderr.String())
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("allocator outlived 60s inside a 48MiB scope — memory.max not enforced (stderr: %s)", stderr.String())
	}
	if !lease.Finish() {
		t.Fatalf("OOM kill not confirmed by the slice's memory.events (stderr: %s)", stderr.String())
	}
}
