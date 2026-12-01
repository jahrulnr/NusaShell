package control

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

func TestStoreRoundTripsControlBundleAtomically(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)
	receipt := DomainReceipt(validReceipt(t))
	if err := store.WriteReceipt(receipt); err != nil {
		t.Fatalf("WriteReceipt: %v", err)
	}
	gotReceipt, exists, err := store.ReadReceipt()
	if err != nil || !exists {
		t.Fatalf("ReadReceipt exists=%v err=%v", exists, err)
	}
	if gotReceipt.MigrationID != receipt.MigrationID || gotReceipt.PlanDigest != receipt.PlanDigest {
		t.Fatalf("receipt round trip = %+v", gotReceipt)
	}
	info, err := os.Stat(filepath.Join(root, ReceiptPath))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("receipt mode = %o, want 600", info.Mode().Perm())
	}

	binding := migration.IDBinding{
		Source: migration.SourceRef{Kind: "project", IDParts: []string{"source-project"}},
		Target: migration.TargetRef{Kind: "project", ID: "prj_0123456789abcdef01234567"},
		Status: migration.BindingCommitted, ObjectDigest: strings.Repeat("f", 64),
	}
	idMap := migration.IDMap{FormatVersion: migration.FormatVersion, MigrationID: receipt.MigrationID, PlanDigest: receipt.PlanDigest, UpdatedAt: time.Now().UTC(), Bindings: []migration.IDBinding{binding}}
	if err := store.WriteIDMap(idMap); err != nil {
		t.Fatalf("WriteIDMap: %v", err)
	}
	gotMap, exists, err := store.ReadIDMap()
	if err != nil || !exists {
		t.Fatalf("ReadIDMap exists=%v err=%v", exists, err)
	}
	if len(gotMap.Bindings) != 1 || !reflect.DeepEqual(gotMap.Bindings[0], binding) {
		t.Fatalf("ID map round trip = %+v", gotMap)
	}

	for seq := int64(1); seq <= 2; seq++ {
		operation := migration.OperationReserve
		state := migration.LedgerReserved
		if seq == 2 {
			operation = migration.OperationCommit
			state = migration.LedgerCommitted
		}
		entry := migration.LedgerEntry{
			FormatVersion: migration.FormatVersion, MigrationID: receipt.MigrationID, Seq: seq, At: time.Now().UTC(),
			Surface: string(migration.SurfaceProjects), Source: binding.Source, Target: binding.Target,
			Operation: operation, State: state, PlanDigest: receipt.PlanDigest, ObjectDigest: binding.ObjectDigest,
		}
		if err := store.AppendLedger(entry); err != nil {
			t.Fatalf("AppendLedger(%d): %v", seq, err)
		}
	}
	entries, exists, err := store.ReadLedger()
	if err != nil || !exists {
		t.Fatalf("ReadLedger exists=%v err=%v", exists, err)
	}
	if len(entries) != 2 || entries[0].Operation != migration.OperationReserve || entries[1].Operation != migration.OperationCommit {
		t.Fatalf("ledger round trip = %+v", entries)
	}
	rawLedger, err := os.ReadFile(filepath.Join(root, LedgerPath))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(rawLedger, []byte{'\n'}) != 2 {
		t.Fatalf("ledger does not contain two newline-terminated lines: %q", rawLedger)
	}

	if err := store.WriteReceiptRevision(receipt); err != nil {
		t.Fatalf("WriteReceiptRevision: %v", err)
	}
	revision, exists, err := store.ReadReceiptRevision(receipt.Revision)
	if err != nil || !exists {
		t.Fatalf("ReadReceiptRevision exists=%v err=%v", exists, err)
	}
	if revision.MigrationID != receipt.MigrationID {
		t.Fatalf("revision round trip = %+v", revision)
	}
	if err := store.WriteReceiptRevision(receipt); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second revision write error = %v, want immutable-file refusal", err)
	}
}

func TestStoreReadRejectsUnknownControlFields(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)
	receipt := DomainReceipt(validReceipt(t))
	if err := store.WriteReceipt(receipt); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ReceiptPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte(`"formatVersion":1`), []byte(`"formatVersion":1,"unexpected":true`), 1)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReadReceipt(); ErrorCode(err) != "MIGRATION_RECEIPT_CORRUPT" {
		t.Fatalf("unknown receipt field error = %v", err)
	}

	ledgerDir := filepath.Join(root, "migrations", "nusamation")
	badLine := []byte(`{"formatVersion":1,"unexpected":true}` + "\n")
	if err := os.WriteFile(filepath.Join(ledgerDir, "ledger.jsonl"), badLine, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReadLedger(); ErrorCode(err) != "MIGRATION_STATE_CONFLICT" {
		t.Fatalf("unknown ledger field error = %v", err)
	}
}
