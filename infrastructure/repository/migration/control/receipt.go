package control

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ReceiptInProgress = "in_progress"
	ReceiptComplete   = "complete"
	ReceiptPartial    = "partial"
	ReceiptFailed     = "failed"

	SurfaceNotSelected = "not_selected"
	SurfacePending     = "pending"
	SurfaceComplete    = "complete"
	SurfacePartial     = "partial"
	SurfaceExcluded    = "excluded"
	SurfaceFailed      = "failed"
	SurfaceBlocked     = "blocked"

	VerifyNotRun  = "not_run"
	VerifyPass    = "pass"
	VerifyPartial = "partial"
	VerifyFail    = "fail"

	CheckPass    = "pass"
	CheckFail    = "fail"
	CheckSkipped = "skipped"
)

type SourceDescriptor struct {
	Kind          string            `json:"kind"`
	Root          string            `json:"root"`
	SchemaVersion int               `json:"schemaVersion"`
	Fingerprint   SourceFingerprint `json:"fingerprint"`
}

type TargetDescriptor struct {
	Identity       Identity `json:"identity"`
	StorageRoot    string   `json:"storageRoot"`
	WorkspaceRoot  string   `json:"workspaceRoot"`
	WorkspaceChild string   `json:"workspaceChild"`
}

type Selection struct {
	Requested []SurfaceID `json:"requested"`
	Effective []SurfaceID `json:"effective"`
}

type Issue struct {
	Code      string     `json:"code"`
	Source    *SourceRef `json:"source,omitempty"`
	Field     string     `json:"field"`
	Message   string     `json:"message"`
	Retryable bool       `json:"retryable"`
}

type Counts struct {
	Source      int64 `json:"source"`
	Imported    int64 `json:"imported"`
	Skipped     int64 `json:"skipped"`
	Unsupported int64 `json:"unsupported"`
	Failed      int64 `json:"failed"`
	Blocked     int64 `json:"blocked"`
}

type SurfaceResult struct {
	State  string  `json:"state"`
	Counts Counts  `json:"counts"`
	Issues []Issue `json:"issues"`
}

