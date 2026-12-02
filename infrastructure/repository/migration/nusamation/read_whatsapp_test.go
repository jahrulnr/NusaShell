package nusamation

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

func writeWhatsAppDeviceStore(t *testing.T, root string) string {
	t.Helper()
	path := filepath.Join(root, "whatsapp.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE whatsmeow_device(jid TEXT PRIMARY KEY, noise_key BLOB, identity_key BLOB); CREATE TABLE whatsmeow_version(version INTEGER, compat INTEGER); INSERT INTO whatsmeow_version(version, compat) VALUES (16, 8); INSERT INTO whatsmeow_device(jid) VALUES ('6282218594993:42@s.whatsapp.net');`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWhatsAppDeviceReadsCleanStore(t *testing.T) {
	root := scratchDir(t)
	path := writeWhatsAppDeviceStore(t, root)
	wantDigest, err := hashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	records, issues, err := NewReader().WhatsAppDevice(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 || len(records) != 1 {
		t.Fatalf("records=%d issues=%v", len(records), issues)
	}
	record := records[0]
	if record.Asset.RelativePath != "whatsapp.db" || record.Asset.SHA256 != wantDigest || record.Asset.Size == 0 {
		t.Fatalf("asset = %+v", record.Asset)
	}
	if record.WhatsmeowVersion != "16" || !record.CleanSnapshot {
		t.Fatalf("record = %+v", record)
	}
	again, _, err := NewReader().WhatsAppDevice(context.Background(), root)
	if err != nil || len(again) != 1 || again[0].Asset.SHA256 != record.Asset.SHA256 {
		t.Fatalf("repeat read err=%v records=%+v", err, again)
	}
}

func TestWhatsAppDeviceRejectsNonDeviceStore(t *testing.T) {
	root := scratchDir(t)
	if err := os.WriteFile(filepath.Join(root, "whatsapp.db"), []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewReader().WhatsAppDevice(context.Background(), root)
	if !errors.Is(err, domain.ErrSourceSchemaUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

func TestWhatsAppDeviceRejectsWALSnapshot(t *testing.T) {
	root := scratchDir(t)
	writeWhatsAppDeviceStore(t, root)
	if err := os.WriteFile(filepath.Join(root, "whatsapp.db-wal"), []byte("wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewReader().WhatsAppDevice(context.Background(), root)
	if !errors.Is(err, domain.ErrWhatsAppSnapshotRequired) {
		t.Fatalf("err = %v", err)
	}
}

func TestWhatsAppDeviceReportsUnpairedStore(t *testing.T) {
	root := scratchDir(t)
	path := filepath.Join(root, "whatsapp.db")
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
	records, issues, err := NewReader().WhatsAppDevice(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("records = %+v, want none", records)
	}
	if len(issues) != 1 || issues[0].Code != "WHATSAPP_DEVICE_UNPAIRED" {
		t.Fatalf("issues = %+v", issues)
	}
}
