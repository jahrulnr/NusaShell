//go:build !windows

package system

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookPathFindsALoginOnlyExecutable(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "login-only-tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	got, err := LookPath("login-only-tool")
	if err != nil {
		t.Fatalf("LookPath: %v", err)
	}
	if got != filepath.Join(bin, "login-only-tool") {
		t.Fatalf("LookPath() = %q", got)
	}
}

func TestLoginEnvironReplacesTheFrozenProcessPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/frozen/bin")
	env := LoginEnviron([]string{"PATH=/frozen/bin", "OTHER=1"})
	if got := PathInEnv(env); got != LoginPath() {
		t.Fatalf("login PATH = %q, want %q", got, LoginPath())
	}
	count := 0
	for _, entry := range env {
		if len(entry) >= 5 && entry[:5] == "PATH=" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("PATH entries = %d, env=%v", count, env)
	}
}
