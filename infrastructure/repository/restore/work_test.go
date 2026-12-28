package reporestore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// appDBOpener is the production OpenAppDB shape: store.Open with the
// embedded migrations.
func appDBOpener(ctx context.Context, path string) (*sql.DB, error) {
	return store.Open(ctx, path, migration.Files)
}

func authFactory(db *sql.DB) drepo.Auth { return repoauth.New(db) }

// openSeedDB opens (and migrates) the app database at path for fixture
// writes, returning the handle the caller closes when done.
func openSeedDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := appDBOpener(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// seedAppDB writes the app database at path through the owning
// repositories and closes it, leaving a clean single file behind.
func seedAppDB(t *testing.T, path string, seed func(t *testing.T, db *sql.DB)) {
	t.Helper()
	db := openSeedDB(t, path)
	seed(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// workLayout is one test's live storage root plus its staging tree.
type workLayout struct {
	live     string // live storage dir
	staging  string // <staging>
	extend   string // <staging>/extend
	inputDir string // <staging>/extend/input
	work     string // <staging>/extend/work
	sel      valueobject.RestoreSelection
}

func newWorkLayout(t *testing.T, sel valueobject.RestoreSelection) workLayout {
	t.Helper()
	dir := t.TempDir()
	l := workLayout{
		live:     filepath.Join(dir, "live"),
		staging:  filepath.Join(dir, "staging"),
		extend:   filepath.Join(dir, "staging", ExtendName),
		inputDir: filepath.Join(dir, "staging", ExtendName, "input"),
		work:     filepath.Join(dir, "staging", ExtendName, "work"),
		sel:      sel,
	}
	for _, d := range []string{l.live, l.inputDir, filepath.Join(l.inputDir, "storage"), filepath.Join(l.inputDir, "domains")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

func (l workLayout) deps() ExtendWorkInput {
	return ExtendWorkInput{
		StorageDir: l.live, StagingDir: l.staging, Selection: l.sel,
		OpenAppDB: appDBOpener, Auth: authFactory,
	}
}

// writeDomainDoc writes one staged domain document the way a scoped
// archive's domains/ entry lands under extend/input/domains/.
func writeDomainDoc(t *testing.T, dir, file string, doc any) {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// scopedDomainDocs writes the five domain documents a scoped archive
// carries; records may be empty lists.
func scopedDomainDocs(t *testing.T, inputDomains string, projects, automations, mcp, channels, memories any) {
	t.Helper()
	writeDomainDoc(t, inputDomains, domainDocProjects, map[string]any{"projects": projects})
	writeDomainDoc(t, inputDomains, domainDocAutomations, map[string]any{"automations": automations})
	writeDomainDoc(t, inputDomains, domainDocMCPServers, map[string]any{"mcp_servers": mcp})
	writeDomainDoc(t, inputDomains, domainDocChannelSettings, map[string]any{"channel_settings": channels})
	writeDomainDoc(t, inputDomains, domainDocMemories, map[string]any{"memories": memories})
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s missing: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should not exist (err %v)", path, err)
	}
}

// openWorkDB opens a finished work product read-only for assertions.
func openWorkDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := store.OpenReadOnly(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// TestPrepareExtendWorkScopedSettingsMemory covers the scoped path:
// valid domain documents merge into a private clone of the live app
// database while unrelated live rows survive untouched.
func TestPrepareExtendWorkScopedSettingsMemory(t *testing.T) {
	ctx := context.Background()
	l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
		valueobject.BackupSettings: true, valueobject.BackupMemory: true,
	}})

	// Live install: an app database holding unrelated rows plus a
	// session sentinel.
	liveDBPath := filepath.Join(l.live, "nusashell.db")
	seedAppDB(t, liveDBPath, func(t *testing.T, db *sql.DB) {
		mustProject(t, repoproject.New(db), "p_live", "live project", false)
		mustMemory(t, repomemory.New(db), "mem_live", "global", "", "live-memory", "live desc", "live body")
		if _, err := db.ExecContext(ctx, `INSERT INTO sessions (token_hash, csrf_token, created_at, last_seen_at, expires_at)
			VALUES ('live-session', 'csrf', 1, 1, 4102444800)`); err != nil {
			t.Fatal(err)
		}
	})
	liveHash := fileSHA(t, liveDBPath)

	// Staged scoped archive documents.
	created := time.Date(2024, 3, 1, 10, 0, 0, 0, time.UTC)
	scopedDomainDocs(t, filepath.Join(l.inputDir, "domains"),
		[]valueobject.ExportedProject{{
			ID: "p_arc", Name: "archive project", Folders: []string{"/arc"},
			Instructions: "arc instructions", CreatedAt: created, UpdatedAt: created,
		}},
		[]any{},
		[]valueobject.ExportedMCPServer{{
			ID: "mcp_arc", Name: "arcserver", Transport: "stdio", Command: "arc-cmd",
			Enabled: true, EnvKeys: []string{"ARC_KEY"},
			CreatedAt: created, UpdatedAt: created,
		}},
		[]valueobject.ExportedChannelSettings{{Channel: "telegram", Document: json.RawMessage(`{"enabled":true}`)}},
		[]valueobject.ExportedMemory{{
			ID: "mem_arc", Scope: "global", Type: "project", Name: "arc-memory",
			Description: "arc desc", Body: "arc body", Source: "owner", Status: "active",
			CreatedAt: created, UpdatedAt: created,
		}},
	)
	if err := os.WriteFile(filepath.Join(l.inputDir, "config.json"), []byte(`{"server":{"port":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := PrepareExtendWork(ctx, l.deps())
	if err != nil {
		t.Fatal(err)
	}
	if out.AppDB != filepath.Join("work", "nusashell.db") {
		t.Fatalf("AppDB = %q", out.AppDB)
	}
	if out.SecretsDB != "" || out.SecretsKey != "" {
		t.Fatalf("unexpected vault outputs: %+v", out)
	}
	wantCounts := map[string]int{
		"projects": 1, "automations": 0, "mcp_servers": 1, "channel_settings": 1, "memories": 1,
	}
	for k, want := range wantCounts {
		if out.Counts[k] != want {
			t.Fatalf("counts[%q] = %d want %d (all %v)", k, out.Counts[k], want, out.Counts)
		}
	}

	// The published clone holds archive and live rows together.
	workDB := openWorkDB(t, filepath.Join(l.extend, out.AppDB))
	defer workDB.Close()
	if _, err := repoproject.New(workDB).Get(ctx, "p_arc"); err != nil {
		t.Fatalf("archive project missing from work db: %v", err)
	}
	if _, err := repoproject.New(workDB).Get(ctx, "p_live"); err != nil {
		t.Fatalf("live project lost in work db: %v", err)
	}
	if _, err := repomemory.New(workDB).Get(ctx, "mem_arc"); err != nil {
		t.Fatalf("archive memory missing: %v", err)
	}
	if _, err := repomemory.New(workDB).Get(ctx, "mem_live"); err != nil {
		t.Fatalf("live memory lost: %v", err)
	}
	if n := countRows(t, workDB, `SELECT COUNT(*) FROM sessions WHERE token_hash = 'live-session'`); n != 1 {
		t.Fatalf("live session sentinel = %d, want 1", n)
	}
	// The live database file itself was never opened for writing.
	if got := fileSHA(t, liveDBPath); got != liveHash {
		t.Fatal("live nusashell.db changed during preparation")
	}
	mustNotExist(t, filepath.Join(l.work, "vault"))
}

// TestPrepareExtendWorkFreshInstall: with no live app database the
// working database starts empty and the merge still produces a
// publishable file.
func TestPrepareExtendWorkFreshInstall(t *testing.T) {
	ctx := context.Background()
	l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
		valueobject.BackupMemory: true,
	}})
	srcPath := filepath.Join(l.inputDir, "storage", "nusashell.db")
	seedAppDB(t, srcPath, func(t *testing.T, db *sql.DB) {
		mustMemory(t, repomemory.New(db), "mem_fresh", "global", "", "fresh-memory", "d", "b")
	})
	// No live nusashell.db at all.
	out, err := PrepareExtendWork(ctx, l.deps())
	if err != nil {
		t.Fatal(err)
	}
	if out.AppDB == "" {
		t.Fatal("fresh install produced no app database output")
	}
	workDB := openWorkDB(t, filepath.Join(l.extend, out.AppDB))
	defer workDB.Close()
	if _, err := repomemory.New(workDB).Get(ctx, "mem_fresh"); err != nil {
		t.Fatalf("archive memory missing from fresh work db: %v", err)
	}
}

// TestPrepareExtendWorkWholeMemoryOnly: a whole archive's database is
// the memory source even though settings is not selected — and nothing
// else leaks out of it.
func TestPrepareExtendWorkWholeMemoryOnly(t *testing.T) {
	ctx := context.Background()
	l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
		valueobject.BackupMemory: true,
	}})

	// The staged whole-archive database: memories plus content the
	// selection does not own — a project, an owner row, sessions.
	srcPath := filepath.Join(l.inputDir, "storage", "nusashell.db")
	seedAppDB(t, srcPath, func(t *testing.T, db *sql.DB) {
		mustMemory(t, repomemory.New(db), "mem_whole", "global", "", "whole-memory", "desc", "body")
		mustProject(t, repoproject.New(db), "p_whole", "whole project", false)
		auth := repoauth.New(db)
		if err := auth.SetOwnerPassword(ctx, "src-owner-hash", true); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO sessions (token_hash, csrf_token, created_at, last_seen_at, expires_at)
			VALUES ('src-session', 'csrf', 1, 1, 4102444800)`); err != nil {
			t.Fatal(err)
		}
	})

	liveDBPath := filepath.Join(l.live, "nusashell.db")
	seedAppDB(t, liveDBPath, func(t *testing.T, db *sql.DB) {
		mustProject(t, repoproject.New(db), "p_target", "target project", false)
	})

	out, err := PrepareExtendWork(ctx, l.deps())
	if err != nil {
		t.Fatal(err)
	}
	if out.AppDB == "" {
		t.Fatal("memory selection produced no app database output")
	}
	if out.Counts["memories"] != 1 || out.Counts["projects"] != 0 {
		t.Fatalf("counts = %v; want only the memory merged", out.Counts)
	}
	if out.Login != "" {
		t.Fatalf("Login = %q; no opt-in means no login decision", out.Login)
	}

	workDB := openWorkDB(t, filepath.Join(l.extend, out.AppDB))
	defer workDB.Close()
	if _, err := repomemory.New(workDB).Get(ctx, "mem_whole"); err != nil {
		t.Fatalf("whole-archive memory missing: %v", err)
	}
	// Settings was not selected: the archive's project stays behind.
	if _, err := repoproject.New(workDB).Get(ctx, "p_whole"); err == nil {
		t.Fatal("unselected settings content leaked into the work db")
	}
	if _, err := repoproject.New(workDB).Get(ctx, "p_target"); err != nil {
		t.Fatalf("target project lost: %v", err)
	}
	// The archive's owner row and sessions never cross — not even
	// implicitly, with no opt-in.
	auth := repoauth.New(workDB)
	if _, err := auth.OwnerPasswordHash(ctx); err == nil {
		t.Fatal("archive owner password reached the work db without opt-in")
	}
	if n := countRows(t, workDB, `SELECT COUNT(*) FROM sessions`); n != 0 {
		t.Fatalf("archive sessions reached the work db: %d rows", n)
	}
}

// TestPrepareExtendWorkOwnerPassword covers D9: explicit opt-in only,
// target password always wins, archive sessions never copied.
func TestPrepareExtendWorkOwnerPassword(t *testing.T) {
	ctx := context.Background()

	stagedSourceWithOwner := func(t *testing.T, l workLayout, hash string, generated bool, sessions int) {
		t.Helper()
		srcPath := filepath.Join(l.inputDir, "storage", "nusashell.db")
		seedAppDB(t, srcPath, func(t *testing.T, db *sql.DB) {
			mustMemory(t, repomemory.New(db), "mem_d9", "global", "", "d9-memory", "d", "b")
			if err := repoauth.New(db).SetOwnerPassword(ctx, hash, generated); err != nil {
				t.Fatal(err)
			}
			for i := range sessions {
				if _, err := db.ExecContext(ctx, `INSERT INTO sessions (token_hash, csrf_token, created_at, last_seen_at, expires_at)
					VALUES (?, 'csrf', 1, 1, 4102444800)`, "src-sess-"+string(rune('a'+i))); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	sel := valueobject.RestoreSelection{
		Categories:           map[valueobject.BackupCategory]bool{valueobject.BackupMemory: true},
		RestoreOwnerPassword: true,
	}

	t.Run("restored when target has none", func(t *testing.T) {
		l := newWorkLayout(t, sel)
		stagedSourceWithOwner(t, l, "src-hash", true, 2)
		seedAppDB(t, filepath.Join(l.live, "nusashell.db"), func(t *testing.T, db *sql.DB) {
			if _, err := db.ExecContext(ctx, `INSERT INTO sessions (token_hash, csrf_token, created_at, last_seen_at, expires_at)
				VALUES ('tgt-sess', 'csrf', 1, 1, 4102444800)`); err != nil {
				t.Fatal(err)
			}
		})
		out, err := PrepareExtendWork(ctx, l.deps())
		if err != nil {
			t.Fatal(err)
		}
		if out.Login != "restored" {
			t.Fatalf("Login = %q, want restored", out.Login)
		}
		workDB := openWorkDB(t, filepath.Join(l.extend, out.AppDB))
		defer workDB.Close()
		hash, err := repoauth.New(workDB).OwnerPasswordHash(ctx)
		if err != nil || hash != "src-hash" {
			t.Fatalf("work owner hash = %q err %v", hash, err)
		}
		if gen, err := repoauth.New(workDB).OwnerPasswordGenerated(ctx); err != nil || !gen {
			t.Fatalf("work owner generated = %v err %v", gen, err)
		}
		// Target sessions survive; archive sessions do not.
		if n := countRows(t, workDB, `SELECT COUNT(*) FROM sessions WHERE token_hash = 'tgt-sess'`); n != 1 {
			t.Fatalf("target session = %d, want 1", n)
		}
		if n := countRows(t, workDB, `SELECT COUNT(*) FROM sessions WHERE token_hash LIKE 'src-sess-%'`); n != 0 {
			t.Fatalf("archive sessions leaked: %d", n)
		}
	})

	t.Run("kept when target gained a password", func(t *testing.T) {
		l := newWorkLayout(t, sel)
		stagedSourceWithOwner(t, l, "src-hash", true, 0)
		seedAppDB(t, filepath.Join(l.live, "nusashell.db"), func(t *testing.T, db *sql.DB) {
			if err := repoauth.New(db).SetOwnerPassword(ctx, "tgt-hash", false); err != nil {
				t.Fatal(err)
			}
		})
		out, err := PrepareExtendWork(ctx, l.deps())
		if err != nil {
			t.Fatal(err)
		}
		if out.Login != "kept" {
			t.Fatalf("Login = %q, want kept", out.Login)
		}
		workDB := openWorkDB(t, filepath.Join(l.extend, out.AppDB))
		defer workDB.Close()
		if hash, err := repoauth.New(workDB).OwnerPasswordHash(ctx); err != nil || hash != "tgt-hash" {
			t.Fatalf("work owner hash = %q err %v; target password must win", hash, err)
		}
	})

	t.Run("fails when the archive has no owner row", func(t *testing.T) {
		l := newWorkLayout(t, sel)
		srcPath := filepath.Join(l.inputDir, "storage", "nusashell.db")
		seedAppDB(t, srcPath, func(t *testing.T, db *sql.DB) {
			mustMemory(t, repomemory.New(db), "mem_d9", "global", "", "d9", "d", "b")
		})
		seedAppDB(t, filepath.Join(l.live, "nusashell.db"), func(t *testing.T, db *sql.DB) {})
		if _, err := PrepareExtendWork(ctx, l.deps()); err == nil {
			t.Fatal("opt-in with no archive owner row should fail safely")
		}
	})

	t.Run("fails when the archive has no database at all", func(t *testing.T) {
		l := newWorkLayout(t, sel)
		seedAppDB(t, filepath.Join(l.live, "nusashell.db"), func(t *testing.T, db *sql.DB) {})
		if _, err := PrepareExtendWork(ctx, l.deps()); err == nil {
			t.Fatal("opt-in without a staged source database should fail safely")
		}
	})

	t.Run("nil auth fails only for the opt-in", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupMemory: true,
		}})
		srcPath := filepath.Join(l.inputDir, "storage", "nusashell.db")
		seedAppDB(t, srcPath, func(t *testing.T, db *sql.DB) {
			mustMemory(t, repomemory.New(db), "mem_x", "global", "", "m", "d", "b")
		})
		seedAppDB(t, filepath.Join(l.live, "nusashell.db"), func(t *testing.T, db *sql.DB) {})
		in := l.deps()
		in.Auth = nil
		if _, err := PrepareExtendWork(ctx, in); err != nil {
			t.Fatalf("ordinary merge must not need auth: %v", err)
		}
		inOptIn := l.deps()
		inOptIn.Auth = nil
		inOptIn.Selection.RestoreOwnerPassword = true
		if _, err := PrepareExtendWork(ctx, inOptIn); err == nil {
			t.Fatal("opt-in without auth should fail")
		}
	})
}

// TestPrepareExtendWorkCredentialsOnly: credentials selection merges the
// vault pair and touches nothing else — the app database is never even
// opened.
func TestPrepareExtendWorkCredentialsOnly(t *testing.T) {
	ctx := context.Background()
	l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
		valueobject.BackupCredentials: true,
	}})

	// Live install: app database with a marker row, vault with its own key.
	liveDBPath := filepath.Join(l.live, "nusashell.db")
	seedAppDB(t, liveDBPath, func(t *testing.T, db *sql.DB) {
		mustProject(t, repoproject.New(db), "p_marker", "marker", false)
	})
	liveDBHash := fileSHA(t, liveDBPath)
	liveVault, err := reposecret.New(filepath.Join(l.live, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := liveVault.Set(ctx, "shared", "live-value"); err != nil {
		t.Fatal(err)
	}
	if err := liveVault.Set(ctx, "live-only", "keep-me"); err != nil {
		t.Fatal(err)
	}
	liveVault.Close()
	liveVaultHash := fileSHA(t, filepath.Join(l.live, "secrets.db"))
	liveKeyHash := fileSHA(t, filepath.Join(l.live, "secrets.key"))

	// Staged archive vault pair plus file payload the work phase ignores.
	srcVault, err := reposecret.New(filepath.Join(l.inputDir, "storage", "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := srcVault.Set(ctx, "shared", "archive-value"); err != nil {
		t.Fatal(err)
	}
	if err := srcVault.Set(ctx, "archive-only", "from-archive"); err != nil {
		t.Fatal(err)
	}
	if err := srcVault.Close(); err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(l.inputDir, "storage", "secrets.key"))
	if err := os.MkdirAll(filepath.Join(l.extend, "storage", "browser", "profile"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.extend, "storage", "browser", "profile", "Cookies"), []byte("cookies"), 0o600); err != nil {
		t.Fatal(err)
	}

	calls := 0
	in := l.deps()
	in.OpenAppDB = func(ctx context.Context, path string) (*sql.DB, error) {
		calls++
		return appDBOpener(ctx, path)
	}
	out, err := PrepareExtendWork(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("credentials-only selection opened the app database %d times", calls)
	}
	if out.AppDB != "" {
		t.Fatalf("AppDB = %q; credentials-only must not touch the app db", out.AppDB)
	}
	if out.Login != "" {
		t.Fatalf("Login = %q; no db work means no login decision", out.Login)
	}
	if out.SecretsDB != filepath.Join("work", "vault", "secrets.db") {
		t.Fatalf("SecretsDB = %q", out.SecretsDB)
	}
	// The target already had a key: only the database publishes.
	if out.SecretsKey != "" {
		t.Fatalf("SecretsKey = %q; target key already exists", out.SecretsKey)
	}

	// The work vault opens under the target's key and holds the merge:
	// archive wins on the shared name, target-only keys survive.
	workVault, err := reposecret.New(filepath.Join(l.extend, out.SecretsDB))
	if err != nil {
		t.Fatal(err)
	}
	defer workVault.Close()
	if v, err := workVault.Get(ctx, "shared"); err != nil || v != "archive-value" {
		t.Fatalf("merged shared = %q err %v; archive must win", v, err)
	}
	if v, err := workVault.Get(ctx, "live-only"); err != nil || v != "keep-me" {
		t.Fatalf("target-only key lost: %q err %v", v, err)
	}
	if v, err := workVault.Get(ctx, "archive-only"); err != nil || v != "from-archive" {
		t.Fatalf("archive key missing: %q err %v", v, err)
	}

	// Live files are byte-identical.
	if got := fileSHA(t, liveDBPath); got != liveDBHash {
		t.Fatal("live nusashell.db changed")
	}
	if got := fileSHA(t, filepath.Join(l.live, "secrets.db")); got != liveVaultHash {
		t.Fatal("live secrets.db changed")
	}
	if got := fileSHA(t, filepath.Join(l.live, "secrets.key")); got != liveKeyHash {
		t.Fatal("live secrets.key changed")
	}
}

// TestPrepareExtendWorkCredentialsEmptyAndUnused: a credentials
// selection with nothing to merge is a no-op, and a scoped
// settings+credentials merge whose document carries no values never
// publishes a vault.
func TestPrepareExtendWorkCredentialsEmptyAndUnused(t *testing.T) {
	ctx := context.Background()

	t.Run("empty archive pair absent", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupCredentials: true,
		}})
		out, err := PrepareExtendWork(ctx, l.deps())
		if err != nil {
			t.Fatal(err)
		}
		if out.SecretsDB != "" || out.SecretsKey != "" || out.AppDB != "" {
			t.Fatalf("empty credentials selection produced outputs: %+v", out)
		}
		mustNotExist(t, filepath.Join(l.work, "vault"))
	})

	t.Run("scoped doc without values opens no vault", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupSettings: true, valueobject.BackupCredentials: true,
		}})
		seedAppDB(t, filepath.Join(l.live, "nusashell.db"), func(t *testing.T, db *sql.DB) {})
		created := time.Now()
		scopedDomainDocs(t, filepath.Join(l.inputDir, "domains"),
			[]any{}, []any{},
			[]valueobject.ExportedMCPServer{{
				ID: "mcp_k", Name: "keysonly", Transport: "stdio", Command: "cmd",
				Enabled: true, EnvKeys: []string{"A"}, HeaderKeys: []string{"X"},
				CreatedAt: created, UpdatedAt: created,
			}},
			[]any{}, []any{},
		)
		out, err := PrepareExtendWork(ctx, l.deps())
		if err != nil {
			t.Fatal(err)
		}
		if out.Counts["mcp_servers"] != 1 {
			t.Fatalf("mcp merge count = %v", out.Counts)
		}
		if out.SecretsDB != "" || out.SecretsKey != "" {
			t.Fatalf("vault published without any credential content: %+v", out)
		}
		mustNotExist(t, filepath.Join(l.work, "vault"))
	})

	t.Run("scoped doc with values and no target key publishes both", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupSettings: true, valueobject.BackupCredentials: true,
		}})
		seedAppDB(t, filepath.Join(l.live, "nusashell.db"), func(t *testing.T, db *sql.DB) {})
		created := time.Now()
		scopedDomainDocs(t, filepath.Join(l.inputDir, "domains"),
			[]any{}, []any{},
			[]valueobject.ExportedMCPServer{{
				ID: "mcp_v", Name: "valuesrv", Transport: "stdio", Command: "cmd",
				Enabled: true, Env: map[string]string{"TOKEN": "doc-value"},
				CreatedAt: created, UpdatedAt: created,
			}},
			[]any{}, []any{},
		)
		out, err := PrepareExtendWork(ctx, l.deps())
		if err != nil {
			t.Fatal(err)
		}
		if out.SecretsDB == "" || out.SecretsKey == "" {
			t.Fatalf("new vault with values must publish db and key: %+v", out)
		}
		workVault, err := reposecret.New(filepath.Join(l.extend, out.SecretsDB))
		if err != nil {
			t.Fatal(err)
		}
		defer workVault.Close()
		// The document value lands under the owning repository's key.
		if v, err := workVault.Get(ctx, "mcp/mcp_v"); err != nil || !json.Valid([]byte(v)) {
			t.Fatalf("mcp values not persisted: %q err %v", v, err)
		}
	})
}

