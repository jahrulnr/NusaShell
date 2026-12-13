package repobackup

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestArchiveRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	a := NewArchive(&buf)
	payloads := []struct {
		category valueobject.BackupCategory
		name     string
		body     string
	}{
		{valueobject.BackupSettings, "config.json", `{"storage":{"dir":"/data"}}`},
		{valueobject.BackupChats, "storage/conversations/c_1/meta.json", `{"id":"c_1"}`},
		{valueobject.BackupChats, "storage/conversations/c_1/active.jsonl", "{\"type\":\"message\"}\n"},
		{valueobject.BackupCredentials, "storage/secrets.key", "AAAA"},
	}
	for _, p := range payloads {
		if err := a.Add(p.category, p.name, strings.NewReader(p.body)); err != nil {
			t.Fatalf("Add(%s): %v", p.name, err)
		}
	}
	// An already-compressed entry stores rather than deflates.
	png := bytes.Repeat([]byte{0x89, 0x50}, 100)
	if err := a.Add(valueobject.BackupUploads, "storage/uploads/u_1/pic.png", bytes.NewReader(png)); err != nil {
		t.Fatalf("Add(png): %v", err)
	}
	meta := valueobject.BackupManifest{
		AppVersion:      "test",
		MigrationNumber: 52,
		CreatedAt:       time.Now(),
		Categories:      []valueobject.BackupCategory{valueobject.BackupSettings, valueobject.BackupChats, valueobject.BackupCredentials, valueobject.BackupUploads},
		RunningThreads:  []string{"c_1"},
	}
	got, err := a.Finish(meta)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if len(got.Files) != len(payloads)+1 {
		t.Fatalf("manifest records %d files, want %d", len(got.Files), len(payloads)+1)
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	if len(zr.File) != len(payloads)+2 {
		t.Fatalf("zip holds %d entries, want %d", len(zr.File), len(payloads)+2)
	}
	last := zr.File[len(zr.File)-1]
	if last.Name != "manifest.json" {
		t.Fatalf("last entry is %q, want manifest.json", last.Name)
	}
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[f.Name] = f
	}
	for _, p := range payloads {
		f, ok := entries[p.name]
		if !ok {
			t.Fatalf("entry %q missing", p.name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %q: %v", p.name, err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("read %q: %v", p.name, err)
		}
		if string(body) != p.body {
			t.Fatalf("entry %q body = %q, want %q", p.name, body, p.body)
		}
		sum := sha256.Sum256([]byte(p.body))
		var rec *valueobject.BackupFile
		for i := range got.Files {
			if got.Files[i].Name == p.name {
				rec = &got.Files[i]
			}
		}
		if rec == nil {
			t.Fatalf("manifest has no record for %q", p.name)
		}
		if rec.SHA256 != hex.EncodeToString(sum[:]) || rec.Size != int64(len(p.body)) || rec.Category != p.category {
			t.Fatalf("manifest record for %q = %+v", p.name, rec)
		}
	}
	// The stored (uncompressed) method applies to .png only.
	if got := entries["storage/uploads/u_1/pic.png"].Method; got != zip.Store {
		t.Fatalf("png method = %d, want Store", got)
	}
	if got := entries["config.json"].Method; got != zip.Deflate {
		t.Fatalf("config.json method = %d, want Deflate", got)
	}
	// manifest.json decodes back to the returned manifest.
	rc, err := last.Open()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	var decoded valueobject.BackupManifest
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("manifest.json does not decode: %v", err)
	}
	if len(decoded.Files) != len(got.Files) {
		t.Fatalf("decoded manifest files = %d, want %d", len(decoded.Files), len(got.Files))
	}
}

func TestArchiveRefusesBadNames(t *testing.T) {
	var buf bytes.Buffer
	a := NewArchive(&buf)
	for _, name := range []string{"../escape", "/abs", `a\b`, "a//b", "a/./b", "", "manifest.json"} {
		if err := a.Add(valueobject.BackupChats, name, strings.NewReader("x")); err == nil {
			t.Fatalf("Add(%q) accepted", name)
		}
	}
	// A refused name wrote nothing: a valid add still lands and Finish
	// sees only it.
	if err := a.Add(valueobject.BackupChats, "ok.txt", strings.NewReader("x")); err != nil {
		t.Fatalf("Add after refusals: %v", err)
	}
	meta, err := a.Finish(valueobject.BackupManifest{Categories: []valueobject.BackupCategory{valueobject.BackupChats}})
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if len(meta.Files) != 1 || meta.Files[0].Name != "ok.txt" {
		t.Fatalf("files = %+v", meta.Files)
	}
}

func TestArchiveRefusesDuplicateAndBadCategory(t *testing.T) {
	var buf bytes.Buffer
	a := NewArchive(&buf)
	if err := a.Add(valueobject.BackupChats, "a.txt", strings.NewReader("1")); err != nil {
		t.Fatal(err)
	}
	if err := a.Add(valueobject.BackupChats, "a.txt", strings.NewReader("2")); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if err := a.Add(valueobject.BackupCategory("misc"), "b.txt", strings.NewReader("1")); err == nil {
		t.Fatal("unknown category accepted")
	}
}

func TestArchiveFinishValidatesManifest(t *testing.T) {
	var buf bytes.Buffer
	a := NewArchive(&buf)
	if err := a.Add(valueobject.BackupChats, "a.txt", strings.NewReader("1")); err != nil {
		t.Fatal(err)
	}
	// A manifest naming an unknown category fails before manifest.json
	// is written.
	if _, err := a.Finish(valueobject.BackupManifest{Categories: []valueobject.BackupCategory{"bogus"}}); err == nil {
		t.Fatal("Finish accepted an invalid manifest")
	}
}
