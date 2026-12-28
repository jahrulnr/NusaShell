package restore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appbackup "github.com/jahrulnr/nusashell/application/backup"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// --- B2b.3 fixtures: real DBs, vault, and domain sources --------------------

// vaultAt opens (creating when absent) the secret store inside dir —
// secrets.db plus its secrets.key, exactly the live layout.
func vaultAt(t *testing.T, dir string) *reposecret.Store {
	t.Helper()
	v, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	return v
}

func seedProject(t *testing.T, repo *repoproject.Repository, id, name string) {
	t.Helper()
	p, err := aggregate.NewProject(id, name, []string{"/work/" + id}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func seedAutomation(t *testing.T, repo *repoautomation.Repository, id, name, prompt string) {
	t.Helper()
	a, err := aggregate.NewAutomation(id, name, prompt, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("", "prov-x", "model-x", ""); err != nil {
		t.Fatal(err)
	}
	sched, err := valueobject.NewCronSchedule("0 9 * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(sched, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), a); err != nil {
		t.Fatal(err)
	}
}

func seedMCP(t *testing.T, repo *repomcpserver.Repository, id, name string, env map[string]string) {
	t.Helper()
	s, err := aggregate.NewMCPServer(id, name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStdio("run-"+name, []string{"--serve"}, env); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), s); err != nil {
		t.Fatal(err)
	}
}

func seedMemory(t *testing.T, repo *repomemory.Repository, id, name, body string) {
	t.Helper()
	m, err := aggregate.NewMemory(id, valueobject.GlobalMemoryScope(), valueobject.LocalMemoryMachine(), enum.MemoryTypeProject,
		name, "desc for "+name, body, enum.MemorySourceOwner, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), m); err != nil {
		t.Fatal(err)
	}
}

// realArchiveFull is realArchiveWithRooms with every domain source
// wired — the scoped categories export their documents, and the MCP
// document resolves env/header values through the install's own vault.
func realArchiveFull(t *testing.T, storage, configPath string, db *sql.DB, secrets *reposecret.Store, cats []valueobject.BackupCategory, password string) []byte {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	rooms := &fakeSnapshotter{ids: []string{"c_alpha", "c_beta", "c_gamma"}}
	src := repobackup.NewSource(repobackup.SourceConfig{
		StorageDir: storage, ConfigPath: configPath, Rooms: rooms,
		Domains: &repobackup.DomainSources{
			Projects:        repoproject.New(db),
			Automations:     repoautomation.New(db),
			MCPServers:      repomcpserver.New(db, secrets),
			ChannelSettings: repochannel.New(db),
			Memories:        repomemory.New(db),
		},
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

// stageExtendIO is stageExtend plus merge-input files under
// extend/input (archive-relative names: "config.json",
// "storage/nusashell.db", "domains/projects.json", ...) and the D9
// consent flag on the marker.
func stageExtendIO(t *testing.T, storage string, payload, input map[string]string, cats []valueobject.BackupCategory, restoreOwner bool) string {
	t.Helper()
	staging := stageExtend(t, storage, payload, cats, nil)
	inRoot := filepath.Join(staging, reporestore.ExtendName, "input")
	for rel, body := range input {
		p := filepath.Join(inRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if restoreOwner {
		m, err := reporestore.ReadPending(storage)
		if err != nil || m == nil {
			t.Fatalf("marker: %v %v", m, err)
		}
		m.RestoreOwnerPassword = true
		if err := reporestore.WritePending(staging, m); err != nil {
			t.Fatal(err)
		}
	}
	return staging
}

// confirmExtend runs Upload+Confirm for the extend mode and waits for
// the confirm job — the same path the page drives.
func confirmExtend(t *testing.T, app *App, archive []byte, cats []valueobject.BackupCategory, restoreOwner bool) Progress {
	t.Helper()
	intake, err := app.Upload(context.Background(), "b.zip", bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if intake.State != StateReady {
		t.Fatalf("intake %s reason %+v", intake.State, intake.Reason)
	}
	if _, err := app.Confirm(context.Background(), ConfirmRequest{
		Mode: "extend", Categories: cats, RestoreOwnerPassword: restoreOwner,
	}); err != nil {
		t.Fatal(err)
	}
	final := waitConfirm(t, app)
	if final.State != "succeeded" {
		t.Fatalf("confirm %s: %s", final.State, final.Error)
	}
	return final
}

// openAppDBCounted wraps the real opener and counts invocations — the
// credentials-only selection must never open the application database.
func openAppDBCounted(counter *int) func(context.Context, string) (*sql.DB, error) {
	return func(ctx context.Context, p string) (*sql.DB, error) {
		*counter = *counter + 1
		return store.Open(ctx, p, migration.Files)
	}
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

// --- tests -------------------------------------------------------------------

// The flagship B2b.3 path: a scoped archive carrying settings, memory,
// and credentials merges its domain documents and vault into private
// working copies, then publishes them through the journal — target-only
// rows, sessions, and the target's vault key all survive.
func TestApplyExtendScopedMergeEndToEnd(t *testing.T) {
	ctx := context.Background()

	// Source install: domain rows of every settings domain, a memory,
	// channel settings, a vault secret, a WhatsApp database, a browser
	// profile, and a distinguishable provider file.
	srcStorage, srcConfig, srcDB := storageTree(t, false, false)
	srcVault := vaultAt(t, srcStorage)
	seedProject(t, repoproject.New(srcDB), "p_src", "source project")
	seedAutomation(t, repoautomation.New(srcDB), "au_src", "src auto", "source prompt")
	seedMCP(t, repomcpserver.New(srcDB, srcVault), "mcp_src", "srcserver", map[string]string{"API_KEY": "src-env-secret"})
	seedMemory(t, repomemory.New(srcDB), "mem_src", "src-memory", "source body")
	if err := repochannel.New(srcDB).Put(ctx, "telegram", json.RawMessage(`{"enabled":true}`)); err != nil {
		t.Fatal(err)
	}
	if err := srcVault.Set(ctx, "misc/shared", "src-vault-secret"); err != nil {
		t.Fatal(err)
	}
	waDB, err := sql.Open("sqlite", filepath.Join(srcStorage, "whatsapp.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := waDB.Exec(`CREATE TABLE wa (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO wa (v) VALUES ('src-wa')`); err != nil {
		t.Fatal(err)
	}
	waDB.Close()
	writeFile(t, filepath.Join(srcStorage, "browser", "default", "Default", "Cookies"), "src-cookie")
	writeFile(t, filepath.Join(srcStorage, "providers", "gw.json"), `{"id":"src-gw"}`)

	archive := realArchiveFull(t, srcStorage, srcConfig, srcDB, srcVault,
		[]valueobject.BackupCategory{valueobject.BackupSettings, valueobject.BackupMemory, valueobject.BackupCredentials}, "")
	srcDB.Close()
	srcVault.Close()

	// Target install: its own domain rows, vault, session, and config —
	// every one must survive the merge.
	tgtStorage, tgtConfig, tgtDB := storageTree(t, false, false)
	tgtVault := vaultAt(t, tgtStorage)
	seedProject(t, repoproject.New(tgtDB), "p_keep", "target project")
	seedMemory(t, repomemory.New(tgtDB), "mem_keep", "keep-memory", "keep body")
	seedMCP(t, repomcpserver.New(tgtDB, tgtVault), "mcp_keep", "keepserver", map[string]string{"KEEP": "target-env"})
	if err := tgtVault.Set(ctx, "misc/keep", "target-vault-secret"); err != nil {
		t.Fatal(err)
	}
	if err := repoauth.New(tgtDB).SaveSession(ctx, mustSession(t, "target-token-hash")); err != nil {
		t.Fatal(err)
	}
	keyBefore, err := os.ReadFile(filepath.Join(tgtStorage, "secrets.key"))
	if err != nil {
		t.Fatal(err)
	}
	tgtDB.Close()
	tgtVault.Close()

	app, rs, _ := newTargetApp(t, tgtStorage, tgtConfig, tgtDB, false)
	prog := confirmExtend(t, app, archive,
		[]valueobject.BackupCategory{valueobject.BackupSettings, valueobject.BackupMemory, valueobject.BackupCredentials}, false)
	if prog.FilesDone != prog.FilesTotal || prog.FilesTotal == 0 {
		t.Fatalf("progress files %d/%d", prog.FilesDone, prog.FilesTotal)
	}
	if rs.calls != 1 {
		t.Fatalf("restarter calls=%d", rs.calls)
	}

	out := ApplyExtend(ctx, applyDepsFor(tgtStorage, tgtConfig, nil))
	if !out.Applied {
		t.Fatalf("apply %+v result %+v", out, out.Result)
	}
	res := out.Result
	if res.State != valueobject.RestoreSucceeded {
		t.Fatalf("result %+v", res)
	}

	// Merged app database: source and target rows of every domain.
	db, err := store.Open(ctx, filepath.Join(tgtStorage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projects, err := repoproject.New(db).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	projectIDs := map[string]bool{}
	for _, p := range projects {
		projectIDs[p.ID()] = true
	}
	if !projectIDs["p_src"] || !projectIDs["p_keep"] {
		t.Fatalf("projects %+v", projectIDs)
	}
	mems, err := repomemory.New(db).ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	memIDs := map[string]bool{}
	for _, m := range mems {
		memIDs[m.ID()] = true
	}
	if !memIDs["mem_src"] || !memIDs["mem_keep"] {
		t.Fatalf("memories %+v", memIDs)
	}
	// The target vault — unchanged key — now opens the merged store:
	// source env values and vault keys merged, target's kept.
	mergedVault, err := reposecret.New(filepath.Join(tgtStorage, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mergedVault.Close()
	for key, want := range map[string]string{
		"misc/shared": "src-vault-secret",
		"misc/keep":   "target-vault-secret",
	} {
		got, err := mergedVault.Get(ctx, key)
		if err != nil || got != want {
			t.Fatalf("vault %s = %q err %v, want %q", key, got, err, want)
		}
	}
	mcpList, err := repomcpserver.New(db, mergedVault).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mcpEnv := map[string]map[string]string{}
	for _, s := range mcpList {
		mcpEnv[s.Name()] = s.Env()
	}
	if mcpEnv["srcserver"]["API_KEY"] != "src-env-secret" {
		t.Fatalf("merged mcp env %+v", mcpEnv)
	}
	if mcpEnv["keepserver"]["KEEP"] != "target-env" {
		t.Fatalf("target mcp env lost: %+v", mcpEnv)
	}
	// Sessions are the target's own — archives never contribute them.
	if _, err := repoauth.New(db).Session(ctx, "target-token-hash"); err != nil {
		t.Fatalf("target session lost: %v", err)
	}

	// Payload files landed; the target's vault key was never replaced.
	for _, p := range []string{
		"providers/gw.json", "whatsapp.db",
		"browser/default/Default/Cookies",
	} {
		if _, err := os.Stat(filepath.Join(tgtStorage, filepath.FromSlash(p))); err != nil {
			t.Fatalf("%s missing: %v", p, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(tgtStorage, "providers", "gw.json")); string(b) != `{"id":"src-gw"}` {
		t.Fatalf("providers payload %q", b)
	}
	keyAfter, _ := os.ReadFile(filepath.Join(tgtStorage, "secrets.key"))
	if !bytes.Equal(keyBefore, keyAfter) {
		t.Fatal("secrets.key was rewritten — target already had one")
	}
	// The WhatsApp store is the archive's snapshot, verbatim.
	waCheck, err := sql.Open("sqlite", filepath.Join(tgtStorage, "whatsapp.db"))
	if err != nil {
		t.Fatal(err)
	}
	var waVal string
	if err := waCheck.QueryRow(`SELECT v FROM wa`).Scan(&waVal); err != nil || waVal != "src-wa" {
		t.Fatalf("whatsapp.db content %q err %v", waVal, err)
	}
	waCheck.Close()

	// Counts carry the domain merge totals beside the item counts.
	for k, want := range map[string]int{
		"projects": 1, "automations": 1, "mcp_servers": 1,
		"channel_settings": 1, "memories": 1,
		"settings": 1, "credentials": 2,
	} {
		if res.Counts[k] != want {
			t.Fatalf("counts[%s]=%d want %d (all %+v)", k, res.Counts[k], want, res.Counts)
		}
	}
	if res.Login != "kept" {
		t.Fatalf("login %q", res.Login)
	}
	// No secret value anywhere in the result record.
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"src-env-secret", "src-vault-secret", "target-vault-secret", "target-env"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("result record leaks %q: %s", secret, raw)
		}
	}
	if _, err := os.Stat(reporestore.Dir(tgtStorage)); !os.IsNotExist(err) {
		t.Fatal("staging should be gone")
	}
}

func mustSession(t *testing.T, tokenHash string) valueobject.Session {
	t.Helper()
	s, err := valueobject.NewSession(tokenHash, "csrf-"+tokenHash, time.Now(), time.Now(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A whole archive restored selectively: memory only pulls the archived
// nusashell.db in as merge input — its other domains never land, and
// the target's own rows all survive inside the published clone.
func TestApplyExtendWholeMemoryOnly(t *testing.T) {
	ctx := context.Background()
	srcStorage, srcConfig, srcDB := storageTree(t, false, false)
	seedProject(t, repoproject.New(srcDB), "p_src", "source project")
	seedMemory(t, repomemory.New(srcDB), "mem_src", "src-memory", "source body")
	archive := realArchive(t, srcStorage, srcConfig, srcDB, allCats(), "")
	srcDB.Close()

	tgtStorage, tgtConfig, tgtDB := storageTree(t, false, false)
	seedProject(t, repoproject.New(tgtDB), "p_keep", "target project")
	seedMemory(t, repomemory.New(tgtDB), "mem_keep", "keep-memory", "keep body")
	if err := repoauth.New(tgtDB).SaveSession(ctx, mustSession(t, "keep-hash")); err != nil {
		t.Fatal(err)
	}
	tgtDB.Close()

	app, _, _ := newTargetApp(t, tgtStorage, tgtConfig, tgtDB, false)
	confirmExtend(t, app, archive, []valueobject.BackupCategory{valueobject.BackupMemory}, false)

	// The staged input holds the private DB copy — never payload.
	staging := reporestore.Dir(tgtStorage)
	if _, err := os.Stat(filepath.Join(staging, reporestore.ExtendName, "input", "storage", "nusashell.db")); err != nil {
		t.Fatalf("input db not staged: %v", err)
	}
	if _, err := os.Stat(filepath.Join(staging, reporestore.ExtendName, "storage", "nusashell.db")); !os.IsNotExist(err) {
		t.Fatal("nusashell.db staged as payload")
	}

	out := ApplyExtend(ctx, applyDepsFor(tgtStorage, tgtConfig, nil))
	if !out.Applied {
		t.Fatalf("apply %+v result %+v", out, out.Result)
	}
	db, err := store.Open(ctx, filepath.Join(tgtStorage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projects, _ := repoproject.New(db).List(ctx)
	for _, p := range projects {
		if p.ID() == "p_src" {
			t.Fatal("unselected settings domain leaked into the merge")
		}
	}
	found := false
	for _, p := range projects {
		found = found || p.ID() == "p_keep"
	}
	if !found {
		t.Fatal("target project lost")
	}
	mems, _ := repomemory.New(db).ListAll(ctx)
	memIDs := map[string]bool{}
	for _, m := range mems {
		memIDs[m.ID()] = true
	}
	if !memIDs["mem_src"] || !memIDs["mem_keep"] {
		t.Fatalf("memories %+v", memIDs)
	}
	if _, err := repoauth.New(db).Session(ctx, "keep-hash"); err != nil {
		t.Fatalf("session lost: %v", err)
	}
	if out.Result.Counts["memories"] != 1 || out.Result.Counts["projects"] != 0 {
		t.Fatalf("counts %+v", out.Result.Counts)
	}
}

// Credentials alone never opens the application database: the vault
// pair is the only work product, and the live app DB stays byte-exact.
func TestApplyExtendCredentialsOnlyNoAppDB(t *testing.T) {
	ctx := context.Background()
	srcStorage, srcConfig, srcDB := storageTree(t, false, false)
	srcVault := vaultAt(t, srcStorage)
	if err := srcVault.Set(ctx, "cred/src", "src-cred-value"); err != nil {
		t.Fatal(err)
	}
	archive := realArchiveFull(t, srcStorage, srcConfig, srcDB, srcVault,
		[]valueobject.BackupCategory{valueobject.BackupCredentials}, "")
	srcDB.Close()
	srcVault.Close()

	tgtStorage, tgtConfig, tgtDB := storageTree(t, false, false)
	tgtVault := vaultAt(t, tgtStorage)
	if err := tgtVault.Set(ctx, "cred/keep", "target-cred-value"); err != nil {
		t.Fatal(err)
	}
	tgtDB.Close()
	dbBefore, err := os.ReadFile(filepath.Join(tgtStorage, "nusashell.db"))
	if err != nil {
		t.Fatal(err)
	}

	app, _, _ := newTargetApp(t, tgtStorage, tgtConfig, tgtDB, false)
	confirmExtend(t, app, archive, []valueobject.BackupCategory{valueobject.BackupCredentials}, false)

	opens := 0
	deps := applyDepsFor(tgtStorage, tgtConfig, nil)
	deps.Storage = reporestore.NewStorage(tgtStorage, deps.FS, openAppDBCounted(&opens),
		func(db *sql.DB) drepo.Auth { return repoauth.New(db) }, nil)
	out := ApplyExtend(ctx, deps)
	if !out.Applied {
		t.Fatalf("apply %+v result %+v", out, out.Result)
	}
	if opens != 0 {
		t.Fatalf("credentials-only extend opened the app db %d times", opens)
	}
	dbAfter, _ := os.ReadFile(filepath.Join(tgtStorage, "nusashell.db"))
	if !bytes.Equal(dbBefore, dbAfter) {
		t.Fatal("nusashell.db changed during credentials-only extend")
	}
	merged, err := reposecret.New(filepath.Join(tgtStorage, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer merged.Close()
	for key, want := range map[string]string{"cred/src": "src-cred-value", "cred/keep": "target-cred-value"} {
		got, err := merged.Get(ctx, key)
		if err != nil || got != want {
			t.Fatalf("vault %s = %q err %v", key, got, err)
		}
	}
	// The result carries no credential material.
	raw, _ := json.Marshal(out.Result)
	if bytes.Contains(raw, []byte("src-cred-value")) || bytes.Contains(raw, []byte("target-cred-value")) {
		t.Fatalf("result leaks credential values: %s", raw)
	}
}

// The D9 opt-in on the extend path: the archive's owner hash is copied
// into the published clone only when the target has none — the target's
// own password always wins, and archive sessions never come along.
func TestApplyExtendD9(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		targetHas bool
		wantLogin string
	}{
		{"target empty restores", false, "restored"},
		{"target owns keeps", true, "kept"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			storage := filepath.Join(tmp, "data")
			if err := os.MkdirAll(storage, 0o700); err != nil {
				t.Fatal(err)
			}
			// Live app db: real, migrated, with a session and — in the
			// "kept" case — its own owner hash.
			liveDB, err := store.Open(ctx, filepath.Join(storage, "nusashell.db"), migration.Files)
			if err != nil {
				t.Fatal(err)
			}
			liveAuth := repoauth.New(liveDB)
			if err := liveAuth.SaveSession(ctx, mustSession(t, "live-hash")); err != nil {
				t.Fatal(err)
			}
			if tc.targetHas {
				if err := liveAuth.SetOwnerPasswordHash(ctx, "target-owner-hash"); err != nil {
					t.Fatal(err)
				}
			}
			liveDB.Close()

			// The archive's private input db: an owner row and a session
			// that must never survive the merge.
			srcDB, err := store.Open(ctx, filepath.Join(tmp, "src-app.db"), migration.Files)
			if err != nil {
				t.Fatal(err)
			}
			srcAuth := repoauth.New(srcDB)
			if err := srcAuth.SetOwnerPasswordHash(ctx, "archive-owner-hash"); err != nil {
				t.Fatal(err)
			}
			if err := srcAuth.SaveSession(ctx, mustSession(t, "archive-hash")); err != nil {
				t.Fatal(err)
			}
			srcDB.Close()
			srcRaw, err := os.ReadFile(filepath.Join(tmp, "src-app.db"))
			if err != nil {
				t.Fatal(err)
			}

			stageExtendIO(t, storage, map[string]string{}, map[string]string{
				"storage/nusashell.db": string(srcRaw),
			}, []valueobject.BackupCategory{valueobject.BackupChats}, true)

			out := ApplyExtend(ctx, applyDepsFor(storage, "", nil))
			if !out.Applied {
				t.Fatalf("apply %+v result %+v", out, out.Result)
			}
			if out.Result.Login != tc.wantLogin {
				t.Fatalf("login %q want %q", out.Result.Login, tc.wantLogin)
			}
			db, err := store.Open(ctx, filepath.Join(storage, "nusashell.db"), migration.Files)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			auth := repoauth.New(db)
			hash, err := auth.OwnerPasswordHash(ctx)
			if tc.targetHas {
				if err != nil || hash != "target-owner-hash" {
					t.Fatalf("target owner not kept: %q %v", hash, err)
				}
			} else {
				if err != nil || hash != "archive-owner-hash" {
					t.Fatalf("archive owner not restored: %q %v", hash, err)
				}
			}
			if _, err := auth.Session(ctx, "live-hash"); err != nil {
				t.Fatalf("live session lost: %v", err)
			}
			if _, err := auth.Session(ctx, "archive-hash"); err == nil {
				t.Fatal("archive session leaked into the result")
			}
		})
	}
}

// Settings restore merges the config document onto the target's own:
// storage.dir and server.* stay the target's, everything else comes
// from the archive — and the previous bytes sit in staging until the
// marker commits.
func TestApplyExtendConfigMerge(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	if err := os.MkdirAll(storage, 0o700); err != nil {
		t.Fatal(err)
	}
	liveDB, err := store.Open(ctx, filepath.Join(storage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	liveDB.Close()
	configPath := filepath.Join(tmp, "config.json")
	targetCfg := `{"storage":{"dir":"` + storage + `"},"server":{"port":1234,"bind":"127.0.0.1"},"boss":{"workspace":"~/boss-ws"}}`
	writeFile(t, configPath, targetCfg)

	archiveCfg := `{"storage":{"dir":"/archive/data"},"server":{"port":9999,"bind":"0.0.0.0"},"boss":{"workspace":"/archive-ws"},"log":{"max_lines":50}}`
	stageExtendIO(t, storage, map[string]string{}, map[string]string{
		"config.json":                   archiveCfg,
		"domains/projects.json":         `{"projects":[]}`,
		"domains/automations.json":      `{"automations":[]}`,
		"domains/mcp_servers.json":      `{"mcp_servers":[]}`,
		"domains/channel_settings.json": `{"channel_settings":[]}`,
	}, []valueobject.BackupCategory{valueobject.BackupSettings}, false)

	out := ApplyExtend(ctx, applyDepsFor(storage, configPath, nil))
	if !out.Applied {
		t.Fatalf("apply %+v result %+v", out, out.Result)
	}
	merged, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(merged, &doc); err != nil {
		t.Fatal(err)
	}
	storageObj := doc["storage"].(map[string]any)
	if storageObj["dir"] != storage {
		t.Fatalf("storage.dir not preserved: %s", merged)
	}
	serverObj := doc["server"].(map[string]any)
	if serverObj["port"] != float64(1234) || serverObj["bind"] != "127.0.0.1" {
		t.Fatalf("server.* not preserved: %s", merged)
	}
	bossObj := doc["boss"].(map[string]any)
	if bossObj["workspace"] != "/archive-ws" {
		t.Fatalf("archive boss.workspace not merged: %s", merged)
	}
	logObj := doc["log"].(map[string]any)
	if logObj["max_lines"] != float64(50) {
		t.Fatalf("archive log.max_lines not merged: %s", merged)
	}
	// The pre-restore dir holds the owner's previous config copy.
	preDir := out.Result.PreRestorePath
	if preDir == "" {
		t.Fatal("no preRestorePath")
	}
	prev, err := os.ReadFile(filepath.Join(preDir, valueobject.PreviousConfigName))
	if err != nil || string(prev) != targetCfg {
		t.Fatalf("preDir config copy: %v %q", err, prev)
	}
	// Marker committed — staging is gone.
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging should be gone")
	}
}

// A merged config the strict contract rejects fails the apply during
// prepare — before a single live item moves — and the install is
// byte-identical afterwards.
func TestApplyExtendBadConfigRefuses(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	if err := os.MkdirAll(filepath.Join(storage, "uploads"), 0o700); err != nil {
		t.Fatal(err)
	}
	liveDB, err := store.Open(ctx, filepath.Join(storage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	liveDB.Close()
	writeFile(t, filepath.Join(storage, "uploads", "keep.txt"), "keep")
	configPath := filepath.Join(tmp, "config.json")
	targetCfg := `{"storage":{"dir":"` + storage + `"}}`
	writeFile(t, configPath, targetCfg)

	// log.max_lines is an int the archive controls — a string fails the
	// strict type check and survives MergeConfig (only storage.dir and
	// server.* come from the target).
	badCfg := `{"storage":{"dir":"/x"},"log":{"max_lines":"fifty"}}`
	stageExtendIO(t, storage, map[string]string{
		"uploads/new.txt": "new",
	}, map[string]string{
		"config.json":                   badCfg,
		"domains/projects.json":         `{"projects":[]}`,
		"domains/automations.json":      `{"automations":[]}`,
		"domains/mcp_servers.json":      `{"mcp_servers":[]}`,
		"domains/channel_settings.json": `{"channel_settings":[]}`,
	}, []valueobject.BackupCategory{valueobject.BackupSettings, valueobject.BackupUploads}, false)

	beforeTree := hashTree(t, storage)
	beforeCfg, _ := os.ReadFile(configPath)
	out := ApplyExtend(ctx, applyDepsFor(storage, configPath, nil))
	if out.Result.State != valueobject.RestoreFailed || !out.RolledBack {
		t.Fatalf("outcome %+v result %+v", out, out.Result)
	}
	afterTree := hashTree(t, storage)
	delete(afterTree, "restore-result.json")
	for rel, sum := range beforeTree {
		if afterTree[rel] != sum {
			t.Fatalf("tree %s changed: %s -> %s", rel, sum, afterTree[rel])
		}
	}
	if len(afterTree) != len(beforeTree) {
		t.Fatal("tree size changed")
	}
	afterCfg, _ := os.ReadFile(configPath)
	if !bytes.Equal(beforeCfg, afterCfg) {
		t.Fatal("config changed")
	}
	// The error never carries the rejected document's content.
	if strings.Contains(out.Result.Error, "fifty") {
		t.Fatalf("error leaks document value: %q", out.Result.Error)
	}
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging should be removed")
	}
}

// Browser profiles whose effective dir resolves outside
// <storage>/browser are outside the storage lease: the profile items
// are skipped and reported by name — never written — while the rest of
// the selection still lands.
func TestApplyExtendBrowserExternalSkip(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "external-browser")
	storage := filepath.Join(tmp, "data")
	if err := os.MkdirAll(storage, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(tmp, "config.json")
	writeFile(t, configPath, `{"storage":{"dir":"`+storage+`"},"browser":{"dir":"`+outside+`"}}`)
	stageExtend(t, storage, map[string]string{
		"browser/profile1/Default/Cookies": "cookie-bytes",
		"browser/profile2/Default/Cookies": "cookie2",
		"uploads/new.txt":                  "up",
	}, []valueobject.BackupCategory{valueobject.BackupCredentials, valueobject.BackupUploads}, nil)

	out := ApplyExtend(ctx, applyDepsFor(storage, configPath, nil))
	if !out.Applied {
		t.Fatalf("apply %+v result %+v", out, out.Result)
	}
	// Both profiles skipped by relative name; the upload still landed.
	wantSkipped := []string{"browser/profile1", "browser/profile2"}
	if len(out.Result.Skipped) != len(wantSkipped) {
		t.Fatalf("skipped %+v", out.Result.Skipped)
	}
	for i, s := range wantSkipped {
		if out.Result.Skipped[i] != s {
			t.Fatalf("skipped[%d]=%q want %q", i, out.Result.Skipped[i], s)
		}
	}
	for _, p := range []string{"browser/profile1", "browser/profile2"} {
		if _, err := os.Stat(filepath.Join(storage, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Fatalf("%s must not be written outside the lease decision", p)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "profile1")); !os.IsNotExist(err) {
		t.Fatal("nothing may be written to the external browser dir")
	}
	if _, err := os.Stat(filepath.Join(storage, "uploads", "new.txt")); err != nil {
		t.Fatalf("non-browser item should land: %v", err)
	}
	// The skipped names carry no file contents.
	raw, _ := json.Marshal(out.Result)
	if bytes.Contains(raw, []byte("cookie-bytes")) {
		t.Fatal("skipped report leaks file content")
	}
}

// With the default browser dir the same profiles land under
// <storage>/browser — the skip is about the effective location, not
// the category.
func TestApplyExtendBrowserDefaultLands(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	if err := os.MkdirAll(storage, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(tmp, "config.json")
	writeFile(t, configPath, `{"storage":{"dir":"`+storage+`"}}`)
	stageExtend(t, storage, map[string]string{
		"browser/profile1/Default/Cookies": "cookie-bytes",
	}, []valueobject.BackupCategory{valueobject.BackupCredentials}, nil)

	out := ApplyExtend(ctx, applyDepsFor(storage, configPath, nil))
	if !out.Applied {
		t.Fatalf("apply %+v result %+v", out, out.Result)
	}
	if len(out.Result.Skipped) != 0 {
		t.Fatalf("skipped %+v", out.Result.Skipped)
	}
	if b, err := os.ReadFile(filepath.Join(storage, "browser", "profile1", "Default", "Cookies")); err != nil || string(b) != "cookie-bytes" {
		t.Fatalf("browser profile not restored: %v %q", err, b)
	}
}

// A replaced database's SQLite sidecars are displaced — journaled,
// moved to the pre-restore dir — before its main file, in fixed order;
// the journal proves the sequence and a crash+Recover replays it back
// byte-identically.
func TestApplyExtendSidecarOrderAndRecover(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	storage := filepath.Join(tmp, "data")
	if err := os.MkdirAll(storage, 0o700); err != nil {
		t.Fatal(err)
	}
	// whatsapp.db is payload — its sidecars are displaced the same way
	// the merged databases' are, and its bytes are never opened.
	writeFile(t, filepath.Join(storage, "whatsapp.db"), "OLD-WA")
	writeFile(t, filepath.Join(storage, "whatsapp.db-wal"), "WAL-BYTES")
	writeFile(t, filepath.Join(storage, "whatsapp.db-shm"), "SHM-BYTES")
	writeFile(t, filepath.Join(storage, "whatsapp.db-journal"), "JRNL-BYTES")
	before := hashTree(t, storage)
	now := fixedNow()
	stageExtend(t, storage, map[string]string{
		"whatsapp.db": "NEW-WA",
	}, []valueobject.BackupCategory{valueobject.BackupCredentials}, nil)

	// Crash after every item ran but before the result record — the
	// journal holds the complete op sequence.
	hook := func(s string) error {
		if s == "result" {
			return ErrSimulatedCrash
		}
		return nil
	}
	ApplyExtend(ctx, extendDepsFor(storage, nil, now, hook))

	staging := reporestore.Dir(storage)
	ops, err := reporestore.JournalRead(reporestore.OSFS{}, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Sidecars displace in deterministic rel order — per database
	// -journal, -shm, -wal — all ahead of the main file's own pair.
	want := []valueobject.RestoreJournalOp{
		{Op: valueobject.RestoreJournalDisplace, Rel: "whatsapp.db-journal"},
		{Op: valueobject.RestoreJournalDisplace, Rel: "whatsapp.db-shm"},
		{Op: valueobject.RestoreJournalDisplace, Rel: "whatsapp.db-wal"},
		{Op: valueobject.RestoreJournalDisplace, Rel: "whatsapp.db"},
		{Op: valueobject.RestoreJournalPlace, Rel: "whatsapp.db", Staged: "storage/whatsapp.db"},
	}
	if len(ops) != len(want) {
		t.Fatalf("journal ops %+v", ops)
	}
	for i, op := range want {
		if ops[i] != op {
			t.Fatalf("op[%d] = %+v want %+v (all %+v)", i, ops[i], op, ops)
		}
	}
	// The new file is live; the sidecars and old db sit in preDir.
	if b, _ := os.ReadFile(filepath.Join(storage, "whatsapp.db")); string(b) != "NEW-WA" {
		t.Fatalf("whatsapp.db %q", b)
	}
	preDir := reporestore.PreRestoreDirName(storage, now)
	for _, rel := range []string{"whatsapp.db", "whatsapp.db-wal", "whatsapp.db-shm", "whatsapp.db-journal"} {
		if _, err := os.Stat(filepath.Join(preDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("preDir %s missing: %v", rel, err)
		}
	}

	// Recover replays the journal backwards — every byte returns.
	out := Recover(ctx, extendDepsFor(storage, nil, now, nil))
	if !out.RolledBack {
		t.Fatalf("recover %+v", out)
	}
	after := hashTree(t, storage)
	delete(after, "restore-result.json")
	for rel, sum := range before {
		if after[rel] != sum {
			t.Fatalf("tree %s changed after recover: %s -> %s", rel, sum, after[rel])
		}
	}
	if len(after) != len(before) {
		t.Fatalf("tree size %d -> %d", len(before), len(after))
	}
	if b, _ := os.ReadFile(filepath.Join(storage, "whatsapp.db-wal")); string(b) != "WAL-BYTES" {
		t.Fatalf("wal sidecar not restored: %q", b)
	}
}
