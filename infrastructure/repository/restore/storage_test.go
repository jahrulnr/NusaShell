package reporestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// The goldens were written by the code BEFORE #496 moved these records
// into the domain (json.Marshal of the old structs): the documents the
// storage writes must stay byte for byte what they were.
const (
	goldenMarkerJSON          = `{"state":"applying","mode":"extend","categories":["chats","memory","settings"],"restoreOwnerPassword":true,"sourceName":"nusashell-backup-20261228.zip","createdAt":"2026-12-28T09:30:00Z","manifest":{"appVersion":"0.2.2","migrationNumber":88,"files":12},"preRestoreDir":"/tmp/data.pre-restore-20261228T093000Z","startedAt":"2026-12-28T09:30:00Z","oldMoved":true,"renames":[{"ID":"c_1","Label":"otter","Title":"Planner","LabelChanged":false,"TitleChanged":false},{"ID":"c_2","Label":"raven","Title":"Audit","LabelChanged":false,"TitleChanged":false}],"configWritePending":true,"configExisted":true}`
	goldenResultReplaceJSON   = `{"state":"succeeded","at":"2026-12-28T09:30:00Z","mode":"replace","categories":["chats","memory"],"files":12,"threads":{"before":7,"after":5},"login":"kept","preRestorePath":"/tmp/data.pre-restore-20261228T093000Z","error":"","rolledBack":false}`
	goldenResultExtendJSON    = `{"state":"failed","at":"2026-12-28T09:30:00Z","mode":"extend","categories":["chats","uploads","credentials"],"files":40,"threads":{"before":3,"after":8},"login":"restored","preRestorePath":"/tmp/data.pre-restore-20261228T093000Z","error":"an interrupted restore was rolled back","rolledBack":true,"overwritten":[{"id":"c_1","title":"Planner","label":"otter"}],"renames":[{"id":"c_1","oldLabel":"otter","newLabel":"otter-2","oldTitle":"Planner","newTitle":"Planner (restored)"}],"counts":{"chats":4,"memory":3,"uploads":9},"skipped":["browser/Default"]}`
	goldenJournalPlaceJSON    = `{"op":"place","rel":"nusashell.db","staged":"work/nusashell.db"}`
	goldenJournalDisplaceJSON = `{"op":"displace","rel":"conversations/c_1"}`
)

var goldenAt = time.Date(2026, 12, 28, 9, 30, 0, 0, time.UTC)

func goldenMarker() *valueobject.RestoreMarker {
	return &valueobject.RestoreMarker{
		State:                valueobject.RestoreMarkerApplying,
		Mode:                 valueobject.RestoreModeExtend,
		Categories:           []valueobject.BackupCategory{valueobject.BackupChats, valueobject.BackupMemory, valueobject.BackupSettings},
		RestoreOwnerPassword: true,
		SourceName:           "nusashell-backup-20261228.zip",
		CreatedAt:            goldenAt,
		Manifest:             valueobject.RestoreManifest{AppVersion: "0.2.2", MigrationNumber: 88, Files: 12},
		PreRestoreDir:        "/tmp/data.pre-restore-20261228T093000Z",
		StartedAt:            "2026-12-28T09:30:00Z",
		OldMoved:             true,
		Renames: []valueobject.RoomRename{
			{ID: "c_1", Label: "otter", Title: "Planner"},
			{ID: "c_2", Label: "raven", Title: "Audit"},
		},
		ConfigWritePending: true,
		ConfigExisted:      true,
	}
}

func goldenReplaceResult() valueobject.RestoreResult {
	return valueobject.RestoreResult{
		State:          valueobject.RestoreSucceeded,
		At:             goldenAt,
		Mode:           valueobject.RestoreModeReplace,
		Categories:     []valueobject.BackupCategory{valueobject.BackupChats, valueobject.BackupMemory},
		Files:          12,
		Threads:        valueobject.RestoreThreads{Before: 7, After: 5},
		Login:          "kept",
		PreRestorePath: "/tmp/data.pre-restore-20261228T093000Z",
	}
}

