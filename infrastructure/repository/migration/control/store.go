package control

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

// Store owns durable writes and validated reads for the NusaMation control
// bundle beneath one leased storage root. It does not decide lifecycle policy;
// the migration target writer does.
type Store struct {
	storageRoot string
}

func NewStore(storageRoot string) *Store {
	return &Store{storageRoot: storageRoot}
}

func (s *Store) WriteReceipt(receipt migration.Receipt) error {
	raw, err := MarshalReceipt(ControlReceipt(receipt))
	if err != nil {
		return err
	}
	return s.writeAtomic(s.controlDir(), "receipt.json", raw, false)
}

func (s *Store) ReadReceipt() (migration.Receipt, bool, error) {
	raw, exists, err := readFile(filepath.Join(s.controlDir(), "receipt.json"))
	if err != nil || !exists {
		return migration.Receipt{}, exists, err
	}
	receipt, err := UnmarshalReceipt(raw)
	if err != nil {
		return migration.Receipt{}, true, err
	}
	return DomainReceipt(receipt), true, nil
}

func (s *Store) WriteIDMap(idMap migration.IDMap) error {
	raw, err := MarshalIDMap(ControlIDMap(idMap))
	if err != nil {
		return err
	}
	return s.writeAtomic(s.controlDir(), "id-map.json", raw, false)
}

func (s *Store) ReadIDMap() (migration.IDMap, bool, error) {
	raw, exists, err := readFile(filepath.Join(s.controlDir(), "id-map.json"))
	if err != nil || !exists {
		return migration.IDMap{}, exists, err
	}
	idMap, err := UnmarshalIDMap(raw)
	if err != nil {
		return migration.IDMap{}, true, err
	}
	return DomainIDMap(idMap), true, nil
}

func (s *Store) CreateLedger() error {
	return s.writeAtomic(s.controlDir(), "ledger.jsonl", nil, false)
}

