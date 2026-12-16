//go:build linux

package browser

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeBrowser writes its argv, one per line, to args.txt beside itself and
// exits 0, so OpenWindow's flags can be read back without a real browser.
func fakeBrowser(t *testing.T) (exe, argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args.txt")
	exe = filepath.Join(dir, "fake-chrome")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + argsFile + "\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe, argsFile
}

func TestOpenWindowUsesServerKeyringAndNoAutomation(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	exe, argsFile := fakeBrowser(t)
	profiles := t.TempDir()
	m := New(Options{ExecPath: exe, ProfileDir: profiles})
	defer m.Shutdown()

	var out bytes.Buffer
	if err := m.OpenWindow("default", &out); err != nil {
		t.Fatalf("OpenWindow: %v", err)
	}
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	has := func(want string) bool {
		for _, a := range args {
			if a == want {
				return true
			}
		}
		return false
	}
	// The keyring flags must match the server's launch, or cookies stored
	// here would not decrypt in its sessions.
	for _, want := range []string{"--password-store=basic", "--use-mock-keychain", "--no-first-run", "--user-data-dir=" + filepath.Join(profiles, "default")} {
		if !has(want) {
			t.Errorf("argv lacks %s; got %v", want, args)
		}
	}
	// A sign-in window carries no automation: no headless mode, no
	// automation switch, no DevTools channel.
	for _, bad := range []string{"--headless", "--enable-automation", "--remote-debugging-port", "--remote-debugging-pipe"} {
		for _, a := range args {
			if strings.HasPrefix(a, bad) {
				t.Errorf("argv carries %s; got %v", a, args)
			}
		}
	}
	if !strings.Contains(out.String(), "Sign in, then close the window.") {
		t.Errorf("output = %q, want the sign-in hint", out.String())
	}
}

func TestOpenWindowRefusesLiveProfileLock(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	exe, argsFile := fakeBrowser(t)
	profiles := t.TempDir()
	dir := filepath.Join(profiles, "default")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The test process itself stands for a live browser that is not ours:
	// its cmdline does not name this profile dir, so reapOrphan leaves it.
	if err := os.Symlink("host-"+strconv.Itoa(os.Getpid()), filepath.Join(dir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	m := New(Options{ExecPath: exe, ProfileDir: profiles})
	defer m.Shutdown()

	err := m.OpenWindow("default", &bytes.Buffer{})
	if got := apperror.As(err).StatusCode(); got != 409 {
		t.Fatalf("OpenWindow with a live lock: status %d, err %v; want 409", got, err)
	}
	if _, statErr := os.Stat(argsFile); statErr == nil {
		t.Fatal("the browser ran despite a live profile lock")
	}
}

func TestOpenWindowClearsStaleLock(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	exe, argsFile := fakeBrowser(t)
	profiles := t.TempDir()
	dir := filepath.Join(profiles, "default")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// pid 0x7fffffff is not a running process on Linux, so the lock is stale.
	if err := os.Symlink("host-2147483647", filepath.Join(dir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	m := New(Options{ExecPath: exe, ProfileDir: profiles})
	defer m.Shutdown()

	if err := m.OpenWindow("default", &bytes.Buffer{}); err != nil {
		t.Fatalf("OpenWindow with a stale lock: %v", err)
	}
	if _, err := os.Stat(argsFile); err != nil {
		t.Fatalf("the browser did not run after the stale lock was cleared: %v", err)
	}
}
