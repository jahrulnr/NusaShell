package restore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appbackup "github.com/jahrulnr/nusashell/application/backup"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	backup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	project "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// --- fakes ---------------------------------------------------------------

type fakeRooms struct{ rooms []valueobject.ThreadRef }

func (f fakeRooms) Rooms(context.Context) ([]valueobject.ThreadRef, error) { return f.rooms, nil }

type fakeThreads struct{ busy []valueobject.BusyThread }

func (f fakeThreads) BusyThreads(context.Context) ([]valueobject.BusyThread, error) {
	return f.busy, nil
}

type fakeOwner struct{ has bool }

func (f fakeOwner) HasOwnerPassword(context.Context) (bool, error) { return f.has, nil }

type fakeSnapshotter struct {
	ids     []string
	gotoErr error
}

func (f *fakeSnapshotter) RoomIDs(context.Context) ([]string, error) { return f.ids, nil }
func (f *fakeSnapshotter) SnapshotRoom(_ context.Context, id, dst string) error {
	if f.gotoErr != nil {
		return f.gotoErr
	}
	if err := os.MkdirAll(filepath.Join(dst, "tool-output"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dst, "meta.json"), []byte(`{"id":"`+id+`"}`), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, "active.jsonl"), []byte(`{"type":"msg"}`+"\n"), 0o600)
}

// --- fixtures ------------------------------------------------------------

