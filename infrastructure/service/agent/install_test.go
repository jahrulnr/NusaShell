//go:build !windows

package agent

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func TestInstallArgv(t *testing.T) {
	name, args := installArgv("windows", "Get-Thing")
	if name != "powershell.exe" {
		t.Fatalf("windows name = %q", name)
	}
	wantArgs := []string{
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-OutputFormat", "Text",
		"-Command",
		"$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'\nGet-Thing",
	}
	if strings.Join(args, "\x00") != strings.Join(wantArgs, "\x00") {
		t.Fatalf("windows args = %q", args)
	}

	for _, goos := range []string{"linux", "darwin", "freebsd"} {
		name, args := installArgv(goos, "curl x | bash")
		want := []string{"-o", "pipefail", "-c", "curl x | bash"}
		if name != "bash" || strings.Join(args, "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("%s argv = %q %q", goos, name, args)
		}
	}
}

func TestInstallOutput(t *testing.T) {
	var many strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&many, "line %d\n", i)
	}
	var wantMany strings.Builder
	for i := 6; i <= 25; i++ {
		fmt.Fprintf(&wantMany, "line %d", i)
		if i != 25 {
			wantMany.WriteByte('\n')
		}
	}

	tests := []struct {
		name string
		in   string
		want string
	}{
		{"ansi removed", "\x1b[32mok\x1b[0m\n", "ok"},
		{"carriage repaint", "10%\r55%\r100%\n", "100%"},
		{"carriage line end", "done\r\nnext\n", "done\nnext"},
		{"blank lines dropped", "one\n\n   \n\ttail\n", "one\n\ttail"},
		{"trailing space trimmed", "done   \n", "done"},
		{"last 20 lines", many.String(), wantMany.String()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := installOutput([]byte(tc.in)); got != tc.want {
				t.Fatalf("installOutput = %q, want %q", got, tc.want)
			}
		})
	}
}

// tapWriter streams each write to fn while buffering it for the return.
type tapWriter struct {
	buf *bytes.Buffer
	fn  func([]byte)
}

func (w tapWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	if w.fn != nil {
		w.fn(p)
	}
	return len(p), nil
}

// execRunOutput is a RunOutput runner on os/exec for tests: it streams
// stdout and stderr to onOutput as they arrive.
func execRunOutput(ctx context.Context, env []string, dir string, onOutput func([]byte), name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = tapWriter{&stdout, onOutput}
	cmd.Stderr = tapWriter{&stderr, onOutput}
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// RunInstall runs the command through the real bash and returns the
// cleaned tail of what it printed.
func TestRunInstallRealBash(t *testing.T) {
	d := Detector{RunOutput: execRunOutput}

	out, err := d.RunInstall(context.Background(), "echo hi; exit 3", func(int) {})
	if err == nil {
		t.Fatal("exit 3 succeeded")
	}
	if out != "hi" {
		t.Fatalf("output = %q, want %q", out, "hi")
	}

	out, err = d.RunInstall(context.Background(), "false | true", func(int) {})
	if err == nil {
		t.Fatal("pipefail let a failed pipeline pass")
	}
	if out != "" {
		t.Fatalf("output = %q, want empty", out)
	}

	out, err = d.RunInstall(context.Background(), "echo ok", func(int) {})
	if err != nil {
		t.Fatalf("echo ok: %v", err)
	}
	if out != "ok" {
		t.Fatalf("output = %q, want %q", out, "ok")
	}
}
