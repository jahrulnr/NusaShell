//go:build !windows

package toolexec

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exec never consults the workload supervisor: there is no lease to
// fail, so a host without systemd, cgroup, or Job Object support runs
// commands exactly the same.
func TestLocalRunnerNeedsNoWorkloadBoundary(t *testing.T) {
	runner := NewLocalRunner(nil, "")
	var out bytes.Buffer
	res, err := runner.Run(t.Context(), "echo free && exit 0", "", nil, &out)
	if err != nil || res.Code != 0 || !strings.Contains(out.String(), "free") {
		t.Fatalf("run = %+v, %v, output %q", res, err, out.String())
	}
}

// A descendant whose stdio is redirected away from the pipes holds
// nothing Wait watches: the leader exits at once, and only the group
// cleanup after the reap can reach what it left.
func TestLocalRunnerLeaderExitKillsRedirectedGroupMember(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "survived")
	// The background subshell's stdio goes to /dev/null, so Run returns
	// as soon as the leader exits; the subshell would touch the marker
	// one second in — only the group kill lands first.
	command := "(sleep 1.0; touch " + marker + ") >/dev/null 2>&1 & echo bg"
	runner := NewLocalRunner(nil, "")
	var out bytes.Buffer
	start := time.Now()
	res, err := runner.Run(t.Context(), command, dir, nil, &out)
	if err != nil || res.Code != 0 {
		t.Fatalf("run = %+v, %v", res, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Run blocked %s on a descendant that holds no pipe", elapsed)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a redirected group member survived the leader's exit")
	}
}

// A ctx cancel racing the leader's natural exit serializes on the gate:
// the signal either lands while the group id is still pinned or is
// refused, and the run still reports a sane exit.
func TestLocalRunnerCancelRacesExit(t *testing.T) {
	runner := NewLocalRunner(nil, "")
	for i := 0; i < 30; i++ {
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			time.Sleep(time.Duration(i%7) * 5 * time.Millisecond)
			cancel()
		}()
		var out bytes.Buffer
		res, err := runner.Run(ctx, "exit 0", t.TempDir(), nil, &out)
		if err != nil {
			// A cancel that lands before Start refuses the launch —
			// the command never ran, which is a valid interleaving.
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("run %d: %v", i, err)
			}
			continue
		}
		if res.Code != 0 && res.Signal == "" && res.Err == nil {
			t.Fatalf("run %d: unexpected exit %+v", i, res)
		}
	}
}

// The deadline's group kill must reach a redirected descendant the same
// way it reaches the foreground command holding the pipe.
func TestLocalRunnerTimeoutKillsRedirectedGroupMember(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "survived")
	command := "(sleep 1.5; touch " + marker + ") >/dev/null 2>&1 & sleep 30"
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	runner := NewLocalRunner(nil, "")
	var out bytes.Buffer
	start := time.Now()
	res, err := runner.Run(ctx, command, dir, nil, &out)
	if err != nil {
		t.Fatalf("Run returned a Go error: %v", err)
	}
	if res.Code == 0 && res.Signal == "" && res.Err == nil {
		t.Fatalf("timed-out run exited cleanly: %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Run took %s after the deadline — the group survived", elapsed)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a redirected group member survived the timeout kill")
	}
}
