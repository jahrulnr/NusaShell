package nusamation

import (
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

type publicMessageError struct {
	err     error
	message string
}

func (e *publicMessageError) Error() string { return e.err.Error() }
func (e *publicMessageError) Unwrap() error { return e.err }
func (e *publicMessageError) PublicMessage() string {
	return e.message
}

func fail(code, message string) error {
	var sentinel error
	switch code {
	case "SOURCE_PATH_INVALID":
		sentinel = migration.ErrSourcePathInvalid
	case "SOURCE_TARGET_OVERLAP":
		sentinel = migration.ErrSourceTargetOverlap
	case "SOURCE_SCHEMA_UNSUPPORTED":
		sentinel = migration.ErrSourceSchemaUnsupported
	case "SOURCE_SNAPSHOT_NOT_CLEAN":
		sentinel = migration.ErrSourceSnapshotNotClean
	case "SOURCE_FINGERPRINT_MISMATCH":
		sentinel = migration.ErrSourceFingerprintMismatch
	case "SOURCE_SECRET_UNREADABLE":
		sentinel = migration.ErrSourceSecretUnreadable
	case "SOURCE_PATH_ESCAPE":
		sentinel = migration.ErrSourcePathEscape
	case "WHATSAPP_SNAPSHOT_REQUIRED":
		sentinel = migration.ErrWhatsAppSnapshotRequired
	case "MIGRATION_INCOMPLETE":
		sentinel = migration.ErrMigrationIncomplete
	default:
		sentinel = migration.ErrMigrationIncomplete
	}
	return fmt.Errorf("%w: %s", sentinel, message)
}