// TestPrepareExtendWorkFileOnly: a chats-only selection never opens a
// database at all — the opener may even be nil.
func TestPrepareExtendWorkFileOnly(t *testing.T) {
	ctx := context.Background()
	l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
		valueobject.BackupChats: true,
	}})
	// Staged payload the work phase does not read.
	if err := os.MkdirAll(filepath.Join(l.extend, "storage", "conversations", "c1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.extend, "storage", "conversations", "c1", "meta.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := l.deps()
	in.OpenAppDB = nil
	in.Auth = nil
	out, err := PrepareExtendWork(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if out.AppDB != "" || out.SecretsDB != "" || out.SecretsKey != "" || out.Login != "" {
		t.Fatalf("file-only selection produced db outputs: %+v", out)
	}
	if len(out.Counts) != 0 {
		t.Fatalf("file-only counts = %v", out.Counts)
	}
}

// TestPrepareExtendWorkFailuresLeaveLiveUntouched: corrupt, partial,
// and unsafe inputs fail without modifying the live tree.
func TestPrepareExtendWorkFailuresLeaveLiveUntouched(t *testing.T) {
	ctx := context.Background()

	t.Run("live db symlink refused", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupSettings: true,
		}})
		real := filepath.Join(l.live, "real.db")
		seedAppDB(t, real, func(t *testing.T, db *sql.DB) {})
		if err := os.Symlink(real, filepath.Join(l.live, "nusashell.db")); err != nil {
			t.Fatal(err)
		}
		if _, err := PrepareExtendWork(ctx, l.deps()); err == nil {
			t.Fatal("symlinked live db should be refused")
		}
		mustNotExist(t, filepath.Join(l.work, "nusashell.db"))
	})

	t.Run("orphan wal without db refused", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupSettings: true,
		}})
		if err := os.WriteFile(filepath.Join(l.live, "nusashell.db-wal"), []byte("wal"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := PrepareExtendWork(ctx, l.deps()); err == nil {
			t.Fatal("orphaned wal sidecar should be refused")
		}
	})

	t.Run("live vault db without key refused", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupCredentials: true,
		}})
		// A live vault database whose key is gone.
		vault, err := reposecret.New(filepath.Join(l.live, "secrets.db"))
		if err != nil {
			t.Fatal(err)
		}
		vault.Close()
		if err := os.Remove(filepath.Join(l.live, "secrets.key")); err != nil {
			t.Fatal(err)
		}
		liveHash := fileSHA(t, filepath.Join(l.live, "secrets.db"))
		// Staged pair makes the vault work necessary.
		srcVault, err := reposecret.New(filepath.Join(l.inputDir, "storage", "secrets.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := srcVault.Set(ctx, "k", "v"); err != nil {
			t.Fatal(err)
		}
		srcVault.Close()
		if _, err := PrepareExtendWork(ctx, l.deps()); err == nil {
			t.Fatal("vault db without key should fail safely")
		}
		if got := fileSHA(t, filepath.Join(l.live, "secrets.db")); got != liveHash {
			t.Fatal("live secrets.db changed on failure")
		}
		mustNotExist(t, filepath.Join(l.live, "secrets.key"))
	})

	t.Run("incomplete source pair refused", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupCredentials: true,
		}})
		if err := os.WriteFile(filepath.Join(l.inputDir, "storage", "secrets.db"), []byte("not-a-db"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := PrepareExtendWork(ctx, l.deps()); err == nil {
			t.Fatal("lone secrets.db should fail")
		}
	})

	t.Run("corrupt source vault row fails before publish", func(t *testing.T) {
		l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupCredentials: true,
		}})
		// Live vault with its own key.
		liveVault, err := reposecret.New(filepath.Join(l.live, "secrets.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := liveVault.Set(ctx, "live", "v"); err != nil {
			t.Fatal(err)
		}
		liveVault.Close()
		liveHash := fileSHA(t, filepath.Join(l.live, "secrets.db"))
		// Source vault whose row cannot be opened under its key.
		srcVault, err := reposecret.New(filepath.Join(l.inputDir, "storage", "secrets.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := srcVault.Set(ctx, "k", "v"); err != nil {
			t.Fatal(err)
		}
		srcVault.Close()
		// Corrupt one sealed row directly.
		db, err := sql.Open("sqlite", filepath.Join(l.inputDir, "storage", "secrets.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE secrets SET value = 'corrupt' WHERE key = 'k'`); err != nil {
			t.Fatal(err)
		}
		db.Close()
		if _, err := PrepareExtendWork(ctx, l.deps()); err == nil {
			t.Fatal("corrupt source row should fail the merge")
		}
		if got := fileSHA(t, filepath.Join(l.live, "secrets.db")); got != liveHash {
			t.Fatal("live secrets.db changed on failure")
		}
	})
}

