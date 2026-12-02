package nusamation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/pathutil"
)

const supportedNusamationSchema = 14

func unsupportedSchemaError(schemaVersion int) error {
	message := fmt.Sprintf("source NusaMation schema %d is not supported; this build migrates schema %d (NusaMation 0.3.x). Update NusaMation to the current release and re-export the offline snapshot. No target data was changed.", schemaVersion, supportedNusamationSchema)
	return &publicMessageError{err: fail("SOURCE_SCHEMA_UNSUPPORTED", message), message: message}
}

// openSource validates an offline NusaMation root and opens its database
// read-only/immutable for one surface reader. The caller owns closing the DB.
func openSource(ctx context.Context, root string, surfaces []domain.SurfaceID) (*sql.DB, int, error) {
	if !filepath.IsAbs(root) {
		return nil, 0, fail("SOURCE_PATH_INVALID", "--from must be an OS-native absolute path. No target data was changed.")
	}
	canonical, err := pathutil.Canonical(root)
	if err != nil || pathutil.IsRoot(canonical) {
		return nil, 0, fail("SOURCE_PATH_INVALID", "source path cannot be canonicalized safely. No target data was changed.")
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return nil, 0, fail("SOURCE_PATH_INVALID", "source path must be an existing directory. No target data was changed.")
	}
	dbPath := filepath.Join(canonical, "nusamation.db")
	dbInfo, err := os.Lstat(dbPath)
	if err != nil || dbInfo.Mode()&os.ModeSymlink != 0 || !dbInfo.Mode().IsRegular() {
		return nil, 0, fail("SOURCE_PATH_INVALID", "source nusamation.db must be a regular file, not a symlink. No target data was changed.")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(dbPath + suffix); err == nil {
			return nil, 0, fail("SOURCE_SNAPSHOT_NOT_CLEAN", "source has WAL/SHM state; supply a clean checkpointed offline copy. No target data was changed.")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, 0, fail("SOURCE_SNAPSHOT_NOT_CLEAN", "source WAL/SHM state cannot be inspected. No target data was changed.")
		}
	}
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(dbPath))
	if err != nil {
		return nil, 0, fail("SOURCE_SCHEMA_UNSUPPORTED", "source database cannot be opened immutable/read-only. No target data was changed.")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	closeOnError := func(err error) (*sql.DB, int, error) {
		_ = db.Close()
		return nil, 0, err
	}
	if _, err := db.ExecContext(ctx, `PRAGMA query_only = ON`); err != nil {
		return closeOnError(fail("SOURCE_SCHEMA_UNSUPPORTED", "source database cannot be placed in query-only mode. No target data was changed."))
	}
	var schemaVersion int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&schemaVersion); err != nil {
		return closeOnError(fail("SOURCE_SCHEMA_UNSUPPORTED", "source user_version cannot be read. No target data was changed."))
	}
	if schemaVersion != supportedNusamationSchema {
		return closeOnError(unsupportedSchemaError(schemaVersion))
	}
	tables, err := readTables(ctx, db)
	if err != nil {
		return closeOnError(fail("SOURCE_SCHEMA_UNSUPPORTED", "source schema cannot be inspected. No target data was changed."))
	}
	if err := validateSchema(ctx, db, tables, schemaVersion, surfaces); err != nil {
		return closeOnError(err)
	}
	return db, schemaVersion, nil
}
