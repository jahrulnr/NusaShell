// Package control owns the durable BL-34 control schemas. It validates and
// serializes receipts, ID maps, and ledger lines; it never writes storage.
package control

import (
	"errors"
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

const (
	FormatVersion = 1
	SourceKind    = "nusamation"

	ReceiptPath = "migrations/nusamation/receipt.json"
	IDMapPath   = "migrations/nusamation/id-map.json"
	LedgerPath  = "migrations/nusamation/ledger.jsonl"
)

// Error is a stable public migration refusal. Cause is deliberately not part
// of the CLI rendering: source and secret errors must not leak raw values.
type Error struct {
	Code     string
	Message  string
	ExitCode int
	Cause    error
	Sentinel error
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

func (e *Error) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.Sentinel == nil {
		if e.Cause == nil {
			return nil
		}
		return []error{e.Cause}
	}
	if e.Cause == nil {
		return []error{e.Sentinel}
	}
	return []error{e.Sentinel, e.Cause}
}

// ErrorCode returns the stable identifier for an error chain.
func ErrorCode(err error) string {
	if migrationErr, ok := errors.AsType[*Error](err); ok {
		return migrationErr.Code
	}
	return ""
}

func validationError(code, artifact string, cause error) error {
	sentinel := migration.ErrReceiptCorrupt
	if code == "MIGRATION_STATE_CONFLICT" {
		sentinel = migration.ErrStateConflict
	}
	return &Error{
		Code:     code,
		Message:  fmt.Sprintf("%s is invalid; no target data was changed.", artifact),
		ExitCode: 1,
		Cause:    cause,
		Sentinel: sentinel,
	}
}
