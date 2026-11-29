package migration

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSourceRefCanonicalEncodingPreservesCompositeParts(t *testing.T) {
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
		t.Fatal("distinct source identities collided")
	}
}

func TestValidateBundleRejectsReceiptImportWithoutCommit(t *testing.T) {
	now := time.Now().UTC()
	started := now.Add(-time.Minute)
	surfaces := NewSurfaceResults()
	surfaces[SurfaceAgents] = SurfaceResult{State: SurfaceComplete, Counts: Counts{Source: 1, Imported: 1}, Issues: []Issue{}}
	surfaces[SurfaceSecrets] = SurfaceResult{State: SurfaceComplete, Issues: []Issue{}}
	receipt := Receipt{
		FormatVersion: FormatVersion, MigrationID: strings.Repeat("a", 32), Revision: 1, Status: ReceiptComplete,
		Source: SourceDescriptor{Kind: SourceKind, Root: "/var/tmp/source", SchemaVersion: 14, Fingerprint: SourceFingerprint{
			DBSHA256: strings.Repeat("b", 64), ManifestSHA256: strings.Repeat("c", 64),
			SecretKeyHMAC: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", SchemaVersion: 14,
		}},
		Target:     TargetDescriptor{Identity: StorageIdentity{Path: "/var/tmp/target", Volume: "dev", File: "inode"}, StorageRoot: "/var/tmp/target", WorkspaceRoot: "/var/tmp/workspace", WorkspaceChild: "/var/tmp/workspace/source"},
		Selection:  Selection{Requested: []SurfaceID{SurfaceAgents}, Effective: []SurfaceID{SurfaceAgents, SurfaceSecrets}},
		PlanDigest: strings.Repeat("d", 64), StartedAt: started, UpdatedAt: now, FinishedAt: &now,
		Surfaces: surfaces, Verify: VerifyResult{Status: VerifyPass, Checks: []VerifyCheck{}},
	}
	idMap := IDMap{FormatVersion: FormatVersion, MigrationID: receipt.MigrationID, PlanDigest: receipt.PlanDigest, UpdatedAt: now, Bindings: []IDBinding{}}
	if err := ValidateBundle(receipt, idMap, nil); !errors.Is(err, ErrStateConflict) {
		t.Fatalf("inconsistent bundle error = %v", err)
	}
}

func TestReceiptValidateStatusRejectsInconsistentCompleteReceipts(t *testing.T) {
	if err := completeStatusReceipt().ValidateStatus(); err != nil {
		t.Fatalf("consistent complete receipt rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Receipt)
	}{
		{"partial surface", func(r *Receipt) { r.Surfaces[SurfaceAgents] = SurfaceResult{State: SurfacePartial, Issues: []Issue{}} }},
		{"unsupported count", func(r *Receipt) {
			r.Surfaces[SurfaceAgents] = SurfaceResult{State: SurfaceComplete, Counts: Counts{Unsupported: 1}, Issues: []Issue{}}
		}},
		{"failed count", func(r *Receipt) {
			r.Surfaces[SurfaceAgents] = SurfaceResult{State: SurfaceComplete, Counts: Counts{Failed: 1}, Issues: []Issue{}}
		}},
		{"blocked count", func(r *Receipt) {
			r.Surfaces[SurfaceAgents] = SurfaceResult{State: SurfaceComplete, Counts: Counts{Blocked: 1}, Issues: []Issue{}}
		}},
		{"not selected", func(r *Receipt) {
			r.Surfaces[SurfaceAgents] = SurfaceResult{State: SurfaceNotSelected, Issues: []Issue{}}
		}},
		{"verify not run", func(r *Receipt) { r.Verify.Status = VerifyNotRun }},
		{"verify partial", func(r *Receipt) { r.Verify.Status = VerifyPartial }},
		{"verify fail", func(r *Receipt) { r.Verify.Status = VerifyFail }},
		{"failed check", func(r *Receipt) {
			r.Verify.Checks = []VerifyCheck{{Surface: "agents", Name: "count", Status: CheckFail}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			receipt := completeStatusReceipt()
			tc.mutate(&receipt)
			if err := receipt.ValidateStatus(); !errors.Is(err, ErrStateConflict) {
				t.Fatalf("inconsistent complete receipt error = %v", err)
			}
		})
	}
}

func TestReceiptValidateStatusAcceptsConsistentPartialReceipt(t *testing.T) {
	receipt := completeStatusReceipt()
	receipt.Status = ReceiptPartial
	receipt.Verify.Status = VerifyPartial
	receipt.Surfaces[SurfaceAgents] = SurfaceResult{State: SurfacePartial, Counts: Counts{Source: 1, Unsupported: 1}, Issues: []Issue{{Code: "UNSUPPORTED_FIELD", Field: "key", Message: "unsupported", Retryable: false}}}
	if err := receipt.ValidateStatus(); err != nil {
		t.Fatalf("consistent partial receipt rejected: %v", err)
	}
}

func completeStatusReceipt() Receipt {
	now := time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	started := now.Add(-time.Minute)
	surfaces := NewSurfaceResults()
	surfaces[SurfaceAgents] = SurfaceResult{State: SurfaceComplete, Issues: []Issue{}}
	surfaces[SurfaceSecrets] = SurfaceResult{State: SurfaceComplete, Issues: []Issue{}}
	return Receipt{
		FormatVersion: FormatVersion, MigrationID: strings.Repeat("c", 32), Revision: 1, Status: ReceiptComplete,
		Source: SourceDescriptor{Kind: SourceKind, Root: "/var/tmp/source", SchemaVersion: 14, Fingerprint: SourceFingerprint{
			DBSHA256: strings.Repeat("b", 64), ManifestSHA256: strings.Repeat("c", 64),
			SecretKeyHMAC: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", SchemaVersion: 14,
		}},
		Target:     TargetDescriptor{Identity: StorageIdentity{Path: "/var/tmp/target", Volume: "dev", File: "inode"}, StorageRoot: "/var/tmp/target", WorkspaceRoot: "/var/tmp/workspace", WorkspaceChild: "/var/tmp/workspace/source"},
		Selection:  Selection{Requested: []SurfaceID{SurfaceAgents}, Effective: []SurfaceID{SurfaceAgents, SurfaceSecrets}},
		PlanDigest: strings.Repeat("d", 64), StartedAt: started, UpdatedAt: now, FinishedAt: &now,
		Surfaces: surfaces, Verify: VerifyResult{Status: VerifyPass, Checks: []VerifyCheck{}},
	}
}
