package desktopkey

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPathXDGDataHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-Windows path rule")
	}
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "nusashell", "desktop-bridge.key")
	if p != want {
		t.Fatalf("Path = %q, want %q", p, want)
	}
}

func TestPathHomeShare(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-Windows path rule")
	}
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", home)
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".local", "share", "nusashell", "desktop-bridge.key")
	if p != want {
		t.Fatalf("Path = %q, want %q", p, want)
	}
}

func TestEnsureCreatesCredential(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nusashell", "desktop-bridge.key")
	key, err := Ensure(path)
	if err != nil {
		t.Fatal(err)
	}
	if !keyPattern.MatchString(key) {
		t.Fatalf("key %q is not 64 lowercase hex", key)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != key {
		t.Fatalf("file content %q != returned key", raw)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %o, want 600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %o, want 700", di.Mode().Perm())
	}
}

func TestEnsureIsStable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nusashell", "desktop-bridge.key")
	first, err := Ensure(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Ensure(path)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("Ensure rotated a valid credential")
	}
}

func TestEnsureReplacesMalformed(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"short", "abc123"},
		{"uppercase", strings.Repeat("A", 64)},
		{"extra text", strings.Repeat("a", 64) + " trailing"},
		{"empty", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "desktop-bridge.key")
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			key, err := Ensure(path)
			if err != nil {
				t.Fatal(err)
			}
			if !keyPattern.MatchString(key) {
				t.Fatalf("key %q is not 64 lowercase hex", key)
			}
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Fatalf("file mode = %o, want 600", fi.Mode().Perm())
			}
		})
	}
}

func TestEnsureRepairsMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "desktop-bridge.key")
	key, err := Ensure(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	again, err := Ensure(path)
	if err != nil {
		t.Fatal(err)
	}
	if again != key {
		t.Fatal("Ensure rotated a valid credential while repairing mode")
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %o, want 600", fi.Mode().Perm())
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.key")
	if _, err := Load(missing); err == nil {
		t.Fatal("Load on a missing file must fail")
	}

	path := filepath.Join(dir, "desktop-bridge.key")
	for _, tc := range []struct {
		name string
		body string
		ok   bool
	}{
		{"valid", strings.Repeat("a", 64), true},
		{"valid with newline", strings.Repeat("b", 64) + "\n", true},
		{"uppercase", strings.Repeat("A", 64), false},
		{"short", strings.Repeat("a", 63), false},
		{"trailing text", strings.Repeat("a", 64) + "x", false},
		{"two newlines", strings.Repeat("a", 64) + "\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			key, err := Load(path)
			if tc.ok {
				if err != nil {
					t.Fatalf("Load = %v", err)
				}
				if key != strings.TrimSuffix(tc.body, "\n") {
					t.Fatalf("Load = %q", key)
				}
			} else if err == nil {
				t.Fatalf("Load = %q, want error", key)
			}
		})
	}
}