// TestPrepareExtendWorkNewVaultKey: with no live key at all, a needed
// vault publishes both files; the key is generated inside work/, never
// beside the live database.
func TestPrepareExtendWorkNewVaultKey(t *testing.T) {
	ctx := context.Background()
	l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
		valueobject.BackupCredentials: true,
	}})
	srcVault, err := reposecret.New(filepath.Join(l.inputDir, "storage", "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := srcVault.Set(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	srcVault.Close()

	out, err := PrepareExtendWork(ctx, l.deps())
	if err != nil {
		t.Fatal(err)
	}
	if out.SecretsDB == "" || out.SecretsKey == "" {
		t.Fatalf("new vault must publish db and key: %+v", out)
	}
	mustNotExist(t, filepath.Join(l.live, "secrets.key"))
	mustNotExist(t, filepath.Join(l.live, "secrets.db"))
	// The pair reopens together under the generated key.
	workVault, err := reposecret.New(filepath.Join(l.extend, out.SecretsDB))
	if err != nil {
		t.Fatal(err)
	}
	defer workVault.Close()
	if v, err := workVault.Get(ctx, "k"); err != nil || v != "v" {
		t.Fatalf("merged value = %q err %v", v, err)
	}
}

// TestPrepareExtendWorkLiveWALCopied: committed rows living only in the
// live WAL still reach the work clone — the private copy carries the
// db+wal pair, never the shm.
func TestPrepareExtendWorkLiveWALCopied(t *testing.T) {
	ctx := context.Background()
	l := newWorkLayout(t, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
		valueobject.BackupMemory: true,
	}})

	liveDBPath := filepath.Join(l.live, "nusashell.db")
	// Keep the seed connection open: the committed memory lives only in
	// the WAL, so a clone that skipped the sidecar would lose it.
	db, err := appDBOpener(ctx, liveDBPath)
	if err != nil {
		t.Fatal(err)
	}
	mustMemory(t, repomemory.New(db), "mem_wal", "global", "", "wal-memory", "d", "b")
	if _, err := os.Stat(liveDBPath + "-wal"); err != nil {
		t.Fatalf("expected a live wal sidecar: %v", err)
	}

	srcPath := filepath.Join(l.inputDir, "storage", "nusashell.db")
	seedAppDB(t, srcPath, func(t *testing.T, db *sql.DB) {
		mustMemory(t, repomemory.New(db), "mem_src", "global", "", "src", "d", "b")
	})

	out, err := PrepareExtendWork(ctx, l.deps())
	if err != nil {
		t.Fatal(err)
	}
	workDB := openWorkDB(t, filepath.Join(l.extend, out.AppDB))
	defer workDB.Close()
	if _, err := repomemory.New(workDB).Get(ctx, "mem_wal"); err != nil {
		t.Fatalf("wal-resident memory missing from work clone: %v", err)
	}
	// The live sidecars were copied, never moved or deleted.
	if _, err := os.Stat(liveDBPath + "-wal"); err != nil {
		t.Fatalf("live wal disturbed: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestExtendEntriesRouting: the shared routing/validation half —
// payload vs input destinations per selection, including the
// settings-tagged database exception and unselected ignores.
func TestExtendEntriesRouting(t *testing.T) {
	entries := []valueobject.BackupFile{
		{Name: "storage/conversations/c1/meta.json", Category: valueobject.BackupChats, Size: 1, SHA256: "aa"},
		{Name: "storage/providers/gw.json", Category: valueobject.BackupSettings, Size: 1, SHA256: "aa"},
		{Name: "storage/agents/a1/agent.json", Category: valueobject.BackupSettings, Size: 1, SHA256: "aa"},
		{Name: "storage/nusashell.db", Category: valueobject.BackupSettings, Size: 1, SHA256: "aa"},
		{Name: "storage/secrets.db", Category: valueobject.BackupCredentials, Size: 1, SHA256: "aa"},
		{Name: "storage/secrets.key", Category: valueobject.BackupCredentials, Size: 1, SHA256: "aa"},
		{Name: "storage/whatsapp.db", Category: valueobject.BackupCredentials, Size: 1, SHA256: "aa"},
		{Name: "storage/browser/profile/Cookies", Category: valueobject.BackupCredentials, Size: 1, SHA256: "aa"},
		{Name: "storage/logs/app.log", Category: valueobject.BackupLogs, Size: 1, SHA256: "aa"},
		{Name: "config.json", Category: valueobject.BackupSettings, Size: 1, SHA256: "aa"},
		{Name: "domains/projects.json", Category: valueobject.BackupSettings, Size: 1, SHA256: "aa"},
		{Name: "domains/memories.json", Category: valueobject.BackupMemory, Size: 1, SHA256: "aa"},
	}
	names := func(list []valueobject.BackupFile) []string {
		var out []string
		for _, f := range list {
			out = append(out, f.Name)
		}
		return out
	}
	eq := func(got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("entries = %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("entries = %v, want %v", got, want)
			}
		}
	}

	t.Run("chats only stages payload and nothing else", func(t *testing.T) {
		got, err := ExtendEntries(entries, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupChats: true,
		}})
		if err != nil {
			t.Fatal(err)
		}
		eq(names(got), "storage/conversations/c1/meta.json")
	})

	t.Run("memory selects the settings-tagged db", func(t *testing.T) {
		got, err := ExtendEntries(entries, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupMemory: true,
		}})
		if err != nil {
			t.Fatal(err)
		}
		eq(names(got), "storage/nusashell.db", "domains/memories.json")
	})

	t.Run("opt-in alone selects the db", func(t *testing.T) {
		got, err := ExtendEntries(entries, valueobject.RestoreSelection{
			Categories:           map[valueobject.BackupCategory]bool{valueobject.BackupChats: true},
			RestoreOwnerPassword: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		eq(names(got), "storage/conversations/c1/meta.json", "storage/nusashell.db")
	})

	t.Run("credentials split input from payload", func(t *testing.T) {
		got, err := ExtendEntries(entries, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupCredentials: true,
		}})
		if err != nil {
			t.Fatal(err)
		}
		eq(names(got), "storage/secrets.db", "storage/secrets.key", "storage/whatsapp.db", "storage/browser/profile/Cookies")
	})

	t.Run("settings selects docs config trees and db", func(t *testing.T) {
		got, err := ExtendEntries(entries, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupSettings: true,
		}})
		if err != nil {
			t.Fatal(err)
		}
		eq(names(got),
			"storage/providers/gw.json", "storage/agents/a1/agent.json", "storage/nusashell.db",
			"config.json", "domains/projects.json")
	})

	t.Run("unknown selected entry fails", func(t *testing.T) {
		withUnknown := append(append([]valueobject.BackupFile{}, entries...), valueobject.BackupFile{
			Name: "domains/unknown.json", Category: valueobject.BackupSettings, Size: 1, SHA256: "aa",
		})
		if _, err := ExtendEntries(withUnknown, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupSettings: true,
		}}); err == nil {
			t.Fatal("undefined domains/ entry should fail when settings selected")
		}
	})

	t.Run("mistagged staged entry fails", func(t *testing.T) {
		bad := append([]valueobject.BackupFile{}, entries...)
		bad = append(bad, valueobject.BackupFile{
			Name: "storage/nusashell.db-wal", Category: valueobject.BackupSettings, Size: 1, SHA256: "aa",
		})
		if _, err := ExtendEntries(bad, valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
			valueobject.BackupSettings: true,
		}}); err == nil {
			t.Fatal("descendant under a single-file root should fail")
		}
	})
}

