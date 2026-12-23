package leaderboard

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/filemigration"
)

// FileMigrationSteps is the leaderboard cache's owed file steps. Versions
// are one sequence across every store, so wire.go appends these after the
// conversation store's.
func FileMigrationSteps() []filemigration.Step {
	return []filemigration.Step{
		{Version: 5, Name: "leaderboard_rekey", Apply: migrateRekey},
	}
}

// migrateRekey recomputes each cached row's key, effort, and ambiguous
// flag under the current matching rule. Released versions sorted the
// version digits, and a cached key is only replaced by the next fetch.
func migrateRekey(ctx context.Context, storageDir, backupDir string) error {
	path := filepath.Join(storageDir, "leaderboard", "cache.json")
	store, err := New(path)
	if err != nil {
		return err
	}
	snap, err := store.Load(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A cache that cannot be read has no keys to carry forward, and
		// it must not stop the server from starting.
		slog.Warn("leaderboard cache left as is", "error", err)
		return nil
	}
	rows := slices.Clone(snap.Entries)
	for i := range rows {
		rows[i].Key, rows[i].Effort = valueobject.ArenaKey(rows[i].ModelDisplay)
		rows[i].Ambiguous = false
	}
	rows = valueobject.DedupeBenchmarkEntries(rows)
	same := slices.EqualFunc(rows, snap.Entries, func(a, b valueobject.BenchmarkEntry) bool {
		return a.ModelDisplay == b.ModelDisplay && a.Key == b.Key && a.Effort == b.Effort && a.Ambiguous == b.Ambiguous
	})
	if same {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(backupDir, "cache.json"), raw, 0o600); err != nil {
		return err
	}
	snap.Entries = rows
	return store.Save(ctx, snap)
}
