//go:build linux

package toolexec

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
)

// TestMain makes the test binary double as the sandbox's `self`: a
// `sandbox-exec` first argument runs sandbox.Main, which re-execs the
// confined command in place.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "sandbox-exec" {
		args := os.Args[2:]
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if err := sandbox.Main(args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(126)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// sandboxedRunner returns a LocalRunner whose `self` is this test binary,
// plus a scope that read-write binds stage and read-only binds the
// binary's own directory.
func sandboxedRunner(t *testing.T) dservice.CommandRunner {
	t.Helper()
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return NewLocalRunner(nil, nil, self)
}

func sandboxScope(t *testing.T, stage string) context.Context {
	t.Helper()
	binDir, err := filepath.Abs(filepath.Dir(os.Args[0]))
	if err != nil {
		t.Fatal(err)
	}
	return dservice.WithSandbox(t.Context(), dservice.SandboxScope{
		ReadOnly:  []string{binDir},
		ReadWrite: []string{stage},
	})
}

func requireSandbox(t *testing.T) {
	t.Helper()
	if caps := sandbox.Probe(); !caps.Available {
		t.Skipf("sandbox unavailable on this host: %s", caps.Reason)
	}
}

// A bound scope runs the command confined: writes land inside the stage,
// reads outside the policy are denied, and the scratch environment never
// carries the parent's secrets.
func TestLocalRunnerSandboxedExec(t *testing.T) {
	requireSandbox(t)
	stage := t.TempDir()
	secretDir := t.TempDir()
	secret := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(secret, []byte("s3cr3t"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_API_KEY", "x")
	runner := sandboxedRunner(t)
	ctx := sandboxScope(t, stage)

	var out bytes.Buffer
	res, err := runner.Run(ctx, "echo hi > out.txt", stage, nil, &out)
	if err != nil {
		t.Fatalf("sandboxed write run: %v (%s)", err, out.String())
	}
	if res.Code != 0 {
		t.Fatalf("sandboxed write exit = %+v", res)
	}
	if raw, err := os.ReadFile(filepath.Join(stage, "out.txt")); err != nil || string(raw) != "hi\n" {
		t.Fatalf("stage/out.txt = %q, %v", raw, err)
	}

	out.Reset()
	res, err = runner.Run(ctx, "cat "+secret, stage, nil, &out)
	if err != nil {
		t.Fatalf("sandboxed read run returned a Go error: %v", err)
	}
	if res.Code == 0 || !strings.Contains(out.String(), "Permission denied") {
		t.Fatalf("reading outside the policy => %+v output %q", res, out.String())
	}

	out.Reset()
	res, err = runner.Run(ctx, "env", stage, nil, &out)
	if err != nil || res.Code != 0 {
		t.Fatalf("env run: %v %+v", err, res)
	}
	if strings.Contains(out.String(), "FAKE_API_KEY") {
		t.Fatalf("the confined environment leaked FAKE_API_KEY:\n%s", out.String())
	}
}

// Canceling the turn's context kills the confined process group and Run
// returns promptly — the same contract the unconfined path keeps.
func TestLocalRunnerSandboxedCancelKillsTheGroup(t *testing.T) {
	requireSandbox(t)
	stage := t.TempDir()
	runner := sandboxedRunner(t)
	ctx, cancel := context.WithCancel(sandboxScope(t, stage))
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	var out bytes.Buffer
	start := time.Now()
	res, err := runner.Run(ctx, "sleep 30", stage, nil, &out)
	elapsed := time.Since(start)
	if elapsed >= 5*time.Second {
		t.Fatalf("Run took %s after cancel — the process group survived", elapsed)
	}
	if res.Code == 0 && res.Signal == "" && res.Err == nil {
		t.Fatalf("canceled sleep 30 exited cleanly: %+v", res)
	}
	if err != nil {
		t.Fatalf("Run returned a Go error: %v", err)
	}
}
