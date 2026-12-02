package nusamation

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/pathutil"
)

func (Reader) WhatsAppDevice(ctx context.Context, root string) ([]domain.WhatsAppDeviceRecord, []domain.Issue, error) {
	canonicalRoot, err := pathutil.Canonical(root)
	if err != nil || pathutil.IsRoot(canonicalRoot) {
		return nil, nil, fail("SOURCE_PATH_INVALID", "source path cannot be canonicalized safely. No target data was changed.")
	}
	dbPath := filepath.Join(canonicalRoot, "whatsapp.db")
	info, err := os.Lstat(dbPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() == 0 || !pathutil.IsWithin(canonicalRoot, dbPath) {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "whatsapp.db is not a regular non-empty confined device store; select a clean NusaMation data directory. No target data was changed.")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(dbPath + suffix); err == nil {
			return nil, nil, fail("WHATSAPP_SNAPSHOT_REQUIRED", "whatsapp.db has unresolved WAL/SHM state; stop NusaMation and copy a clean offline snapshot. No target data was changed.")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, fail("WHATSAPP_SNAPSHOT_REQUIRED", "whatsapp.db WAL/SHM state cannot be inspected. No target data was changed.")
		}
	}
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(dbPath))
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "whatsapp.db cannot be opened immutable/read-only. No target data was changed.")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	defer db.Close()
	if _, err := db.ExecContext(ctx, `PRAGMA query_only = ON`); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "whatsapp.db cannot be placed in query-only mode. No target data was changed.")
	}
	var tableName string
	if err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='whatsmeow_device'`).Scan(&tableName); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "whatsapp.db is not a WhatsApp device store; select a clean NusaMation data directory. No target data was changed.")
	}
	whatsmeowVersion := ""
	var version int64
	if err := db.QueryRowContext(ctx, `SELECT version FROM whatsmeow_version`).Scan(&version); err == nil {
		whatsmeowVersion = strconv.FormatInt(version, 10)
	}
	var paired int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM whatsmeow_device`).Scan(&paired); err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "whatsapp.db device rows cannot be read. No target data was changed.")
	}
	if paired == 0 {
		return []domain.WhatsAppDeviceRecord{}, []domain.Issue{{
			Code:      "WHATSAPP_DEVICE_UNPAIRED",
			Field:     "whatsapp_device",
			Message:   "whatsapp.db holds no paired device; there is nothing to transfer and NusaShell will ask for a QR code",
			Retryable: false,
		}}, nil
	}
	digest, err := hashFile(dbPath)
	if err != nil {
		return nil, nil, fail("SOURCE_SCHEMA_UNSUPPORTED", "whatsapp.db cannot be hashed. No target data was changed.")
	}
	return []domain.WhatsAppDeviceRecord{{
		Source:           domain.SourceRef{Kind: "whatsapp-device", IDParts: []string{"whatsapp.db"}},
		Asset:            domain.AssetRef{RelativePath: "whatsapp.db", Size: info.Size(), SHA256: digest},
		WhatsmeowVersion: whatsmeowVersion,
		CleanSnapshot:    true,
	}}, []domain.Issue{}, nil
}
