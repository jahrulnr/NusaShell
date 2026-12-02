package migration

import (
	"errors"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

type Error struct {
	Code     string
	Message  string
	ExitCode int
	Cause    error
}

type publicMessager interface {
	error
	PublicMessage() string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return e.Code
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

func Usage(message string) *Error {
	return &Error{Code: "MIGRATION_USAGE", Message: message, ExitCode: 2}
}

func NewError(code, message string, exitCode int, cause error) *Error {
	return &Error{Code: code, Message: message, ExitCode: exitCode, Cause: cause}
}

func ErrorCode(err error) string {
	if public, ok := errors.AsType[*Error](err); ok {
		return public.Code
	}
	return ""
}

func ExitCode(err error) int {
	if public, ok := errors.AsType[*Error](err); ok {
		return public.ExitCode
	}
	return 1
}

func FromError(err error) *Error {
	if err == nil {
		return nil
	}
	if public, ok := errors.AsType[*Error](err); ok {
		return public
	}
	code, message, exit := publicErrorFor(err)
	return &Error{Code: code, Message: message, ExitCode: exit, Cause: err}
}

func withMessage(err error, message string) *Error {
	public := FromError(err)
	public.Message = message
	return public
}

func publicErrorFor(err error) (code, message string, exit int) {
	switch {
	case errors.Is(err, domain.ErrSourcePathInvalid):
		return "SOURCE_PATH_INVALID", "source must be a readable offline directory that is not a filesystem root. No target data was changed.", 1
	case errors.Is(err, domain.ErrSourceTargetOverlap):
		return "SOURCE_TARGET_OVERLAP", "source, target, and workspace must be canonically disjoint. No target data was changed.", 1
	case errors.Is(err, domain.ErrSourceSchemaUnsupported):
		if detailed, ok := errors.AsType[publicMessager](err); ok {
			return "SOURCE_SCHEMA_UNSUPPORTED", detailed.PublicMessage(), 1
		}
		return "SOURCE_SCHEMA_UNSUPPORTED", "source schema is unsupported or required parent schema cannot be queried safely. No target data was changed.", 1
	case errors.Is(err, domain.ErrSourceSnapshotNotClean):
		return "SOURCE_SNAPSHOT_NOT_CLEAN", "source has unresolved WAL/SHM state; supply a clean checkpointed offline copy. No target data was changed.", 1
	case errors.Is(err, domain.ErrSourceFingerprintMismatch):
		return "SOURCE_FINGERPRINT_MISMATCH", "source fingerprint changed or differs from the target receipt; changed sources are never merged. No target data was changed.", 1
	case errors.Is(err, domain.ErrSourceSecretUnreadable):
		return "SOURCE_SECRET_UNREADABLE", "selected source secret data cannot be opened with the supplied key. No secret value or target data was changed.", 1
	case errors.Is(err, domain.ErrSourcePathEscape):
		if detailed, ok := errors.AsType[publicMessager](err); ok {
			return "SOURCE_PATH_ESCAPE", detailed.PublicMessage(), 1
		}
		return "SOURCE_PATH_ESCAPE", "a selected source or planned target path escapes its declared root. No target data was changed.", 1
	case errors.Is(err, domain.ErrLeaseBusy):
		return "STORAGE_LEASE_BUSY", "storage is in use by a lock-aware NusaShell holder; stop it normally and retry. Do not delete the lock sidecar. No target data was changed.", 1
	case errors.Is(err, domain.ErrLeaseUnsupported):
		return "STORAGE_LEASE_UNSUPPORTED", "storage filesystem does not meet certified durable cross-process locking requirements. No storage was opened.", 1
	case errors.Is(err, domain.ErrLeasePath):
		return "STORAGE_LEASE_PATH", "storage lease sidecar or holder path cannot be used safely. No storage was opened.", 1
	case errors.Is(err, domain.ErrTargetNotEmpty):
		return "TARGET_NOT_EMPTY", "target contains data without a matching NusaMation receipt; choose a new empty storage or resume the matching migration. No target data was changed.", 1
	case errors.Is(err, domain.ErrTargetConfigInvalid):
		return "TARGET_CONFIG_INVALID", "effective target config/workspace cannot resolve safely. No target data was changed.", 1
	case errors.Is(err, domain.ErrWorkspaceNameInvalid):
		return "WORKSPACE_NAME_INVALID", "source directory name is not a safe target workspace component. No target data was changed.", 1
	case errors.Is(err, domain.ErrPathCaseCollision):
		return "PATH_CASE_COLLISION", "planned target paths collide after target case-fold; rename one source path and retry. No target data was changed.", 1
	case errors.Is(err, domain.ErrMarkerCorrupt):
		return "MIGRATION_MARKER_CORRUPT", "migration marker cannot be parsed/validated; do not edit or remove it. No target data was changed.", 1
	case errors.Is(err, domain.ErrReceiptMissing):
		return "MIGRATION_RECEIPT_MISSING", "verify requires a matching terminal NusaMation receipt. No target data was changed.", 1
	case errors.Is(err, domain.ErrReceiptCorrupt):
		return "MIGRATION_RECEIPT_CORRUPT", "receipt, ID map, or control schema is invalid. No target data was changed.", 1
	case errors.Is(err, domain.ErrStateConflict):
		return "MIGRATION_STATE_CONFLICT", "receipt, marker, ledger, ID map, or target states disagree. No target data was changed.", 1
	case errors.Is(err, domain.ErrSelectionConflict):
		return "MIGRATION_SELECTION_CONFLICT", "requested/effective selection differs from the target receipt. No target data was changed.", 1
	case errors.Is(err, domain.ErrWhatsAppTransferUnproven):
		if detailed, ok := errors.AsType[publicMessager](err); ok {
			return "WHATSAPP_TRANSFER_UNPROVEN", detailed.PublicMessage(), 1
		}
		return "WHATSAPP_TRANSFER_UNPROVEN", "whatsapp-device transfer is Windows-only. No target data was changed.", 1
	case errors.Is(err, domain.ErrWhatsAppSnapshotRequired):
		return "WHATSAPP_SNAPSHOT_REQUIRED", "whatsapp.db has unresolved WAL/SHM state; stop NusaMation and copy a clean offline snapshot. No target data was changed.", 1
	case errors.Is(err, domain.ErrVerifyFailed):
		return "VERIFY_FAILED", "verification failed: target data does not match the migration receipt, ID map, and ledger. No repair was attempted and no target data was changed.", 1
	case errors.Is(err, domain.ErrTargetObjectConflict):
		return "TARGET_OBJECT_CONFLICT", "a target object already exists with different content than the imported source object. No further target data was changed.", 1
	case errors.Is(err, domain.ErrMigrationWriteFailed):
		return "MIGRATION_WRITE_FAILED", "the migration could not durably write target data or control files. The marker and ledger remain for a resume.", 1
	case errors.Is(err, domain.ErrMigrationIncomplete):
		return "MIGRATION_INCOMPLETE", "migration lifecycle is incomplete or unavailable in this slice. No target data was changed.", 1
	default:
		return "MIGRATION_INCOMPLETE", "migration preflight failed; no target data was changed.", 1
	}
}
