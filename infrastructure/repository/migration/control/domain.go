package control

import (
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

func DomainIdentity(identity Identity) migration.StorageIdentity {
	return migration.StorageIdentity{Path: identity.Path, Volume: identity.Volume, File: identity.File}
}

func DomainFingerprint(fingerprint SourceFingerprint) migration.SourceFingerprint {
	return migration.SourceFingerprint{
		DBSHA256: fingerprint.DBSHA256, ManifestSHA256: fingerprint.ManifestSHA256,
		SecretKeyHMAC: fingerprint.SecretKeyHMAC, SecretKeyPresent: fingerprint.SecretKeyPresent,
		SchemaVersion: fingerprint.SchemaVersion,
	}
}

func DomainReceipt(receipt Receipt) migration.Receipt {
	previous := make([]int64, 0, len(receipt.Artifacts.PreviousReceipts))
	for _, path := range receipt.Artifacts.PreviousReceipts {
		digits := strings.TrimSuffix(strings.TrimPrefix(path, "migrations/nusamation/revisions/"), ".receipt.json")
		if revision, err := strconv.ParseInt(digits, 10, 64); err == nil {
			previous = append(previous, revision)
		}
	}
	surfaces := make(map[migration.SurfaceID]migration.SurfaceResult, len(receipt.Surfaces))
	for surface, result := range receipt.Surfaces {
		issues := make([]migration.Issue, 0, len(result.Issues))
		for _, issue := range result.Issues {
			mapped := migration.Issue{Code: issue.Code, Field: issue.Field, Message: issue.Message, Retryable: issue.Retryable}
			if issue.Source != nil {
				source := DomainSourceRef(*issue.Source)
				mapped.Source = &source
			}
			issues = append(issues, mapped)
		}
		surfaces[migration.SurfaceID(surface)] = migration.SurfaceResult{
			State: result.State,
			Counts: migration.Counts{
				Source: result.Counts.Source, Imported: result.Counts.Imported, Skipped: result.Counts.Skipped,
				Unsupported: result.Counts.Unsupported, Failed: result.Counts.Failed, Blocked: result.Counts.Blocked,
			},
			Issues: issues,
		}
	}
	checks := make([]migration.VerifyCheck, 0, len(receipt.Verify.Checks))
	for _, check := range receipt.Verify.Checks {
		checks = append(checks, migration.VerifyCheck{Surface: check.Surface, Name: check.Name, Status: check.Status, Expected: check.Expected, Actual: check.Actual})
	}
	return migration.Receipt{
		FormatVersion: receipt.FormatVersion, MigrationID: receipt.MigrationID, Revision: receipt.Revision,
		Status:     receipt.Status,
		Source:     migration.SourceDescriptor{Kind: receipt.Source.Kind, Root: receipt.Source.Root, SchemaVersion: receipt.Source.SchemaVersion, Fingerprint: DomainFingerprint(receipt.Source.Fingerprint)},
		Target:     migration.TargetDescriptor{Identity: DomainIdentity(receipt.Target.Identity), StorageRoot: receipt.Target.StorageRoot, WorkspaceRoot: receipt.Target.WorkspaceRoot, WorkspaceChild: receipt.Target.WorkspaceChild},
		Selection:  migration.Selection{Requested: DomainSurfaces(receipt.Selection.Requested), Effective: DomainSurfaces(receipt.Selection.Effective)},
		PlanDigest: receipt.PlanDigest, StartedAt: receipt.StartedAt, UpdatedAt: receipt.UpdatedAt, FinishedAt: receipt.FinishedAt,
		Surfaces:  surfaces,
		Verify:    migration.VerifyResult{Status: receipt.Verify.Status, Checks: checks},
		Artifacts: migration.Artifacts{PreviousRevisions: previous},
		Warnings:  append([]string(nil), receipt.Warnings...),
	}
}

func DomainSurfaces(surfaces []SurfaceID) []migration.SurfaceID {
	out := make([]migration.SurfaceID, len(surfaces))
	for i, surface := range surfaces {
		out[i] = migration.SurfaceID(surface)
	}
	return out
}

func DomainSourceRef(source SourceRef) migration.SourceRef {
	return migration.SourceRef{Kind: source.Kind, IDParts: append([]string(nil), source.IDParts...)}
}

func DomainTargetRef(target TargetRef) migration.TargetRef {
	return migration.TargetRef{Kind: target.Kind, ID: target.ID}
}

func DomainIDMap(idMap IDMap) migration.IDMap {
	bindings := make([]migration.IDBinding, 0, len(idMap.Bindings))
	for _, binding := range idMap.Bindings {
		bindings = append(bindings, migration.IDBinding{Source: DomainSourceRef(binding.Source), Target: DomainTargetRef(binding.Target), Status: binding.Status, ObjectDigest: binding.ObjectDigest})
	}
	return migration.IDMap{FormatVersion: idMap.FormatVersion, MigrationID: idMap.MigrationID, PlanDigest: idMap.PlanDigest, UpdatedAt: idMap.UpdatedAt, Bindings: bindings}
}

func DomainLedgerEntry(entry LedgerEntry) migration.LedgerEntry {
	return migration.LedgerEntry{
		FormatVersion: entry.FormatVersion, MigrationID: entry.MigrationID, Seq: entry.Seq, At: entry.At,
		Surface: entry.Surface, Source: DomainSourceRef(entry.Source), Target: DomainTargetRef(entry.Target),
		Operation: entry.Operation, State: entry.State, PlanDigest: entry.PlanDigest,
		ObjectDigest: entry.ObjectDigest, Code: entry.Code, Message: entry.Message,
	}
}

func DomainLedger(entries []LedgerEntry) []migration.LedgerEntry {
	out := make([]migration.LedgerEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, DomainLedgerEntry(entry))
	}
	return out
}
