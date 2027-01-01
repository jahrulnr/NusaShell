//go:build !windows

package admin

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// realUserPath lets one test edit the startup files of its own home.
func realUserPath(t *testing.T, shell string) string {
	t.Helper()
	home := isolateInstallHome(t)
	t.Setenv("SHELL", shell)
	t.Setenv("ZDOTDIR", "")
	add, remove := addUserPath, removeUserPath
	addUserPath, removeUserPath = system.AddUserPath, system.RemoveUserPath
	t.Cleanup(func() { addUserPath, removeUserPath = add, remove })
	return home
}

func install(t *testing.T) (stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install", "--no-service", "--no-migrate"}, nil, &out, &errs, &fakeService{}); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	return out.String(), errs.String()
}

func TestInstallPutsTheCLIOnPathAndUninstallTakesItOff(t *testing.T) {
	home := realUserPath(t, "/bin/zsh")
	zshrc := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(zshrc, []byte("setopt autocd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ := install(t)
	if !strings.Contains(out, "to PATH in "+zshrc) || !strings.Contains(out, "open a new terminal") {
		t.Fatalf("stdout = %q, want the edited file and the next step", out)
	}
	first, err := os.ReadFile(zshrc)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:"+filepath.Join(home, ".local", "bin"))
	if out, _ := install(t); strings.Contains(out, "PATH") || strings.Contains(out, "new terminal") {
		t.Fatalf("a reinstall on PATH still speaks of it: %q", out)
	}
	if again, _ := os.ReadFile(zshrc); !bytes.Equal(again, first) {
		t.Fatalf("a reinstall changed .zshrc:\n%s", again)
	}

	// Another tool installed beside NusaShell may rely on the entry.
	other := filepath.Join(home, ".local", "bin", "uv")
	if err := os.WriteFile(other, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Uninstall(nil, &stdout, &stderr, &fakeService{}); code != 0 {
		t.Fatalf("uninstall exit %d: %s", code, stderr.String())
	}
	if kept, _ := os.ReadFile(zshrc); !bytes.Equal(kept, first) || !strings.Contains(stdout.String(), "other programs") {
		t.Fatalf("PATH was taken from the other program: %q\n%s", stdout.String(), kept)
	}

	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if code := Uninstall(nil, &stdout, &stderr, &fakeService{}); code != 0 {
		t.Fatalf("uninstall exit %d: %s", code, stderr.String())
	}
	if left, _ := os.ReadFile(zshrc); string(left) != "setopt autocd\n" {
		t.Fatalf(".zshrc = %q after uninstall", left)
	}
}

func TestInstallSaysWhenAnotherCopyComesFirst(t *testing.T) {
	realUserPath(t, "/bin/zsh")
	old := t.TempDir()
	if err := os.WriteFile(filepath.Join(old, "nusashell"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", old)
	if _, errs := install(t); !strings.Contains(errs, "runs "+filepath.Join(old, "nusashell")) {
		t.Fatalf("stderr = %q, want the copy that runs", errs)
	}
}

func TestInstallSurvivesAPathItCannotEdit(t *testing.T) {
	isolateInstallHome(t)
	add := addUserPath
	addUserPath = func(string) ([]string, error) { return nil, errors.New("read-only dotfiles") }
	t.Cleanup(func() { addUserPath = add })
	if _, errs := install(t); !strings.Contains(errs, "read-only dotfiles") || !strings.Contains(errs, "export PATH=") {
		t.Fatalf("stderr = %q, want the reason and the line to add", errs)
	}
}
