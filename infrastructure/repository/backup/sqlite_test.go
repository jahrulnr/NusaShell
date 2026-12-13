package repobackup

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestSnapshotDB(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "nusashell.db")

	// A real database through the app's own opener: WAL, one pooled
	// connection, the embedded migration set.
	db, err := store.Open(ctx, src, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var srcVersion int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&srcVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE backup_probe (seq INTEGER PRIMARY KEY AUTOINCREMENT, v TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}

	// A writer keeps the database busy for the whole test: every snapshot
	// must be a consistent point-in-time read beside it, and the app's
	// own handle must stay usable throughout.
	stop := make(chan struct{})
	var writes atomic.Int64
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for i := int64(0); ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO backup_probe (v) VALUES (?)`, "w"); err == nil {
				writes.Add(1)
			}
		}
	}()
	defer func() {
		close(stop)
		<-writerDone
	}()

	for i := 0; i < 5; i++ {
		dst := filepath.Join(dir, "snap-"+strconv.Itoa(i)+".db")
		if err := SnapshotDB(ctx, src, dst); err != nil {
			t.Fatalf("SnapshotDB #%d: %v", i, err)
		}
		// The destination is private like the source.
		if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("snapshot mode = %v, %v", fi.Mode().Perm(), err)
		}
		snap, err := sql.Open("sqlite", dst)
		if err != nil {
			t.Fatal(err)
		}
		var integrity string
		if err := snap.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
			t.Fatalf("snapshot %d integrity_check: %v", i, err)
		}
		if integrity != "ok" {
			t.Fatalf("snapshot %d integrity_check = %q", i, integrity)
		}
		var version int
		if err := snap.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != srcVersion {
			t.Fatalf("snapshot %d user_version = %d, source %d", i, version, srcVersion)
		}
		// The probe table came through VACUUM INTO with its rows.
		var n int
		if err := snap.QueryRow(`SELECT COUNT(*) FROM backup_probe`).Scan(&n); err != nil {
			t.Fatalf("snapshot %d probe count: %v", i, err)
		}
		if n < 0 || n > int(writes.Load()) {
			t.Fatalf("snapshot %d holds %d rows, writer committed %d", i, n, writes.Load())
		}
		snap.Close()

		// The app's pooled handle answers while snapshots run beside it.
		var live int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM backup_probe`).Scan(&live); err != nil {
			t.Fatalf("source handle unusable during snapshot %d: %v", i, err)
		}
	}
	if writes.Load() == 0 {
		t.Fatal("writer never committed — the concurrency premise is untested")
	}
}

func TestSnapshotDBRefusals(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// Missing source is os.ErrNotExist so the caller can skip optional DBs.
	err := SnapshotDB(ctx, filepath.Join(dir, "absent.db"), filepath.Join(dir, "out.db"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing src = %v, want os.ErrNotExist", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "out.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused snapshot still wrote its destination")
	}

	src := filepath.Join(dir, "src.db")
	if err := os.WriteFile(src, []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Existing destination is refused rather than overwritten.
	existing := filepath.Join(dir, "existing.db")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SnapshotDB(ctx, src, existing); err == nil {
		t.Fatal("SnapshotDB overwrote an existing destination")
	}
	if body, err := os.ReadFile(existing); err != nil || string(body) != "keep" {
		t.Fatalf("existing destination changed: %q, %v", body, err)
	}

	// A directory is not a database.
	if err := SnapshotDB(ctx, dir, filepath.Join(dir, "dir.db")); err == nil {
		t.Fatal("SnapshotDB accepted a directory source")
	}
}

// SnapshotDB must not leave the destination half-written when the source
// turns out not to be a database: VACUUM INTO fails before creating it.
func TestSnapshotDBNonSQLiteSource(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "fake.db")
	if err := os.WriteFile(src, []byte("this is not a sqlite file at all........"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.db")
	err := SnapshotDB(ctx, src, dst)
	if err == nil {
		t.Fatal("SnapshotDB accepted a non-SQLite source")
	}
	// Whatever VACUUM INTO left is not a usable database.
	if _, statErr := os.Stat(dst); statErr == nil {
		db, oerr := sql.Open("sqlite", dst)
		if oerr != nil {
			t.Fatalf("open snapshot residue: %v", oerr)
		}
		var integrity string
		qerr := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity)
		db.Close()
		if qerr == nil && integrity == "ok" {
			t.Fatal("non-database source produced a valid snapshot")
		}
	}
}
