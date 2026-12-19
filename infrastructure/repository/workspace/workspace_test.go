package repoworkspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/system/livedb"
)

func TestLocalWorkspaceConfinesStorage(t *testing.T) {
	root := t.TempDir()
	store := NewLocal()
	abs, err := store.CheckRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.Open(context.Background(), abs)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.WriteFile("child.txt", []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := session.ReadFile("child.txt"); err != nil || string(data) != "inside" {
		t.Fatalf("read = %q, %v", data, err)
	}
	if _, err := session.ReadFile("../outside.txt"); err == nil {
		t.Fatal("traversal escaped workspace")
	}
	if err := os.Symlink(filepath.Dir(root), filepath.Join(root, "link")); err == nil {
		if _, err := session.ReadFile("link/outside.txt"); err == nil {
			t.Fatal("symlink escaped workspace")
		}
	}
}

func TestLocalWorkspaceOpenHost(t *testing.T) {
	store := NewLocal()
	dir := t.TempDir()
	path := filepath.Join(dir, "host.bin")
	if err := os.WriteFile(path, []byte("host bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, info, err := store.OpenHost(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len("host bytes")) || info.Name() != "host.bin" {
		t.Fatalf("info = %v", info)
	}
	if got := store.HostURI(path); got != "file://"+path {
		t.Fatalf("uri = %q", got)
	}
	f.Close()
	// Non-regular and non-absolute inputs never produce a handle.
	if _, _, err := store.OpenHost(context.Background(), dir); err == nil {
		t.Fatal("directory must not open")
	}
	if _, _, err := store.OpenHost(context.Background(), "relative.bin"); err == nil {
		t.Fatal("relative path must not open")
	}
}

// Exported transcripts can contain pasted secrets. CreateFile is the
// export path, so it must create owner-only files rather than relying on
// the process umask.
func TestLocalWorkspaceCreateFileIsPrivate(t *testing.T) {
	root := t.TempDir()
	store := NewLocal()
	abs, err := store.CheckRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.Open(context.Background(), abs)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	f, err := session.CreateFile("export.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("private")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(root, "export.md"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("exported file is group/world accessible: %o", fi.Mode().Perm())
	}
}

// An export overwrites an existing path. A file left at 0644 by an older
// export (or another tool) must be re-clamped when this owner-only path
// truncates it; mode-on-create alone leaves the new transcript readable
// by group/other.
func TestLocalWorkspaceCreateFileReclampsExisting(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "export.md")
	if err := os.WriteFile(old, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(old, 0o644); err != nil {
		t.Fatal(err)
	}
	store := NewLocal()
	abs, err := store.CheckRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.Open(context.Background(), abs)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	f, err := session.CreateFile("export.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("existing export remained group/world accessible: %o", fi.Mode().Perm())
	}
}

// A database this process holds open must never be re-opened through a
// plain file handle: closing that handle drops SQLite's POSIX locks.
func TestLocalWorkspaceRefusesLiveDatabaseHostOpen(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	livedb.Register(db)

	store := NewLocal()
	for _, path := range []string{db, db + "-shm", db + "-wal", db + "-journal"} {
		if _, _, err := store.OpenHost(context.Background(), path); !errors.Is(err, drepo.ErrLiveDatabase) {
			t.Fatalf("OpenHost(%s) err = %v, want ErrLiveDatabase", path, err)
		}
	}
}

func TestLocalWorkspaceSessionRefusesLiveDatabase(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	livedb.Register(db)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := NewLocal()
	abs, err := store.CheckRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.Open(context.Background(), abs)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	for _, name := range []string{"a.db", "a.db-wal", "a.db-shm", "a.db-journal"} {
		if _, _, err := session.OpenRegular(name); !errors.Is(err, drepo.ErrLiveDatabase) {
			t.Fatalf("OpenRegular(%s) err = %v, want ErrLiveDatabase", name, err)
		}
		if _, err := session.ReadFile(name); !errors.Is(err, drepo.ErrLiveDatabase) {
			t.Fatalf("ReadFile(%s) err = %v, want ErrLiveDatabase", name, err)
		}
		if err := session.WriteFile(name, []byte("x"), 0o600); !errors.Is(err, drepo.ErrLiveDatabase) {
			t.Fatalf("WriteFile(%s) err = %v, want ErrLiveDatabase", name, err)
		}
		if f, err := session.CreateFile(name); !errors.Is(err, drepo.ErrLiveDatabase) {
			if f != nil {
				_ = f.Close()
			}
			t.Fatalf("CreateFile(%s) err = %v, want ErrLiveDatabase", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "a.db-journal")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a.db-journal exists after refused WriteFile: %v", err)
	}

	// Ordinary files in the same directory are unaffected.
	if data, err := session.ReadFile("notes.txt"); err != nil || string(data) != "hello" {
		t.Fatalf("notes.txt read = %q, %v", data, err)
	}
}

// A session opened on a relative directory must still resolve live
// database names against that directory, not the process cwd.
func TestLocalWorkspaceSessionRefusesLiveDatabaseRelativeDir(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	livedb.Register(db)

	t.Chdir(t.TempDir())
	rel, err := filepath.Rel(mustGetwd(t), dir)
	if err != nil {
		t.Fatal(err)
	}
	session, err := NewLocal().Open(context.Background(), rel)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if _, err := session.ReadFile("a.db-shm"); !errors.Is(err, drepo.ErrLiveDatabase) {
		t.Fatalf("ReadFile(a.db-shm) err = %v, want ErrLiveDatabase", err)
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}
