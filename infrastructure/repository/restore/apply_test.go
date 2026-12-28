package reporestore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type fakeArchive struct {
	entries map[string][]byte
	cats    map[string]valueobject.BackupCategory
}

func (f *fakeArchive) Entries() []valueobject.BackupFile {
	var out []valueobject.BackupFile
	for name, body := range f.entries {
		sum := sha256.Sum256(body)
		out = append(out, valueobject.BackupFile{
			Name: name, Category: f.cats[name], Size: int64(len(body)),
			SHA256: hex.EncodeToString(sum[:]),
		})
	}
	return out
}
func (f *fakeArchive) Open(name string) (io.ReadCloser, error) {
	b, ok := f.entries[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (f *fakeArchive) HasEntry(name string) bool { _, ok := f.entries[name]; return ok }

func TestPendingMarkerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	storage := filepath.Join(dir, "data")
	if PendingExists(storage) {
		t.Fatal("no marker expected")
	}
	m := &valueobject.RestoreMarker{
		State: valueobject.RestoreMarkerStaged, Mode: "replace",
		Categories: valueobject.AllBackupCategories,
		SourceName: "b.zip", CreatedAt: time.Now(),
		Manifest: valueobject.RestoreManifest{AppVersion: "1.0", MigrationNumber: 3, Files: 9},
	}
	staging := Dir(storage)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WritePending(staging, m); err != nil {
		t.Fatal(err)
	}
	if !PendingExists(storage) {
		t.Fatal("marker should exist")
	}
	got, err := ReadPending(storage)
	if err != nil || got == nil {
		t.Fatalf("read: %v %v", got, err)
	}
	if got.State != valueobject.RestoreMarkerStaged || got.Mode != "replace" || got.Manifest.Files != 9 {
		t.Fatalf("marker %+v", got)
	}
	// Atomic rewrite to applying.
	got.State = valueobject.RestoreMarkerApplying
	got.PreRestoreDir = "/tmp/pre"
	got.StartedAt = "2026-01-01T00:00:00Z"
	if err := WritePending(staging, got); err != nil {
		t.Fatal(err)
	}
	got2, _ := ReadPending(storage)
	if got2.State != valueobject.RestoreMarkerApplying || got2.PreRestoreDir != "/tmp/pre" {
		t.Fatalf("marker %+v", got2)
	}
}

func TestResultRecordRoundTrip(t *testing.T) {
	storage := t.TempDir()
	if _, err := ReadResult(storage); err != nil {
		t.Fatal(err)
	}
	r := &valueobject.RestoreResult{
		State: valueobject.RestoreSucceeded, At: time.Now(), Mode: "replace",
		Categories: valueobject.AllBackupCategories, Files: 3,
		Threads: valueobject.RestoreThreads{Before: 2, After: 5}, Login: "kept",
		PreRestorePath: "/tmp/pre", RolledBack: false,
	}
	if err := WriteResult(storage, r); err != nil {
		t.Fatal(err)
	}
	got, err := ReadResult(storage)
	if err != nil || got == nil {
		t.Fatalf("read: %v %v", got, err)
	}
	if got.State != valueobject.RestoreSucceeded || got.Login != "kept" || got.Threads.After != 5 {
		t.Fatalf("result %+v", got)
	}
	if err := RemoveResult(storage); err != nil {
		t.Fatal(err)
	}
	if got, _ := ReadResult(storage); got != nil {
		t.Fatal("result should be gone")
	}
}

func TestMergeConfig(t *testing.T) {
	archive := []byte(`{"storage":{"dir":"/archive/data"},"server":{"port":1,"auth":"x"},"boss":{"workspace":"/arc-boss"},"keep":"yes"}`)
	target := []byte(`{"storage":{"dir":"/target/data","extra":1},"server":{"port":9999},"other":true}`)
	out, err := MergeConfig(archive, target, "/resolved/data")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	var storageDoc, serverDoc map[string]json.RawMessage
	json.Unmarshal(doc["storage"], &storageDoc)
	json.Unmarshal(doc["server"], &serverDoc)
	var dir string
	json.Unmarshal(storageDoc["dir"], &dir)
	if dir != "/resolved/data" {
		t.Fatalf("storage.dir %q", dir)
	}
	if _, ok := storageDoc["extra"]; !ok {
		t.Fatal("target storage extras should merge")
	}
	var port float64
	json.Unmarshal(serverDoc["port"], &port)
	if port != 9999 {
		t.Fatalf("server.port %v", port)
	}
	if _, ok := serverDoc["auth"]; ok {
		t.Fatal("archive server.auth leaked")
	}
	var keep string
	json.Unmarshal(doc["keep"], &keep)
	if keep != "yes" {
		t.Fatal("archive keep key lost")
	}
	// Target without server → archive's server dropped entirely.
	out2, err := MergeConfig(archive, []byte(`{"storage":{"dir":"/t"}}`), "/t")
	if err != nil {
		t.Fatal(err)
	}
	var doc2 map[string]json.RawMessage
	json.Unmarshal(out2, &doc2)
	if _, ok := doc2["server"]; ok {
		t.Fatal("server should be absent when target has none")
	}
}

func TestStageArchiveExtractsAndVerifies(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	body1 := []byte("hello")
	body2 := []byte("world!")
	arc := &fakeArchive{
		entries: map[string][]byte{
			"storage/nusashell.db":               []byte("DB"),
			"storage/conversations/c1/meta.json": body1,
			"storage/uploads/f.bin":              body2,
			"config.json":                        []byte(`{"a":1}`),
			"manifest.json":                      []byte(`{}`),
			"domains/projects.json":              []byte(`{}`),
		},
		cats: map[string]valueobject.BackupCategory{},
	}
	var files []valueobject.BackupFile
	err := StageArchive(arc, staging, OSFS{}, func(f valueobject.BackupFile) { files = append(files, f) })
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("onFile count %d", len(files))
	}
	got, err := os.ReadFile(filepath.Join(staging, "root", "conversations", "c1", "meta.json"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("extracted %q %v", got, err)
	}
	cfg, err := os.ReadFile(filepath.Join(staging, "config.json"))
	if err != nil || string(cfg) != `{"a":1}` {
		t.Fatalf("config %q %v", cfg, err)
	}
	// Non-storage entries must not land in root/.
	if _, err := os.Stat(filepath.Join(staging, "root", "domains")); !os.IsNotExist(err) {
		t.Fatal("domains leaked into root")
	}
	// File perms 0600, dirs 0700.
	fi, _ := os.Stat(filepath.Join(staging, "root", "uploads", "f.bin"))
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("perm %o", fi.Mode().Perm())
	}
}