func (s *Store) AppendLedger(entry migration.LedgerEntry) error {
	raw, err := MarshalLedgerLine(ControlLedgerEntry(entry))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.controlDir(), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(s.controlDir(), "ledger.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	writeErr := error(nil)
	if _, err := file.Write(raw); err != nil {
		writeErr = err
	} else if err := file.Sync(); err != nil {
		writeErr = err
	}
	closeErr := file.Close()
	return errors.Join(writeErr, closeErr)
}

func (s *Store) ReadLedger() ([]migration.LedgerEntry, bool, error) {
	path := filepath.Join(s.controlDir(), "ledger.jsonl")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	entries := []migration.LedgerEntry{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		raw := bytes.TrimSuffix(scanner.Bytes(), []byte{'\r'})
		if len(raw) == 0 {
			return nil, true, validationError("MIGRATION_STATE_CONFLICT", "ledger", errors.New("empty line"))
		}
		entry, err := UnmarshalLedgerEntry(raw)
		if err != nil {
			return nil, true, err
		}
		entries = append(entries, DomainLedgerEntry(entry))
	}
	if err := scanner.Err(); err != nil {
		return nil, true, err
	}
	return entries, true, nil
}

func (s *Store) WriteReceiptRevision(receipt migration.Receipt) error {
	if receipt.Revision < 1 {
		return validationError("MIGRATION_RECEIPT_CORRUPT", "receipt revision", errors.New("revision must be at least 1"))
	}
	raw, err := MarshalReceipt(ControlReceipt(receipt))
	if err != nil {
		return err
	}
	return s.writeAtomic(s.revisionsDir(), strconv.FormatInt(receipt.Revision, 10)+".receipt.json", raw, true)
}

func (s *Store) ReadReceiptRevision(revision int64) (migration.Receipt, bool, error) {
	if revision < 1 {
		return migration.Receipt{}, false, validationError("MIGRATION_RECEIPT_CORRUPT", "receipt revision", errors.New("revision must be at least 1"))
	}
	raw, exists, err := readFile(filepath.Join(s.revisionsDir(), strconv.FormatInt(revision, 10)+".receipt.json"))
	if err != nil || !exists {
		return migration.Receipt{}, exists, err
	}
	receipt, err := UnmarshalReceipt(raw)
	if err != nil {
		return migration.Receipt{}, true, err
	}
	return DomainReceipt(receipt), true, nil
}

func (s *Store) controlDir() string {
	return filepath.Join(s.storageRoot, "migrations", "nusamation")
}

func (s *Store) revisionsDir() string {
	return filepath.Join(s.controlDir(), "revisions")
}

func (s *Store) writeAtomic(dir, name string, raw []byte, refuseExisting bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	final := filepath.Join(dir, name)
	if refuseExisting {
		if _, err := os.Lstat(final); err == nil {
			return fmt.Errorf("immutable control file %s already exists", final)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	writeErr := error(nil)
	if err := tmp.Chmod(0o600); err != nil {
		writeErr = err
	} else if _, err := tmp.Write(raw); err != nil {
		writeErr = err
	} else if err := tmp.Sync(); err != nil {
		writeErr = err
	}
	if closeErr := tmp.Close(); writeErr == nil {
		writeErr = closeErr
	} else {
		_ = closeErr
	}
	if writeErr != nil {
		return writeErr
	}
	if err := os.Rename(tmpName, final); err != nil {
		return err
	}
	if directory, err := os.Open(dir); err == nil {
		// Windows cannot flush a directory handle (FlushFileBuffers → Access denied); NTFS journals the rename, and file contents are already fsynced.
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}

func readFile(path string) ([]byte, bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return bytes.TrimSpace(raw), true, nil
}

func ControlReceipt(receipt migration.Receipt) Receipt {
	surfaces := make(map[SurfaceID]SurfaceResult, len(receipt.Surfaces))
	for surface, result := range receipt.Surfaces {
		issues := make([]Issue, 0, len(result.Issues))
		for _, issue := range result.Issues {
			mapped := Issue{Code: issue.Code, Field: issue.Field, Message: issue.Message, Retryable: issue.Retryable}
			if issue.Source != nil {
				source := ControlSourceRef(*issue.Source)
				mapped.Source = &source
			}
			issues = append(issues, mapped)
		}
		surfaces[SurfaceID(surface)] = SurfaceResult{State: result.State, Counts: Counts{
			Source: result.Counts.Source, Imported: result.Counts.Imported, Skipped: result.Counts.Skipped,
			Unsupported: result.Counts.Unsupported, Failed: result.Counts.Failed, Blocked: result.Counts.Blocked,
		}, Issues: issues}
	}
	checks := make([]VerifyCheck, 0, len(receipt.Verify.Checks))
	for _, check := range receipt.Verify.Checks {
		checks = append(checks, VerifyCheck{Surface: check.Surface, Name: check.Name, Status: check.Status, Expected: check.Expected, Actual: check.Actual})
	}
	previous := make([]string, 0, len(receipt.Artifacts.PreviousRevisions))
	for _, revision := range receipt.Artifacts.PreviousRevisions {
		previous = append(previous, "migrations/nusamation/revisions/"+strconv.FormatInt(revision, 10)+".receipt.json")
	}
	return Receipt{
		FormatVersion: receipt.FormatVersion, MigrationID: receipt.MigrationID, Revision: receipt.Revision,
		Status:     receipt.Status,
		Source:     SourceDescriptor{Kind: receipt.Source.Kind, Root: receipt.Source.Root, SchemaVersion: receipt.Source.SchemaVersion, Fingerprint: ControlFingerprint(receipt.Source.Fingerprint)},
		Target:     TargetDescriptor{Identity: ControlIdentity(receipt.Target.Identity), StorageRoot: receipt.Target.StorageRoot, WorkspaceRoot: receipt.Target.WorkspaceRoot, WorkspaceChild: receipt.Target.WorkspaceChild},
		Selection:  ControlSelection(receipt.Selection),
		PlanDigest: receipt.PlanDigest, StartedAt: receipt.StartedAt, UpdatedAt: receipt.UpdatedAt, FinishedAt: receipt.FinishedAt,
		Surfaces: surfaces,
		Verify:   VerifyResult{Status: receipt.Verify.Status, Checks: checks},
		Artifacts: Artifacts{
			Receipt: ReceiptPath, IDMap: IDMapPath, Ledger: LedgerPath, PreviousReceipts: previous,
		},
		Warnings: append([]string(nil), receipt.Warnings...),
	}
}

func ControlIdentity(identity migration.StorageIdentity) Identity {
	return Identity{Path: identity.Path, Volume: identity.Volume, File: identity.File}
}

func ControlFingerprint(fingerprint migration.SourceFingerprint) SourceFingerprint {
	return SourceFingerprint{
		DBSHA256: fingerprint.DBSHA256, ManifestSHA256: fingerprint.ManifestSHA256,
		SecretKeyHMAC: fingerprint.SecretKeyHMAC, SecretKeyPresent: fingerprint.SecretKeyPresent,
		SchemaVersion: fingerprint.SchemaVersion,
	}
}

func ControlSelection(selection migration.Selection) Selection {
	return Selection{Requested: ControlSurfaces(selection.Requested), Effective: ControlSurfaces(selection.Effective)}
}

func ControlSurfaces(surfaces []migration.SurfaceID) []SurfaceID {
	out := make([]SurfaceID, len(surfaces))
	for i, surface := range surfaces {
		out[i] = SurfaceID(surface)
	}
	return out
}

func ControlSourceRef(source migration.SourceRef) SourceRef {
	return SourceRef{Kind: source.Kind, IDParts: append([]string(nil), source.IDParts...)}
}

func ControlTargetRef(target migration.TargetRef) TargetRef {
	return TargetRef{Kind: target.Kind, ID: target.ID}
}

func ControlIDMap(idMap migration.IDMap) IDMap {
	bindings := make([]IDBinding, 0, len(idMap.Bindings))
	for _, binding := range idMap.Bindings {
		bindings = append(bindings, IDBinding{Source: ControlSourceRef(binding.Source), Target: ControlTargetRef(binding.Target), Status: binding.Status, ObjectDigest: binding.ObjectDigest})
	}
	return IDMap{FormatVersion: idMap.FormatVersion, MigrationID: idMap.MigrationID, PlanDigest: idMap.PlanDigest, UpdatedAt: idMap.UpdatedAt, Bindings: bindings}
}

func ControlLedgerEntry(entry migration.LedgerEntry) LedgerEntry {
	return LedgerEntry{
		FormatVersion: entry.FormatVersion, MigrationID: entry.MigrationID, Seq: entry.Seq, At: entry.At,
		Surface: entry.Surface, Source: ControlSourceRef(entry.Source), Target: ControlTargetRef(entry.Target),
		Operation: entry.Operation, State: entry.State, PlanDigest: entry.PlanDigest,
		ObjectDigest: entry.ObjectDigest, Code: entry.Code, Message: entry.Message,
	}
}
