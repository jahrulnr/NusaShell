package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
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

	BindingReserved  = "reserved"
	BindingCommitted = "committed"

	OperationReserve = "reserve"
	OperationCommit  = "commit"
	OperationSkip    = "skip"
	OperationFail    = "fail"

	LedgerReserved  = "reserved"
	LedgerCommitted = "committed"
	LedgerSkipped   = "skipped"
	LedgerFailed    = "failed"

	MarkerFormatVersion    = 1
	MarkerStatusInProgress = "in_progress"
)

func validDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func validMigrationID(value string) bool {
	if len(value) != 32 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func validCode(value string) bool {
	if len(value) < 3 || len(value) > 80 || value[0] < 'A' || value[0] > 'Z' {
		return false
	}
	for _, r := range value {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func validText(value string, min, max int) bool {
	length := utf8.RuneCountInString(value)
	return utf8.ValidString(value) && length >= min && length <= max
}

func validSourceRef(ref SourceRef) error {
	if !validText(ref.Kind, 1, 80) {
		return fmt.Errorf("%w: source kind", ErrReceiptCorrupt)
	}
	if len(ref.IDParts) == 0 {
		return fmt.Errorf("%w: source id parts", ErrReceiptCorrupt)
	}
	for _, part := range ref.IDParts {
		if !validText(part, 0, 2048) {
			return fmt.Errorf("%w: source id part", ErrReceiptCorrupt)
		}
	}
	return nil
}

func validTargetRef(ref TargetRef) error {
	switch ref.Kind {
	case "agent", "mcp", "project", "workspace", "conversation", "message",
		"upload", "automation", "automation-run", "approval-rule", "channel-link",
		"channel-message", "browser-history", "browser-login", "browser-recording",
		"whatsapp-device", "setting", "secret":
	default:
		return fmt.Errorf("%w: target kind", ErrReceiptCorrupt)
	}
	if !validText(ref.ID, 1, 2048) {
		return fmt.Errorf("%w: target id", ErrReceiptCorrupt)
	}
	return nil
}

func (f SourceFingerprint) Validate() error {
	if !validDigest(f.DBSHA256) || !validDigest(f.ManifestSHA256) || !validDigest(f.SecretKeyHMAC) {
		return fmt.Errorf("%w: fingerprint digest", ErrReceiptCorrupt)
	}
	if f.SchemaVersion < 1 || f.SchemaVersion > 14 {
		return fmt.Errorf("%w: fingerprint schema", ErrReceiptCorrupt)
	}
	if !f.SecretKeyPresent {
		empty := sha256.Sum256(nil)
		if f.SecretKeyHMAC != hex.EncodeToString(empty[:]) {
			return fmt.Errorf("%w: absent key digest", ErrReceiptCorrupt)
		}
	}
	return nil
}

func (i StorageIdentity) Validate() error {
	if i.Path == "" || i.Volume == "" || i.File == "" {
		return fmt.Errorf("%w: storage identity", ErrReceiptCorrupt)
	}
	return nil
}

func (r Receipt) Validate() error {
	if r.FormatVersion != FormatVersion || !validMigrationID(r.MigrationID) || r.Revision < 1 {
		return fmt.Errorf("%w: receipt header", ErrReceiptCorrupt)
	}
	switch r.Status {
	case ReceiptInProgress, ReceiptComplete, ReceiptPartial, ReceiptFailed:
	default:
		return fmt.Errorf("%w: receipt status", ErrReceiptCorrupt)
	}
	if r.Source.Kind != "nusamation" || r.Source.Root == "" || r.Source.SchemaVersion < 1 || r.Source.SchemaVersion > 14 {
		return fmt.Errorf("%w: receipt source", ErrReceiptCorrupt)
	}
	if err := r.Source.Fingerprint.Validate(); err != nil {
		return err
	}
	if r.Source.Fingerprint.SchemaVersion != r.Source.SchemaVersion {
		return fmt.Errorf("%w: source schema mismatch", ErrReceiptCorrupt)
	}
	if err := r.Target.Identity.Validate(); err != nil {
		return err
	}
	if r.Target.StorageRoot == "" || r.Target.WorkspaceRoot == "" || r.Target.WorkspaceChild == "" {
		return fmt.Errorf("%w: receipt target", ErrReceiptCorrupt)
	}
	if err := r.Selection.Validate(); err != nil {
		return err
	}
	if !validDigest(r.PlanDigest) || r.StartedAt.IsZero() || r.UpdatedAt.IsZero() || r.UpdatedAt.Before(r.StartedAt) {
		return fmt.Errorf("%w: receipt plan or time", ErrReceiptCorrupt)
	}
	if r.FinishedAt != nil {
		if r.FinishedAt.IsZero() || r.FinishedAt.Before(r.StartedAt) || r.Status == ReceiptInProgress {
			return fmt.Errorf("%w: receipt finish time", ErrReceiptCorrupt)
		}
	} else if r.Status != ReceiptInProgress {
		return fmt.Errorf("%w: terminal receipt finish time", ErrReceiptCorrupt)
	}
	if len(r.Surfaces) != len(AllSurfaces()) {
		return fmt.Errorf("%w: receipt surfaces", ErrReceiptCorrupt)
	}
	for _, surface := range AllSurfaces() {
		result, ok := r.Surfaces[surface]
		if !ok {
			return fmt.Errorf("%w: missing receipt surface", ErrReceiptCorrupt)
		}
		if err := result.Validate(); err != nil {
			return err
		}
	}
	if err := r.Verify.Validate(); err != nil {
		return err
	}
	for _, warning := range r.Warnings {
		if !validText(warning, 0, 500) {
			return fmt.Errorf("%w: receipt warning", ErrReceiptCorrupt)
		}
	}
	return nil
}

func (r Receipt) ValidateStatus() error {
	partial := false
	for _, surface := range r.Selection.Effective {
		result, ok := r.Surfaces[surface]
		if !ok || result.State == SurfaceNotSelected || result.State == SurfaceExcluded {
			return fmt.Errorf("%w: effective surface %s has no selected result", ErrStateConflict, surface)
		}
		if result.State != SurfaceComplete || result.Counts.Unsupported != 0 || result.Counts.Failed != 0 || result.Counts.Blocked != 0 {
			partial = true
		}
	}
	switch r.Status {
	case ReceiptComplete:
		if partial || r.Verify.Status != VerifyPass {
			return fmt.Errorf("%w: complete receipt retains partial results or non-passing verification", ErrStateConflict)
		}
	case ReceiptPartial:
		if !partial || r.Verify.Status != VerifyPartial {
			return fmt.Errorf("%w: partial receipt lacks partial results or partial verification", ErrStateConflict)
		}
	case ReceiptInProgress:
		if r.Verify.Status != VerifyNotRun {
			return fmt.Errorf("%w: in-progress receipt must not be verified", ErrStateConflict)
		}
	case ReceiptFailed:
		if r.Verify.Status != VerifyNotRun && r.Verify.Status != VerifyFail {
			return fmt.Errorf("%w: failed receipt has inconsistent verification", ErrStateConflict)
		}
	default:
		return fmt.Errorf("%w: receipt status", ErrStateConflict)
	}
	if r.Verify.Status == VerifyPass || r.Verify.Status == VerifyPartial {
		for _, check := range r.Verify.Checks {
			if check.Status == CheckFail {
				return fmt.Errorf("%w: passing verification retains a failed check", ErrStateConflict)
			}
		}
	}
	return nil
}

func (s Selection) Validate() error {
	if s.Requested == nil || s.Effective == nil || len(s.Effective) == 0 {
		return fmt.Errorf("%w: selection arrays", ErrSelectionConflict)
	}
	for _, surfaces := range [][]SurfaceID{s.Requested, s.Effective} {
		seen := map[SurfaceID]bool{}
		for _, surface := range surfaces {
			if !IsKnownSurface(surface) || seen[surface] {
				return fmt.Errorf("%w: selection surface", ErrSelectionConflict)
			}
			seen[surface] = true
		}
	}
	return nil
}

func (r SurfaceResult) Validate() error {
	switch r.State {
	case SurfaceNotSelected, SurfacePending, SurfaceComplete, SurfacePartial,
		SurfaceExcluded, SurfaceFailed, SurfaceBlocked:
	default:
		return fmt.Errorf("%w: surface state", ErrReceiptCorrupt)
	}
	if r.Counts.Source < 0 || r.Counts.Imported < 0 || r.Counts.Skipped < 0 ||
		r.Counts.Unsupported < 0 || r.Counts.Failed < 0 || r.Counts.Blocked < 0 {
		return fmt.Errorf("%w: surface counts", ErrReceiptCorrupt)
	}
	if r.Issues == nil {
		return fmt.Errorf("%w: surface issues", ErrReceiptCorrupt)
	}
	for _, issue := range r.Issues {
		if err := issue.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (i Issue) Validate() error {
	if !validCode(i.Code) || !validText(i.Field, 0, 300) || !validText(i.Message, 1, 500) {
		return fmt.Errorf("%w: issue", ErrReceiptCorrupt)
	}
	if i.Source != nil {
		if err := validSourceRef(*i.Source); err != nil {
			return err
		}
	}
	return nil
}

func (v VerifyResult) Validate() error {
	switch v.Status {
	case VerifyNotRun, VerifyPass, VerifyPartial, VerifyFail:
	default:
		return fmt.Errorf("%w: verify status", ErrReceiptCorrupt)
	}
	if v.Checks == nil {
		return fmt.Errorf("%w: verify checks", ErrReceiptCorrupt)
	}
	for _, check := range v.Checks {
		if err := check.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (c VerifyCheck) Validate() error {
	if !validText(c.Surface, 1, 80) || !validText(c.Name, 1, 120) {
		return fmt.Errorf("%w: verify check", ErrReceiptCorrupt)
	}
	switch c.Status {
	case CheckPass, CheckFail, CheckSkipped:
	default:
		return fmt.Errorf("%w: verify check status", ErrReceiptCorrupt)
	}
	if err := validateScalar(c.Expected); err != nil {
		return err
	}
	return validateScalar(c.Actual)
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
	}
	return fmt.Errorf("%w: verify scalar", ErrReceiptCorrupt)
}

func (m IDMap) Validate() error {
	if m.FormatVersion != FormatVersion || !validMigrationID(m.MigrationID) || !validDigest(m.PlanDigest) || m.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: ID map header", ErrReceiptCorrupt)
	}
	if m.Bindings == nil {
		return fmt.Errorf("%w: ID map bindings", ErrReceiptCorrupt)
	}
	sources := map[string]bool{}
	targets := map[string]bool{}
	for _, binding := range m.Bindings {
		if err := binding.Validate(); err != nil {
			return err
		}
		sourceKey, _ := binding.Source.Key()
		targetKey := binding.Target.Kind + "\x00" + binding.Target.ID
		if sources[sourceKey] || targets[targetKey] {
			return fmt.Errorf("%w: duplicate ID binding", ErrReceiptCorrupt)
		}
		sources[sourceKey] = true
		targets[targetKey] = true
	}
	return nil
}

func (b IDBinding) Validate() error {
	if err := validSourceRef(b.Source); err != nil {
		return err
	}
	if err := validTargetRef(b.Target); err != nil {
		return err
	}
	if b.Status != BindingReserved && b.Status != BindingCommitted {
		return fmt.Errorf("%w: ID binding status", ErrReceiptCorrupt)
	}
	if b.ObjectDigest != "" && !validDigest(b.ObjectDigest) {
		return fmt.Errorf("%w: ID binding digest", ErrReceiptCorrupt)
	}
	return nil
}

func (e LedgerEntry) Validate() error {
	if e.FormatVersion != FormatVersion || !validMigrationID(e.MigrationID) || e.Seq < 1 || e.At.IsZero() || !validText(e.Surface, 1, 80) {
		return fmt.Errorf("%w: ledger header", ErrStateConflict)
	}
	if err := validSourceRef(e.Source); err != nil {
		return fmt.Errorf("%w: ledger source", ErrStateConflict)
	}
	if err := validTargetRef(e.Target); err != nil {
		return fmt.Errorf("%w: ledger target", ErrStateConflict)
	}
	expected := map[string]string{
		OperationReserve: LedgerReserved, OperationCommit: LedgerCommitted,
		OperationSkip: LedgerSkipped, OperationFail: LedgerFailed,
	}[e.Operation]
	if expected == "" || e.State != expected || !validDigest(e.PlanDigest) {
		return fmt.Errorf("%w: ledger operation", ErrStateConflict)
	}
	if (e.ObjectDigest != "" && !validDigest(e.ObjectDigest)) || (e.Code != "" && !validCode(e.Code)) || !validText(e.Message, 0, 500) {
		return fmt.Errorf("%w: ledger detail", ErrStateConflict)
	}
	return nil
}

func (m MigrationMarker) Validate() error {
	if m.FormatVersion != MarkerFormatVersion || !validMigrationID(m.MigrationID) || m.Target.Path == "" || m.Target.Volume == "" || m.Target.File == "" || m.StartedAt.IsZero() || m.Status != MarkerStatusInProgress {
		return fmt.Errorf("%w: marker", ErrMarkerCorrupt)
	}
	return nil
}
