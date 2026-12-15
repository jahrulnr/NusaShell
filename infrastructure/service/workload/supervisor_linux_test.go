//go:build linux

package workload

import (
	"bytes"
	"os/exec"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// TestSupervisorRealScope runs the whole lease lifecycle against the
// host's real systemd --user manager. It skips — loudly — when scopes
// cannot be created here.
func TestSupervisorRealScope(t *testing.T) {
	sup := New(64<<20, 0.5, nil)
	if sup == nil {
		t.Skip("no workload supervisor on this platform")
	}
	if sup.Mode() != dservice.WorkloadHard {
		t.Skipf("workload scopes unavailable on this host: %v", sup.probeErr)
	}
	lease, err := sup.Lease()
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	var out bytes.Buffer
	cmd := exec.Command("sh", "-c", "echo scope-ok")
	cmd.Stdout = &out
	lease.Apply(cmd)
	if err := cmd.Start(); err != nil {
		lease.Finish()
		t.Fatalf("start: %v", err)
	}
	lease.Started()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if lease.Finish() {
		t.Fatal("clean exit reported a memory-limit kill")
	}
	if out.String() != "scope-ok\n" {
		t.Fatalf("output = %q, want scope-ok", out.String())
	}
}

// TestSupervisorRealOOMKill proves the full detection path: a workload
// that exceeds its per-job memory is killed by the kernel OOM killer and
// the lease confirms it through the scope's memory.events — not from the
// bare signal.
func TestSupervisorRealOOMKill(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH — cannot run the allocator fixture")
	}
	sup := New(48<<20, 0.5, nil)
	if sup == nil || sup.Mode() != dservice.WorkloadHard {
		t.Skip("workload scopes unavailable on this host")
	}
	lease, err := sup.Lease()
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	// Touch pages as fast as the allocator can — 64 MiB chunks, no
	// sleep — until the 48 MiB scope limit kills it. Swap is disabled
	// inside the scope, so reclaim cannot postpone the kill.
	cmd := exec.Command("python3", "-c",
		"x=[]\nwhile True:\n    x.append(bytearray(64*1024*1024))\n")
	lease.Apply(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		lease.Finish()
		t.Fatalf("start: %v", err)
	}
	lease.Started()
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
		t.Fatalf("OOM kill not confirmed by the scope's memory.events (stderr: %s)", stderr.String())
	}
}
