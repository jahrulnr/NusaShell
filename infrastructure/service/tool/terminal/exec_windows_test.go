//go:build windows

package toolexec

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// cmd.exe does not parse by the C runtime rules os/exec escapes for
// (ADR-0019 §3): the shell line reaches it verbatim through
// SysProcAttr.CmdLine, so quoted text inside the command survives.
func TestShellCommandPassesTheLineVerbatim(t *testing.T) {
	line := `echo "a b" & if "a b"=="a b" exit 3`
	cmd := shellCommand(t.Context(), line)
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
	cmd := sessionCommand(line)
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
	cmd := shellCommand(t.Context(), `type "`+target+`"`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("type failed: %v (%s)", err, out)
	}
	if !strings.Contains(string(out), "space-content") {
		t.Fatalf("output = %q, want the file's content", out)
	}
}
