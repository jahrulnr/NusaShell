package system

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startScript writes a program that counts its runs in the file beside it.
func startScript(t *testing.T, dir, body string) (path string, runs func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script programs")
	}
	count := filepath.Join(t.TempDir(), "runs")
	path = filepath.Join(dir, "tool")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho >> '"+count+"'\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, func() int {
		raw, _ := os.ReadFile(count)
		return len(raw)
	}
}

// One pass serves later lookups until the program, its folder, or a caller
// says it may have changed.
func TestStartCheckRemembersAPass(t *testing.T) {
	dir := t.TempDir()
	path, runs := startScript(t, dir, "exit 0\n")
	c := &StartCheck{Args: []string{"--version"}, Timeout: 5 * time.Second}
	for range 3 {
		if reason := c.Reason(path); reason != "" {
			t.Fatal(reason)
		}
	}
	if runs() != 1 {
		t.Fatalf("started %d times, want 1", runs())
	}
	// A library deleted beside it changes only the folder.
	if err := os.WriteFile(filepath.Join(dir, "libtool.so"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(dir, time.Now(), time.Now().Add(time.Hour))
	c.Reason(path)
	if runs() != 2 {
		t.Fatalf("a changed folder was not checked again: %d", runs())
	}
	c.Forget(path)
	c.Reason(path)
	if runs() != 3 {
		t.Fatalf("a forgotten pass was repeated: %d", runs())
	}
}

// What fixes a failure usually leaves the program untouched, so a failure is
// asked again; a hang is not, or every status read would wait for it.
func TestStartCheckAsksAgainAfterAFailureNotAHang(t *testing.T) {
	path, runs := startScript(t, t.TempDir(), "echo 'license expired' >&2\nexit 1\n")
	c := &StartCheck{Timeout: 5 * time.Second}
	for range 2 {
		if reason := c.Reason(path); reason != "license expired" {
			t.Fatalf("reason = %q", reason)
		}
	}
	if runs() != 2 {
		t.Fatalf("started %d times, want 2", runs())
	}
	path, runs = startScript(t, t.TempDir(), "exec sleep 30\n")
	c = &StartCheck{Timeout: 200 * time.Millisecond}
	for range 2 {
		if reason := c.Reason(path); reason != "it did not answer within 200ms" {
			t.Fatalf("reason = %q", reason)
		}
	}
	if runs() != 1 {
		t.Fatalf("a hung program was started %d times, want 1", runs())
	}
}

func TestStartCheckNamesAMissingFile(t *testing.T) {
	c := &StartCheck{Timeout: time.Second}
	if reason := c.Reason(filepath.Join(t.TempDir(), "absent")); reason == "" {
		t.Fatal("a missing file starts")
	}
}

// Windows ends a process whose DLLs do not load with a status and no output,
// which as a number tells the owner nothing.
func TestWindowsStartStatus(t *testing.T) {
	for code, want := range map[uint32]string{
		0xC0000135: "Visual C++ Redistributable",
		0xC0000139: "incompatible version",
		0xC000007B: "another processor",
		0xC000001D: "instructions",
		1:          "",
		0:          "",
	} {
		got := windowsStartStatus(code)
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("0x%X = %q, want %q", code, got, want)
		}
	}
	// What ExitError.ExitCode answers on 64-bit Windows.
	if code, _ := strconv.Atoi("3221225781"); windowsStartStatus(uint32(code)) == "" {
		t.Error("the exit code form was not recognized")
	}
}

func TestStartFailureWithoutARun(t *testing.T) {
	err := &os.PathError{Op: "fork/exec", Path: "/x", Err: errors.New("%1 is not a valid Win32 application.")}
	if got := StartFailure("/x", err, ""); got != "%1 is not a valid Win32 application." {
		t.Fatalf("reason = %q", got)
	}
}
