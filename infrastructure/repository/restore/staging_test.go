package reporestore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureCreatesStaging(t *testing.T) {
	storage := t.TempDir()
	dir, err := Ensure(storage)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Clean(storage) + DirSuffix
	if dir != want {
		t.Fatalf("dir = %q want %q", dir, want)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %o", fi.Mode().Perm())
	}
}

func TestEnsureParentNotWritable(t *testing.T) {
	parent := t.TempDir()
	storage := filepath.Join(parent, "data")
	if err := os.MkdirAll(storage, 0o700); err != nil {
		t.Fatal(err)
	}
	// Make the storage root's parent read-only: the staging sibling
	// cannot be created.
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0o700)
	if _, err := Ensure(storage); err == nil {
		t.Fatal("Ensure succeeded under a read-only parent")
	}
}

func TestSweep(t *testing.T) {
	storage := t.TempDir()
	dir := Dir(storage)

	// No staging dir: nothing to do.
	if removed, err := Sweep(storage); err != nil || removed {
		t.Fatalf("empty sweep: removed=%v err=%v", removed, err)
	}

	// Leftover without pending.json is removed.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, IncomingName), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err := Sweep(storage)
	if err != nil || !removed {
		t.Fatalf("sweep: removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("staging dir survived sweep")
	}

	// With pending.json the dir belongs to a pending apply: kept.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, PendingName), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err = Sweep(storage)
	if err != nil || removed {
		t.Fatalf("pending sweep: removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, PendingName)); err != nil {
		t.Fatal("pending marker lost")
	}
}