func goldenExtendResult() valueobject.RestoreResult {
	return valueobject.RestoreResult{
		State:          valueobject.RestoreFailed,
		At:             goldenAt,
		Mode:           valueobject.RestoreModeExtend,
		Categories:     []valueobject.BackupCategory{valueobject.BackupChats, valueobject.BackupUploads, valueobject.BackupCredentials},
		Files:          40,
		Threads:        valueobject.RestoreThreads{Before: 3, After: 8},
		Login:          "restored",
		PreRestorePath: "/tmp/data.pre-restore-20261228T093000Z",
		Error:          "an interrupted restore was rolled back",
		RolledBack:     true,
		Overwritten:    []valueobject.ThreadRef{{ID: "c_1", Title: "Planner", Label: "otter"}},
		Renames: []valueobject.RoomRenameRecord{
			{ID: "c_1", OldLabel: "otter", NewLabel: "otter-2", OldTitle: "Planner", NewTitle: "Planner (restored)"},
		},
		Counts:  map[string]int{"chats": 4, "uploads": 9, "memory": 3},
		Skipped: []string{"browser/Default"},
	}
}

// openTestDB is the composition's opener: the forward-migrating
// store.Open.
func openTestDB(ctx context.Context, path string) (*sql.DB, error) {
	return store.Open(ctx, path, migration.Files)
}

func authTest(db *sql.DB) drepo.Auth { return repoauth.New(db) }

func storageAt(t *testing.T, dir string, f drepo.RestoreFS) *Storage {
	t.Helper()
	if f == nil {
		f = OSFS{}
	}
	return NewStorage(dir, f, openTestDB, authTest, nil)
}

// recordingFS records the calls that decide the restore, so a test can
// prove which writer ran and in what order.
type recordingFS struct {
	OSFS
	removes     []string
	writes      []string
	appends     []string
	failRemove  string
	failRemoveE error
	failWrite   string
}

func (f *recordingFS) RemoveAll(path string) error {
	f.removes = append(f.removes, path)
	if f.failRemove != "" && path == f.failRemove {
		return f.failRemoveE
	}
	return f.OSFS.RemoveAll(path)
}

func (f *recordingFS) WriteFileAtomic(path string, data []byte) error {
	f.writes = append(f.writes, path)
	if f.failWrite != "" && path == f.failWrite {
		return errors.New("write refused")
	}
	return f.OSFS.WriteFileAtomic(path, data)
}

func (f *recordingFS) AppendFile(path string, data []byte) error {
	f.appends = append(f.appends, path)
	return f.OSFS.AppendFile(path, data)
}