func TestStageArchiveRejectsEscape(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	arc := &fakeArchive{
		entries: map[string][]byte{
			"storage/../evil.txt": []byte("x"),
		},
		cats: map[string]valueobject.BackupCategory{},
	}
	if err := StageArchive(arc, staging, OSFS{}, nil); err == nil {
		t.Fatal("zip-slip entry should be refused")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("evil file written outside root")
	}
}

func TestStageArchiveChecksumMismatch(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	arc := &fakeArchive{
		entries: map[string][]byte{"storage/f.txt": []byte("data")},
		cats:    map[string]valueobject.BackupCategory{},
	}
	// Corrupt the manifest hash after Entries() is built — simulate by
	// wrapping: easiest is a source whose Open returns different bytes.
	arc2 := &flipArchive{fakeArchive: arc}
	if err := StageArchive(arc2, staging, OSFS{}, nil); err == nil {
		t.Fatal("checksum mismatch should fail")
	}
}

type flipArchive struct{ *fakeArchive }

func (f *flipArchive) Open(name string) (io.ReadCloser, error) {
	rc, err := f.fakeArchive.Open(name)
	if err != nil {
		return nil, err
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if name == "storage/f.txt" {
		b = []byte("XXXX")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func TestPreRestoreDirName(t *testing.T) {
	got := PreRestoreDirName("/data/store", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	want := "/data/store.pre-restore-20260102T030405Z"
	if got != want {
		t.Fatalf("%q != %q", got, want)
	}
}
