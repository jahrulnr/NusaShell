package restore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	appbackup "github.com/jahrulnr/nusashell/application/backup"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	project "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
)

// --- extend fixtures --------------------------------------------------------

// extendRoomMeta is the smallest meta.json the conversation repository's
// Load accepts: the id must match the directory name and environment must
// parse.
func extendRoomMeta(id, label, title string) string {
	return fmt.Sprintf(`{"id":%q,"environment":"local","label":%q,"title":%q}`+"\n", id, label, title)
}

// writeRoom creates <root>/conversations/<id> with a meta.json and a
// payload file whose bytes identify which copy this is.
func writeRoom(t *testing.T, root, id, label, title, payload string) {
	t.Helper()
	dir := filepath.Join(root, "conversations", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(extendRoomMeta(id, label, title)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "payload.txt"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
}

// stageExtend writes a staged extend restore by hand: pending.json plus
// the extend/storage tree, exactly what confirm's StageArchiveCategories
// leaves behind. files maps slash-separated paths relative to
// extend/storage to their contents.
func stageExtend(t *testing.T, storage string, files map[string]string, cats []valueobject.BackupCategory, renames []valueobject.RoomRename) string {
	t.Helper()
	staging := reporestore.Dir(storage)
	root := filepath.Join(staging, reporestore.ExtendName, "storage")
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// extend/storage exists even when the selection staged nothing.
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := reporestore.WritePending(staging, &reporestore.PendingMarker{
		State:      reporestore.PendingStaged,
		Mode:       reporestore.ModeExtend,
		Categories: cats,
		Manifest:   reporestore.PendingManifest{Files: len(files)},
		Renames:    renames,
	}); err != nil {
		t.Fatal(err)
	}
	return staging
}

// extendDepsFor builds apply deps for extend: the database opener is a
// fail seam — file-only extend must never touch nusashell.db — and FS
// may be wrapped to inject faults.
func extendDepsFor(storage string, fs drepo.RestoreFS, now time.Time, hook func(string) error) ApplyDeps {
	d := applyDepsFor(storage, "", hook)
	if fs != nil {
		d.FS = fs
	}
	d.Now = func() time.Time { return now }
	d.OpenAppDB = func(context.Context, string) (*sql.DB, error) {
		return nil, errors.New("extend apply must never open nusashell.db")
	}
	d.Auth = nil
	return d
}

// flakyFS wraps RestoreFS and fails the first matching operation — the
// seam for a crash in the middle of a rollback's undo.
type flakyFS struct {
	drepo.RestoreFS
	failRemoveAll func(path string) bool
	failRename    func(oldPath, newPath string) bool
}

func (f *flakyFS) RemoveAll(path string) error {
	if f.failRemoveAll != nil && f.failRemoveAll(path) {
		return errors.New("injected RemoveAll failure")
	}
	return f.RestoreFS.RemoveAll(path)
}

func (f *flakyFS) Rename(oldPath, newPath string) error {
	if f.failRename != nil && f.failRename(oldPath, newPath) {
		return errors.New("injected Rename failure")
	}
	return f.RestoreFS.Rename(oldPath, newPath)
}

var extendCats = []valueobject.BackupCategory{
	valueobject.BackupChats, valueobject.BackupUploads, valueobject.BackupLogs,
}

// roomMetaSnapshotter snapshots rooms whose meta.json passes the
// conversation repository's Load — the extend apply validates every
// staged transcript, so fixture rooms must carry a real environment.
type roomMetaSnapshotter struct {
	metas map[string]string // room id → meta.json body
}

func (s roomMetaSnapshotter) RoomIDs(context.Context) ([]string, error) {
	ids := make([]string, 0, len(s.metas))
	for id := range s.metas {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func (s roomMetaSnapshotter) SnapshotRoom(_ context.Context, id, dst string) error {
	body, ok := s.metas[id]
	if !ok {
		return drepo.ErrRoomGone
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dst, "meta.json"), []byte(body), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, "active.jsonl"), []byte(`{"type":"msg"}`+"\n"), 0o600)
}

// realArchiveWithRooms is realArchive with the room snapshotter
// injected — extend fixtures need Load-valid metas the shared
// fakeSnapshotter does not write.
func realArchiveWithRooms(t *testing.T, storage, configPath string, db *sql.DB, cats []valueobject.BackupCategory, password string, snap drepo.RoomSnapshotter) []byte {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	src := repobackup.NewSource(repobackup.SourceConfig{
		StorageDir: storage, ConfigPath: configPath, Rooms: snap,
		Domains: &repobackup.DomainSources{Projects: project.New(db)},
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

// extendFixture is the standard live+staged pair: two live rooms (c1
// overwritten by the archive, c2 untouched), one archive-only room c3
// whose names the marker renames, plus one item per file category.
func extendFixture(t *testing.T) (storage string, files map[string]string, renames []valueobject.RoomRename) {
	t.Helper()
	tmp := t.TempDir()
	storage = filepath.Join(tmp, "data")
	if err := os.MkdirAll(storage, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(storage, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("nusashell.db", "LIVE-DB-BYTES")
	write("providers/gw.json", `{"id":"gw"}`)
	writeRoom(t, storage, "c1", "old", "Old Title", "ORIGINAL-c1")
	writeRoom(t, storage, "c2", "taken", "Taken Title", "LIVE-c2")
	write("uploads/existing.txt", "keep-me")
	write("picks/live-pick.txt", "live-pick")
	write("recordings/live-rec/x.bin", "live-rec")
	write("logs/existing.log", "old-log")

	files = map[string]string{
		"conversations/c1/meta.json":   extendRoomMeta("c1", "new", "Archive One"),
		"conversations/c1/payload.txt": "ARCHIVE-c1",
		"conversations/c3/meta.json":   extendRoomMeta("c3", "taken", "Taken Title"),
		"conversations/c3/payload.txt": "ARCHIVE-c3",
		"uploads/new.txt":              "new-upload",
		"picks/p1.txt":                 "new-pick",
		"recordings/rec1/blob.bin":     "new-rec",
		"logs/app.log":                 "archive-log",
		"logs/sub/x.log":               "archive-sub",
	}
	// c3's archived label and title collide with live c2's — the marker
	// carries the confirm-time decision.
	renames = []valueobject.RoomRename{
		{ID: "c3", Label: "taken-2", Title: "Taken Title (2)", LabelChanged: true, TitleChanged: true},
	}
	return storage, files, renames
}

func fixedNow() time.Time {
	return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
}

func roomPayload(t *testing.T, storage, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(storage, "conversations", id, "payload.txt"))
	if err != nil {
		t.Fatalf("room %s payload: %v", id, err)
	}
	return string(b)
}

func roomMetaField(t *testing.T, storage, id, field string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(storage, "conversations", id, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	s, _ := m[field].(string)
	return s
}

// --- tests -------------------------------------------------------------------

func TestApplyExtendSuccess(t *testing.T) {
	storage, files, renames := extendFixture(t)
	now := fixedNow()
	stageExtend(t, storage, files, extendCats, renames)

	dbBefore, err := os.ReadFile(filepath.Join(storage, "nusashell.db"))
	if err != nil {
		t.Fatal(err)
	}
	outcome := ApplyExtend(context.Background(), extendDepsFor(storage, nil, now, nil))
	if !outcome.Applied {
		t.Fatalf("outcome %+v result %+v", outcome, outcome.Result)
	}
	res := outcome.Result
	if res.State != reporestore.ResultSucceeded || res.Mode != reporestore.ModeExtend {
		t.Fatalf("result %+v", res)
	}

	// Overwritten room: archive bytes and names took the live path.
	if got := roomPayload(t, storage, "c1"); got != "ARCHIVE-c1" {
		t.Fatalf("c1 payload %q", got)
	}
	if got := roomMetaField(t, storage, "c1", "title"); got != "Archive One" {
		t.Fatalf("c1 title %q", got)
	}
	// The untouched live room is byte-identical.
	if got := roomPayload(t, storage, "c2"); got != "LIVE-c2" {
		t.Fatalf("c2 payload %q", got)
	}
	// The renamed room landed with the marker's decided names.
	if got := roomMetaField(t, storage, "c3", "label"); got != "taken-2" {
		t.Fatalf("c3 label %q", got)
	}
	if got := roomMetaField(t, storage, "c3", "title"); got != "Taken Title (2)" {
		t.Fatalf("c3 title %q", got)
	}
	// File categories placed; pre-existing files kept.
	for _, p := range []string{
		"uploads/new.txt", "uploads/existing.txt",
		"picks/p1.txt", "picks/live-pick.txt",
		"recordings/rec1/blob.bin", "recordings/live-rec/x.bin",
		"logs/existing.log",
	} {
		if _, err := os.Stat(filepath.Join(storage, filepath.FromSlash(p))); err != nil {
			t.Fatalf("%s missing: %v", p, err)
		}
	}
	logDir := "logs/restored-" + now.UTC().Format("20060102T150405Z")
	for _, p := range []string{logDir + "/app.log", logDir + "/sub/x.log"} {
		if _, err := os.Stat(filepath.Join(storage, filepath.FromSlash(p))); err != nil {
			t.Fatalf("%s missing: %v", p, err)
		}
	}
	// Untouched roots stay untouched.
	if b, _ := os.ReadFile(filepath.Join(storage, "providers", "gw.json")); string(b) != `{"id":"gw"}` {
		t.Fatal("providers changed")
	}
	dbAfter, _ := os.ReadFile(filepath.Join(storage, "nusashell.db"))
	if string(dbBefore) != string(dbAfter) {
		t.Fatal("nusashell.db bytes changed during extend")
	}

	// The overwritten original waits in the pre-restore dir.
	preDir := reporestore.PreRestoreDirName(storage, now)
	if got := func() string {
		b, err := os.ReadFile(filepath.Join(preDir, "conversations", "c1", "payload.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}(); got != "ORIGINAL-c1" {
		t.Fatalf("pre-restore c1 payload %q", got)
	}

	// Result record carries the extend detail.
	if len(res.Overwritten) != 1 || res.Overwritten[0].ID != "c1" ||
		res.Overwritten[0].Title != "Old Title" || res.Overwritten[0].Label != "old" {
		t.Fatalf("overwritten %+v", res.Overwritten)
	}
	if len(res.Renames) != 1 || res.Renames[0].ID != "c3" ||
		res.Renames[0].OldLabel != "taken" || res.Renames[0].NewLabel != "taken-2" ||
		res.Renames[0].OldTitle != "Taken Title" || res.Renames[0].NewTitle != "Taken Title (2)" {
		t.Fatalf("renames %+v", res.Renames)
	}
	wantCounts := map[string]int{"chats": 2, "uploads": 2, "logs": 2}
	for k, v := range wantCounts {
		if res.Counts[k] != v {
			t.Fatalf("counts[%s]=%d want %d (all %+v)", k, res.Counts[k], v, res.Counts)
		}
	}
	if res.Threads.Before != 2 || res.Threads.After != 3 {
		t.Fatalf("threads %+v", res.Threads)
	}
	if res.Login != "kept" || res.PreRestorePath != preDir {
		t.Fatalf("login %q preRestore %q", res.Login, res.PreRestorePath)
	}
	// Staging is gone — pending.json committed first.
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging should be removed")
	}
}

func TestApplyExtendCrashThenRecover(t *testing.T) {
	now := fixedNow()
	crashAt := []string{
		"read", "mark",
		"item:conversations/c1", "item:conversations/c3",
		"item:logs/restored-" + now.UTC().Format("20060102T150405Z"),
		"item:picks/p1.txt", "item:recordings/rec1", "item:uploads/new.txt",
		"result", "cleanup",
	}
	for _, step := range crashAt {
		t.Run(step, func(t *testing.T) {
			// Fresh fixture per crash point.
			st, f2, rn := extendFixture(t)
			stageExtend(t, st, f2, extendCats, rn)
			before := hashTree(t, st)

			hook := func(s string) error {
				if s == step {
					return ErrSimulatedCrash
				}
				return nil
			}
			deps := extendDepsFor(st, nil, now, hook)
			ApplyExtend(context.Background(), deps)

			marker, err := reporestore.ReadPending(st)
			if err != nil {
				t.Fatal(err)
			}
			if marker == nil {
				t.Fatal("marker lost on crash")
			}
			if step == "read" || step == "mark" {
				// The apply never began: the marker still says staged,
				// Recover is a no-op, and a fresh ApplyExtend completes.
				if marker.State != reporestore.PendingStaged {
					t.Fatalf("marker state %s", marker.State)
				}
				if out := Recover(context.Background(), deps); out.Applied || out.RolledBack {
					t.Fatalf("recover on staged marker: %+v", out)
				}
				out := ApplyExtend(context.Background(), extendDepsFor(st, nil, now, nil))
				if !out.Applied {
					t.Fatalf("re-apply after early crash: %+v", out.Result)
				}
				return
			}

			// Mid/late crash: Recover must roll everything back by facts.
			if marker.State != reporestore.PendingApplying {
				t.Fatalf("marker state %s", marker.State)
			}
			out := Recover(context.Background(), extendDepsFor(st, nil, now, nil))
			if !out.RolledBack || out.Result.State != reporestore.ResultFailed {
				t.Fatalf("recover outcome %+v result %+v", out, out.Result)
			}
			after := hashTree(t, st)
			delete(after, "restore-result.json")
			for rel, sum := range before {
				if after[rel] != sum {
					t.Fatalf("tree %s changed after recover: %s -> %s", rel, sum, after[rel])
				}
			}
			if len(after) != len(before) {
				t.Fatalf("tree size changed %d -> %d", len(before), len(after))
			}
			if _, err := os.Stat(reporestore.Dir(st)); !os.IsNotExist(err) {
				t.Fatal("staging should be removed after rollback")
			}
			// Idempotent: a second Recover does nothing.
			if out2 := Recover(context.Background(), extendDepsFor(st, nil, now, nil)); out2.Applied || out2.RolledBack {
				t.Fatalf("second recover %+v", out2)
			}
		})
	}
}

// The regression the journal rework exists for: a rollback that dies
// AFTER restoring an overwritten original must not let the next replay
// delete that original. Facts decide: the staged source is back, so the
// place-undo leaves live alone.
func TestApplyExtendUndoReplayKeepsOriginal(t *testing.T) {
	storage, files, renames := extendFixture(t)
	now := fixedNow()
	stageExtend(t, storage, files, extendCats, renames)

	// Crash after c1's displace+place but before c3's item — the
	// journal holds exactly the overwrite pair.
	hook := func(s string) error {
		if s == "item:conversations/c3" {
			return ErrSimulatedCrash
		}
		return nil
	}
	ApplyExtend(context.Background(), extendDepsFor(storage, nil, now, hook))
	if got := roomPayload(t, storage, "c1"); got != "ARCHIVE-c1" {
		t.Fatalf("c1 payload after crash %q", got)
	}

	// First Recover: the undo completes but the staging commit fails —
	// marker, journal, and staged copies all survive.
	failPending := true
	flaky := &flakyFS{
		RestoreFS: reporestore.OSFS{},
		failRemoveAll: func(p string) bool {
			if failPending && strings.HasSuffix(filepath.ToSlash(p), "/pending.json") {
				failPending = false
				return true
			}
			return false
		},
	}
	out1 := Recover(context.Background(), extendDepsFor(storage, flaky, now, nil))
	if !out1.RolledBack {
		t.Fatalf("first recover %+v", out1)
	}
	if got := roomPayload(t, storage, "c1"); got != "ORIGINAL-c1" {
		t.Fatalf("c1 payload after first undo %q", got)
	}
	if _, err := os.Stat(reporestore.PendingPath(reporestore.Dir(storage))); err != nil {
		t.Fatal("pending.json should survive the failed commit")
	}

	// Second Recover replays the same journal against new facts: the
	// staged archive copy is back, so live — now the restored original —
	// must NOT be touched.
	out2 := Recover(context.Background(), extendDepsFor(storage, nil, now, nil))
	if !out2.RolledBack {
		t.Fatalf("second recover %+v", out2)
	}
	if got := roomPayload(t, storage, "c1"); got != "ORIGINAL-c1" {
		t.Fatalf("c1 payload after replay %q — original was destroyed", got)
	}
	if got := roomPayload(t, storage, "c2"); got != "LIVE-c2" {
		t.Fatalf("c2 payload %q", got)
	}
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging should be gone after the replay commits")
	}
}

// A staged room that cannot be read by the conversation repository —
// here a meta id that does not match its directory — refuses the whole
// apply and rolls back cleanly.
func TestApplyExtendCorruptRoomRefuses(t *testing.T) {
	storage, files, _ := extendFixture(t)
	files["conversations/c3/meta.json"] = `{"id":"not-c3","environment":"local"}` + "\n"
	now := fixedNow()
	stageExtend(t, storage, files, extendCats, nil)
	before := hashTree(t, storage)

	out := ApplyExtend(context.Background(), extendDepsFor(storage, nil, now, nil))
	if out.Result.State != reporestore.ResultFailed || !out.RolledBack {
		t.Fatalf("outcome %+v result %+v", out, out.Result)
	}
	after := hashTree(t, storage)
	delete(after, "restore-result.json")
	for rel, sum := range before {
		if after[rel] != sum {
			t.Fatalf("tree %s changed: %s -> %s", rel, sum, after[rel])
		}
	}
	if len(after) != len(before) {
		t.Fatal("tree size changed")
	}
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging should be removed")
	}
}

// A selected category that staged zero entries is a valid no-op — the
// apply succeeds, places nothing, and reports empty counts.
func TestApplyExtendEmptyCategory(t *testing.T) {
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	writeRoom(t, storage, "c1", "", "", "LIVE-c1")
	now := fixedNow()
	stageExtend(t, storage, map[string]string{}, []valueobject.BackupCategory{valueobject.BackupUploads}, nil)

	out := ApplyExtend(context.Background(), extendDepsFor(storage, nil, now, nil))
	if !out.Applied {
		t.Fatalf("outcome %+v result %+v", out, out.Result)
	}
	if len(out.Result.Counts) != 0 {
		t.Fatalf("counts %+v", out.Result.Counts)
	}
	if out.Result.Threads.Before != 1 || out.Result.Threads.After != 1 {
		t.Fatalf("threads %+v", out.Result.Threads)
	}
	if got := roomPayload(t, storage, "c1"); got != "LIVE-c1" {
		t.Fatalf("c1 payload %q", got)
	}
}

// A symlinked live parent would redirect the place outside the storage
// root — the apply refuses before anything moves and leaves both the
// link and its target untouched.
func TestApplyExtendSymlinkParentRefused(t *testing.T) {
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(filepath.Join(storage, "conversations"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(storage, "uploads")); err != nil {
		t.Fatal(err)
	}
	now := fixedNow()
	stageExtend(t, storage, map[string]string{
		"uploads/evil.txt": "escaped",
	}, []valueobject.BackupCategory{valueobject.BackupUploads}, nil)

	out := ApplyExtend(context.Background(), extendDepsFor(storage, nil, now, nil))
	if out.Result.State != reporestore.ResultFailed || !out.RolledBack {
		t.Fatalf("outcome %+v result %+v", out, out.Result)
	}
	if _, err := os.Stat(filepath.Join(outside, "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("file escaped through the symlinked parent")
	}
	info, err := os.Lstat(filepath.Join(storage, "uploads"))
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink should be preserved")
	}
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging should be removed")
	}
}

// A staged logs tree never displaces a live restored-<ts> dir that
// happens to share the timestamp — the free-suffix rule picks -1.
func TestApplyExtendLogSuffix(t *testing.T) {
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	now := fixedNow()
	ts := now.UTC().Format("20060102T150405Z")
	liveLogDir := filepath.Join(storage, "logs", "restored-"+ts)
	if err := os.MkdirAll(liveLogDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(liveLogDir, "keep.log"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	stageExtend(t, storage, map[string]string{
		"logs/app.log": "archive-log",
	}, []valueobject.BackupCategory{valueobject.BackupLogs}, nil)

	out := ApplyExtend(context.Background(), extendDepsFor(storage, nil, now, nil))
	if !out.Applied {
		t.Fatalf("outcome %+v result %+v", out, out.Result)
	}
	b, err := os.ReadFile(filepath.Join(liveLogDir, "keep.log"))
	if err != nil || string(b) != "keep" {
		t.Fatalf("same-timestamp log tree was displaced: %v %q", err, b)
	}
	if _, err := os.Stat(filepath.Join(storage, "logs", "restored-"+ts+"-1", "app.log")); err != nil {
		t.Fatalf("suffixed log dir missing: %v", err)
	}
}

// A same-named non-room file is displaced into the pre-restore dir —
// overwrite semantics apply to every item, not just rooms.
func TestApplyExtendFileOverwrite(t *testing.T) {
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	writeFile := func(rel, body string) {
		p := filepath.Join(storage, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("uploads/same.txt", "ORIGINAL-upload")
	now := fixedNow()
	stageExtend(t, storage, map[string]string{
		"uploads/same.txt": "ARCHIVE-upload",
	}, []valueobject.BackupCategory{valueobject.BackupUploads}, nil)

	out := ApplyExtend(context.Background(), extendDepsFor(storage, nil, now, nil))
	if !out.Applied {
		t.Fatalf("outcome %+v", out.Result)
	}
	b, _ := os.ReadFile(filepath.Join(storage, "uploads", "same.txt"))
	if string(b) != "ARCHIVE-upload" {
		t.Fatalf("upload payload %q", b)
	}
	// The displaced original waits in the pre-restore dir.
	preDir := reporestore.PreRestoreDirName(storage, now)
	b, err := os.ReadFile(filepath.Join(preDir, "uploads", "same.txt"))
	if err != nil || string(b) != "ORIGINAL-upload" {
		t.Fatalf("pre-restore upload: %v %q", err, b)
	}
}

// --- replace-mode regressions -------------------------------------------------

// A pre-existing pre-restore dir at the apply's chosen name is foreign
// property: the apply refuses before the mark, the staged restore is
// discarded, and the foreign dir is never read, written, or removed.
func TestApplyPreRestoreDirCollision(t *testing.T) {
	archive, _ := sourceArchive(t, false, "", false, allCats(), "")
	targetStorage, targetConfig, targetDB := storageTree(t, false, false)
	targetDB.Close()
	app, _, _ := newTargetApp(t, targetStorage, targetConfig, targetDB, false)
	stageArchive(t, app, archive, "b.zip", false)

	now := fixedNow()
	preDir := reporestore.PreRestoreDirName(targetStorage, now)
	if err := os.MkdirAll(filepath.Join(preDir, "conversations"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(preDir, "conversations", "foreign.txt"), []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}

	beforeTree := hashTree(t, targetStorage)
	deps := applyDepsFor(targetStorage, targetConfig, nil)
	deps.Now = func() time.Time { return now }
	out := Apply(context.Background(), deps)
	if out.Result.State != reporestore.ResultFailed {
		t.Fatalf("result %+v", out.Result)
	}
	// Live tree untouched apart from the result record.
	after := hashTree(t, targetStorage)
	delete(after, "restore-result.json")
	for rel, sum := range beforeTree {
		if after[rel] != sum {
			t.Fatalf("tree %s changed: %s -> %s", rel, sum, after[rel])
		}
	}
	// The foreign pre-restore dir is fully preserved.
	b, err := os.ReadFile(filepath.Join(preDir, "conversations", "foreign.txt"))
	if err != nil || string(b) != "foreign" {
		t.Fatalf("foreign preDir touched: %v %q", err, b)
	}
	// The unusable staged restore was discarded — no retry loop.
	if _, err := os.Stat(reporestore.Dir(targetStorage)); !os.IsNotExist(err) {
		t.Fatal("staging should be removed after the refused apply")
	}
}

// Rollback with storage and pre-restore both present but OldMoved
// unset must not delete anything: the facts cannot prove the
// pre-restore dir is ours, so both trees stay and staging is kept for
// the next boot's retry.
func TestRecoverBothTreesWithoutOldMoved(t *testing.T) {
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	preDir := storage + ".pre-restore-20260101T000000Z"
	staging := reporestore.Dir(storage)
	for _, d := range []string{storage, preDir, staging} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile := func(root, rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(storage, "nusashell.db", "LIVE-DB")
	writeFile(preDir, "nusashell.db", "OLD-DB")
	writeFile(preDir, "conversations/c1/meta.json", `{"id":"c1"}`)
	configPath := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(configPath, []byte(`{"storage":{"dir":"`+storage+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// A marker claiming applying WITHOUT the recorded move — the
	// pre-restore dir may be foreign.
	if err := reporestore.WritePending(staging, &reporestore.PendingMarker{
		State:         reporestore.PendingApplying,
		Mode:          reporestore.ModeReplace,
		PreRestoreDir: preDir,
		OldMoved:      false,
	}); err != nil {
		t.Fatal(err)
	}

	out := Recover(context.Background(), applyDepsFor(storage, configPath, nil))
	if out.RolledBack {
		t.Fatalf("recover claimed rollback on unproven facts: %+v", out)
	}
	if out.Result.State != reporestore.ResultFailed {
		t.Fatalf("result %+v", out.Result)
	}
	// Both trees survive byte-for-byte.
	if b, _ := os.ReadFile(filepath.Join(storage, "nusashell.db")); string(b) != "LIVE-DB" {
		t.Fatalf("live db %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(preDir, "nusashell.db")); string(b) != "OLD-DB" {
		t.Fatalf("pre db %q", b)
	}
	// Staging (marker included) is preserved for the next boot.
	if _, err := os.Stat(reporestore.PendingPath(staging)); err != nil {
		t.Fatal("pending.json should survive the unproven rollback")
	}
	// The config is the target's own — never read from the unowned dir.
	if b, _ := os.ReadFile(configPath); !strings.Contains(string(b), storage) {
		t.Fatalf("config changed: %q", b)
	}
}

// Recover restores the config from the copy saved inside staging —
// never from a config.json inside the pre-restore dir, which the
// marker cannot prove is ours.
func TestRecoverConfigFromStagingNotPreDir(t *testing.T) {
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	preDir := storage + ".pre-restore-20260101T000000Z"
	staging := reporestore.Dir(storage)
	for _, d := range []string{storage, preDir, staging} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile := func(root, rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Live = the failed new root (regenerable); preDir = old root with a
	// decoy config.json inside it.
	writeFile(storage, "nusashell.db", "NEW-DB")
	writeFile(preDir, "nusashell.db", "OLD-DB")
	writeFile(preDir, "config.json", `{"decoy":true}`)
	configPath := filepath.Join(tmp, "config.json")
	origConfig := []byte(`{"storage":{"dir":"` + storage + `"},"server":{"port":1}}`)
	if err := os.WriteFile(configPath, origConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	// The apply had already written the merged config before crashing;
	// staging carries the saved pre-restore copy.
	merged := []byte(`{"storage":{"dir":"` + storage + `"},"server":{"port":2}}`)
	if err := os.WriteFile(configPath, merged, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, reporestore.PreviousConfigName), origConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reporestore.WritePending(staging, &reporestore.PendingMarker{
		State:         reporestore.PendingApplying,
		Mode:          reporestore.ModeReplace,
		PreRestoreDir: preDir,
		OldMoved:      true,
	}); err != nil {
		t.Fatal(err)
	}

	out := Recover(context.Background(), applyDepsFor(storage, configPath, nil))
	if !out.RolledBack {
		t.Fatalf("recover %+v", out)
	}
	// Old root is live again; the merged config was replaced by the
	// saved copy — the decoy inside preDir never mattered.
	if b, _ := os.ReadFile(filepath.Join(storage, "nusashell.db")); string(b) != "OLD-DB" {
		t.Fatalf("db after rollback %q", b)
	}
	if b, _ := os.ReadFile(configPath); string(b) != string(origConfig) {
		t.Fatalf("config after rollback %q", b)
	}
	// The decoy inside the old root moved with the tree — nothing read
	// it as the config; the external config came from staging.
	if b, _ := os.ReadFile(filepath.Join(storage, "config.json")); string(b) != `{"decoy":true}` {
		t.Fatalf("preDir contents should move wholesale: %q", b)
	}
}

// The whole B2a path through the real use cases: a partial archive
// (chats+uploads) previews with extend available, Confirm stages only
// the selected categories under extend/, computes the room renames
// against the live rooms, and ApplyExtend lands them — the database
// never opens.
func TestConfirmExtendEndToEnd(t *testing.T) {
	// Source install: two rooms with Load-valid metas and an uploads file.
	// c_new needs a source dir — chatUnits skips ids the store does not
	// hold on disk even though the snapshotter would write them.
	srcStorage, srcConfig, srcDB := storageTree(t, false, false)
	if err := os.MkdirAll(filepath.Join(srcStorage, "conversations", "c_new"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcStorage, "conversations", "c_new", "seed.txt"), []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap := roomMetaSnapshotter{metas: map[string]string{
		"c_alpha": `{"id":"c_alpha","environment":"local","label":"shared","title":"Shared Title"}`,
		"c_new":   `{"id":"c_new","environment":"local","label":"taken","title":"Taken"}`,
	}}
	archive := realArchiveWithRooms(t, srcStorage, srcConfig, srcDB,
		[]valueobject.BackupCategory{valueobject.BackupChats, valueobject.BackupUploads}, "", snap)
	srcDB.Close()

	// Target install: three live rooms. c_beta (not overwritten) holds
	// the label+title the archive's c_new will collide with — c_alpha's
	// own names stop counting because the archive overwrites that room.
	targetStorage, targetConfig, targetDB := storageTree(t, false, false)
	targetDB.Close()
	liveRooms := []valueobject.ThreadRef{
		{ID: "c_alpha", Title: "Alpha Live", Label: "other"},
		{ID: "c_beta", Title: "Taken", Label: "taken"},
		{ID: "c_gamma", Title: "Gamma"},
	}
	rs := &fakeRestarter{mode: "process"}
	app := New(Deps{
		StorageDir: targetStorage, Rooms: fakeRooms{rooms: liveRooms},
		Threads: fakeThreads{}, Owner: fakeOwner{}, BinaryMigration: 100,
		Lifetime: context.Background(), Restarter: rs, RestartLead: time.Millisecond,
	})
	if _, err := app.Upload(context.Background(), "partial.zip", bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	_, preview, err := app.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if preview.Archive.Whole || len(preview.Modes) != 1 || preview.Modes[0] != "extend" {
		t.Fatalf("modes = %v whole=%v", preview.Modes, preview.Archive.Whole)
	}

	prog, err := app.Confirm(context.Background(), ConfirmRequest{
		Mode:       "extend",
		Categories: []valueobject.BackupCategory{valueobject.BackupChats, valueobject.BackupUploads},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = prog
	final := waitConfirm(t, app)
	if final.State != "succeeded" {
		t.Fatalf("confirm %s: %s", final.State, final.Error)
	}
	if rs.calls != 1 {
		t.Fatalf("restarter calls=%d", rs.calls)
	}

	// Staged layout: extend/storage holds only the selected categories —
	// no nusashell.db, no settings roots — and the marker carries the
	// rename decision for c_new.
	staging := reporestore.Dir(targetStorage)
	extendRoot := filepath.Join(staging, reporestore.ExtendName, "storage")
	for _, p := range []string{
		"conversations/c_alpha/meta.json", "conversations/c_new/meta.json",
		"uploads/pic.png",
	} {
		if _, err := os.Stat(filepath.Join(extendRoot, filepath.FromSlash(p))); err != nil {
			t.Fatalf("staged %s missing: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(extendRoot, "nusashell.db")); !os.IsNotExist(err) {
		t.Fatal("nusashell.db staged for file-only extend")
	}
	if _, err := os.Stat(filepath.Join(extendRoot, "providers")); !os.IsNotExist(err) {
		t.Fatal("settings roots staged for file-only extend")
	}
	marker, err := reporestore.ReadPending(targetStorage)
	if err != nil || marker == nil {
		t.Fatalf("marker: %v %v", marker, err)
	}
	if marker.Mode != reporestore.ModeExtend || len(marker.Categories) != 2 {
		t.Fatalf("marker %+v", marker)
	}
	var cNewRename *valueobject.RoomRename
	for i := range marker.Renames {
		if marker.Renames[i].ID == "c_new" {
			cNewRename = &marker.Renames[i]
		}
	}
	if cNewRename == nil {
		t.Fatalf("no rename decision for c_new: %+v", marker.Renames)
	}
	if cNewRename.Label == "taken" || cNewRename.Label == "" {
		t.Fatalf("c_new label should have been re-picked: %+v", cNewRename)
	}
	if cNewRename.Title != "Taken (2)" || !cNewRename.TitleChanged {
		t.Fatalf("c_new title rename: %+v", cNewRename)
	}

	// Boot apply.
	dbBefore, err := os.ReadFile(filepath.Join(targetStorage, "nusashell.db"))
	if err != nil {
		t.Fatal(err)
	}
	deps := applyDepsFor(targetStorage, targetConfig, nil)
	deps.OpenAppDB = func(context.Context, string) (*sql.DB, error) {
		return nil, errors.New("extend apply must never open nusashell.db")
	}
	deps.Auth = nil
	out := ApplyExtend(context.Background(), deps)
	if !out.Applied {
		t.Fatalf("apply %+v result %+v", out, out.Result)
	}

	// c_alpha was overwritten by the archive room; c_new landed with the
	// decided names; the other live rooms are untouched.
	meta, err := os.ReadFile(filepath.Join(targetStorage, "conversations", "c_alpha", "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(meta), `"title":"Shared Title"`) {
		t.Fatalf("c_alpha meta %s", meta)
	}
	meta, err = os.ReadFile(filepath.Join(targetStorage, "conversations", "c_new", "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(meta), `"title":"Taken (2)"`) ||
		!strings.Contains(string(meta), `"label":"`+cNewRename.Label+`"`) {
		t.Fatalf("c_new meta %s", meta)
	}
	for _, id := range []string{"c_beta", "c_gamma"} {
		if _, err := os.Stat(filepath.Join(targetStorage, "conversations", id, "meta.json")); err != nil {
			t.Fatalf("live room %s lost: %v", id, err)
		}
	}
	// The archive's uploads file displaced the target's same-named one.
	if _, err := os.Stat(filepath.Join(targetStorage, "uploads", "pic.png")); err != nil {
		t.Fatalf("uploads/pic.png: %v", err)
	}
	preDir := out.Result.PreRestorePath
	if preDir == "" {
		t.Fatal("preRestorePath not reported")
	}
	if _, err := os.Stat(filepath.Join(preDir, "uploads", "pic.png")); err != nil {
		t.Fatalf("displaced upload not in preDir: %v", err)
	}
	// DB byte-identical; the opener was never called.
	dbAfter, _ := os.ReadFile(filepath.Join(targetStorage, "nusashell.db"))
	if string(dbBefore) != string(dbAfter) {
		t.Fatal("nusashell.db changed during extend")
	}
	// Result record tells the extend story.
	res := out.Result
	if len(res.Overwritten) != 1 || res.Overwritten[0].ID != "c_alpha" {
		t.Fatalf("overwritten %+v", res.Overwritten)
	}
	if len(res.Renames) != 1 || res.Renames[0].ID != "c_new" {
		t.Fatalf("renames %+v", res.Renames)
	}
	if res.Counts["chats"] != 2 || res.Counts["uploads"] != 1 {
		t.Fatalf("counts %+v", res.Counts)
	}
	if res.Threads.Before != 3 || res.Threads.After != 4 {
		t.Fatalf("threads %+v", res.Threads)
	}
	if _, err := os.Stat(reporestore.Dir(targetStorage)); !os.IsNotExist(err) {
		t.Fatal("staging should be gone")
	}
	// targetConfig was never part of extend — it is not even a dep here.
	_ = targetConfig
}
