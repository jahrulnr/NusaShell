package repobackup

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repostore "github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

var allCats = []valueobject.BackupCategory{
	valueobject.BackupSettings, valueobject.BackupChats, valueobject.BackupMemory,
	valueobject.BackupUploads, valueobject.BackupCredentials, valueobject.BackupLogs,
}

// testLayout is a populated storage.dir plus the out-of-tree config file.
type testLayout struct {
	storage string
	config  string
	rooms   *repoconversation.ConversationRepository
	appDB   *sql.DB
	secrets *reposecret.Store
	ctx     context.Context
	source  *Source
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTestLayout(t *testing.T) *testLayout {
	t.Helper()
	ctx := context.Background()
	storage := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, configPath, `{"storage":{"dir":"data"}}`)

	// One file tree per directory unit, plus a browser profile holding
	// content and every kind of debris the skip rules name.
	for path, body := range map[string]string{
		"providers/p_openrouter.json":                           `{"id":"openrouter"}`,
		"agents/a_claude.json":                                  `{"id":"claude"}`,
		"uploads/u_1/blob.bin":                                  "blob",
		"picks/p_1/pick.json":                                   `{"id":"p_1"}`,
		"logs/app-2025.jsonl":                                   "{}\n",
		"recordings/rec_1.wav":                                  "RIFF",
		"browser/default/Default/Preferences":                   "prefs",
		"browser/default/Default/Cookies":                       "cookies",
		"browser/default/Default/Login Data":                    "logins",
		"browser/default/Default/Service Worker/Database/x":     "swdb",
		"browser/default/Default/Cache/data_0":                  "cache",
		"browser/default/Default/Code Cache/data_0":             "cache",
		"browser/default/Default/GPUCache/data_0":               "cache",
		"browser/default/Default/Service Worker/CacheStorage/x": "cache",
		"browser/default/SingletonLock":                         "lock",
		"browser/default/SingletonSocket":                       "sock",
		"browser/default/SingletonCookie":                       "cookie",
		"browser/default/Default/LOCK":                          "lock",
		"browser/default/Default/Preferences.tmp":               "tmp",
		"browser/default/Default/Network/Cookies":               "netcookies",
	} {
		writeFile(t, filepath.Join(storage, filepath.FromSlash(path)), body)
	}

	// The databases: the app DB through its real opener and the real
	// migration set (the domain repos need its full schema), secrets
	// through the real store, whatsapp as a plain SQLite file.
	appDB, err := repostore.Open(ctx, filepath.Join(storage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := reposecret.New(filepath.Join(storage, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	waDB, err := sql.Open("sqlite", filepath.Join(storage, "whatsapp.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := waDB.Exec(`CREATE TABLE msgs (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if err := waDB.Close(); err != nil {
		t.Fatal(err)
	}

	// One conversation room through the store's own write paths.
	rooms := repoconversation.NewConversationRepository(filepath.Join(storage, "conversations"))
	conv, err := aggregate.NewConversation("c_room1")
	if err != nil {
		t.Fatal(err)
	}
	if err := rooms.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	msg, err := entity.NewMessage(enum.RoleUser, "hello backup")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rooms.AppendMessage(ctx, "c_room1", msg); err != nil {
		t.Fatal(err)
	}

	return &testLayout{
		storage: storage, config: configPath, rooms: rooms,
		appDB: appDB, secrets: secrets, ctx: ctx,
		source: NewSource(SourceConfig{
			StorageDir: storage, ConfigPath: configPath, Rooms: rooms,
			Domains: &DomainSources{
				Projects:        repoproject.New(appDB),
				Automations:     repoautomation.New(appDB),
				MCPServers:      repomcpserver.New(appDB, secrets),
				ChannelSettings: repochannel.New(appDB),
				Memories:        repomemory.New(appDB),
			},
		}),
	}
}

func (l *testLayout) close() {
	l.appDB.Close()
	l.secrets.Close()
}

func sel(cats []valueobject.BackupCategory, whole bool) drepo.BackupSelection {
	return drepo.BackupSelection{Categories: cats, Whole: whole}
}

func unitIDs(units []drepo.BackupUnit) []string {
	ids := make([]string, len(units))
	for i, u := range units {
		ids[i] = u.ID
	}
	return ids
}

func findUnit(units []drepo.BackupUnit, id string) *drepo.BackupUnit {
	for i := range units {
		if units[i].ID == id {
			return &units[i]
		}
	}
	return nil
}

func discardAdd(_ valueobject.BackupCategory, _ string, r io.Reader) error {
	_, err := io.Copy(io.Discard, r)
	return err
}

func TestSourceUnitsPerCategory(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()

	cases := []struct {
		cats  []valueobject.BackupCategory
		whole bool
		want  []string
	}{
		{[]valueobject.BackupCategory{valueobject.BackupSettings}, false,
			[]string{"config", "tree:providers", "tree:agents",
				"domain:projects", "domain:automations", "domain:mcp_servers", "domain:channel_settings"}},
		{[]valueobject.BackupCategory{valueobject.BackupSettings}, true,
			[]string{"config", "tree:providers", "tree:agents", "db:nusashell.db"}},
		{[]valueobject.BackupCategory{valueobject.BackupChats}, false,
			[]string{"room:c_room1"}},
		{[]valueobject.BackupCategory{valueobject.BackupMemory}, false,
			[]string{"domain:memories"}},
		{[]valueobject.BackupCategory{valueobject.BackupMemory}, true, nil},
		{[]valueobject.BackupCategory{valueobject.BackupUploads}, false,
			[]string{"tree:uploads", "tree:picks"}},
		{[]valueobject.BackupCategory{valueobject.BackupCredentials}, false,
			[]string{"db:secrets.db", "file:secrets.key", "db:whatsapp.db", "tree:browser"}},
		{[]valueobject.BackupCategory{valueobject.BackupLogs}, false,
			[]string{"tree:logs", "tree:recordings"}},
		{allCats, false,
			[]string{"config", "tree:providers", "tree:agents",
				"domain:projects", "domain:automations", "domain:mcp_servers:secrets", "domain:channel_settings",
				"room:c_room1", "domain:memories",
				"tree:uploads", "tree:picks", "db:secrets.db", "file:secrets.key",
				"db:whatsapp.db", "tree:browser", "tree:logs", "tree:recordings"}},
		{allCats, true,
			[]string{"config", "tree:providers", "tree:agents", "db:nusashell.db",
				"room:c_room1", "tree:uploads", "tree:picks", "db:secrets.db",
				"file:secrets.key", "db:whatsapp.db", "tree:browser",
				"tree:logs", "tree:recordings"}},
	}
	for _, tc := range cases {
		units, err := l.source.Units(l.ctx, sel(tc.cats, tc.whole))
		if err != nil {
			t.Fatalf("Units(%v, %v): %v", tc.cats, tc.whole, err)
		}
		got := unitIDs(units)
		if tc.want == nil {
			if len(got) != 0 {
				t.Fatalf("Units(%v, %v) = %v, want empty", tc.cats, tc.whole, got)
			}
			continue
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("Units(%v, %v) =\n %v\nwant\n %v", tc.cats, tc.whole, got, tc.want)
		}
		for _, u := range units {
			if u.Size < 0 || u.Label == "" {
				t.Fatalf("unit %+v lacks size/label", u)
			}
		}
	}
	// A partial selection never carries the whole application database.
	for _, cats := range [][]valueobject.BackupCategory{
		{valueobject.BackupSettings, valueobject.BackupChats},
		{valueobject.BackupUploads, valueobject.BackupCredentials, valueobject.BackupLogs},
	} {
		units, err := l.source.Units(l.ctx, sel(cats, false))
		if err != nil {
			t.Fatal(err)
		}
		if findUnit(units, "db:nusashell.db") != nil {
			t.Fatalf("partial selection %v listed nusashell.db", cats)
		}
	}
}

func TestSourceUnitsMissingAndSymlinks(t *testing.T) {
	ctx := context.Background()
	storage := t.TempDir()
	// Only uploads exists; a symlink inside it is never content, and a
	// symlinked tree root is not a directory the backup follows.
	writeFile(t, filepath.Join(storage, "uploads", "real.txt"), "data")
	if err := os.Symlink("real.txt", filepath.Join(storage, "uploads", "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(storage, "uploads"), filepath.Join(storage, "logs")); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []string{"", filepath.Join(t.TempDir(), "absent.json")} {
		src := NewSource(SourceConfig{
			StorageDir: storage, ConfigPath: cfg,
			Rooms: repoconversation.NewConversationRepository(filepath.Join(storage, "conversations")),
		})
		units, err := src.Units(ctx, sel(allCats, true))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := unitIDs(units), []string{"tree:uploads"}; !slices.Equal(got, want) {
			t.Fatalf("Units(config %q) = %v, want %v", cfg, got, want)
		}
	}
}

// snapshotAll drives every unit of a whole backup through the real
// archive and returns the zip bytes, per-unit info, and the manifest.
func snapshotAll(t *testing.T, src *Source, ctx context.Context) ([]byte, []drepo.BackupUnitInfo, valueobject.BackupManifest) {
	t.Helper()
	var buf bytes.Buffer
	arch := NewArchive(&buf)
	units, err := src.Units(ctx, sel(allCats, true))
	if err != nil {
		t.Fatal(err)
	}
	var infos []drepo.BackupUnitInfo
	for _, u := range units {
		info, err := src.Snapshot(ctx, u, arch.Add)
		if err != nil {
			t.Fatalf("Snapshot(%s): %v", u.ID, err)
		}
		infos = append(infos, info)
	}
	manifest, err := arch.Finish(valueobject.BackupManifest{
		AppVersion: "test", MigrationNumber: 1, CreatedAt: time.Now(),
		Categories: allCats,
	})
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), infos, manifest
}

func TestSourceSnapshotArchive(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()

	zipBytes, infos, manifest := snapshotAll(t, l.source, l.ctx)

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[f.Name] = f
	}
	if last := zr.File[len(zr.File)-1]; last.Name != "manifest.json" {
		t.Fatalf("last entry = %q", last.Name)
	}

	// Every settled entry name is present with its category recorded.
	wantEntries := map[string]valueobject.BackupCategory{
		"config.json":                                               valueobject.BackupSettings,
		"storage/providers/p_openrouter.json":                       valueobject.BackupSettings,
		"storage/agents/a_claude.json":                              valueobject.BackupSettings,
		"storage/nusashell.db":                                      valueobject.BackupSettings,
		"storage/conversations/c_room1/meta.json":                   valueobject.BackupChats,
		"storage/conversations/c_room1/active.jsonl":                valueobject.BackupChats,
		"storage/uploads/u_1/blob.bin":                              valueobject.BackupUploads,
		"storage/picks/p_1/pick.json":                               valueobject.BackupUploads,
		"storage/secrets.db":                                        valueobject.BackupCredentials,
		"storage/secrets.key":                                       valueobject.BackupCredentials,
		"storage/whatsapp.db":                                       valueobject.BackupCredentials,
		"storage/browser/default/Default/Cookies":                   valueobject.BackupCredentials,
		"storage/browser/default/Default/Preferences":               valueobject.BackupCredentials,
		"storage/browser/default/Default/Login Data":                valueobject.BackupCredentials,
		"storage/browser/default/Default/Service Worker/Database/x": valueobject.BackupCredentials,
		"storage/logs/app-2025.jsonl":                               valueobject.BackupLogs,
		"storage/recordings/rec_1.wav":                              valueobject.BackupLogs,
	}
	catByName := map[string]valueobject.BackupCategory{}
	for _, f := range manifest.Files {
		catByName[f.Name] = f.Category
	}
	for name, cat := range wantEntries {
		if _, ok := entries[name]; !ok {
			t.Fatalf("entry %q missing from archive", name)
		}
		if catByName[name] != cat {
			t.Fatalf("manifest category for %q = %q, want %q", name, catByName[name], cat)
		}
	}
	// Browser debris and the uploads symlink never reach the archive.
	for _, name := range []string{
		"storage/browser/default/Default/Cache/data_0",
		"storage/browser/default/Default/Code Cache/data_0",
		"storage/browser/default/Default/GPUCache/data_0",
		"storage/browser/default/Default/Service Worker/CacheStorage/x",
		"storage/browser/default/SingletonLock",
		"storage/browser/default/SingletonSocket",
		"storage/browser/default/SingletonCookie",
		"storage/browser/default/Default/LOCK",
		"storage/browser/default/Default/Preferences.tmp",
	} {
		if _, ok := entries[name]; ok {
			t.Fatalf("debris entry %q reached the archive", name)
		}
	}
	// Content round-trips byte-for-byte.
	rc, err := entries["storage/uploads/u_1/blob.bin"].Open()
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(body) != "blob" {
		t.Fatalf("blob content = %q, %v", body, err)
	}

	// The room copy loads through a real repository.
	extract := t.TempDir()
	for name, f := range entries {
		if !strings.HasPrefix(name, "storage/conversations/") {
			continue
		}
		dst := filepath.Join(extract, filepath.FromSlash(strings.TrimPrefix(name, "storage/")))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := repoconversation.NewConversationRepository(filepath.Join(extract, "conversations")).Load(l.ctx, "c_room1")
	if err != nil {
		t.Fatalf("snapshot room Load: %v", err)
	}
	if n := len(loaded.Messages()); n != 1 || loaded.Messages()[0].Content() != "hello backup" {
		t.Fatalf("snapshot room messages = %+v", loaded.Messages())
	}

	// The database entries open as SQLite and pass integrity_check.
	for _, name := range []string{"storage/nusashell.db", "storage/secrets.db", "storage/whatsapp.db"} {
		f := entries[name]
		if f == nil {
			t.Fatalf("entry %q missing", name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(t.TempDir(), filepath.Base(name))
		if err := os.WriteFile(dbPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		var integrity string
		qerr := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity)
		db.Close()
		if qerr != nil || integrity != "ok" {
			t.Fatalf("%s integrity_check = %q, %v", name, integrity, qerr)
		}
	}
	// No owner row was ever set: every unit reports false.
	for _, info := range infos {
		if info.HasOwnerPassword {
			t.Fatal("HasOwnerPassword true without an owner row")
		}
	}
}

func TestSourceHasOwnerPassword(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()

	units, err := l.source.Units(l.ctx, sel([]valueobject.BackupCategory{valueobject.BackupSettings}, true))
	if err != nil {
		t.Fatal(err)
	}
	dbUnit := findUnit(units, "db:nusashell.db")
	if dbUnit == nil {
		t.Fatal("nusashell.db unit missing")
	}

	snap := func() (drepo.BackupUnitInfo, []string) {
		var names []string
		info, err := l.source.Snapshot(l.ctx, *dbUnit, func(cat valueobject.BackupCategory, name string, r io.Reader) error {
			names = append(names, name)
			return discardAdd(cat, name, r)
		})
		if err != nil {
			t.Fatal(err)
		}
		return info, names
	}

	info, _ := snap()
	if info.HasOwnerPassword {
		t.Fatal("owner password reported before any owner row exists")
	}

	// Set the owner through the real auth repository, then snapshot again.
	const hash = "scrypt$deadbeef$deadbeef"
	if err := repoauth.New(l.appDB).SetOwnerPasswordHash(l.ctx, hash); err != nil {
		t.Fatal(err)
	}
	info, names := snap()
	if !info.HasOwnerPassword {
		t.Fatal("owner row present but HasOwnerPassword false")
	}
	// The unit info is a bare bool and the only entry is the database
	// itself — the hash is never copied into manifest-bound data.
	if len(names) != 1 || names[0] != "storage/nusashell.db" {
		t.Fatalf("snapshot entries = %v", names)
	}
	for _, n := range names {
		if strings.Contains(n, hash) {
			t.Fatal("password hash leaked into an entry name")
		}
	}
}

func TestSourceSnapshotUnitGone(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	ctx := l.ctx

	// A room deleted between Units and Snapshot.
	units, err := l.source.Units(ctx, sel([]valueobject.BackupCategory{valueobject.BackupChats}, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.rooms.Delete(ctx, "c_room1"); err != nil {
		t.Fatal(err)
	}
	_, err = l.source.Snapshot(ctx, units[0], discardAdd)
	if !errors.Is(err, drepo.ErrBackupUnitGone) {
		t.Fatalf("deleted room snapshot = %v, want ErrBackupUnitGone", err)
	}

	// A plain file deleted between Units and Snapshot.
	units, err = l.source.Units(ctx, sel([]valueobject.BackupCategory{valueobject.BackupCredentials}, false))
	if err != nil {
		t.Fatal(err)
	}
	keyUnit := findUnit(units, "file:secrets.key")
	if keyUnit == nil {
		t.Fatal("secrets.key unit missing")
	}
	if err := os.Remove(filepath.Join(l.storage, "secrets.key")); err != nil {
		t.Fatal(err)
	}
	_, err = l.source.Snapshot(ctx, *keyUnit, discardAdd)
	if !errors.Is(err, drepo.ErrBackupUnitGone) {
		t.Fatalf("deleted file snapshot = %v, want ErrBackupUnitGone", err)
	}

	// A tree deleted between Units and Snapshot.
	units, err = l.source.Units(ctx, sel([]valueobject.BackupCategory{valueobject.BackupUploads}, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(l.storage, "uploads")); err != nil {
		t.Fatal(err)
	}
	_, err = l.source.Snapshot(ctx, units[0], discardAdd)
	if !errors.Is(err, drepo.ErrBackupUnitGone) {
		t.Fatalf("deleted tree snapshot = %v, want ErrBackupUnitGone", err)
	}
}

func TestSourceOptionalAbsent(t *testing.T) {
	ctx := context.Background()
	storage := t.TempDir()
	// Nothing optional exists: no trees, no databases, no config, no
	// rooms repo — Units answers empty lists, not errors.
	src := NewSource(SourceConfig{
		StorageDir: storage,
		Rooms:      repoconversation.NewConversationRepository(filepath.Join(storage, "conversations")),
	})
	for _, cats := range [][]valueobject.BackupCategory{allCats, {valueobject.BackupCredentials}} {
		units, err := src.Units(ctx, sel(cats, true))
		if err != nil {
			t.Fatalf("Units(%v): %v", cats, err)
		}
		if len(units) != 0 {
			t.Fatalf("Units(%v) on empty storage = %v", cats, unitIDs(units))
		}
	}
	// whatsapp.db absent inside an otherwise populated credentials set
	// contributes no unit and no error.
	writeFile(t, filepath.Join(storage, "secrets.db"), "x")
	writeFile(t, filepath.Join(storage, "secrets.key"), "k")
	units, err := src.Units(ctx, sel([]valueobject.BackupCategory{valueobject.BackupCredentials}, false))
	if err != nil {
		t.Fatal(err)
	}
	if got := unitIDs(units); !slices.Equal(got, []string{"db:secrets.db", "file:secrets.key"}) {
		t.Fatalf("credentials units = %v", got)
	}
}

func TestSourceMigrationNumber(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	// The mechanism: the adapter answers the database's own user_version,
	// which store.Open leaves at the migration count.
	got, err := l.source.MigrationNumber(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			want++
		}
	}
	if got != want {
		t.Fatalf("MigrationNumber = %d, migration FS holds %d files", got, want)
	}
	// A storage dir without the app database reports the missing file.
	empty := NewSource(SourceConfig{StorageDir: t.TempDir()})
	if _, err := empty.MigrationNumber(l.ctx); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("MigrationNumber on missing db = %v", err)
	}
}

func TestSourceSnapshotWorkingDirCleanup(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	leftover := func() []string {
		matches, _ := filepath.Glob(filepath.Join(tmp, "nusashell-backup-*"))
		return matches
	}

	units, err := l.source.Units(l.ctx, sel([]valueobject.BackupCategory{valueobject.BackupCredentials}, false))
	if err != nil {
		t.Fatal(err)
	}
	dbUnit := findUnit(units, "db:whatsapp.db")
	if dbUnit == nil {
		t.Fatal("whatsapp.db unit missing")
	}

	// Success leaves nothing.
	if _, err := l.source.Snapshot(l.ctx, *dbUnit, discardAdd); err != nil {
		t.Fatal(err)
	}
	if n := len(leftover()); n != 0 {
		t.Fatalf("%d working dirs left after success", n)
	}

	// An add failure leaves nothing.
	boom := errors.New("archive refused")
	if _, err := l.source.Snapshot(l.ctx, *dbUnit, func(valueobject.BackupCategory, string, io.Reader) error {
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("Snapshot with failing add = %v", err)
	}
	if n := len(leftover()); n != 0 {
		t.Fatalf("%d working dirs left after add error", n)
	}

	// A canceled context leaves nothing — the room path allocates its
	// working dir before the store lock check runs.
	roomUnits, err := l.source.Units(l.ctx, sel([]valueobject.BackupCategory{valueobject.BackupChats}, false))
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(l.ctx)
	cancel()
	if _, err := l.source.Snapshot(canceled, roomUnits[0], discardAdd); err == nil {
		t.Fatal("Snapshot on canceled ctx succeeded")
	}
	if n := len(leftover()); n != 0 {
		t.Fatalf("%d working dirs left after ctx cancel", n)
	}
}

// A whole backup driven end-to-end while rooms and the app database are
// written concurrently: every snapshot must still produce loadable,
// integrity-clean content.
func TestSourceSnapshotConcurrent(t *testing.T) {
	l := newTestLayout(t)
	defer l.close()
	ctx := l.ctx

	// A probe table the writer goroutine fills for the whole test.
	if _, err := l.appDB.Exec(`CREATE TABLE IF NOT EXISTS backup_probe (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var roomWrites, dbWrites atomic.Int64
	var writers sync.WaitGroup
	writers.Add(2)
	go func() {
		defer writers.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			m, err := entity.NewMessage(enum.RoleUser, "live-"+strconv.Itoa(i))
			if err != nil {
				return
			}
			if _, err := l.rooms.AppendMessage(ctx, "c_room1", m); err == nil {
				roomWrites.Add(1)
			}
		}
	}()
	go func() {
		defer writers.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := l.appDB.Exec(`INSERT INTO backup_probe (v) VALUES ('x')`); err == nil {
				dbWrites.Add(1)
			}
		}
	}()
	defer func() {
		close(stop)
		writers.Wait()
		if roomWrites.Load() == 0 || dbWrites.Load() == 0 {
			t.Errorf("writers committed room=%d db=%d — concurrency premise untested", roomWrites.Load(), dbWrites.Load())
		}
	}()

	zipBytes, _, _ := snapshotAll(t, l.source, ctx)

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[f.Name] = f
	}

	// Every room entry extracts and the room loads.
	extract := t.TempDir()
	for name, f := range entries {
		if !strings.HasPrefix(name, "storage/conversations/") {
			continue
		}
		dst := filepath.Join(extract, filepath.FromSlash(strings.TrimPrefix(name, "storage/")))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := repoconversation.NewConversationRepository(filepath.Join(extract, "conversations")).Load(ctx, "c_room1")
	if err != nil {
		t.Fatalf("concurrent snapshot room Load: %v", err)
	}
	if len(loaded.Messages()) < 1 {
		t.Fatal("concurrent snapshot room is empty")
	}

	// The app database entry passes integrity_check.
	f := entries["storage/nusashell.db"]
	if f == nil {
		t.Fatal("nusashell.db entry missing")
	}
	rc, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "nusashell.db")
	if err := os.WriteFile(dbPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var integrity string
	qerr := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity)
	db.Close()
	if qerr != nil || integrity != "ok" {
		t.Fatalf("nusashell.db integrity_check = %q, %v", integrity, qerr)
	}
}

// TestSourceBrowserDirOutsideStorage covers SourceConfig.BrowserDir: a
// profiles root outside storage.dir is still archived under
// storage/browser/..., the in-storage browser/ tree is ignored, and the
// extended cache-dir skip list applies.
func TestSourceBrowserDirOutsideStorage(t *testing.T) {
	storage := t.TempDir()
	browserRoot := t.TempDir()
	for path, body := range map[string]string{
		"default/Default/Preferences":                           "prefs",
		"default/Default/Cookies":                               "cookies",
		"default/Default/DawnGraphiteCache/x":                   "cache",
		"default/Default/DawnWebGPUCache/x":                     "cache",
		"default/Default/GPUPersistentCache/GPUCache/x":         "cache",
		"default/Default/component_crx_cache/x":                 "cache",
		"default/Default/extensions_crx_cache/x":                "cache",
		"default/Default/AutofillAiModelCache/x":                "cache",
		"default/Default/optimization_guide_hint_cache_store/x": "cache",
	} {
		writeFile(t, filepath.Join(browserRoot, filepath.FromSlash(path)), body)
	}
	// A decoy tree inside storage.dir must not be picked up.
	writeFile(t, filepath.Join(storage, "browser", "decoy", "Default", "Cookies"), "decoy")

	src := NewSource(SourceConfig{StorageDir: storage, BrowserDir: browserRoot})
	units, err := src.Units(context.Background(), sel([]valueobject.BackupCategory{valueobject.BackupCredentials}, false))
	if err != nil {
		t.Fatal(err)
	}
	var browser *drepo.BackupUnit
	for i := range units {
		if units[i].ID == "tree:browser" {
			browser = &units[i]
		}
	}
	if browser == nil {
		t.Fatalf("no browser unit in %+v", units)
	}
	// Size counts kept files only: Preferences + Cookies.
	if browser.Size != int64(len("prefs")+len("cookies")) {
		t.Fatalf("browser size = %d", browser.Size)
	}

	var entries []string
	_, err = src.Snapshot(context.Background(), *browser, func(_ valueobject.BackupCategory, name string, r io.Reader) error {
		entries = append(entries, name)
		_, err := io.Copy(io.Discard, r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"storage/browser/default/Default/Cookies",
		"storage/browser/default/Default/Preferences",
	}
	if len(entries) != len(want) {
		t.Fatalf("entries = %v", entries)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Fatalf("entries = %v", entries)
		}
	}
}
