package repobackup

import (
	"context"
	"database/sql"
	"fmt"
	"os"

	_ "modernc.org/sqlite"
)

// SnapshotDB writes a transactionally consistent copy of the SQLite file
// at srcPath to dstPath through VACUUM INTO. dstPath must not exist. It
// opens its own connection to srcPath — never the app's pooled single
// connection — so the app's queries are not blocked; the app database is
// WAL, so a reader snapshot runs beside writers. A missing srcPath is
// reported as os.ErrNotExist so the caller can skip optional databases.
func SnapshotDB(ctx context.Context, srcPath, dstPath string) error {
	info, err := os.Stat(srcPath)
	if err != nil {
		return fmt.Errorf("snapshot %s: %w", srcPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("snapshot %s: is a directory", srcPath)
	}
	if _, err := os.Stat(dstPath); err == nil {
		return fmt.Errorf("snapshot %s: destination %s already exists", srcPath, dstPath)
	} else if !os.IsNotExist(err) {
		return err
	}
	db, err := sql.Open("sqlite", srcPath)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA busy_timeout = 5000`); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dstPath); err != nil {
		return err
	}
	// VACUUM INTO creates the file with the process umask; the snapshot
	// holds the same account rows the source does, so it gets the source's
	// privacy.
	return os.Chmod(dstPath, 0o600)
}