func TestStorageMarkerRoundTripMatchesTheGolden(t *testing.T) {
	dir := t.TempDir()
	s := storageAt(t, dir, nil)
	if err := s.SaveMarker(goldenMarker()); err != nil {
		t.Fatal(err)
	}
	got, err := s.Marker()
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !reflect.DeepEqual(*got, *goldenMarker()) {
		t.Fatalf("marker round trip = %+v, want %+v", got, goldenMarker())
	}
	raw, err := os.ReadFile(PendingPath(Dir(dir)))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != goldenMarkerJSON {
		t.Fatalf("pending.json = %s\nwant          %s", raw, goldenMarkerJSON)
	}
	enc, err := json.Marshal(goldenMarker())
	if err != nil {
		t.Fatal(err)
	}
	if string(enc) != goldenMarkerJSON {
		t.Fatalf("marker JSON = %s\nwant           %s", enc, goldenMarkerJSON)
	}
	// An unreadable marker stays an error, a missing one answers nil.
	if err := os.WriteFile(PendingPath(Dir(dir)), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Marker(); err == nil {
		t.Fatal("a malformed marker read as valid")
	}
	if err := os.Remove(PendingPath(Dir(dir))); err != nil {
		t.Fatal(err)
	}
	if m, err := s.Marker(); m != nil || err != nil {
		t.Fatalf("missing marker = %v, %v; want nil, nil", m, err)
	}
}

func TestStorageResultJSONMatchesTheGoldens(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value valueobject.RestoreResult
		want  string
	}{
		{"replace", goldenReplaceResult(), goldenResultReplaceJSON},
		{"extend", goldenExtendResult(), goldenResultExtendJSON},
	} {
		enc, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(enc) != tc.want {
			t.Fatalf("%s result JSON = %s\nwant               %s", tc.name, enc, tc.want)
		}
	}
	dir := t.TempDir()
	s := storageAt(t, dir, nil)
	replace := goldenReplaceResult()
	if err := s.SaveResult(&replace); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(ResultPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != goldenResultReplaceJSON {
		t.Fatalf("restore-result.json = %s\nwant                   %s", raw, goldenResultReplaceJSON)
	}
	back, err := ReadResult(dir)
	if err != nil || back == nil || !reflect.DeepEqual(*back, replace) {
		t.Fatalf("result round trip = %+v, %v", back, err)
	}
}

func TestStorageCommitRemovesTheMarkerBeforeAnythingElse(t *testing.T) {
	dir := t.TempDir()
	s := storageAt(t, dir, nil)
	if err := s.SaveMarker(goldenMarker()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(Dir(dir), StagingRootName), 0o700); err != nil {
		t.Fatal(err)
	}
	rec := &recordingFS{}
	s = storageAt(t, dir, rec)
	leftover, err := s.Commit()
	if err != nil {
		t.Fatalf("commit error = %v", err)
	}
	if leftover != nil {
		t.Fatalf("leftover = %v, want none", leftover)
	}
	want := []string{PendingPath(Dir(dir)), Dir(dir)}
	if !reflect.DeepEqual(rec.removes, want) {
		t.Fatalf("removal order = %v, want %v", rec.removes, want)
	}
	if PendingExists(dir) {
		t.Fatal("the marker survived the commit")
	}
	if _, err := os.Stat(Dir(dir)); !os.IsNotExist(err) {
		t.Fatalf("staging survived the commit: %v", err)
	}
}

func TestStorageCommitReportsALeftoverWithoutAnError(t *testing.T) {
	dir := t.TempDir()
	if err := storageAt(t, dir, nil).SaveMarker(goldenMarker()); err != nil {
		t.Fatal(err)
	}
	rec := &recordingFS{failRemove: Dir(dir), failRemoveE: errors.New("staging is held open")}
	leftover, err := storageAt(t, dir, rec).Commit()
	if err != nil {
		t.Fatalf("commit error = %v, want none for a leftover", err)
	}
	if leftover == nil || !strings.Contains(leftover.Error(), "held open") {
		t.Fatalf("leftover = %v, want the staging removal failure", leftover)
	}
	if PendingExists(dir) {
		t.Fatal("the marker survived the commit that reported a leftover")
	}
	// A marker that cannot be removed is an error, not a leftover.
	if err := os.MkdirAll(Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := storageAt(t, dir, nil).SaveMarker(goldenMarker()); err != nil {
		t.Fatal(err)
	}
	rec = &recordingFS{failRemove: PendingPath(Dir(dir)), failRemoveE: errors.New("marker is locked")}
	leftover, err = storageAt(t, dir, rec).Commit()
	if err == nil || !strings.Contains(err.Error(), "marker is locked") {
		t.Fatalf("commit error = %v, want the marker removal failure", err)
	}
	if leftover != nil {
		t.Fatalf("leftover = %v, want none when the marker itself failed", leftover)
	}
	if len(rec.removes) != 1 {
		t.Fatalf("removals = %v, want only the marker attempted", rec.removes)
	}
}

func TestStorageJournalKeepsTheOrder(t *testing.T) {
	dir := t.TempDir()
	ops := []valueobject.RestoreJournalOp{
		{Op: valueobject.RestoreJournalDisplace, Rel: "conversations/c_1"},
		{Op: valueobject.RestoreJournalPlace, Rel: "nusashell.db", Staged: "work/nusashell.db"},
		{Op: valueobject.RestoreJournalPlace, Rel: "conversations/c_1", Staged: "storage/conversations/c_1"},
	}
	rec := &recordingFS{}
	s := storageAt(t, dir, rec)
	for _, op := range ops {
		if err := s.AppendJournal(op); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Journal()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, ops) {
		t.Fatalf("journal = %+v, want %+v", got, ops)
	}
	if len(rec.appends) != len(ops) || rec.appends[0] != JournalPath(Dir(dir)) {
		t.Fatalf("journal appends = %v, want three appends to %s", rec.appends, JournalPath(Dir(dir)))
	}
	place, err := json.Marshal(ops[1])
	if err != nil {
		t.Fatal(err)
	}
	if string(place) != goldenJournalPlaceJSON {
		t.Fatalf("journal line = %s, want %s", place, goldenJournalPlaceJSON)
	}
	displace, err := json.Marshal(ops[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(displace) != goldenJournalDisplaceJSON {
		t.Fatalf("journal line = %s, want %s", displace, goldenJournalDisplaceJSON)
	}
	// A fresh storage reads the same journal back from disk.
	fresh, err := storageAt(t, dir, nil).Journal()
	if err != nil || !reflect.DeepEqual(fresh, ops) {
		t.Fatalf("journal from disk = %+v, %v", fresh, err)
	}
}

func TestStoragePreviousConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	rec := &recordingFS{}
	s := storageAt(t, dir, rec)
	doc := []byte(`{"storage":{"dir":"/old"},"server":{"port":1234}}`)
	if err := s.SavePreviousConfig(doc); err != nil {
		t.Fatal(err)
	}
	got, err := s.PreviousConfig()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(doc) {
		t.Fatalf("previous config = %s, want %s", got, doc)
	}
	wantPath := filepath.Join(Dir(dir), valueobject.PreviousConfigName)
	if len(rec.writes) != 1 || rec.writes[0] != wantPath {
		t.Fatalf("config writes = %v, want one atomic write to %s", rec.writes, wantPath)
	}
	// The write goes through the RestoreFS writer: its failure is the error.
	failing := &recordingFS{failWrite: wantPath}
	if err := storageAt(t, dir, failing).SavePreviousConfig(doc); err == nil {
		t.Fatal("a refused config write reported success")
	}
}

func TestStorageLayoutPaths(t *testing.T) {
	dir := "/data/store"
	s := storageAt(t, dir, nil)
	staging := Dir(dir)
	for _, tc := range []struct{ name, got, want string }{
		{"staging", staging, "/data/store.restore-staging"},
		{"replace tree", s.ReplaceTree(), filepath.Join(staging, StagingRootName)},
		{"replace config", s.ReplaceConfig(), filepath.Join(staging, ConfigName)},
		{"extend tree", s.ExtendTree(), filepath.Join(staging, ExtendName, "storage")},
		{"extend config", s.ExtendConfig(), filepath.Join(staging, ExtendName, "input", ConfigName)},
		{"extend item payload", s.ExtendItem("storage/conversations/c_1"), filepath.Join(staging, ExtendName, "storage", "conversations", "c_1")},
		{"extend item work", s.ExtendItem("work/nusashell.db"), filepath.Join(staging, ExtendName, "work", "nusashell.db")},
		{"pre-restore dir", s.PreRestoreDir(goldenAt), "/data/store.pre-restore-20261228T093000Z"},
	} {
		if tc.got != tc.want {
			t.Fatalf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestStorageCurrentLoginCases(t *testing.T) {
	ctx := context.Background()

	// A storage with no database answers an empty login and no error.
	empty := t.TempDir()
	login, err := storageAt(t, empty, nil).CurrentLogin(ctx)
	if err != nil {
		t.Fatalf("no database error = %v", err)
	}
	if login.HasOwner || login.PasswordHash != "" || login.Generated || len(login.Sessions) != 0 {
		t.Fatalf("no database login = %+v, want the zero value", login)
	}

	// A database with no owner: no owner, no sessions.
	noOwner := t.TempDir()
	db, err := openTestDB(ctx, filepath.Join(noOwner, "nusashell.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	login, err = storageAt(t, noOwner, nil).CurrentLogin(ctx)
	if err != nil {
		t.Fatalf("no owner error = %v", err)
	}
	if login.HasOwner || login.PasswordHash != "" || login.Generated || len(login.Sessions) != 0 {
		t.Fatalf("no owner login = %+v, want no owner and no sessions", login)
	}

	// An owner with the generated marker and one session row.
	withOwner := t.TempDir()
	db, err = openTestDB(ctx, filepath.Join(withOwner, "nusashell.db"))
	if err != nil {
		t.Fatal(err)
	}
	auth := authTest(db)
	if err := auth.SetOwnerPassword(ctx, "pbkdf2$hash", true); err != nil {
		t.Fatal(err)
	}
	sess, err := valueobject.NewSession("token-hash", "csrf-token", goldenAt, goldenAt, goldenAt.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.ReplaceSessions(ctx, []valueobject.Session{sess}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	login, err = storageAt(t, withOwner, nil).CurrentLogin(ctx)
	if err != nil {
		t.Fatalf("owner error = %v", err)
	}
	if !login.HasOwner || login.PasswordHash != "pbkdf2$hash" || !login.Generated {
		t.Fatalf("owner login = %+v, want the owner with its generated marker", login)
	}
	if len(login.Sessions) != 1 || login.Sessions[0].TokenHash() != "token-hash" {
		t.Fatalf("sessions = %+v, want the one stored row", login.Sessions)
	}

	// A database that does not open: the error names it, the same text
	// the boot apply always reported.
	corrupt := t.TempDir()
	if err := os.WriteFile(filepath.Join(corrupt, "nusashell.db"), []byte("this is not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := storageAt(t, corrupt, nil).CurrentLogin(ctx); err == nil {
		t.Fatal("a corrupt database read as a login")
	} else if !strings.HasPrefix(err.Error(), "cannot open current nusashell.db: ") {
		t.Fatalf("corrupt database error = %q", err)
	}

	// An opener that refuses is reported the same way.
	refused := errors.New("openers are asleep")
	_, err = NewStorage(noOwner, OSFS{}, func(context.Context, string) (*sql.DB, error) { return nil, refused }, authTest, nil).CurrentLogin(ctx)
	if !errors.Is(err, refused) || !strings.HasPrefix(err.Error(), "cannot open current nusashell.db: ") {
		t.Fatalf("refused opener error = %v", err)
	}
}

// failingSessionsAuth answers the owner lookup but fails the session
// list, capturing the handle it was built on.
type failingSessionsAuth struct {
	repoauth.Repository
	db *sql.DB
}

func (a *failingSessionsAuth) Sessions(context.Context) ([]valueobject.Session, error) {
	return nil, errors.New("sessions unreadable")
}

func TestStorageCurrentLoginFailsAndClosesOnAnUnreadableSessionList(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := openTestDB(ctx, filepath.Join(dir, "nusashell.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var held *sql.DB
	s := NewStorage(dir, OSFS{}, openTestDB, func(db *sql.DB) drepo.Auth {
		held = db
		return &failingSessionsAuth{Repository: *repoauth.New(db), db: db}
	}, nil)
	if _, err := s.CurrentLogin(ctx); err == nil || !strings.HasPrefix(err.Error(), "cannot list current sessions: ") {
		t.Fatalf("session list error = %v", err)
	}
	if held == nil {
		t.Fatal("the login reader was never handed a database")
	}
	if err := held.PingContext(ctx); err == nil {
		t.Fatal("the current database stayed open after the session list failed")
	}
}

func TestStorageRestoredLoginMigratesAndCloses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// An older database: only the first ten migrations ever ran on it.
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) < 11 {
		t.Fatalf("migration set has %d files, want more than ten", len(names))
	}
	old := fstest.MapFS{}
	for _, name := range names[:10] {
		body, err := fs.ReadFile(migration.Files, name)
		if err != nil {
			t.Fatal(err)
		}
		old[name] = &fstest.MapFile{Data: body}
	}
	dbPath := filepath.Join(dir, "nusashell.db")
	oldDB, err := store.Open(ctx, dbPath, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := oldDB.Close(); err != nil {
		t.Fatal(err)
	}

	login, err := storageAt(t, dir, nil).RestoredLogin(ctx)
	if err != nil {
		t.Fatalf("restored login error = %v", err)
	}
	restored, ok := login.(*restoredLogin)
	if !ok {
		t.Fatalf("restored login is %T, want the opened database", login)
	}
	var version int
	if err := restored.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != len(names) {
		t.Fatalf("restored user_version = %d, want %d — the database was not migrated forward", version, len(names))
	}
	var table string
	if err := restored.db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='skill_build_outcomes'`).Scan(&table); err != nil {
		t.Fatalf("a table from a later migration is missing: %v", err)
	}
	if err := login.Close(); err != nil {
		t.Fatalf("close error = %v", err)
	}
	if err := restored.db.PingContext(ctx); err == nil {
		t.Fatal("the restored database stayed open after Close")
	}
}

func TestStorageRestoredLoginRefusesADatabaseThatDoesNotOpen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nusashell.db"), []byte("this is not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	login, err := storageAt(t, dir, nil).RestoredLogin(ctx)
	if err == nil {
		_ = login.Close()
		t.Fatal("a corrupt restored database opened")
	}
	if !strings.HasPrefix(err.Error(), "cannot open restored nusashell.db: ") {
		t.Fatalf("restored open error = %q", err)
	}
}
