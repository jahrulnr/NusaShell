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

func NewError(code, message string, exitCode int) *Error {
	return &Error{Code: code, Message: message, ExitCode: exitCode}
}

func Usage(message string) *Error {
	return NewError("MIGRATION_USAGE", message, 2)
}

func Operational(code, message string) *Error {
	return NewError(code, message, 1)
}

// ErrorCode returns the stable identifier for an error chain.
func ErrorCode(err error) string {
	var migrationErr *Error
	if errors.As(err, &migrationErr) {
		return migrationErr.Code
	}
	return ""
}

// ExitCode returns the CLI exit code for an error chain.
func ExitCode(err error) int {
	var migrationErr *Error
	if errors.As(err, &migrationErr) {
		return migrationErr.ExitCode
	}
	return 1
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
