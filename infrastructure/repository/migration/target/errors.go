package target

import (
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

func fail(code, message string) error {
	var sentinel error
	switch code {
	case "SOURCE_PATH_ESCAPE":
		sentinel = migration.ErrSourcePathEscape
	case "PATH_CASE_COLLISION":
		sentinel = migration.ErrPathCaseCollision
	case "TARGET_CONFIG_INVALID":
		sentinel = migration.ErrTargetConfigInvalid
	case "WORKSPACE_NAME_INVALID":
		sentinel = migration.ErrWorkspaceNameInvalid
	case "MIGRATION_MARKER_CORRUPT":
		sentinel = migration.ErrMarkerCorrupt
	case "MIGRATION_RECEIPT_CORRUPT":
		sentinel = migration.ErrReceiptCorrupt
	case "MIGRATION_STATE_CONFLICT":
		sentinel = migration.ErrStateConflict
	default:
		sentinel = migration.ErrMigrationIncomplete
	}
	return fmt.Errorf("%w: %s", sentinel, message)
}
