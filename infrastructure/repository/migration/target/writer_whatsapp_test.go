package target

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/control"
)

func writeTargetWhatsAppStore(t *testing.T, path string) []byte {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE whatsmeow_device(jid TEXT PRIMARY KEY, noise_key BLOB, identity_key BLOB); CREATE TABLE whatsmeow_version(version INTEGER, compat INTEGER); INSERT INTO whatsmeow_version(version, compat) VALUES (16, 8);`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func whatsappRecord(t *testing.T, raw []byte) domain.WhatsAppDeviceRecord {
	t.Helper()
	sum := sha256.Sum256(raw)
	return domain.WhatsAppDeviceRecord{
		Source:        domain.SourceRef{Kind: "whatsapp-device", IDParts: []string{"whatsapp.db"}},
		Asset:         domain.AssetRef{RelativePath: "whatsapp.db", Size: int64(len(raw)), SHA256: hex.EncodeToString(sum[:])},
		CleanSnapshot: true,
	}
}

func TestWriterImportsWhatsAppDeviceAndVerifiesStructure(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	sourceRoot := filepath.Join(root, "source")
	if err := os.MkdirAll(sourceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := writeTargetWhatsAppStore(t, filepath.Join(sourceRoot, "whatsapp.db"))
	record := whatsappRecord(t, raw)
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)
	input.Source.Root = sourceRoot
	input.Selection = domain.Selection{Requested: []domain.SurfaceID{domain.SurfaceWhatsAppDevice}, Effective: []domain.SurfaceID{domain.SurfaceWhatsAppDevice}}
	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	outcome, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceWhatsAppDevice, Payload: domain.SurfacePayload{WhatsAppDevice: []domain.WhatsAppDeviceRecord{record}}})
	if err != nil {
		t.Fatalf("ImportSurface: %v", err)
	}
	if outcome.Counts.Imported != 1 || len(outcome.Objects) != 1 || outcome.Objects[0].State != domain.LedgerCommitted {
		t.Fatalf("outcome = %+v objects=%+v", outcome.Counts, outcome.Objects)
	}
	copied, err := os.ReadFile(filepath.Join(root, "whatsapp.db"))
	if err != nil {
		t.Fatal(err)
	}
	if string(copied) != string(raw) {
		t.Fatal("copied whatsapp.db is not byte-identical")
	}
	store := control.NewStore(root)
	ledger, exists, err := store.ReadLedger()
	if err != nil || !exists || len(ledger) != 2 || ledger[0].Operation != domain.OperationReserve || ledger[1].Operation != domain.OperationCommit {
		t.Fatalf("ledger = %+v exists=%v err=%v", ledger, exists, err)
	}
	again, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceWhatsAppDevice, Payload: domain.SurfacePayload{WhatsAppDevice: []domain.WhatsAppDeviceRecord{record}}})
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if len(again.Objects) != 1 || again.Objects[0].State != domain.LedgerSkipped {
		t.Fatalf("second import objects = %+v", again.Objects)
	}
	surfaces := domain.NewSurfaceResults()
	surfaces[domain.SurfaceWhatsAppDevice] = domain.SurfaceResult{State: domain.SurfaceComplete, Counts: domain.Counts{Source: 1, Imported: 1}, Issues: []domain.Issue{}}
	if err := writer.FinishRun(ctx, domain.RunOutcome{Status: domain.ReceiptComplete, Surfaces: surfaces, Warnings: []string{}}); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	verify, err := NewRepository().VerifyRun(ctx, root)
	if err != nil {
		t.Fatalf("VerifyRun: %v", err)
	}
	if verify.Status != domain.VerifyPass || len(verify.Checks) == 0 {
		t.Fatalf("verify = %+v", verify)
	}
}

func TestWriterWhatsAppDeviceConflict(t *testing.T) {
	ctx := context.Background()
	root := scratchDir(t)
	sourceRoot := filepath.Join(root, "source")
	if err := os.MkdirAll(sourceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := writeTargetWhatsAppStore(t, filepath.Join(sourceRoot, "whatsapp.db"))
	record := whatsappRecord(t, raw)
	if err := os.WriteFile(filepath.Join(root, "whatsapp.db"), []byte("different"), 0o600); err != nil {
		t.Fatal(err)
	}
	lease := acquireWriterLease(t, root)
	input := writerRunStart(t, lease, root)
	input.Source.Root = sourceRoot
	input.Selection = domain.Selection{Requested: []domain.SurfaceID{domain.SurfaceWhatsAppDevice}, Effective: []domain.SurfaceID{domain.SurfaceWhatsAppDevice}}
	writer := NewRepository()
	if _, err := writer.StartRun(ctx, input); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	_, err := writer.ImportSurface(ctx, domain.SurfaceInput{Surface: domain.SurfaceWhatsAppDevice, Payload: domain.SurfacePayload{WhatsAppDevice: []domain.WhatsAppDeviceRecord{record}}})
	if !errors.Is(err, domain.ErrTargetObjectConflict) {
		t.Fatalf("err = %v, want target object conflict", err)
	}
}
