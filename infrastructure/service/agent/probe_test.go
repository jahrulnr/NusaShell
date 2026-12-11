package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func probeCandidate(t *testing.T, id string, env map[string]string) *aggregate.Agent {
	t.Helper()
	a, err := aggregate.NewAgent(id, id, buildFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetEnv(env); err != nil {
		t.Fatal(err)
	}
	return &a
}

func TestProbeAnswersAndLeavesNothingBehind(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	a := probeCandidate(t, "candidate", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	probe, err := rt.Probe(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if probe.AuthNeeded {
		t.Fatalf("probe = %+v, want no sign-in needed", probe)
	}
	for _, want := range []string{"fake-fast", "fake-smart"} {
		if !slices.Contains(probe.Models, want) {
			t.Fatalf("models = %v, want %s among them", probe.Models, want)
		}
	}
	// The probe is a proof, not a registration: no process stays in the
	// table, no model list is cached, no status row appears.
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.procs) != 0 || len(rt.sessions) != 0 || len(rt.models) != 0 || len(rt.status) != 0 {
		t.Fatalf("probe left state behind: procs=%d sessions=%d models=%d status=%d",
			len(rt.procs), len(rt.sessions), len(rt.models), len(rt.status))
	}
}

func TestProbeReportsAuthNeededWithItsMethods(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	a := probeCandidate(t, "candidate", map[string]string{"FAKE_ACP_AUTH": "1"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	probe, err := rt.Probe(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if !probe.AuthNeeded {
		t.Fatalf("probe = %+v, want authNeeded", probe)
	}
	if len(probe.AuthMethods) != 2 {
		t.Fatalf("auth methods = %+v", probe.AuthMethods)
	}
	var terminal bool
	for _, m := range probe.AuthMethods {
		if m.Type == "terminal" {
			terminal = true
			if !slices.Contains(m.Command, "--login") {
				t.Fatalf("terminal command = %v, want the method's args appended", m.Command)
			}
		}
	}
	if !terminal {
		t.Fatalf("auth methods = %+v, want the terminal one carried", probe.AuthMethods)
	}
	if len(probe.Models) != 0 {
		t.Fatalf("models = %v, want none behind a sign-in wall", probe.Models)
	}
}

func TestProbeReportsAnUnlaunchableCommand(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	a, err := aggregate.NewAgent("bad", "Bad", "nushell-definitely-missing-binary", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err = rt.Probe(ctx, &a)
	if err == nil || apperror.As(err).StatusCode() != 502 {
		t.Fatalf("err = %v, want a 502 the wizard can show", err)
	}
}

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
