package control

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	OperationReserve = "reserve"
	OperationCommit  = "commit"
	OperationSkip    = "skip"
	OperationFail    = "fail"

	LedgerReserved  = "reserved"
	LedgerCommitted = "committed"
	LedgerSkipped   = "skipped"
	LedgerFailed    = "failed"
)

type LedgerEntry struct {
	FormatVersion int       `json:"formatVersion"`
	MigrationID   string    `json:"migrationId"`
	Seq           int64     `json:"seq"`
	At            time.Time `json:"at"`
	Surface       string    `json:"surface"`
	Source        SourceRef `json:"source"`
	Target        TargetRef `json:"target"`
	Operation     string    `json:"operation"`
	State         string    `json:"state"`
	PlanDigest    string    `json:"planDigest"`
	ObjectDigest  string    `json:"objectDigest,omitempty"`
	Code          string    `json:"code,omitempty"`
	Message       string    `json:"message,omitempty"`
}

func (e LedgerEntry) Validate() error {
	if e.FormatVersion != FormatVersion {
		return fmt.Errorf("formatVersion = %d, want %d", e.FormatVersion, FormatVersion)
	}
	if !validMigrationID(e.MigrationID) {
		return fmt.Errorf("migrationId must be 32 lowercase hexadecimal characters")
	}
	if e.Seq < 1 {
		return fmt.Errorf("seq must be at least 1")
	}
	if e.At.IsZero() {
		return fmt.Errorf("at must be a date-time")
	}
	if !validText(e.Surface, 1, 80) {
		return fmt.Errorf("surface must contain 1..80 UTF-8 characters")
	}
	if err := validSourceRef(e.Source); err != nil {
		return err
	}
	if err := validTargetRef(e.Target); err != nil {
		return err
	}
	expectedState := map[string]string{
		OperationReserve: LedgerReserved,
		OperationCommit:  LedgerCommitted,
		OperationSkip:    LedgerSkipped,
		OperationFail:    LedgerFailed,
	}[e.Operation]
	if expectedState == "" {
		return fmt.Errorf("operation %q is invalid", e.Operation)
	}
	if e.State != expectedState {
		return fmt.Errorf("operation %q requires state %q", e.Operation, expectedState)
	}
	if !validDigest(e.PlanDigest) {
		return fmt.Errorf("planDigest must be 64 lowercase hexadecimal characters")
	}
	if e.ObjectDigest != "" && !validDigest(e.ObjectDigest) {
		return fmt.Errorf("objectDigest must be 64 lowercase hexadecimal characters")
	}
	if e.Code != "" && !validCode(e.Code) {
		return fmt.Errorf("code must be an uppercase stable identifier")
	}
	if !validText(e.Message, 0, 500) {
		return fmt.Errorf("message must contain at most 500 UTF-8 characters")
	}
	return nil
}

func MarshalLedgerEntry(entry LedgerEntry) ([]byte, error) {
	if err := entry.Validate(); err != nil {
		return nil, validationError("MIGRATION_STATE_CONFLICT", "ledger line", err)
	}
	if err := DomainLedgerEntry(entry).Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return nil, validationError("MIGRATION_STATE_CONFLICT", "ledger line", err)
	}
	return raw, nil
}

func MarshalLedgerLine(entry LedgerEntry) ([]byte, error) {
	raw, err := MarshalLedgerEntry(entry)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func UnmarshalLedgerEntry(raw []byte) (LedgerEntry, error) {
	var entry LedgerEntry
	if err := decodeStrict(raw, &entry); err != nil {
		return LedgerEntry{}, validationError("MIGRATION_STATE_CONFLICT", "ledger line", err)
	}
	if err := entry.Validate(); err != nil {
		return LedgerEntry{}, validationError("MIGRATION_STATE_CONFLICT", "ledger line", err)
	}
	if err := DomainLedgerEntry(entry).Validate(); err != nil {
		return LedgerEntry{}, err
	}
	return entry, nil
}
