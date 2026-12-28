// Package filemigration runs the numbered file steps that migrate data
// stored as files outside the application database — conversation
// meta.json and .jsonl records — at serve startup, after the storage
// lease is held and before any repository or request exists. The ledger
// lives in nusashell.db (the file_migrations table a migration/ SQL file
// creates), so a step is recorded only after its Apply returns nil: a
// crash mid-step leaves no row and the next boot reruns it, which is why
// every Apply must be idempotent. Mechanics mirror store.migrate: steps
// are contiguous from 1, and a ledger newer than the binary refuses to
// boot rather than silently skipping work it cannot see.
package filemigration

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"time"
)

// Step is one numbered file migration. Apply converts the files under
// storageDir in place — back up each file it changes into backupDir
// first, then write atomically — and must be safe to rerun after a crash:
// files already converted are skipped. backupDir is
// <storageDir>/backups/file-migrations/<version>_<name>/.
type Step struct {
	Version int
	Name    string
	Apply   func(ctx context.Context, storageDir, backupDir string) error
}

// Run applies every pending step in order and records each in the ledger
// only after Apply returns nil. A ledger version beyond the last known
// step means the storage was written by a newer binary: refuse, the same
// verdict store.migrate gives a newer schema.
func Run(ctx context.Context, db *sql.DB, storageDir string, steps []Step) error {
	for i, s := range steps {
		if s.Version != i+1 {
			return fmt.Errorf("file migration step %d: versions must be contiguous from 1, got %d", i, s.Version)
		}
		if s.Name == "" {
			return fmt.Errorf("file migration step %d: name required", s.Version)
		}
		if s.Apply == nil {
			return fmt.Errorf("file migration %d_%s: apply required", s.Version, s.Name)
		}
	}
	applied, err := ledger(ctx, db)
	if err != nil {
		return err
	}
	for v := range applied {
		if v > len(steps) {
			return fmt.Errorf("file migration ledger version %d is newer than this binary knows (%d)", v, len(steps))
		}
	}
	for _, s := range steps {
		if name, ok := applied[s.Version]; ok {
			if name != s.Name {
				return fmt.Errorf("file migration %d: ledger records %q but this binary ships %q", s.Version, name, s.Name)
			}
			continue
		}
		backupDir := filepath.Join(storageDir, "backups", "file-migrations", fmt.Sprintf("%d_%s", s.Version, s.Name))
		if err := s.Apply(ctx, storageDir, backupDir); err != nil {
			return fmt.Errorf("file migration %d_%s: %w", s.Version, s.Name, err)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO file_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			s.Version, s.Name, time.Now().UTC().Format(time.RFC3339)); err != nil {
			return fmt.Errorf("file migration %d_%s ledger: %w", s.Version, s.Name, err)
		}
	}
	return nil
}

// Convert runs every step over a tree that carries no ledger — files staged
// from a backup, whose version is unknown. Steps are idempotent, so a tree
// that is already current is left as it is.
func Convert(ctx context.Context, storageDir, backupDir string, steps []Step) error {
	for _, s := range steps {
		if err := s.Apply(ctx, storageDir, filepath.Join(backupDir, fmt.Sprintf("%d_%s", s.Version, s.Name))); err != nil {
			return fmt.Errorf("file migration %d_%s: %w", s.Version, s.Name, err)
		}
	}
	return nil
}

// ledger reads the applied steps: version → recorded name.
func ledger(ctx context.Context, db *sql.DB) (map[int]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT version, name FROM file_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("file migration ledger: %w", err)
	}
	defer rows.Close()
	applied := map[int]string{}
	for rows.Next() {
		var v int
		var name string
		if err := rows.Scan(&v, &name); err != nil {
			return nil, fmt.Errorf("file migration ledger: %w", err)
		}
		applied[v] = name
	}
	return applied, rows.Err()
}
