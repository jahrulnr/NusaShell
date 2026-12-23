package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

func validReceipt(t *testing.T) Receipt {
	t.Helper()
	started := time.Date(2026, 11, 30, 1, 2, 3, 0, time.UTC)
	finished := started.Add(time.Second)
	emptyKey := sha256.Sum256(nil)
	results := NewSurfaceResults()
	results[SurfaceAgents] = SurfaceResult{State: SurfaceComplete, Counts: Counts{Source: 1, Imported: 1}, Issues: []Issue{}}
	results[SurfaceSecrets] = SurfaceResult{State: SurfaceComplete, Counts: Counts{Source: 1, Imported: 1}, Issues: []Issue{}}
	results[SurfaceWebSessions] = SurfaceResult{State: SurfaceExcluded, Issues: []Issue{}}
	return Receipt{
		FormatVersion: FormatVersion,
		MigrationID:   strings.Repeat("a", 32),
		Revision:      1,
		Status:        ReceiptComplete,
		Source: SourceDescriptor{
			Kind: SourceKind, Root: "/var/tmp/source", SchemaVersion: 14,
			Fingerprint: SourceFingerprint{
				DBSHA256: strings.Repeat("b", 64), ManifestSHA256: strings.Repeat("c", 64),
				SecretKeyHMAC: hex.EncodeToString(emptyKey[:]), SecretKeyPresent: false, SchemaVersion: 14,
			},
		},
		Target: TargetDescriptor{
			Identity:    Identity{Path: "/var/tmp/target", Volume: "dev", File: "inode"},
			StorageRoot: "/var/tmp/target", WorkspaceRoot: "/var/tmp/home/workspace",
			WorkspaceChild: "/var/tmp/home/workspace/source",
		},
		Selection:  Selection{Requested: []SurfaceID{SurfaceAgents}, Effective: []SurfaceID{SurfaceAgents, SurfaceSecrets}},
		PlanDigest: strings.Repeat("e", 64),
		StartedAt:  started, UpdatedAt: finished, FinishedAt: &finished,
		Surfaces:  results,
		Verify:    VerifyResult{Status: VerifyPass, Checks: []VerifyCheck{}},
		Artifacts: Artifacts{Receipt: ReceiptPath, IDMap: IDMapPath, Ledger: LedgerPath, PreviousReceipts: []string{}},
	}
}

