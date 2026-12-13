package filemigration

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(context.Background(), ":memory:", migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func appliedVersions(t *testing.T, db *sql.DB) map[int]string {
	t.Helper()
	rows, err := db.Query(`SELECT version, name FROM file_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int]string{}
	for rows.Next() {
		var v int
		var name string
		if err := rows.Scan(&v, &name); err != nil {
			t.Fatal(err)
		}
		out[v] = name
	}
	return out
}

func TestRunAppliesPendingStepsInOrder(t *testing.T) {
	db := openDB(t)
	storage := t.TempDir()
	var order []int
	steps := []Step{
		{Version: 1, Name: "first", Apply: func(ctx context.Context, storageDir, backupDir string) error {
			order = append(order, 1)
			if filepath.Base(backupDir) != "1_first" {
				t.Fatalf("backupDir = %q", backupDir)
			}
			if storageDir != storage {
				t.Fatalf("storageDir = %q", storageDir)
			}
			return nil
		}},
		{Version: 2, Name: "second", Apply: func(ctx context.Context, storageDir, backupDir string) error {
			order = append(order, 2)
			return nil
		}},
	}
	if err := Run(context.Background(), db, storage, steps); err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("order = %v", order)
	}
	got := appliedVersions(t, db)
	if got[1] != "first" || got[2] != "second" || len(got) != 2 {
		t.Fatalf("ledger = %v", got)
	}
	// A second run applies nothing.
	if err := Run(context.Background(), db, storage, steps); err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 {
		t.Fatalf("rerun applied steps: %v", order)
	}
}

func TestRunRefusesNonContiguousSteps(t *testing.T) {
	db := openDB(t)
	steps := []Step{
		{Version: 2, Name: "skipped_one", Apply: func(context.Context, string, string) error { return nil }},
	}
	if err := Run(context.Background(), db, t.TempDir(), steps); err == nil {
		t.Fatal("expected contiguity error")
	}
}

func TestRunRefusesNewerLedger(t *testing.T) {
	db := openDB(t)
	storage := t.TempDir()
	steps := []Step{{Version: 1, Name: "only", Apply: func(context.Context, string, string) error { return nil }}}
	if err := Run(context.Background(), db, storage, steps); err != nil {
		t.Fatal(err)
	}
	// A ledger row beyond the known steps — as a newer binary would leave.
	if _, err := db.Exec(`INSERT INTO file_migrations (version, name, applied_at) VALUES (2, 'future', '2025-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	err := Run(context.Background(), db, storage, steps)
	if err == nil {
		t.Fatal("expected newer-ledger refusal")
	}
}

func TestRunRecordsOnlyAfterSuccess(t *testing.T) {
	db := openDB(t)
	storage := t.TempDir()
	fail := errors.New("apply failed")
	attempts := 0
	steps := []Step{{
		Version: 1, Name: "flaky",
		Apply: func(ctx context.Context, storageDir, backupDir string) error {
			attempts++
			if attempts == 1 {
				return fail
			}
			return nil
		},
	}}
	if err := Run(context.Background(), db, storage, steps); !errors.Is(err, fail) {
		t.Fatalf("err = %v", err)
	}
	if got := appliedVersions(t, db); len(got) != 0 {
		t.Fatalf("ledger after failure = %v", got)
	}
	// The rerun applies the step and only then records it.
	if err := Run(context.Background(), db, storage, steps); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d", attempts)
	}
	if got := appliedVersions(t, db); got[1] != "flaky" {
		t.Fatalf("ledger = %v", got)
	}
}

func TestRunRefusesMismatchedStepName(t *testing.T) {
	db := openDB(t)
	storage := t.TempDir()
	steps := []Step{{Version: 1, Name: "original", Apply: func(context.Context, string, string) error { return nil }}}
	if err := Run(context.Background(), db, storage, steps); err != nil {
		t.Fatal(err)
	}
	steps[0].Name = "renamed"
	if err := Run(context.Background(), db, storage, steps); err == nil {
		t.Fatal("expected name-mismatch refusal")
	}
}

func TestRunEmptyStepsWithEmptyLedger(t *testing.T) {
	db := openDB(t)
	if err := Run(context.Background(), db, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestBackupDirShape(t *testing.T) {
	db := openDB(t)
	storage := t.TempDir()
	var saw string
	steps := []Step{{Version: 1, Name: "probe", Apply: func(ctx context.Context, storageDir, backupDir string) error {
		saw = backupDir
		return os.MkdirAll(backupDir, 0o700)
	}}}
	if err := Run(context.Background(), db, storage, steps); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(storage, "backups", "file-migrations", "1_probe")
	if saw != want {
		t.Fatalf("backupDir = %q, want %q", saw, want)
	}
}