// TestStageArchiveCategoriesInputs verifies the on-disk layout: payload
// under extend/storage, inputs under extend/input with archive-relative
// names.
func TestStageArchiveCategoriesInputs(t *testing.T) {
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")

	body := func(s string) []byte { return []byte(s) }
	arc := &fakeArchive{
		entries: map[string][]byte{
			"storage/conversations/c1/meta.json": body("meta"),
			"storage/providers/gw.json":          body("{}"),
			"storage/nusashell.db":               body("DB"),
			"storage/secrets.db":                 body("SDB"),
			"storage/secrets.key":                body("SKEY"),
			"storage/whatsapp.db":                body("WADB"),
			"storage/browser/p/Cookies":          body("ck"),
			"config.json":                        body("{}"),
			"domains/projects.json":              body("{}"),
			"domains/memories.json":              body("{}"),
		},
		cats: map[string]valueobject.BackupCategory{
			"storage/conversations/c1/meta.json": valueobject.BackupChats,
			"storage/providers/gw.json":          valueobject.BackupSettings,
			"storage/nusashell.db":               valueobject.BackupSettings,
			"storage/secrets.db":                 valueobject.BackupCredentials,
			"storage/secrets.key":                valueobject.BackupCredentials,
			"storage/whatsapp.db":                valueobject.BackupCredentials,
			"storage/browser/p/Cookies":          valueobject.BackupCredentials,
			"config.json":                        valueobject.BackupSettings,
			"domains/projects.json":              valueobject.BackupSettings,
			"domains/memories.json":              valueobject.BackupMemory,
		},
	}

	sel := valueobject.RestoreSelection{Categories: map[valueobject.BackupCategory]bool{
		valueobject.BackupSettings: true, valueobject.BackupMemory: true,
		valueobject.BackupCredentials: true, valueobject.BackupChats: true,
	}}
	if err := StageArchiveCategories(arc, staging, sel, OSFS{}, nil); err != nil {
		t.Fatal(err)
	}
	extend := filepath.Join(staging, ExtendName)
	for _, p := range []string{
		"storage/conversations/c1/meta.json",
		"storage/providers/gw.json",
		"storage/whatsapp.db",
		"storage/browser/p/Cookies",
		"input/config.json",
		"input/domains/projects.json",
		"input/domains/memories.json",
		"input/storage/nusashell.db",
		"input/storage/secrets.db",
		"input/storage/secrets.key",
	} {
		mustExist(t, filepath.Join(extend, filepath.FromSlash(p)))
	}
	// Nothing leaked across the payload/input boundary.
	mustNotExist(t, filepath.Join(extend, "storage", "nusashell.db"))
	mustNotExist(t, filepath.Join(extend, "storage", "secrets.db"))
	mustNotExist(t, filepath.Join(extend, "storage", "secrets.key"))
	mustNotExist(t, filepath.Join(extend, "storage", "config.json"))
	mustNotExist(t, filepath.Join(extend, "input", "storage", "whatsapp.db"))
}
