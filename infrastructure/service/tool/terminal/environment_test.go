package toolexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

func TestEnvironPrefixesManagedRuntimeAndUsesLoginPath(t *testing.T) {
	storage := t.TempDir()
	e := LocalEnvironment{Storage: storage}
	t.Setenv("PATH", "/parent/bin")
	t.Setenv("NUSASHELL_RUNTIME_DIR", "/stale")
	t.Setenv("CUSTOM_VALUE", "kept")
	values := map[string]string{}
	for _, kv := range e.Environ() {
		key, value, _ := strings.Cut(kv, "=")
		if _, seen := values[key]; seen {
			t.Fatalf("duplicate env key %q", key)
		}
		values[key] = value
	}
	runtimeBin := filepath.Join(storage, "runtimes", "bin")
	wantPath := runtimeBin + string(os.PathListSeparator) + system.LoginPath()
	if values["PATH"] != wantPath {
		t.Fatalf("PATH = %q, want %q", values["PATH"], wantPath)
	}
	if values["CUSTOM_VALUE"] != "kept" {
		t.Fatalf("unrelated parent env lost: %v", values)
	}
	if values["NUSASHELL_RUNTIME_DIR"] != filepath.Join(storage, "runtimes") {
		t.Fatalf("NUSASHELL_RUNTIME_DIR = %q, want the storage-rooted runtime dir", values["NUSASHELL_RUNTIME_DIR"])
	}
	if os.Getenv("PATH") != "/parent/bin" {
		t.Fatal("daemon PATH was mutated")
	}
}

func TestEnvironEmptyStorageEmitsNoRuntimeDir(t *testing.T) {
	e := LocalEnvironment{}
	t.Setenv("PATH", "/parent/bin")
	t.Setenv("NUSASHELL_RUNTIME_DIR", "/stale")
	for _, kv := range e.Environ() {
		key, value, _ := strings.Cut(kv, "=")
		if key == "NUSASHELL_RUNTIME_DIR" {
			t.Fatal("empty storage must not emit a runtime dir")
		}
		if key == "PATH" && value != system.LoginPath() {
			t.Fatalf("PATH = %q, want the reconstructed login PATH", value)
		}
	}
}

func TestEnvironRebuildsLoginEntriesMissingFromTheDaemonPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/frozen/bin")
	values := map[string]string{}
	for _, kv := range (LocalEnvironment{}).Environ() {
		key, value, _ := strings.Cut(kv, "=")
		values[key] = value
	}
	entries := filepath.SplitList(values["PATH"])
	loginBin := filepath.Join(home, ".local", "bin")
	found := false
	for _, entry := range entries {
		found = found || entry == loginBin
	}
	if !found {
		t.Fatalf("login PATH entries = %v, want %q in %q", entries, loginBin, values["PATH"])
	}
}