type VerifyCheck struct {
	Surface  string `json:"surface"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
}

type VerifyResult struct {
	Status string        `json:"status"`
	Checks []VerifyCheck `json:"checks"`
}

type Artifacts struct {
	Receipt          string   `json:"receipt"`
	IDMap            string   `json:"idMap"`
	Ledger           string   `json:"ledger"`
	PreviousReceipts []string `json:"previousReceipts"`
}

type Receipt struct {
	FormatVersion int                         `json:"formatVersion"`
	MigrationID   string                      `json:"migrationId"`
	Revision      int64                       `json:"revision"`
	Status        string                      `json:"status"`
	Source        SourceDescriptor            `json:"source"`
	Target        TargetDescriptor            `json:"target"`
	Selection     Selection                   `json:"selection"`
	PlanDigest    string                      `json:"planDigest"`
	StartedAt     time.Time                   `json:"startedAt"`
	UpdatedAt     time.Time                   `json:"updatedAt"`
	FinishedAt    *time.Time                  `json:"finishedAt,omitempty"`
	Surfaces      map[SurfaceID]SurfaceResult `json:"surfaces"`
	Verify        VerifyResult                `json:"verify"`
	Artifacts     Artifacts                   `json:"artifacts"`
	Warnings      []string                    `json:"warnings,omitempty"`
}

func NewSurfaceResults() map[SurfaceID]SurfaceResult {
	results := make(map[SurfaceID]SurfaceResult, len(AllSurfaces()))
	for _, surface := range AllSurfaces() {
		results[surface] = SurfaceResult{State: SurfaceNotSelected, Issues: []Issue{}}
	}
	return results
}

func (r Receipt) ImportedTotal() int64 {
	var total int64
	for _, result := range r.Surfaces {
		total += result.Counts.Imported
	}
	return total
}

func (r Receipt) Validate() error {
	if r.FormatVersion != FormatVersion {
		return fmt.Errorf("formatVersion = %d, want %d", r.FormatVersion, FormatVersion)
	}
	if !validMigrationID(r.MigrationID) {
		return fmt.Errorf("migrationId must be 32 lowercase hexadecimal characters")
	}
	if r.Revision < 1 {
		return fmt.Errorf("revision must be at least 1")
	}
	switch r.Status {
	case ReceiptInProgress, ReceiptComplete, ReceiptPartial, ReceiptFailed:
	default:
		return fmt.Errorf("status %q is not a BL-34 receipt status", r.Status)
	}
	if r.Source.Kind != SourceKind {
		return fmt.Errorf("source.kind must be %q", SourceKind)
	}
	if !utf8ValidNonEmpty(r.Source.Root) {
		return fmt.Errorf("source.root must not be empty")
	}
	if r.Source.SchemaVersion < 1 || r.Source.SchemaVersion > 14 {
		return fmt.Errorf("source.schemaVersion must be in 1..14")
	}
	if err := r.Source.Fingerprint.Validate(); err != nil {
		return err
	}
	if r.Source.Fingerprint.SchemaVersion != r.Source.SchemaVersion {
		return fmt.Errorf("source schemaVersion and fingerprint schemaVersion disagree")
	}
	if err := r.Target.Identity.Validate(); err != nil {
		return err
	}
	for name, value := range map[string]string{
		"target.storageRoot":    r.Target.StorageRoot,
		"target.workspaceRoot":  r.Target.WorkspaceRoot,
		"target.workspaceChild": r.Target.WorkspaceChild,
	} {
		if !utf8ValidNonEmpty(value) {
			return fmt.Errorf("%s must not be empty", name)
		}
	}
	if err := r.Selection.Validate(); err != nil {
		return err
	}
	if !validDigest(r.PlanDigest) {
		return fmt.Errorf("planDigest must be 64 lowercase hexadecimal characters")
	}
	if r.StartedAt.IsZero() {
		return fmt.Errorf("startedAt must be a date-time")
	}
	if r.UpdatedAt.IsZero() {
		return fmt.Errorf("updatedAt must be a date-time")
	}
	if r.UpdatedAt.Before(r.StartedAt) {
		return fmt.Errorf("updatedAt must not precede startedAt")
	}
	if r.FinishedAt != nil {
		if r.FinishedAt.IsZero() || r.FinishedAt.Before(r.StartedAt) {
			return fmt.Errorf("finishedAt must be a date-time at or after startedAt")
		}
		if r.Status == ReceiptInProgress {
			return fmt.Errorf("in_progress receipt must not have finishedAt")
		}
	} else if r.Status != ReceiptInProgress {
		return fmt.Errorf("terminal receipt must have finishedAt")
	}
	if len(r.Surfaces) != len(AllSurfaces()) {
		return fmt.Errorf("surfaces must contain exactly %d entries", len(AllSurfaces()))
	}
	for _, surface := range AllSurfaces() {
		result, ok := r.Surfaces[surface]
		if !ok {
			return fmt.Errorf("surfaces is missing %q", surface)
		}
		if err := result.Validate(); err != nil {
			return fmt.Errorf("surfaces.%s: %w", surface, err)
		}
	}
	for surface := range r.Surfaces {
		if !IsKnownSurface(surface) {
			return fmt.Errorf("surfaces contains unknown surface %q", surface)
		}
	}
	if err := r.Verify.Validate(); err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	if err := r.Artifacts.Validate(); err != nil {
		return fmt.Errorf("artifacts: %w", err)
	}
	for i, warning := range r.Warnings {
		if !validText(warning, 0, 500) {
			return fmt.Errorf("warnings[%d] must contain at most 500 UTF-8 characters", i)
		}
	}
	return nil
}

func (s Selection) Validate() error {
	if s.Requested == nil {
		return fmt.Errorf("requested must be an array")
	}
	if err := validateSurfaceList(s.Requested, false); err != nil {
		return fmt.Errorf("requested: %w", err)
	}
	if s.Effective == nil || len(s.Effective) == 0 {
		return fmt.Errorf("effective must be a non-empty array")
	}
	if err := validateSurfaceList(s.Effective, true); err != nil {
		return fmt.Errorf("effective: %w", err)
	}
	return nil
}

func validateSurfaceList(surfaces []SurfaceID, effective bool) error {
	seen := make(map[SurfaceID]bool, len(surfaces))
	for _, surface := range surfaces {
		if !IsSelectable(surface) {
			return fmt.Errorf("%q is not a selectable surface", surface)
		}
		if seen[surface] {
			return fmt.Errorf("%q is duplicated", surface)
		}
		seen[surface] = true
	}
	if effective {
		requestedSet := make(map[SurfaceID]bool, len(surfaces))
		for _, surface := range surfaces {
			requestedSet[surface] = true
		}
		if len(requestedSet) != len(surfaces) {
			return fmt.Errorf("effective surfaces must be unique")
		}
	}
	return nil
}

func (r SurfaceResult) Validate() error {
	switch r.State {
	case SurfaceNotSelected, SurfacePending, SurfaceComplete, SurfacePartial,
		SurfaceExcluded, SurfaceFailed, SurfaceBlocked:
	default:
		return fmt.Errorf("state %q is invalid", r.State)
	}
	if r.Counts.Source < 0 || r.Counts.Imported < 0 || r.Counts.Skipped < 0 ||
		r.Counts.Unsupported < 0 || r.Counts.Failed < 0 || r.Counts.Blocked < 0 {
		return fmt.Errorf("counts must be non-negative")
	}
	if r.Issues == nil {
		return fmt.Errorf("issues must be an array")
	}
	for i, issue := range r.Issues {
		if err := issue.Validate(); err != nil {
			return fmt.Errorf("issues[%d]: %w", i, err)
		}
	}
	return nil
}

func (i Issue) Validate() error {
	if !validCode(i.Code) {
		return fmt.Errorf("code must be an uppercase stable identifier")
	}
	if i.Source != nil {
		if err := validSourceRef(*i.Source); err != nil {
			return err
		}
	}
	if !utf8.ValidString(i.Field) || !validText(i.Field, 0, 300) {
		return fmt.Errorf("field must contain at most 300 UTF-8 characters")
	}
	if !utf8.ValidString(i.Message) || !validText(i.Message, 1, 500) {
		return fmt.Errorf("message must contain 1..500 UTF-8 characters")
	}
	return nil
}

func (v VerifyResult) Validate() error {
	switch v.Status {
	case VerifyNotRun, VerifyPass, VerifyPartial, VerifyFail:
	default:
		return fmt.Errorf("status %q is invalid", v.Status)
	}
	if v.Checks == nil {
		return fmt.Errorf("checks must be an array")
	}
	for i, check := range v.Checks {
		if err := check.Validate(); err != nil {
			return fmt.Errorf("checks[%d]: %w", i, err)
		}
	}
	return nil
}

func (c VerifyCheck) Validate() error {
	if !utf8.ValidString(c.Surface) || !validText(c.Surface, 1, 80) {
		return fmt.Errorf("surface must contain 1..80 UTF-8 characters")
	}
	if !utf8.ValidString(c.Name) || !validText(c.Name, 1, 120) {
		return fmt.Errorf("name must contain 1..120 UTF-8 characters")
	}
	switch c.Status {
	case CheckPass, CheckFail, CheckSkipped:
	default:
		return fmt.Errorf("status %q is invalid", c.Status)
	}
	if err := validateScalar(c.Expected); err != nil {
		return fmt.Errorf("expected: %w", err)
	}
	if err := validateScalar(c.Actual); err != nil {
		return fmt.Errorf("actual: %w", err)
	}
	return nil
}

func validateScalar(value any) error {
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return nil
	case json.Number:
		if !strings.ContainsAny(typed.String(), ".eE") {
			if _, ok := new(big.Int).SetString(typed.String(), 10); ok {
				return nil
			}
		}
		return fmt.Errorf("number must be an integer")
	default:
		return fmt.Errorf("value must be a string, integer, or boolean")
	}
}

func (a Artifacts) Validate() error {
	if a.Receipt != ReceiptPath || a.IDMap != IDMapPath || a.Ledger != LedgerPath {
		return fmt.Errorf("artifact paths must match the BL-34 control layout")
	}
	if a.PreviousReceipts == nil {
		return fmt.Errorf("previousReceipts must be an array")
	}
	for _, path := range a.PreviousReceipts {
		if !revisionPattern.MatchString(path) {
			return fmt.Errorf("previous receipt path %q is outside the revision layout", path)
		}
	}
	return nil
}

func utf8ValidNonEmpty(value string) bool {
	return utf8.ValidString(value) && value != ""
}

func MarshalReceipt(receipt Receipt) ([]byte, error) {
	if err := receipt.Validate(); err != nil {
		return nil, validationError("MIGRATION_RECEIPT_CORRUPT", "receipt", err)
	}
	if err := DomainReceipt(receipt).Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return nil, validationError("MIGRATION_RECEIPT_CORRUPT", "receipt", err)
	}
	return raw, nil
}

func UnmarshalReceipt(raw []byte) (Receipt, error) {
	var receipt Receipt
	if err := decodeStrict(raw, &receipt); err != nil {
		return Receipt{}, validationError("MIGRATION_RECEIPT_CORRUPT", "receipt", err)
	}
	if err := receipt.Validate(); err != nil {
		return Receipt{}, validationError("MIGRATION_RECEIPT_CORRUPT", "receipt", err)
	}
	if err := DomainReceipt(receipt).Validate(); err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}
