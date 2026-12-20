//go:build !windows

package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// A probe whose context dies mid-initialize must not leave the harness
// running: the client's Close is the only reaper, and it has to actually
// reach the process — SIGTERM the group, wait, SIGKILL, reap — so the pid
// is really gone, not a zombie.
func TestProbeKillsTheChildWhenItsDeadlineExpires(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh and process-group signals are unix-only")
	}
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	pidFile := filepath.Join(t.TempDir(), "pid")
	a, err := aggregate.NewAgent("stuck", "Stuck", "sh",
		[]string{"-c", "echo $$ > " + pidFile + "; exec sleep 30"}, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = rt.Probe(ctx, &a)
	if err == nil {
		t.Fatal("a harness that never answers must fail the probe")
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the child never wrote its pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("pid file = %q: %v", raw, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid %d still answers after %v — the deadline did not reap it", pid, time.Since(start))
		}
		time.Sleep(50 * time.Millisecond)
	}
	rt.mu.Lock()
	procs := len(rt.procs)
	rt.mu.Unlock()
	if procs != 0 {
		t.Fatalf("procs = %d, want the probe to leave nothing registered", procs)
	}
}