// storageTree builds a minimal install: config.json outside the root, a
// providers tree, an uploads file, conversation rooms, and a real
// migrated nusashell.db (owner row and a project with folders optional).
func storageTree(t *testing.T, ownerPassword, projectFolders bool) (storage, configPath string, db *sql.DB) {
	t.Helper()
	tmp := t.TempDir()
	storage = filepath.Join(tmp, "data")
	for _, d := range []string{
		filepath.Join(storage, "providers"),
		filepath.Join(storage, "uploads"),
		filepath.Join(storage, "conversations", "c_alpha"),
		filepath.Join(storage, "conversations", "c_beta"),
		filepath.Join(storage, "conversations", "c_gamma"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	configPath = filepath.Join(tmp, "config.json")
	write(configPath, `{"storage":{"dir":"`+storage+`"},"boss":{"workspace":"~/boss-ws"}}`)
	write(filepath.Join(storage, "providers", "gw.json"), `{"id":"gw1"}`)
	write(filepath.Join(storage, "uploads", "pic.png"), "PNGDATA")
	write(filepath.Join(storage, "conversations", "c_alpha", "meta.json"), `{"id":"c_alpha","title":"Alpha"}`)
	write(filepath.Join(storage, "conversations", "c_alpha", "active.jsonl"), "{}\n")
	write(filepath.Join(storage, "conversations", "c_beta", "meta.json"), `{"id":"c_beta","title":"Beta"}`)
	write(filepath.Join(storage, "conversations", "c_beta", "active.jsonl"), "{}\n")
	write(filepath.Join(storage, "conversations", "c_gamma", "meta.json"), `{"id":"c_gamma","title":"Gamma"}`)
	write(filepath.Join(storage, "conversations", "c_gamma", "active.jsonl"), "{}\n")

	db, err := store.Open(context.Background(), filepath.Join(storage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	if ownerPassword {
		if err := repoauth.New(db).SetOwnerPasswordHash(context.Background(), "hash"); err != nil {
			t.Fatal(err)
		}
	}
	if projectFolders {
		p, err := aggregate.NewProject("prj1", "Proj", []string{"/definitely/missing/project", t.TempDir()}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := project.New(db).Create(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	return storage, configPath, db
}

// realArchive runs the actual backup use case over the fixture tree and
// returns the downloaded archive bytes.
func realArchive(t *testing.T, storage, configPath string, db *sql.DB, cats []valueobject.BackupCategory, password string) []byte {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	rooms := &fakeSnapshotter{ids: []string{"c_alpha", "c_beta", "c_gamma"}}
	src := backup.NewSource(backup.SourceConfig{
		StorageDir: storage, ConfigPath: configPath, Rooms: rooms,
		Domains: &backup.DomainSources{Projects: project.New(db)},
	})
	b := appbackup.New(appbackup.Deps{
		Source: src, Threads: fakeThreads{}, AppVersion: "test", Lifetime: context.Background(),
	})
	if _, err := b.Start(appbackup.Request{Categories: cats, Password: password}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		p := b.Progress()
		if p.State == appbackup.StateSucceeded {
			break
		}
		if p.State == appbackup.StateFailed || p.State == appbackup.StateCanceled {
			t.Fatalf("backup %s: %s", p.State, p.Error)
		}
		if time.Now().After(deadline) {
			t.Fatal("backup did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	d, err := b.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Done()
	raw, err := io.ReadAll(d.File)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func allCats() []valueobject.BackupCategory { return valueobject.AllBackupCategories }

// rezipManifest rewrites manifest.json inside a real archive, keeping
// every entry byte-identical — used to declare categories the fixture's
// sparse tree did not produce.
func rezipManifest(t *testing.T, raw []byte, fn func(*valueobject.BackupManifest)) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var manifest valueobject.BackupManifest
	entries := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[f.Name] = body
		if f.Name == "manifest.json" {
			if err := json.Unmarshal(body, &manifest); err != nil {
				t.Fatal(err)
			}
		}
	}
	fn(&manifest)
	mraw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	entries["manifest.json"] = mraw
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func archiveWithFile(t *testing.T, raw []byte, name string, category valueobject.BackupCategory, body []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string][]byte{}
	var manifest valueobject.BackupManifest
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[f.Name] = data
		if f.Name == "manifest.json" {
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
		}
	}
	sum := sha256.Sum256(body)
	manifest.Files = append(manifest.Files, valueobject.BackupFile{
		Name: name, Category: category, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:]),
	})
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	entries["manifest.json"] = manifestRaw
	entries[name] = body
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for entryName, data := range entries {
		w, err := zw.Create(entryName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func stagedUpload(t *testing.T, a *App, name string, body []byte) Intake {
	t.Helper()
	intake, err := a.Upload(context.Background(), name, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return intake
}

func newApp(t *testing.T, storage string, rooms []valueobject.ThreadRef, owner bool, paths ...string) *App {
	t.Helper()
	return New(Deps{
		StorageDir:      storage,
		Rooms:           fakeRooms{rooms: rooms},
		Threads:         fakeThreads{busy: []valueobject.BusyThread{{ConversationID: "c_alpha", Title: "Alpha", Running: true}}},
		Owner:           fakeOwner{has: owner},
		BinaryMigration: 100,
		ConfigPaths:     func(context.Context, []byte) []string { return paths },
		Lifetime:        context.Background(),
	})
}

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		out[rel] = path
		return nil
	})
	return out
}

// --- tests ---------------------------------------------------------------

func TestUploadPlainReady(t *testing.T) {
	storage, configPath, db := storageTree(t, true, true)
	defer db.Close()
	raw := realArchive(t, storage, configPath, db, allCats(), "")
	// The sparse fixture produces only some categories; declare all six
	// so the archive reads as whole (files stay the real ones).
	raw = rezipManifest(t, raw, func(m *valueobject.BackupManifest) {
		m.Categories = valueobject.AllBackupCategories
	})

	existing, _ := os.MkdirTemp("", "exists")
	defer os.RemoveAll(existing)
	app := newApp(t, storage,
		[]valueobject.ThreadRef{
			{ID: "c_alpha", Title: "Alpha Current"},
			{ID: "c_beta", Title: "Beta"},
			{ID: "c_delta", Title: "Delta"},
		},
		true, "/definitely/missing/config-path", existing)

	before := snapshotTree(t, storage)
	intake := stagedUpload(t, app, "backup.zip", raw)
	if intake.State != StateReady {
		t.Fatalf("state = %s reason=%+v", intake.State, intake.Reason)
	}
	if !strings.HasSuffix(intake.Name, "backup.zip") || intake.Sealed {
		t.Fatalf("intake = %+v", intake)
	}

	got, preview, err := app.State(context.Background())
	if err != nil || preview == nil {
		t.Fatalf("state: %v preview=%v", err, preview)
	}
	if got.State != StateReady {
		t.Fatalf("state = %s", got.State)
	}
	// archive-derived
	if !preview.Archive.Whole || len(preview.Modes) != 2 || preview.Modes[0] != "replace" {
		t.Fatalf("modes/whole = %+v", preview.Archive)
	}
	if !preview.Archive.HasOwnerPassword || !preview.Archive.IncludesCredentials {
		t.Fatalf("archive info = %+v", preview.Archive)
	}
	// threads: archive has alpha/beta/gamma; current alpha/beta/delta
	if preview.Threads.InArchive != 3 || preview.Threads.Current != 3 {
		t.Fatalf("threads counts = %+v", preview.Threads)
	}
	if len(preview.Threads.Overwritten) != 2 || preview.Threads.Overwritten[0].Title != "Alpha Current" {
		t.Fatalf("overwritten = %+v", preview.Threads.Overwritten)
	}
	if len(preview.Threads.Removed) != 1 || preview.Threads.Removed[0].ID != "c_delta" {
		t.Fatalf("removed = %+v", preview.Threads.Removed)
	}
	if preview.Threads.Added != 1 { // c_gamma in archive, not current
		t.Fatalf("added = %d", preview.Threads.Added)
	}
	// missing paths: config path + project folder /definitely/missing/project
	var sawConfig, sawProject bool
	for _, p := range preview.MissingPaths {
		if p == "/definitely/missing/config-path" {
			sawConfig = true
		}
		if strings.HasSuffix(p, "missing/project") {
			sawProject = true
		}
	}
	if !sawConfig || !sawProject {
		t.Fatalf("missingPaths = %v", preview.MissingPaths)
	}
	if len(preview.Interrupted) != 1 || preview.Interrupted[0].ConversationID != "c_alpha" {
		t.Fatalf("interrupted = %+v", preview.Interrupted)
	}
	if preview.Login.Outcome != "kept" {
		t.Fatalf("login = %+v", preview.Login)
	}
	if preview.StagingPath == "" {
		t.Fatal("stagingPath empty")
	}
	// nothing outside staging changed
	after := snapshotTree(t, storage)
	if len(before) != len(after) {
		t.Fatalf("storage tree changed: %d -> %d files", len(before), len(after))
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			t.Fatalf("storage file lost: %s", k)
		}
	}
	// staging holds only the plain archive — no sealed copy, no plaintext dupes
	entries, _ := os.ReadDir(preview.StagingPath)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != "archive.zip" {
		t.Fatalf("staging entries = %v", names)
	}
}

func TestUploadSealedUnlockFlow(t *testing.T) {
	storage, configPath, db := storageTree(t, true, false)
	defer db.Close()
	raw := realArchive(t, storage, configPath, db, allCats(), "s3cret-pw")
	if !bytes.HasPrefix(raw, []byte("NSBAK")) {
		t.Fatal("expected sealed .nsbak")
	}

	var logBuf bytes.Buffer
	app := newApp(t, storage, nil, true)
	app.log = slog.New(slog.NewTextHandler(&logBuf, nil))

	intake := stagedUpload(t, app, "backup.nsbak", raw)
	if intake.State != StateLocked || !intake.Sealed {
		t.Fatalf("intake = %+v", intake)
	}
	// wrong password: stays locked, sealed file kept, error carries no pw
	_, err := app.Unlock(context.Background(), "wrong-pw")
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("unlock err = %v", err)
	}
	if err.Error() != "wrong password or damaged file" {
		t.Fatalf("err text = %q", err.Error())
	}
	if strings.Contains(err.Error(), "wrong-pw") || strings.Contains(logBuf.String(), "wrong-pw") {
		t.Fatal("password leaked")
	}
	got, _, _ := app.State(context.Background())
	if got.State != StateLocked {
		t.Fatalf("state after wrong pw = %s", got.State)
	}
	if _, err := os.Stat(filepath.Join(app.dir, "incoming.bin")); err != nil {
		t.Fatal("sealed upload lost after wrong password")
	}
	if _, err := os.Stat(filepath.Join(app.dir, "archive.zip")); !os.IsNotExist(err) {
		t.Fatal("partial plaintext archive.zip survived failed unlock")
	}
	// right password on the SAME intake
	intake, err = app.Unlock(context.Background(), "s3cret-pw")
	if err != nil {
		t.Fatal(err)
	}
	if intake.State != StateReady {
		t.Fatalf("state = %s reason=%+v", intake.State, intake.Reason)
	}
	if strings.Contains(logBuf.String(), "s3cret-pw") {
		t.Fatal("password in logs")
	}
}

func TestUploadInvalidArchives(t *testing.T) {
	storage, _, db := storageTree(t, true, false)
	defer db.Close()

	cases := map[string]func() []byte{
		"not a zip": func() []byte { return []byte("plain text, not an archive") },
		"zip no manifest": func() []byte {
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			w, _ := zw.Create("config.json")
			w.Write([]byte("{}"))
			zw.Close()
			return buf.Bytes()
		},
	}
	for name, mk := range cases {
		app := newApp(t, storage, nil, true)
		intake := stagedUpload(t, app, name, mk())
		if intake.State != StateInvalid {
			t.Fatalf("%s: state = %s", name, intake.State)
		}
		if intake.Reason == nil || intake.Reason.Code == "" {
			t.Fatalf("%s: no reason", name)
		}
	}
}

func TestUnlockNotLocked(t *testing.T) {
	storage, _, _ := storageTree(t, true, false)
	app := newApp(t, storage, nil, true)
	if _, err := app.Unlock(context.Background(), "x"); !errors.Is(err, ErrNotLocked) {
		t.Fatalf("err = %v", err)
	}
}

func TestRevisionTooNew(t *testing.T) {
	storage, _, db := storageTree(t, true, false)
	defer db.Close()
	// hand-built archive whose manifest claims a newer migration
	m := valueobject.BackupManifest{
		AppVersion: "future", MigrationNumber: 999, CreatedAt: time.Now(),
		Categories: valueobject.AllBackupCategories,
		Files: []valueobject.BackupFile{
			{Name: "config.json", Category: valueobject.BackupSettings, Size: 2, SHA256: sha("{}")},
		},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"manifest.json": string(raw), "config.json": "{}"} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()

	app := newApp(t, storage, nil, true) // BinaryMigration 100 < 999
	intake := stagedUpload(t, app, "future.zip", buf.Bytes())
	if intake.State != StateInvalid || intake.Reason.Code != "revision_too_new" {
		t.Fatalf("intake = %+v", intake)
	}
	if !strings.Contains(intake.Reason.Detail, "999") || !strings.Contains(intake.Reason.Detail, "100") {
		t.Fatalf("detail = %q", intake.Reason.Detail)
	}
}

func sha(s string) string {
	sum := sha256Sum(s)
	return sum
}

func sha256Sum(s string) string {
	h := sha256.New()
	h.Write([]byte(s))
	return hex.EncodeToString(h.Sum(nil))
}

func TestPartialArchiveExtendOffered(t *testing.T) {
	storage, _, db := storageTree(t, true, false)
	defer db.Close()
	_ = db
	// crafted partial: settings category only, projects.json names a
	// project folder that does not exist here. Every declared category
	// restores selectively now, so a settings-only archive offers
	// extend — replace still needs the whole install.
	missing := "/no/such/project/folder"
	projDoc, _ := json.Marshal(map[string]any{
		"projects": []map[string]any{{"id": "p1", "name": "P", "folders": []string{missing}}},
	})
	files := []valueobject.BackupFile{
		{Name: "config.json", Category: valueobject.BackupSettings, Size: int64(len("{}")), SHA256: sha256Sum("{}")},
		{Name: "domains/projects.json", Category: valueobject.BackupSettings, Size: int64(len(projDoc)), SHA256: sha256Sum(string(projDoc))},
	}
	m := valueobject.BackupManifest{
		AppVersion: "t", MigrationNumber: 1, CreatedAt: time.Now(),
		Categories: []valueobject.BackupCategory{valueobject.BackupSettings}, Files: files,
	}
	mraw, _ := json.Marshal(m)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"manifest.json":         string(mraw),
		"config.json":           "{}",
		"domains/projects.json": string(projDoc),
	} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()

	app := newApp(t, storage, nil, false)
	intake := stagedUpload(t, app, "partial.zip", buf.Bytes())
	if intake.State != StateReady {
		t.Fatalf("state = %s reason=%+v", intake.State, intake.Reason)
	}
	_, preview, err := app.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if preview.Archive.Whole || len(preview.Modes) != 1 || preview.Modes[0] != "extend" {
		t.Fatalf("modes = %v whole=%v", preview.Modes, preview.Archive.Whole)
	}
	// The declared settings category shows even though only its
	// document files carry bytes — and in canonical order.
	if len(preview.Archive.Categories) != 1 || preview.Archive.Categories[0].Category != valueobject.BackupSettings {
		t.Fatalf("categories = %+v", preview.Archive.Categories)
	}
	found := false
	for _, p := range preview.MissingPaths {
		if p == missing {
			found = true
		}
	}
	if !found {
		t.Fatalf("missingPaths = %v", preview.MissingPaths)
	}
	// login: no target password, archive has none → none
	if preview.Login.Outcome != "none" {
		t.Fatalf("login = %+v", preview.Login)
	}
}

func TestLoginAsk(t *testing.T) {
	storage, configPath, db := storageTree(t, true, false)
	defer db.Close()
	raw := realArchive(t, storage, configPath, db, allCats(), "")
	// target has NO password, archive HAS one → ask
	app := newApp(t, storage, nil, false)
	stagedUpload(t, app, "b.zip", raw)
	_, preview, _ := app.State(context.Background())
	if preview.Login.Outcome != "ask" {
		t.Fatalf("login = %+v", preview.Login)
	}
}

// A scoped archive's manifest can assert hasOwnerPassword without
// carrying nusashell.db — the preview must not offer the D9 opt-in an
// extend apply could never honor, and confirm must refuse the consent.
func TestScopedArchiveOwnerFlagIgnored(t *testing.T) {
	storage, configPath, db := storageTree(t, false, false)
	defer db.Close()
	vault := vaultAt(t, storage)
	defer vault.Close()
	archive := realArchiveFull(t, storage, configPath, db, vault,
		[]valueobject.BackupCategory{valueobject.BackupSettings}, "")
	archive = rezipManifest(t, archive, func(m *valueobject.BackupManifest) {
		m.HasOwnerPassword = true
	})
	app := newApp(t, storage, nil, false)
	stagedUpload(t, app, "b.zip", archive)
	_, preview, err := app.State(context.Background())
	if err != nil || preview == nil {
		t.Fatalf("state: %v", err)
	}
	if preview.Archive.HasOwnerPassword {
		t.Fatal("hasOwnerPassword offered without nusashell.db in the archive")
	}
	if preview.Login.Outcome != "none" {
		t.Fatalf("login = %+v", preview.Login)
	}
	if _, err := app.Confirm(context.Background(), ConfirmRequest{
		Mode: "extend", Categories: []valueobject.BackupCategory{valueobject.BackupSettings},
		RestoreOwnerPassword: true,
	}); !errors.Is(err, ErrInvalidChoice) {
		t.Fatalf("confirm err = %v, want ErrInvalidChoice", err)
	}
}

func TestUploadReplacesIntake(t *testing.T) {
	storage, configPath, db := storageTree(t, true, false)
	defer db.Close()
	sealed := realArchive(t, storage, configPath, db, allCats(), "pw")
	plain := realArchive(t, storage, configPath, db, []valueobject.BackupCategory{valueobject.BackupChats}, "")

	app := newApp(t, storage, nil, true)
	first := stagedUpload(t, app, "a.nsbak", sealed)
	if first.State != StateLocked {
		t.Fatalf("first = %+v", first)
	}
	stagedUpload(t, app, "b.zip", plain)
	got, _, _ := app.State(context.Background())
	if got.State != StateReady || got.Name != "b.zip" {
		t.Fatalf("after replace = %+v", got)
	}
	// old sealed file gone
	if _, err := os.Stat(filepath.Join(app.dir, "incoming.bin")); !os.IsNotExist(err) {
		t.Fatal("old incoming.bin survived replacement")
	}
}

func TestNewSweepsStaging(t *testing.T) {
	storage, _, _ := storageTree(t, true, false)
	defer func() {}()
	dir := reporestore.Dir(storage)
	// leftover without pending.json → swept
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "incoming.bin"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	newApp(t, storage, nil, true)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("staging without pending.json not swept")
	}
	// with pending.json → kept
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pending.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	newApp(t, storage, nil, true)
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); err != nil {
		t.Fatal("staging with pending.json swept")
	}
}

func TestDiscard(t *testing.T) {
	storage, configPath, db := storageTree(t, true, false)
	defer db.Close()
	raw := realArchive(t, storage, configPath, db, allCats(), "")
	app := newApp(t, storage, nil, true)
	stagedUpload(t, app, "b.zip", raw)
	app.Discard()
	got, preview, _ := app.State(context.Background())
	if got.State != StateIdle || preview != nil {
		t.Fatalf("after discard = %+v preview=%v", got, preview)
	}
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging dir survived discard")
	}
}
