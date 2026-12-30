//go:build windows

package toolexec

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// cmd.exe does not parse by the C runtime rules os/exec escapes for
// (ADR-0019 §3): the shell line reaches it verbatim through
// SysProcAttr.CmdLine, so quoted text inside the command survives.
func TestShellCommandPassesTheLineVerbatim(t *testing.T) {
	line := `echo "a b" & if "a b"=="a b" exit 3`
	cmd, _ := ShellCommand(t.Context(), line)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("the command did not exit 3")
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 3 {
		t.Fatalf("exit = %v, want exit code 3", err)
	}
	if !strings.Contains(string(out), `"a b"`) || strings.Contains(string(out), `\"`) {
		t.Fatalf("output = %q, want the quoted text verbatim", out)
	}
}

func TestSessionCommandPassesTheLineVerbatim(t *testing.T) {
	line := `echo "a b" & if "a b"=="a b" exit 3`
	cmd, _ := sessionCommand(line)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("the command did not exit 3")
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 3 {
		t.Fatalf("exit = %v, want exit code 3", err)
	}
	if !strings.Contains(string(out), `"a b"`) || strings.Contains(string(out), `\"`) {
		t.Fatalf("output = %q, want the quoted text verbatim", out)
	}
}

// A quoted path with a space survives the verbatim line.
func TestShellCommandQuotedPathWithSpace(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "x y.txt")
	if err := os.WriteFile(target, []byte("space-content"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd, _ := ShellCommand(t.Context(), `type "`+target+`"`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("type failed: %v (%s)", err, out)
	}
	if !strings.Contains(string(out), "space-content") {
		t.Fatalf("output = %q, want the file's content", out)
	}
}

// launch enrolls the command in a private kill-on-close Job Object
// before it resumes — no shared CPU or memory limit, no supervisor
// probe. The leader's exit ends whatever it spawned. The descendant is
// a known process: PowerShell's Start-Process -PassThru records its own
// pid, so the test checks that pid — not a process count — is gone once
// wait returns.
func TestLaunchJobObjectEndsKnownDescendant(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	command := `powershell -NoProfile -Command "$p = Start-Process ping -ArgumentList '-t','127.0.0.1' -PassThru; Set-Content -LiteralPath '` + pidFile + `' -Value $p.Id"`
	cmd, handle := ShellCommand(t.Context(), command)
	if err := launch(cmd, handle); err != nil {
		t.Fatal(err)
	}
	if err := wait(cmd, handle); err != nil {
		t.Fatalf("wait: %v", err)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the descendant never recorded its pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("recorded pid %q: %v", raw, err)
	}
	// The job's synchronous close in wait already ran; a broken close
	// would leave the ping alive. A just-terminated process object can
	// linger a moment, so poll for the pid to go away.
	deadline := time.Now().Add(3 * time.Second)
	for {
		proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return // gone — the job close ended the known descendant
		}
		_ = windows.CloseHandle(proc)
		if time.Now().After(deadline) {
			t.Fatalf("descendant pid %d survived the job close", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestLaunchReportsExitStatus(t *testing.T) {
	cmd, handle := ShellCommand(t.Context(), "exit /b 3")
	if err := launch(cmd, handle); err != nil {
		t.Fatal(err)
	}
	err := wait(cmd, handle)
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exitErr.ExitCode() != 3 {
		t.Fatalf("wait = %v, want exit code 3", err)
	}
}