func TestReceiptSerializerRejectsUnknownFieldsAndTrailingValues(t *testing.T) {
	receipt := validReceipt(t)
	raw, err := MarshalReceipt(receipt)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalReceipt(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.MigrationID != receipt.MigrationID || got.Surfaces[SurfaceAgents].Counts.Imported != 1 {
		t.Fatalf("round trip = %+v", got)
	}
	unknown := bytes.Replace(raw, []byte(`"formatVersion":1`), []byte(`"formatVersion":1,"unknown":true`), 1)
	if _, err := UnmarshalReceipt(unknown); ErrorCode(err) != "MIGRATION_RECEIPT_CORRUPT" {
		t.Fatalf("unknown field error = %v", err)
	}
	if _, err := UnmarshalReceipt(append(raw, []byte(` {}`)...)); ErrorCode(err) != "MIGRATION_RECEIPT_CORRUPT" {
		t.Fatalf("trailing value error = %v", err)
	}
}

func TestReceiptRequiresEverySurfaceAndTerminalTimestamp(t *testing.T) {
	receipt := validReceipt(t)
	delete(receipt.Surfaces, SurfacePicks)
	if _, err := MarshalReceipt(receipt); ErrorCode(err) != "MIGRATION_RECEIPT_CORRUPT" {
		t.Fatalf("missing surface error = %v", err)
	}
	receipt = validReceipt(t)
	receipt.FinishedAt = nil
	if _, err := MarshalReceipt(receipt); ErrorCode(err) != "MIGRATION_RECEIPT_CORRUPT" {
		t.Fatalf("missing finishedAt error = %v", err)
	}
}

func TestSourceRefCanonicalEncodingCannotCollideOnDelimiters(t *testing.T) {
	left := SourceRef{Kind: "channel-message", IDParts: []string{"chat", "message"}}
	right := SourceRef{Kind: "channel-message", IDParts: []string{"chat\x00message"}}
	leftKey, err := left.Key()
	if err != nil {
		t.Fatal(err)
	}
	rightKey, err := right.Key()
	if err != nil {
		t.Fatal(err)
	}
	if leftKey == rightKey {
		t.Fatal("distinct composite identities collided")
	}
	again, err := left.Key()
	if err != nil || again != leftKey {
		t.Fatalf("canonical key is not stable: %q %v", again, err)
	}
	if _, err := (SourceRef{Kind: "message"}).Canonical(); err == nil {
		t.Fatal("empty ID parts accepted")
	}
}

func TestIDMapRejectsDuplicateSourceAndTargetBindings(t *testing.T) {
	now := time.Now().UTC()
	binding := IDBinding{Source: SourceRef{Kind: "agent", IDParts: []string{"a"}}, Target: TargetRef{Kind: "agent", ID: "ag_1"}, Status: BindingReserved}
	idMap := IDMap{FormatVersion: FormatVersion, MigrationID: strings.Repeat("1", 32), PlanDigest: strings.Repeat("2", 64), UpdatedAt: now, Bindings: []IDBinding{binding, binding}}
	if _, err := MarshalIDMap(idMap); ErrorCode(err) != "MIGRATION_RECEIPT_CORRUPT" {
		t.Fatalf("duplicate binding error = %v", err)
	}
	idMap.Bindings[1].Source = SourceRef{Kind: "agent", IDParts: []string{"b"}}
	if _, err := MarshalIDMap(idMap); ErrorCode(err) != "MIGRATION_RECEIPT_CORRUPT" {
		t.Fatalf("duplicate target error = %v", err)
	}
}

func TestLedgerOperationAndStateMustAgree(t *testing.T) {
	entry := LedgerEntry{
		FormatVersion: FormatVersion, MigrationID: strings.Repeat("3", 32), Seq: 1,
		At: time.Now().UTC(), Surface: "agents",
		Source:    SourceRef{Kind: "agent", IDParts: []string{"a"}},
		Target:    TargetRef{Kind: "agent", ID: "ag_1"},
		Operation: OperationReserve, State: LedgerCommitted,
		PlanDigest: strings.Repeat("4", 64),
	}
	if _, err := MarshalLedgerLine(entry); ErrorCode(err) != "MIGRATION_STATE_CONFLICT" {
		t.Fatalf("operation/state mismatch error = %v", err)
	}
	entry.State = LedgerReserved
	raw, err := MarshalLedgerLine(entry)
	if err != nil {
		t.Fatal(err)
	}
	if raw[len(raw)-1] != '\n' {
		t.Fatal("ledger serializer did not terminate the line")
	}
	got, err := UnmarshalLedgerEntry(bytes.TrimSpace(raw))
	if err != nil || got.Seq != 1 {
		t.Fatalf("ledger round trip = %+v, %v", got, err)
	}
}

func TestFingerprintValidationRejectsShortDigest(t *testing.T) {
	fingerprint := SourceFingerprint{DBSHA256: hex.EncodeToString(make([]byte, 31)), ManifestSHA256: strings.Repeat("0", 64), SecretKeyHMAC: strings.Repeat("0", 64), SchemaVersion: 1}
	if err := fingerprint.Validate(); err == nil {
		t.Fatal("short DB digest accepted")
	}
}

func TestValidateBundleReplaysReservationAndCommit(t *testing.T) {
	receipt := validReceipt(t)
	receipt.Surfaces[SurfaceSecrets] = SurfaceResult{State: SurfaceComplete, Counts: Counts{}, Issues: []Issue{}}
	now := time.Now().UTC()
	source := SourceRef{Kind: "agent", IDParts: []string{"source-agent"}}
	target := TargetRef{Kind: "agent", ID: "ag_target"}
	digest := strings.Repeat("f", 64)
	idMap := IDMap{
		FormatVersion: FormatVersion, MigrationID: receipt.MigrationID, PlanDigest: receipt.PlanDigest, UpdatedAt: now,
		Bindings: []IDBinding{{Source: source, Target: target, Status: BindingCommitted, ObjectDigest: digest}},
	}
	ledger := []LedgerEntry{
		{FormatVersion: FormatVersion, MigrationID: receipt.MigrationID, Seq: 1, At: now, Surface: "agents", Source: source, Target: target, Operation: OperationReserve, State: LedgerReserved, PlanDigest: receipt.PlanDigest, ObjectDigest: digest},
		{FormatVersion: FormatVersion, MigrationID: receipt.MigrationID, Seq: 2, At: now, Surface: "agents", Source: source, Target: target, Operation: OperationCommit, State: LedgerCommitted, PlanDigest: receipt.PlanDigest, ObjectDigest: digest},
	}
	if err := ValidateBundle(receipt, idMap, ledger); err != nil {
		t.Fatal(err)
	}
	idMap.Bindings[0].Status = BindingReserved
	if err := ValidateBundle(receipt, idMap, ledger); !errors.Is(err, migration.ErrStateConflict) {
		t.Fatalf("status mismatch error = %v", err)
	}
	idMap.Bindings[0].Status = BindingCommitted
	ledger = ledger[:1]
	if err := ValidateBundle(receipt, idMap, ledger); !errors.Is(err, migration.ErrStateConflict) {
		t.Fatalf("missing commit error = %v", err)
	}
}

func TestLegacyBrowserRecordingReceiptBundleStillValidates(t *testing.T) {
	receipt := validReceipt(t)
	receipt.Selection = Selection{Requested: []SurfaceID{SurfaceBrowserRecordings}, Effective: []SurfaceID{SurfaceBrowserRecordings}}
	receipt.Surfaces = NewSurfaceResults()
	receipt.Surfaces[SurfaceBrowserRecordings] = SurfaceResult{State: SurfaceComplete, Counts: Counts{Source: 1, Imported: 1}, Issues: []Issue{}}
	now := time.Now().UTC()
	source := SourceRef{Kind: "browser_recording", IDParts: []string{"rec1"}}
	target := TargetRef{Kind: "browser-recording", ID: "rec1"}
	digest := strings.Repeat("f", 64)
	idMap := IDMap{FormatVersion: FormatVersion, MigrationID: receipt.MigrationID, PlanDigest: receipt.PlanDigest, UpdatedAt: now,
		Bindings: []IDBinding{{Source: source, Target: target, Status: BindingCommitted, ObjectDigest: digest}}}
	ledger := []LedgerEntry{
		{FormatVersion: FormatVersion, MigrationID: receipt.MigrationID, Seq: 1, At: now, Surface: string(SurfaceBrowserRecordings), Source: source, Target: target, Operation: OperationReserve, State: LedgerReserved, PlanDigest: receipt.PlanDigest, ObjectDigest: digest},
		{FormatVersion: FormatVersion, MigrationID: receipt.MigrationID, Seq: 2, At: now, Surface: string(SurfaceBrowserRecordings), Source: source, Target: target, Operation: OperationCommit, State: LedgerCommitted, PlanDigest: receipt.PlanDigest, ObjectDigest: digest},
	}
	if err := ValidateBundle(receipt, idMap, ledger); err != nil {
		t.Fatalf("control ValidateBundle rejected released browser-recording bundle: %v", err)
	}
	if err := migration.ValidateBundle(DomainReceipt(receipt), DomainIDMap(idMap), DomainLedger(ledger)); err != nil {
		t.Fatalf("domain ValidateBundle rejected released browser-recording bundle: %v", err)
	}
}

func TestUnmarshalReceiptRequiresNormativeFields(t *testing.T) {
	receipt := validReceipt(t)
	receipt.Surfaces[SurfaceAgents] = SurfaceResult{State: SurfacePartial, Counts: Counts{Source: 1, Unsupported: 1}, Issues: []Issue{{Code: "UNSUPPORTED_FIELD", Field: "x", Message: "synthetic", Retryable: false}}}
	raw, err := MarshalReceipt(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	fingerprint := document["source"].(map[string]any)["fingerprint"].(map[string]any)
	delete(fingerprint, "secretKeyPresent")
	if _, err := UnmarshalReceipt(encodeJSON(t, document)); !errors.Is(err, migration.ErrReceiptCorrupt) {
		t.Fatalf("missing secretKeyPresent error = %v", err)
	}

	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	issue := document["surfaces"].(map[string]any)["agents"].(map[string]any)["issues"].([]any)[0].(map[string]any)
	delete(issue, "retryable")
	if _, err := UnmarshalReceipt(encodeJSON(t, document)); !errors.Is(err, migration.ErrReceiptCorrupt) {
		t.Fatalf("missing retryable error = %v", err)
	}

	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	counts := document["surfaces"].(map[string]any)["agents"].(map[string]any)["counts"].(map[string]any)
	delete(counts, "imported")
	if _, err := UnmarshalReceipt(encodeJSON(t, document)); !errors.Is(err, migration.ErrReceiptCorrupt) {
		t.Fatalf("missing imported error = %v", err)
	}
}

func TestSchemaValidLifecycleInvalidReceiptIsStateConflictNotCorrupt(t *testing.T) {
	receipt := validReceipt(t)
	receipt.Surfaces[SurfaceAgents] = SurfaceResult{State: SurfacePartial, Counts: Counts{Source: 1, Unsupported: 1}, Issues: []Issue{{Code: "UNSUPPORTED_FIELD", Field: "key", Message: "unsupported", Retryable: false}}}
	raw, err := MarshalReceipt(receipt)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := UnmarshalReceipt(raw)
	if err != nil {
		t.Fatalf("schema-valid receipt rejected as corrupt: %v", err)
	}
	idMap := IDMap{FormatVersion: FormatVersion, MigrationID: parsed.MigrationID, PlanDigest: parsed.PlanDigest, UpdatedAt: parsed.UpdatedAt, Bindings: []IDBinding{}}
	if err := ValidateBundle(parsed, idMap, nil); !errors.Is(err, migration.ErrStateConflict) {
		t.Fatalf("lifecycle-invalid receipt error = %v", err)
	}
}

func TestControlParseErrorsDoNotEchoValues(t *testing.T) {
	receipt := validReceipt(t)
	raw, err := MarshalReceipt(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	canary := "bl34-control-canary-never-print"
	document["startedAt"] = canary
	_, err = UnmarshalReceipt(encodeJSON(t, document))
	if !errors.Is(err, migration.ErrReceiptCorrupt) {
		t.Fatalf("parse error = %v", err)
	}
	if strings.Contains(err.Error(), canary) {
		t.Fatalf("public error leaked canary: %v", err)
	}
}

func encodeJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
