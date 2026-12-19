package livedb

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
)

// setupDB registers dir/a.db as an open database and returns its path.
func setupDB(t *testing.T) string {
	t.Helper()
	resetRegistry()
	t.Cleanup(resetRegistry)
	dir := t.TempDir()
	db := filepath.Join(dir, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	Register(db)
	return db
}

func TestHoldsDatabaseAndCompanions(t *testing.T) {
	db := setupDB(t)
	dir := filepath.Dir(db)
	base := filepath.Base(db)
	names := []string{base, base + "-wal", base + "-shm", base + "-journal"}
	for _, name := range names {
		if !Holds(filepath.Join(dir, name)) {
			t.Fatalf("Holds(%s) = false while the companion is absent, want true", name)
		}
	}
	for _, name := range []string{base + "-wal", base + "-shm"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		if !Holds(filepath.Join(dir, name)) {
			t.Fatalf("Holds(%s) = false with companions present, want true", name)
		}
	}
}

func TestHoldsRejectsLookalikes(t *testing.T) {
	db := setupDB(t)
	dir := filepath.Dir(db)
	other := t.TempDir()
	for _, p := range []string{
		filepath.Join(dir, "a.dbx"),
		filepath.Join(dir, "b.db"),
		filepath.Join(dir, "a.db-wal.bak"),
		filepath.Join(other, "a.db-shm"),
	} {
		if Holds(p) {
			t.Fatalf("Holds(%s) = true, want false", p)
		}
	}
}

func TestHoldsFollowsSymlinks(t *testing.T) {
	db := setupDB(t)
	dir := filepath.Dir(db)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if !Holds(filepath.Join(link, "a.db-shm")) {
		t.Fatal("Holds(link/a.db-shm) = false, want true")
	}
	x := filepath.Join(t.TempDir(), "x")
	if err := os.Symlink(db, x); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if !Holds(x) {
		t.Fatal("Holds(x -> a.db) = false, want true")
	}
}

func TestHoldsMatchesHardlink(t *testing.T) {
	db := setupDB(t)
	h := filepath.Join(t.TempDir(), "h")
	if err := os.Link(db, h); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	if !Holds(h) {
		t.Fatal("Holds(hardlink to a.db) = false, want true")
	}
}

func TestHoldsDoesNotBlockOnFIFO(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fifo needs a unix platform")
	}
	db := setupDB(t)
	shm := db + "-shm"
	if err := syscall.Mkfifo(shm, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() { done <- Holds(shm) }()
	select {
	case got := <-done:
		if !got {
			t.Fatal("Holds(fifo a.db-shm) = false, want true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Holds blocked on a FIFO")
	}
}

func TestRegisterIgnoresEmptyAndMemory(t *testing.T) {
	resetRegistry()
	t.Cleanup(resetRegistry)
	Register("")
	Register(":memory:")
	dir := t.TempDir()
	f := filepath.Join(dir, "x.db")
	if err := os.WriteFile(f, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Holds(f) || Holds(f+"-wal") {
		t.Fatal("ignored paths registered a database")
	}
}

func TestRegisterAndHoldsConcurrent(t *testing.T) {
	db := setupDB(t)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			Register(fmt.Sprintf("%s-r%d.db", db, i))
			_ = Holds(db)
			_ = Holds(db + "-shm")
		}()
	}
	wg.Wait()
}
