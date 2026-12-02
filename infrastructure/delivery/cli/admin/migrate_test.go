package admin

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appmigration "github.com/jahrulnr/nusashell/application/migration"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	repobrowserlogin "github.com/jahrulnr/nusashell/infrastructure/repository/browserlogin"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/control"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation"
	migrationtarget "github.com/jahrulnr/nusashell/infrastructure/repository/migration/target"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
)

type migrationFixture struct {
	base          string
	home          string
	source        string
	target        string
	workspaceRoot string
	configPath    string
}

func newMigrationFixture(t *testing.T) migrationFixture {
	t.Helper()
	base, err := os.MkdirTemp("/var/tmp", "bl34-cli-")
	if err != nil {
		t.Skipf("certified /var/tmp is unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	fixture := migrationFixture{
		base: base, home: filepath.Join(base, "home"), source: filepath.Join(base, "source"),
		target: filepath.Join(base, "target"), workspaceRoot: filepath.Join(base, "home", "nusashell", "workspace"),
		configPath: filepath.Join(base, "config.json"),
	}
	for _, dir := range []string{fixture.home, fixture.source} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", fixture.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fixture.home, ".config"))
	t.Setenv("CONFIG_PATH", fixture.configPath)
	t.Setenv("NUSASHELL_ADDR", "127.0.0.1:0")
	writeMigrationSourceDB(t, fixture.source)
	configRaw := fmt.Sprintf(`{"storage":{"dir":%q},"boss":{"workspace":%q}}`, filepath.ToSlash(fixture.target), filepath.ToSlash(fixture.workspaceRoot))
	if err := os.WriteFile(fixture.configPath, []byte(configRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func writeMigrationSourceDB(t *testing.T, root string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	script := `
PRAGMA user_version=14;
CREATE TABLE settings(key TEXT PRIMARY KEY,value TEXT NOT NULL,updated_at INTEGER NOT NULL);
CREATE TABLE agents(id TEXT PRIMARY KEY,name TEXT NOT NULL DEFAULT '',slug TEXT NOT NULL DEFAULT '',description TEXT NOT NULL DEFAULT '',command TEXT NOT NULL DEFAULT '',args_json TEXT NOT NULL DEFAULT '[]',env_enc TEXT NOT NULL DEFAULT '',cwd TEXT NOT NULL DEFAULT '',icon TEXT NOT NULL DEFAULT '',color TEXT NOT NULL DEFAULT '',enabled INTEGER NOT NULL DEFAULT 1,auto_start INTEGER NOT NULL DEFAULT 0,approval_policy TEXT NOT NULL DEFAULT 'ask',default_model TEXT NOT NULL DEFAULT '',models_json TEXT NOT NULL DEFAULT '[]',config_options_json TEXT NOT NULL DEFAULT '[]',capabilities_json TEXT NOT NULL DEFAULT '{}',auth_methods_json TEXT NOT NULL DEFAULT '[]',status TEXT NOT NULL DEFAULT 'unknown',last_error TEXT NOT NULL DEFAULT '',last_probe_at INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE mcp_servers(id TEXT PRIMARY KEY,name TEXT NOT NULL DEFAULT '',transport TEXT NOT NULL DEFAULT 'stdio',command TEXT NOT NULL DEFAULT '',args_json TEXT NOT NULL DEFAULT '[]',env_enc TEXT NOT NULL DEFAULT '',url TEXT NOT NULL DEFAULT '',headers_enc TEXT NOT NULL DEFAULT '',enabled INTEGER NOT NULL DEFAULT 1,created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE projects(id TEXT PRIMARY KEY,name TEXT NOT NULL,root_paths TEXT NOT NULL,pinned INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE conversations(id TEXT PRIMARY KEY,title TEXT NOT NULL DEFAULT 'New conversation',agent_id TEXT NOT NULL,acp_session_id TEXT NOT NULL DEFAULT '',cwd TEXT NOT NULL DEFAULT '',status TEXT NOT NULL DEFAULT 'idle',origin_channel TEXT NOT NULL DEFAULT 'web',origin_ref TEXT NOT NULL DEFAULT '',model TEXT NOT NULL DEFAULT '',config_options_json TEXT NOT NULL DEFAULT '[]',routing_json TEXT NOT NULL DEFAULT '{}',pinned INTEGER NOT NULL DEFAULT 0,archived INTEGER NOT NULL DEFAULT 0,plan_json TEXT NOT NULL DEFAULT '[]',usage_json TEXT NOT NULL DEFAULT '{}',metadata_json TEXT NOT NULL DEFAULT '{}',created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0,last_message_at INTEGER NOT NULL DEFAULT 0,label TEXT NOT NULL DEFAULT '',project_id TEXT);
CREATE TABLE messages(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL,turn_id TEXT NOT NULL DEFAULT '',seq INTEGER NOT NULL,role TEXT NOT NULL,kind TEXT NOT NULL DEFAULT 'text',text TEXT NOT NULL DEFAULT '',content_json TEXT NOT NULL DEFAULT '{}',status TEXT NOT NULL DEFAULT 'complete',channel TEXT NOT NULL DEFAULT '',external_id TEXT NOT NULL DEFAULT '',acp_message_id TEXT NOT NULL DEFAULT '',tool_call_id TEXT NOT NULL DEFAULT '',metadata_json TEXT NOT NULL DEFAULT '{}',created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE uploads(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL DEFAULT '',message_id TEXT NOT NULL DEFAULT '',name TEXT NOT NULL DEFAULT '',mime TEXT NOT NULL DEFAULT '',size INTEGER NOT NULL DEFAULT 0,path TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE automations(id TEXT PRIMARY KEY,name TEXT NOT NULL DEFAULT '',prompt TEXT NOT NULL DEFAULT '',agent_id TEXT NOT NULL,conversation_id TEXT NOT NULL DEFAULT '',schedule TEXT NOT NULL,cron TEXT NOT NULL DEFAULT '',run_at INTEGER NOT NULL DEFAULT 0,timezone TEXT NOT NULL,session_mode TEXT NOT NULL DEFAULT '',expires_at INTEGER NOT NULL DEFAULT 0,enabled INTEGER NOT NULL DEFAULT 1,next_run_at INTEGER NOT NULL DEFAULT 0,notify_channel TEXT NOT NULL DEFAULT '',notify_target TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE automation_runs(id TEXT PRIMARY KEY,automation_id TEXT NOT NULL,scheduled_at INTEGER NOT NULL DEFAULT 0,started_at INTEGER NOT NULL DEFAULT 0,ended_at INTEGER NOT NULL DEFAULT 0,conversation_id TEXT NOT NULL DEFAULT '',turn_id TEXT NOT NULL DEFAULT '',status TEXT NOT NULL,error TEXT NOT NULL DEFAULT '');
CREATE TABLE approval_rules(id TEXT PRIMARY KEY,scope TEXT NOT NULL,agent_id TEXT NOT NULL DEFAULT '',conversation_id TEXT NOT NULL DEFAULT '',tool_name TEXT NOT NULL DEFAULT '',tool_kind TEXT NOT NULL,action TEXT NOT NULL,created_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE channel_links(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL,channel TEXT NOT NULL,external_id TEXT NOT NULL DEFAULT '',thread_id TEXT NOT NULL DEFAULT '',display_name TEXT NOT NULL DEFAULT '',is_group INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE whatsapp_messages(chat_jid TEXT NOT NULL,message_id TEXT NOT NULL,sender_jid TEXT NOT NULL DEFAULT '',sender_name TEXT NOT NULL DEFAULT '',chat_name TEXT NOT NULL DEFAULT '',timestamp_ms INTEGER NOT NULL DEFAULT 0,from_me INTEGER NOT NULL DEFAULT 0,is_group INTEGER NOT NULL DEFAULT 0,text TEXT NOT NULL DEFAULT '',raw_json TEXT NOT NULL DEFAULT '{}',is_live INTEGER NOT NULL DEFAULT 0,receipt TEXT NOT NULL DEFAULT '');
CREATE TABLE browser_history(profile TEXT NOT NULL,url TEXT NOT NULL,title TEXT NOT NULL DEFAULT '',visits INTEGER NOT NULL,visited_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE browser_credentials(id TEXT PRIMARY KEY,profile TEXT NOT NULL DEFAULT '',origin TEXT NOT NULL DEFAULT '',username TEXT NOT NULL DEFAULT '',password_enc TEXT NOT NULL,created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE sessions(id TEXT PRIMARY KEY);
CREATE TABLE approvals(id TEXT PRIMARY KEY,status TEXT NOT NULL);
CREATE TABLE turns(id TEXT PRIMARY KEY,status TEXT NOT NULL);
`
	if _, err := db.Exec(script); err != nil {
		t.Fatal(err)
	}
}

func dryRunRequest(fixture migrationFixture) appmigration.Request {
	return appmigration.Request{SourceRoot: fixture.source, TargetRoot: fixture.target, ConfigPath: fixture.configPath, Mode: appmigration.ModeDryRun}
}

func runMigrationCLI(t *testing.T, request appmigration.Request) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runNusamationRequest(request, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func treeManifest(t *testing.T, root string) map[string]string {
	t.Helper()
	manifest := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		manifest[filepath.ToSlash(relative)] = fmt.Sprintf("%d:%s", len(raw), hex.EncodeToString(sum[:]))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func assertManifestEqual(t *testing.T, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("manifest length changed: before=%d after=%d", len(before), len(after))
	}
	for path, digest := range before {
		if after[path] != digest {
			t.Fatalf("manifest changed at %s: before=%s after=%s", path, digest, after[path])
		}
	}
}

func assertTargetAbsent(t *testing.T, target string) {
	t.Helper()
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target was created or changed: %v", err)
	}
}

func TestMigrateHelpAndUsageNeverOpenSourceOrTarget(t *testing.T) {
	fixture := newMigrationFixture(t)
	if err := os.WriteFile(fixture.configPath, []byte(`{"broken":`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Migrate([]string{"nusamation", "--help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("help code=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Usage: nusashell migrate nusamation") || !strings.Contains(stdout.String(), "--dry-run") {
		t.Fatalf("help output = %q", stdout.String())
	}
	assertTargetAbsent(t, fixture.target)

	cases := [][]string{
		{},
		{"nusamation", "--from", fixture.source},
		{"nusamation", "--from", fixture.source, "--from", fixture.source, "--into", fixture.target},
		{"nusamation", "--from", "relative", "--into", fixture.target},
		{"nusamation", "--from", fixture.source, "--into", fixture.target, "--dry-run", "--verify"},
		{"nusamation", "--from", fixture.source, "--into", fixture.target, "--only", "secrets"},
		{"nusamation", "--from", fixture.source, "--into", fixture.target, "--only", "messages,"},
		{"nusamation", "--from", fixture.source, "--into", fixture.target, "--only", "messages", "--only", "agents"},
		{"nusamation", "--from", fixture.source, "--into", fixture.target, "--port", "10994"},
		{"nusamation", "--from", fixture.source, "--into", fixture.target, "positional"},
	}
	for _, args := range cases {
		stdout.Reset()
		stderr.Reset()
		if code := Migrate(args, &stdout, &stderr); code != 2 {
			t.Fatalf("args=%v code=%d stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "MIGRATION_USAGE:") {
			t.Fatalf("args=%v stderr=%s", args, stderr.String())
		}
	}
	assertTargetAbsent(t, fixture.target)
}

func TestMigrateDryRunAndDefaultLeaveSourceAndTargetUnchanged(t *testing.T) {
	fixture := newMigrationFixture(t)
	workspace := filepath.Join(fixture.source, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"one.txt": "one", "nested/two.txt": "two"} {
		path := filepath.Join(workspace, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	beforeSource := treeManifest(t, fixture.source)
	beforeConfig, err := os.ReadFile(fixture.configPath)
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runMigrationCLI(t, dryRunRequest(fixture))
	if code != 0 {
		t.Fatalf("dry-run code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	for _, want := range []string{"Mode: dry-run", "Source schema: 14", "Source fingerprint: sha256:", "Result: ready", "Receipt: not written (dry-run)"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("dry-run stdout missing %q: %s", want, stdout)
		}
	}
	assertManifestEqual(t, beforeSource, treeManifest(t, fixture.source))
	afterConfig, err := os.ReadFile(fixture.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeConfig, afterConfig) {
		t.Fatal("dry-run changed target config")
	}
	assertTargetAbsent(t, fixture.target)

	// Import mode now performs the real migration; the dry-run purity above is
	// what this test keeps locking. The mutating lifecycle is covered by the
	// end-to-end import test.
}

func TestMigrateDryRunRejectsUnsupportedSchemaWithVersions(t *testing.T) {
	fixture := newMigrationFixture(t)
	db, err := sql.Open("sqlite", filepath.Join(fixture.source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version=11`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	beforeSource := treeManifest(t, fixture.source)

	code, stdout, stderr := runMigrationCLI(t, dryRunRequest(fixture))
	if code != 1 {
		t.Fatalf("unsupported schema code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("unsupported schema stdout = %q", stdout)
	}
	for _, want := range []string{"SOURCE_SCHEMA_UNSUPPORTED:", "schema 11", "schema 14"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("unsupported schema stderr missing %q: %s", want, stderr)
		}
	}
	assertManifestEqual(t, beforeSource, treeManifest(t, fixture.source))
	assertTargetAbsent(t, fixture.target)
}

func TestMigrateBusyLeaseRefusesWithoutOpeningTarget(t *testing.T) {
	fixture := newMigrationFixture(t)
	beforeSource := treeManifest(t, fixture.source)
	command := exec.Command(os.Args[0], "-test.run=^TestMigrationLeaseHelperProcess$")
	command.Env = append(os.Environ(), "GO_WANT_BL34_LEASE_HELPER=1", "BL34_LEASE_TARGET="+fixture.target)
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var helperStderr bytes.Buffer
	command.Stderr = &helperStderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if command.ProcessState == nil {
			_ = command.Process.Kill()
		}
	})
	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ready <- strings.TrimSpace(line)
	}()
	select {
	case line := <-ready:
		if line != "ready" {
			t.Fatalf("lease helper did not become ready: line=%q stderr=%s", line, helperStderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lease helper did not acquire its shared lease")
	}
	code, _, stderr := runMigrationCLI(t, dryRunRequest(fixture))
	if code != 1 || !strings.Contains(stderr, "STORAGE_LEASE_BUSY:") {
		t.Fatalf("busy code=%d stderr=%s helper=%s", code, stderr, helperStderr.String())
	}
	assertTargetAbsent(t, fixture.target)
	assertManifestEqual(t, beforeSource, treeManifest(t, fixture.source))
	_ = stdin.Close()
	if err := command.Wait(); err != nil {
		t.Fatalf("lease helper exit: %v stderr=%s", err, helperStderr.String())
	}
}

func TestMigrationLeaseHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_BL34_LEASE_HELPER") != "1" {
		return
	}
	lease, err := storagelease.Acquire(os.Getenv("BL34_LEASE_TARGET"), storagelease.Shared, storagelease.Options{Role: storagelease.RoleStorageCLI, Command: "bl34-test-holder", Version: "test"})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println("ready")
	_, _ = bufio.NewReader(os.Stdin).ReadByte()
	if err := lease.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	os.Exit(0)
}

func TestMigratePopulatedTargetAndCorruptMarkerRefuseReadOnly(t *testing.T) {
	t.Run("populated", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		if err := os.Mkdir(fixture.target, 0o700); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(fixture.target, "sentinel")
		if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := treeManifest(t, fixture.target)
		code, _, stderr := runMigrationCLI(t, dryRunRequest(fixture))
		if code != 1 || !strings.Contains(stderr, "TARGET_NOT_EMPTY:") {
			t.Fatalf("populated code=%d stderr=%s", code, stderr)
		}
		assertManifestEqual(t, before, treeManifest(t, fixture.target))
	})
	t.Run("corrupt marker", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		markerDir := filepath.Join(fixture.target, "migrations")
		if err := os.MkdirAll(markerDir, 0o700); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(markerDir, "in-progress.json")
		if err := os.WriteFile(marker, []byte(`{"formatVersion":1`), 0o600); err != nil {
			t.Fatal(err)
		}
		before := treeManifest(t, fixture.target)
		code, _, stderr := runMigrationCLI(t, dryRunRequest(fixture))
		if code != 1 || !strings.Contains(stderr, "MIGRATION_MARKER_CORRUPT:") {
			t.Fatalf("marker code=%d stderr=%s", code, stderr)
		}
		assertManifestEqual(t, before, treeManifest(t, fixture.target))
	})
}

func TestMigrateSourceFingerprintMismatchRefusesChangedReceiptSource(t *testing.T) {
	fixture := newMigrationFixture(t)
	selection, err := appmigration.DefaultSelection()
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := nusamation.NewReader().Read(t.Context(), fixture.source, selection.Effective)
	if err != nil {
		t.Fatal(err)
	}
	writeMatchingReceipt(t, fixture, selection, snapshot)
	beforeControls := treeManifest(t, filepath.Join(fixture.target, "migrations"))
	db, err := sql.Open("sqlite", filepath.Join(fixture.source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO settings(key,value,updated_at) VALUES('app.installed_at','changed',1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	code, _, stderr := runMigrationCLI(t, dryRunRequest(fixture))
	if code != 1 || !strings.Contains(stderr, "SOURCE_FINGERPRINT_MISMATCH:") {
		t.Fatalf("fingerprint code=%d stderr=%s", code, stderr)
	}
	assertManifestEqual(t, beforeControls, treeManifest(t, filepath.Join(fixture.target, "migrations")))
	if _, err := os.Stat(filepath.Join(fixture.target, "migrations", "in-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("marker was created: %v", err)
	}
}

func TestMigrateWindowsCaseCollisionPlanningRefusesBeforeCopy(t *testing.T) {
	fixture := newMigrationFixture(t)
	workspace := filepath.Join(fixture.source, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Alpha.txt", "alpha.txt"} {
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := treeManifest(t, fixture.source)
	windowsOrdinal := func(a, b string) int { return strings.Compare(strings.ToUpper(a), strings.ToUpper(b)) }
	_, err := migrationtarget.PlanWorkspacePaths(filepath.Join(fixture.workspaceRoot, "source"), []string{"Alpha.txt", "alpha.txt"}, windowsOrdinal)
	if !errors.Is(err, domain.ErrPathCaseCollision) {
		t.Fatalf("collision error = %v", err)
	}
	assertManifestEqual(t, before, treeManifest(t, fixture.source))
	assertTargetAbsent(t, fixture.target)
}

func TestMigrateOnlyExpandsDependenciesAndBlocksOrphans(t *testing.T) {
	t.Run("closure", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		request := dryRunRequest(fixture)
		request.Only = "messages"
		request.OnlySet = true
		code, stdout, stderr := runMigrationCLI(t, request)
		if code != 0 {
			t.Fatalf("closure code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "Selection: messages\n") || !strings.Contains(stdout, "Effective: agents, secrets, projects, workspace, conversations, labels, uploads, browser-recordings, messages\n") {
			t.Fatalf("closure stdout = %s", stdout)
		}
		assertTargetAbsent(t, fixture.target)
	})
	t.Run("orphan", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		db, err := sql.Open("sqlite", filepath.Join(fixture.source, "nusamation.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO conversations(id,agent_id) VALUES('c_orphan','ag_missing')`); err != nil {
			t.Fatal(err)
		}
		db.Close()
		request := dryRunRequest(fixture)
		request.Only = "messages"
		request.OnlySet = true
		code, stdout, stderr := runMigrationCLI(t, request)
		if code != 3 || !strings.Contains(stdout, "Result: partial") || !strings.Contains(stdout, "conversations") {
			t.Fatalf("orphan code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		assertTargetAbsent(t, fixture.target)
	})
}

func TestMigrateVerifyRequiresReceiptAndMatchingEmptyReceiptIsReadOnly(t *testing.T) {
	fixture := newMigrationFixture(t)
	request := dryRunRequest(fixture)
	request.Mode = appmigration.ModeVerify
	code, _, stderr := runMigrationCLI(t, request)
	if code != 1 || !strings.Contains(stderr, "MIGRATION_RECEIPT_MISSING:") {
		t.Fatalf("missing receipt code=%d stderr=%s", code, stderr)
	}
	assertTargetAbsent(t, fixture.target)

	selection, err := appmigration.DefaultSelection()
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := nusamation.NewReader().Read(t.Context(), fixture.source, selection.Effective)
	if err != nil {
		t.Fatal(err)
	}
	writeMatchingReceipt(t, fixture, selection, snapshot)
	beforeControls := treeManifest(t, filepath.Join(fixture.target, "migrations"))
	code, stdout, stderr := runMigrationCLI(t, request)
	if code != 0 || !strings.Contains(stdout, "Result: verified complete") || !strings.Contains(stdout, control.ReceiptPath) {
		t.Fatalf("verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	assertManifestEqual(t, beforeControls, treeManifest(t, filepath.Join(fixture.target, "migrations")))

	request.Mode = appmigration.ModeImport
	code, stdout, stderr = runMigrationCLI(t, request)
	if code != 0 || !strings.Contains(stdout, "Result: idempotent no-op") {
		t.Fatalf("no-op code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	assertManifestEqual(t, beforeControls, treeManifest(t, filepath.Join(fixture.target, "migrations")))
}

func writeMatchingReceipt(t *testing.T, fixture migrationFixture, selection domain.Selection, snapshot domain.SourceSnapshot) {
	t.Helper()
	status := control.ReceiptComplete
	verify := control.VerifyPass
	for _, surface := range selection.Effective {
		counts := snapshot.Counts[surface]
		if counts.Unsupported > 0 || counts.Failed > 0 || counts.Blocked > 0 {
			status = control.ReceiptPartial
			verify = control.VerifyPartial
			break
		}
	}
	writeMatchingReceiptWithStatus(t, fixture, selection, snapshot, status, verify)
}

func writeMatchingReceiptWithStatus(t *testing.T, fixture migrationFixture, selection domain.Selection, snapshot domain.SourceSnapshot, status, verify string) {
	t.Helper()
	lease, err := storagelease.Acquire(fixture.target, storagelease.Exclusive, storagelease.Options{Role: storagelease.RoleMigrator, Command: "bl34-test", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	identity := lease.Identity()
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	started := now.Add(-time.Minute)
	surfaces := control.NewSurfaceResults()
	for _, surface := range selection.Effective {
		counts := snapshot.Counts[surface]
		state := control.SurfaceComplete
		if counts.Unsupported > 0 || counts.Failed > 0 || counts.Blocked > 0 {
			state = control.SurfacePartial
		}
		issues := controlIssues(snapshot.Issues[surface])
		surfaces[control.SurfaceID(surface)] = control.SurfaceResult{State: state, Counts: controlCounts(counts), Issues: issues}
	}
	for _, surface := range control.ExcludedSurfaces() {
		surfaces[surface] = control.SurfaceResult{State: control.SurfaceExcluded, Counts: controlCounts(snapshot.Counts[domain.SurfaceID(surface)]), Issues: []control.Issue{}}
	}
	receipt := control.Receipt{
		FormatVersion: control.FormatVersion, MigrationID: strings.Repeat("a", 32), Revision: 1, Status: status,
		Source: control.SourceDescriptor{Kind: control.SourceKind, Root: snapshot.Root, SchemaVersion: snapshot.SchemaVersion, Fingerprint: controlFingerprint(snapshot.Fingerprint)},
		Target: control.TargetDescriptor{
			Identity:    control.Identity{Path: identity.Path, Volume: identity.Volume, File: identity.File},
			StorageRoot: fixture.target, WorkspaceRoot: fixture.workspaceRoot, WorkspaceChild: filepath.Join(fixture.workspaceRoot, "source"),
		},
		Selection: controlSelection(selection), PlanDigest: snapshot.PlanDigest, StartedAt: started, UpdatedAt: now, FinishedAt: &now,
		Surfaces: surfaces, Verify: control.VerifyResult{Status: verify, Checks: []control.VerifyCheck{}},
		Artifacts: control.Artifacts{Receipt: control.ReceiptPath, IDMap: control.IDMapPath, Ledger: control.LedgerPath, PreviousReceipts: []string{}},
	}
	receiptRaw, err := control.MarshalReceipt(receipt)
	if err != nil {
		t.Fatal(err)
	}
	idMap := control.IDMap{FormatVersion: control.FormatVersion, MigrationID: receipt.MigrationID, PlanDigest: receipt.PlanDigest, UpdatedAt: now, Bindings: []control.IDBinding{}}
	idMapRaw, err := control.MarshalIDMap(idMap)
	if err != nil {
		t.Fatal(err)
	}
	controlDir := filepath.Join(fixture.target, "migrations", "nusamation")
	if err := os.MkdirAll(controlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, raw := range map[string][]byte{
		filepath.Join(controlDir, "receipt.json"): append(receiptRaw, '\n'),
		filepath.Join(controlDir, "id-map.json"):  append(idMapRaw, '\n'),
		filepath.Join(controlDir, "ledger.jsonl"): {},
	} {
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrateDryRunSurfaceOrderIsStable(t *testing.T) {
	fixture := newMigrationFixture(t)
	code, stdout, stderr := runMigrationCLI(t, dryRunRequest(fixture))
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr)
	}
	lines := strings.Split(stdout, "\n")
	positions := map[string]int{}
	for i, line := range lines {
		for _, surface := range []string{"agents", "mcp", "secrets", "settings", "projects", "workspace", "conversations"} {
			if strings.HasPrefix(line, surface+" ") {
				positions[surface] = i
			}
		}
	}
	ordered := []string{"agents", "mcp", "secrets", "settings", "projects", "workspace", "conversations"}
	for i := 1; i < len(ordered); i++ {
		if positions[ordered[i-1]] == 0 || positions[ordered[i-1]] >= positions[ordered[i]] {
			t.Fatalf("unstable surface order %v: %s", positions, stdout)
		}
	}
}

func TestMigrateRejectsReceiptWithoutCommittedEvidenceOrWithForeignContent(t *testing.T) {
	t.Run("claimed import without binding", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		selection, err := appmigration.ResolveSelection("agents", true)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := nusamation.NewReader().Read(t.Context(), fixture.source, selection.Effective)
		if err != nil {
			t.Fatal(err)
		}
		writeMatchingReceipt(t, fixture, selection, snapshot)
		receiptPath := filepath.Join(fixture.target, control.ReceiptPath)
		raw, err := os.ReadFile(receiptPath)
		if err != nil {
			t.Fatal(err)
		}
		var document map[string]any
		if err := json.Unmarshal(raw, &document); err != nil {
			t.Fatal(err)
		}
		counts := document["surfaces"].(map[string]any)["agents"].(map[string]any)["counts"].(map[string]any)
		counts["imported"] = float64(1)
		raw, err = json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(receiptPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []appmigration.Mode{appmigration.ModeVerify, appmigration.ModeImport} {
			request := dryRunRequest(fixture)
			request.Mode = mode
			request.Only = "agents"
			request.OnlySet = true
			code, _, stderr := runMigrationCLI(t, request)
			if code != 1 || !strings.Contains(stderr, "MIGRATION_STATE_CONFLICT:") {
				t.Fatalf("mode=%s code=%d stderr=%s", mode, code, stderr)
			}
		}
	})
	t.Run("zero-object receipt with sentinel", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		selection, err := appmigration.ResolveSelection("agents", true)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := nusamation.NewReader().Read(t.Context(), fixture.source, selection.Effective)
		if err != nil {
			t.Fatal(err)
		}
		writeMatchingReceipt(t, fixture, selection, snapshot)
		if err := os.WriteFile(filepath.Join(fixture.target, "unexplained-sentinel"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []appmigration.Mode{appmigration.ModeVerify, appmigration.ModeImport} {
			request := dryRunRequest(fixture)
			request.Mode = mode
			request.Only = "agents"
			request.OnlySet = true
			code, _, stderr := runMigrationCLI(t, request)
			if code != 1 || !strings.Contains(stderr, "MIGRATION_STATE_CONFLICT:") {
				t.Fatalf("mode=%s code=%d stderr=%s", mode, code, stderr)
			}
		}
	})
}

func TestMigrateRejectsCompleteReceiptForPartialSource(t *testing.T) {
	fixture := newMigrationFixture(t)
	db, err := sql.Open("sqlite", filepath.Join(fixture.source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO settings(key,value,updated_at) VALUES('unknown.setting','x',1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	selection, err := appmigration.ResolveSelection("settings", true)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := nusamation.NewReader().Read(t.Context(), fixture.source, selection.Effective)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Counts[domain.SurfaceSettings].Unsupported != 1 {
		t.Fatalf("source counts = %+v", snapshot.Counts[domain.SurfaceSettings])
	}
	writeMatchingReceiptWithStatus(t, fixture, selection, snapshot, control.ReceiptComplete, control.VerifyPass)
	beforeControls := treeManifest(t, filepath.Join(fixture.target, "migrations"))
	request := dryRunRequest(fixture)
	request.Only = "settings"
	request.OnlySet = true
	var code int
	var stdout, stderr string
	for _, mode := range []appmigration.Mode{appmigration.ModeImport, appmigration.ModeVerify} {
		request.Mode = mode
		code, stdout, stderr = runMigrationCLI(t, request)
		if code != 1 || !strings.Contains(stderr, "MIGRATION_STATE_CONFLICT:") || strings.Contains(stdout, "idempotent no-op") {
			t.Fatalf("mode=%s code=%d stdout=%s stderr=%s", mode, code, stdout, stderr)
		}
	}
	request.Mode = appmigration.ModeImport
	var cliStdout, cliStderr bytes.Buffer
	code = Migrate([]string{"nusamation", "--from", fixture.source, "--into", fixture.target, "--only", "settings"}, &cliStdout, &cliStderr)
	if code != 1 || !strings.Contains(cliStderr.String(), "MIGRATION_STATE_CONFLICT:") || strings.Contains(cliStdout.String(), "idempotent no-op") {
		t.Fatalf("CLI code=%d stdout=%s stderr=%s", code, cliStdout.String(), cliStderr.String())
	}
	assertManifestEqual(t, beforeControls, treeManifest(t, filepath.Join(fixture.target, "migrations")))

	writeMatchingReceipt(t, fixture, selection, snapshot)
	request.Mode = appmigration.ModeVerify
	code, stdout, stderr = runMigrationCLI(t, request)
	if code != 0 || !strings.Contains(stdout, "Result: verified partial") {
		t.Fatalf("consistent partial verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	request.Mode = appmigration.ModeImport
	code, stdout, stderr = runMigrationCLI(t, request)
	if code != 3 || !strings.Contains(stdout, "Result: partial") || strings.Contains(stdout, "idempotent no-op") {
		t.Fatalf("partial import resume code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}

func controlSelection(selection domain.Selection) control.Selection {
	requested := make([]control.SurfaceID, len(selection.Requested))
	for i, surface := range selection.Requested {
		requested[i] = control.SurfaceID(surface)
	}
	effective := make([]control.SurfaceID, len(selection.Effective))
	for i, surface := range selection.Effective {
		effective[i] = control.SurfaceID(surface)
	}
	return control.Selection{Requested: requested, Effective: effective}
}

func controlCounts(counts domain.Counts) control.Counts {
	return control.Counts{Source: counts.Source, Imported: counts.Imported, Skipped: counts.Skipped, Unsupported: counts.Unsupported, Failed: counts.Failed, Blocked: counts.Blocked}
}

func controlIssues(issues []domain.Issue) []control.Issue {
	out := make([]control.Issue, 0, len(issues))
	for _, issue := range issues {
		mapped := control.Issue{Code: issue.Code, Field: issue.Field, Message: issue.Message, Retryable: issue.Retryable}
		if issue.Source != nil {
			mapped.Source = &control.SourceRef{Kind: issue.Source.Kind, IDParts: append([]string(nil), issue.Source.IDParts...)}
		}
		out = append(out, mapped)
	}
	return out
}

func controlFingerprint(fingerprint domain.SourceFingerprint) control.SourceFingerprint {
	return control.SourceFingerprint{DBSHA256: fingerprint.DBSHA256, ManifestSHA256: fingerprint.ManifestSHA256, SecretKeyHMAC: fingerprint.SecretKeyHMAC, SecretKeyPresent: fingerprint.SecretKeyPresent, SchemaVersion: fingerprint.SchemaVersion}
}

func insertCLIProject(t *testing.T, source, id, name string, rootPathsJSON string, pinned int, created, updated int64) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO projects(id,name,root_paths,pinned,created_at,updated_at) VALUES(?,?,?,?,?,?)`, id, name, rootPathsJSON, pinned, created, updated); err != nil {
		t.Fatal(err)
	}
}

func e2eProjectTargetID(t *testing.T, sourceID string) string {
	t.Helper()
	canonical, err := domain.SourceRef{Kind: "project", IDParts: []string{sourceID}}.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	return domain.DeterministicID(domain.TargetPrefix("project"), append([]byte(string(domain.SurfaceProjects)+"|"), canonical...))
}

func migrateArgv(fixture migrationFixture, extra ...string) (int, string, string) {
	args := append([]string{"nusamation", "--from", fixture.source, "--into", fixture.target}, extra...)
	var stdout, stderr bytes.Buffer
	code := Migrate(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestMigrateImportEndToEnd(t *testing.T) {
	t.Run("complete lifecycle", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		workspace := filepath.Join(fixture.source, "workspace")
		if err := os.MkdirAll(filepath.Join(workspace, "alpha"), 0o700); err != nil {
			t.Fatal(err)
		}
		insertCLIProject(t, fixture.source, "p1", "Alpha", `["`+filepath.ToSlash(filepath.Join(workspace, "alpha"))+`"]`, 1, 1700000000001, 1700000000101)
		insertCLIProject(t, fixture.source, "p2", "Beta", `["/elsewhere/beta"]`, 0, 1700000000002, 1700000000102)

		code, stdout, stderr := migrateArgv(fixture, "--only", "projects")
		if code != 0 {
			t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		for _, want := range []string{"Mode: import", "Result: complete", "projects: complete (imported 2, skipped 0, failed 0) issues: -"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("stdout missing %q:\n%s", want, stdout)
			}
		}

		db, err := sql.Open("sqlite", filepath.Join(fixture.target, "nusashell.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		id1 := e2eProjectTargetID(t, "p1")
		var name, folders string
		var pinned, created, updated int64
		if err := db.QueryRow(`SELECT name,folders,pinned,created_at,updated_at FROM projects WHERE id=?`, id1).Scan(&name, &folders, &pinned, &created, &updated); err != nil {
			t.Fatalf("imported project missing: %v", err)
		}
		if name != "Alpha" || pinned != 1 {
			t.Fatalf("row = %q pinned %d", name, pinned)
		}
		if created != 1700000000001*1000000 || updated != 1700000000101*1000000 {
			t.Fatalf("timestamps ns = %d/%d", created, updated)
		}
		wantFolder := filepath.Join(fixture.workspaceRoot, "source", "alpha")
		if !strings.Contains(folders, filepath.ToSlash(wantFolder)) && !strings.Contains(folders, wantFolder) {
			t.Fatalf("folders = %q, want workspace child %q", folders, wantFolder)
		}
		id2 := e2eProjectTargetID(t, "p2")
		var name2 string
		if err := db.QueryRow(`SELECT name FROM projects WHERE id=?`, id2).Scan(&name2); err != nil || name2 != "Beta" {
			t.Fatalf("second project = %q err %v", name2, err)
		}

		store := control.NewStore(fixture.target)
		receipt, exists, err := store.ReadReceipt()
		if err != nil || !exists {
			t.Fatalf("receipt: %v exists=%v", err, exists)
		}
		if receipt.Status != domain.ReceiptComplete {
			t.Fatalf("receipt status = %q", receipt.Status)
		}
		idMap, exists, err := store.ReadIDMap()
		if err != nil || !exists || len(idMap.Bindings) != 2 {
			t.Fatalf("idmap: %v exists=%v bindings=%d", err, exists, len(idMap.Bindings))
		}
		for _, binding := range idMap.Bindings {
			if binding.Status != domain.BindingCommitted || binding.ObjectDigest == "" {
				t.Fatalf("binding = %+v", binding)
			}
		}
		ledger, exists, err := store.ReadLedger()
		if err != nil || !exists {
			t.Fatalf("ledger: %v", err)
		}
		commits := 0
		for _, entry := range ledger {
			if entry.Operation == domain.OperationCommit && entry.State == domain.LedgerCommitted {
				commits++
			}
		}
		if commits != 2 {
			t.Fatalf("committed ledger lines = %d", commits)
		}
		if _, err := os.Stat(filepath.Join(fixture.target, "migrations", "in-progress.json")); !os.IsNotExist(err) {
			t.Fatalf("marker should be closed: %v", err)
		}

		code, stdout, stderr = migrateArgv(fixture, "--only", "projects")
		if code != 0 || !strings.Contains(stdout, "Result: idempotent no-op") {
			t.Fatalf("second run code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}

		code, stdout, stderr = migrateArgv(fixture, "--only", "projects", "--verify")
		if code != 0 || !strings.Contains(stdout, "Result: verified complete") {
			t.Fatalf("verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}

		if _, err := db.Exec(`UPDATE projects SET name='Tampered' WHERE id=?`, id1); err != nil {
			t.Fatal(err)
		}
		code, _, stderr = migrateArgv(fixture, "--only", "projects", "--verify")
		if code != 1 || !strings.Contains(stderr, "VERIFY_FAILED:") {
			t.Fatalf("tampered verify code=%d stderr=%s", code, stderr)
		}
	})

	t.Run("default selection implements every surface", func(t *testing.T) {
		// Every selectable surface except the policy-gated whatsapp-device
		// (excluded from the default selection) is implemented, so a fully
		// mappable source completes clean.
		fixture := newMigrationFixture(t)
		insertCLIProject(t, fixture.source, "p1", "Alpha", `["/x/alpha"]`, 0, 1700000000001, 1700000000101)
		code, stdout, stderr := migrateArgv(fixture)
		if code != 0 {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if strings.Contains(stdout, "SURFACE_NOT_IMPLEMENTED") {
			t.Fatalf("no default surface may be unimplemented:\n%s", stdout)
		}
		if !strings.Contains(stdout, "Result: complete") {
			t.Fatalf("stdout missing complete result:\n%s", stdout)
		}
	})

	t.Run("unrepresentable project row is a partial issue", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		insertCLIProject(t, fixture.source, "p1", "Alpha", `["/x/alpha"]`, 0, 1700000000001, 1700000000101)
		insertCLIProject(t, fixture.source, "bad", "Broken", `["relative/not-absolute"]`, 0, 1700000000003, 1700000000103)
		code, stdout, stderr := migrateArgv(fixture, "--only", "projects")
		if code != 3 {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "UNSUPPORTED_FIELD") {
			t.Fatalf("stdout missing UNSUPPORTED_FIELD:\n%s", stdout)
		}
		if !strings.Contains(stdout, "projects: partial") {
			t.Fatalf("stdout missing projects partial line:\n%s", stdout)
		}
		db, err := sql.Open("sqlite", filepath.Join(fixture.target, "nusashell.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM projects`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("imported rows = %d, want exactly the representable one", count)
		}
	})

	t.Run("only projects leaves other surfaces unselected", func(t *testing.T) {
		fixture := newMigrationFixture(t)
		insertCLIProject(t, fixture.source, "p1", "Alpha", `["/x/alpha"]`, 0, 1700000000001, 1700000000101)
		code, stdout, stderr := migrateArgv(fixture, "--only", "projects")
		if code != 0 {
			t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if strings.Contains(stdout, "agents: failed") || strings.Contains(stdout, "agents: partial") {
			t.Fatalf("--only projects must not drag other surfaces in:\n%s", stdout)
		}
		if !strings.Contains(stdout, "Effective: projects") {
			t.Fatalf("stdout missing effective selection:\n%s", stdout)
		}
	})
}

func writeE2ESecretKey(t *testing.T, root string) []byte {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.key"), []byte(base64.RawStdEncoding.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	return key
}

func sealE2ESecret(t *testing.T, key []byte, entries [][2]string) string {
	t.Helper()
	type entry struct {
		Name     string `json:"name"`
		Value    string `json:"value,omitempty"`
		HasValue bool   `json:"hasValue,omitempty"`
	}
	list := []entry{}
	for _, pair := range entries {
		list = append(list, entry{Name: pair[0], Value: pair[1], HasValue: pair[1] != ""})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, raw, nil))
}

func insertE2EAgent(t *testing.T, source, id, name, command, policy, envEnc string, enabled int) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO agents(id,name,slug,command,args_json,env_enc,cwd,enabled,auto_start,approval_policy,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,1,?,1700000000001,1700000000101)`, id, name, id, command, `["--serve"]`, envEnc, "", enabled, policy); err != nil {
		t.Fatal(err)
	}
}

func insertE2EMCPServer(t *testing.T, source, id, name, transport, command, url, headersEnc string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO mcp_servers(id,name,transport,command,args_json,env_enc,url,headers_enc,enabled,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,1,1700000000001,1700000000101)`, id, name, transport, command, `["serve"]`, "", url, headersEnc); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateImportEndToEndAgentsMCP(t *testing.T) {
	fixture := newMigrationFixture(t)
	key := writeE2ESecretKey(t, fixture.source)
	const canary = "canary-token-value-xyzzy"
	agentEnv := sealE2ESecret(t, key, [][2]string{{"TOKEN", canary}, {"SECOND", "second-value"}})
	insertE2EAgent(t, fixture.source, "ag1", "Alpha", "alpha-cli", "ask", agentEnv, 1)
	insertE2EAgent(t, fixture.source, "ag2", "Beta", "beta-cli", "auto_safe", "", 1)
	mcpHeaders := sealE2ESecret(t, key, [][2]string{{"Authorization", "Bearer xyz"}})
	insertE2EMCPServer(t, fixture.source, "m1", "server", "http", "", "http://localhost:9999", mcpHeaders)

	code, stdout, stderr := migrateArgv(fixture, "--only", "agents,mcp")
	if code != 0 {
		t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	for _, want := range []string{"Result: complete", "agents: complete (imported 2", "mcp: complete (imported 1", "secrets: complete (imported 3"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "AGENT_ENABLED_UNSUPPORTED") {
		t.Fatalf("fully mappable fixture must not report disabled-agent issues:\n%s", stdout)
	}

	// Agent JSON files: refs present, plaintext absent.
	matches, err := filepath.Glob(filepath.Join(fixture.target, "agents", "*.json"))
	if err != nil || len(matches) != 2 {
		t.Fatalf("agent files = %v err %v", matches, err)
	}
	var alphaRaw string
	for _, file := range matches {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"name": "Alpha"`) {
			alphaRaw = string(raw)
		}
	}
	if alphaRaw == "" {
		t.Fatal("Alpha agent file not found")
	}
	if !strings.Contains(alphaRaw, "secret:agent/") || !strings.Contains(alphaRaw, "/env/TOKEN") {
		t.Fatalf("missing secret refs in agent JSON: %s", alphaRaw)
	}

	// Vault holds the real values under canonical keys.
	secrets, err := reposecret.New(filepath.Join(fixture.target, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	ctx := context.Background()
	found := false
	for _, file := range matches {
		raw, _ := os.ReadFile(file)
		var rec struct {
			ID  string            `json:"id"`
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatal(err)
		}
		for name, ref := range rec.Env {
			if name != "TOKEN" {
				continue
			}
			keyName := strings.TrimPrefix(ref, "secret:")
			value, err := secrets.Get(ctx, keyName)
			if err != nil {
				t.Fatal(err)
			}
			if value == canary {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("canary value not readable back from the target vault")
	}
	mcpCanonical := ""
	idMapData, _, err := control.NewStore(fixture.target).ReadIDMap()
	if err != nil {
		t.Fatal(err)
	}
	for _, binding := range idMapData.Bindings {
		if binding.Target.Kind == "mcp" {
			mcpCanonical = binding.Target.ID
		}
	}
	mcpValue, err := secrets.Get(ctx, "mcp/"+mcpCanonical)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mcpValue, "Bearer xyz") {
		t.Fatalf("mcp headers missing from vault: %q", mcpValue)
	}

	// Canary scan across every artifact and output.
	var artifacts strings.Builder
	artifacts.WriteString(stdout)
	artifacts.WriteString(stderr)
	artifacts.WriteString(alphaRaw)
	for _, controlFile := range []string{"receipt.json", "id-map.json", "ledger.jsonl"} {
		raw, err := os.ReadFile(filepath.Join(fixture.target, "migrations", "nusamation", controlFile))
		if err != nil {
			t.Fatal(err)
		}
		artifacts.Write(raw)
	}
	if hits := strings.Count(artifacts.String(), canary); hits != 0 {
		t.Fatalf("canary appears %d times in output/artifacts", hits)
	}

	// Second run: idempotent no-op. Verify passes.
	code, stdout, stderr = migrateArgv(fixture, "--only", "agents,mcp")
	if code != 0 || !strings.Contains(stdout, "Result: idempotent no-op") {
		t.Fatalf("second run code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	code, stdout, stderr = migrateArgv(fixture, "--only", "agents,mcp", "--verify")
	if code != 0 || !strings.Contains(stdout, "Result: verified complete") {
		t.Fatalf("verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}

func TestMigrateImportDisabledAgentIsPartialAndResumes(t *testing.T) {
	fixture := newMigrationFixture(t)
	key := writeE2ESecretKey(t, fixture.source)
	insertE2EAgent(t, fixture.source, "ag1", "Alpha", "alpha-cli", "ask", sealE2ESecret(t, key, [][2]string{{"TOKEN", "x"}}), 1)
	insertE2EAgent(t, fixture.source, "ag2", "Beta", "beta-cli", "auto_safe", "", 0)

	code, stdout, stderr := migrateArgv(fixture, "--only", "agents")
	if code != 3 {
		t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	for _, want := range []string{"agents: partial", "AGENT_ENABLED_UNSUPPORTED", "Result: partial"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	// The disabled agent is still imported with autoStart off.
	matches, err := filepath.Glob(filepath.Join(fixture.target, "agents", "*.json"))
	if err != nil || len(matches) != 2 {
		t.Fatalf("agent files = %v err %v", matches, err)
	}
	var betaRaw string
	for _, file := range matches {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"name": "Beta"`) {
			betaRaw = string(raw)
		}
	}
	if betaRaw == "" {
		t.Fatal("Beta agent file not found")
	}
	var beta struct {
		AutoStart bool `json:"autoStart"`
	}
	if err := json.Unmarshal([]byte(betaRaw), &beta); err != nil {
		t.Fatal(err)
	}
	if beta.AutoStart {
		t.Fatalf("disabled agent must import with autoStart off: %s", betaRaw)
	}

	// A second run resumes the partial receipt rather than claiming a no-op.
	code, stdout, stderr = migrateArgv(fixture, "--only", "agents")
	if code != 3 {
		t.Fatalf("resume code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "idempotent no-op") {
		t.Fatalf("partial receipt must resume, not no-op:\n%s", stdout)
	}
	if !strings.Contains(stdout, "agents: partial") {
		t.Fatalf("resume must end partial again:\n%s", stdout)
	}
}

func TestMigrateVerifyFailsOnCorruptedVaultValues(t *testing.T) {
	build := func(t *testing.T) migrationFixture {
		fixture := newMigrationFixture(t)
		key := writeE2ESecretKey(t, fixture.source)
		insertE2EAgent(t, fixture.source, "ag1", "Alpha", "alpha-cli", "ask", sealE2ESecret(t, key, [][2]string{{"TOKEN", "agent-secret-value"}}), 1)
		insertE2EMCPServer(t, fixture.source, "m1", "server", "http", "", "http://localhost:9999", sealE2ESecret(t, key, [][2]string{{"Authorization", "Bearer abc"}}))
		code, stdout, stderr := migrateArgv(fixture, "--only", "agents,mcp")
		if code != 0 {
			t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		return fixture
	}
	verifyPasses := func(t *testing.T, fixture migrationFixture) {
		code, stdout, stderr := migrateArgv(fixture, "--only", "agents,mcp", "--verify")
		if code != 0 || !strings.Contains(stdout, "Result: verified complete") {
			t.Fatalf("baseline verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
	}
	verifyFailsWithFailedReceipt := func(t *testing.T, fixture migrationFixture) {
		code, _, stderr := migrateArgv(fixture, "--only", "agents,mcp", "--verify")
		if code != 1 || !strings.Contains(stderr, "VERIFY_FAILED") {
			t.Fatalf("verify after corruption code=%d stderr=%s", code, stderr)
		}
		raw, err := os.ReadFile(filepath.Join(fixture.target, "migrations", "nusamation", "receipt.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"status": "failed"`) && !strings.Contains(string(raw), `"status":"failed"`) {
			t.Fatalf("receipt must be failed after verify corruption:\n%s", raw)
		}
	}
	openVault := func(t *testing.T, fixture migrationFixture) *reposecret.Store {
		secrets, err := reposecret.New(filepath.Join(fixture.target, "secrets.db"))
		if err != nil {
			t.Fatal(err)
		}
		return secrets
	}
	ctx := context.Background()

	t.Run("agent env value corruption", func(t *testing.T) {
		fixture := build(t)
		verifyPasses(t, fixture)
		secrets := openVault(t, fixture)
		// Find the agent key through the id map.
		idMapData, _, err := control.NewStore(fixture.target).ReadIDMap()
		if err != nil {
			t.Fatal(err)
		}
		agentID := ""
		for _, binding := range idMapData.Bindings {
			if binding.Target.Kind == "agent" {
				agentID = binding.Target.ID
			}
		}
		key := "agent/" + agentID + "/env/TOKEN"
		original, err := secrets.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := secrets.Set(ctx, key, "corrupted-value"); err != nil {
			t.Fatal(err)
		}
		secrets.Close()
		verifyFailsWithFailedReceipt(t, fixture)
		// No repair: the corrupted value is still what verify left behind.
		secrets = openVault(t, fixture)
		current, err := secrets.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		secrets.Close()
		if current != "corrupted-value" || current == original {
			t.Fatalf("verify must not repair target data: value %q", current)
		}
	})

	t.Run("mcp value corruption", func(t *testing.T) {
		fixture := build(t)
		verifyPasses(t, fixture)
		secrets := openVault(t, fixture)
		idMapData, _, err := control.NewStore(fixture.target).ReadIDMap()
		if err != nil {
			t.Fatal(err)
		}
		mcpID := ""
		for _, binding := range idMapData.Bindings {
			if binding.Target.Kind == "mcp" {
				mcpID = binding.Target.ID
			}
		}
		key := "mcp/" + mcpID
		original, err := secrets.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := secrets.Set(ctx, key, `{"env":{},"headers":{"Authorization":"forged"}}`); err != nil {
			t.Fatal(err)
		}
		secrets.Close()
		verifyFailsWithFailedReceipt(t, fixture)
		secrets = openVault(t, fixture)
		current, err := secrets.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		secrets.Close()
		if current != `{"env":{},"headers":{"Authorization":"forged"}}` || current == original {
			t.Fatalf("verify must not repair target data: value %q", current)
		}
	})
}

func insertE2EConversation(t *testing.T, source, id, title, agentID, label, cwd string, pinned int) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO conversations(id,title,agent_id,cwd,model,usage_json,pinned,created_at,updated_at,last_message_at,label)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, title, agentID, cwd, "test-model", `{"inputTokens":10,"outputTokens":4,"cachedReadTokens":2}`, pinned, 1700000000001, 1700000000101, 1700000000101, label); err != nil {
		t.Fatal(err)
	}
}

func insertE2EMessage(t *testing.T, source, convID, id string, seq int, role, kind, text, contentJSON string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO messages(id,conversation_id,seq,role,kind,text,content_json,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, id, convID, seq, role, kind, text, contentJSON, 1700000000001+int64(seq), 1700000000001+int64(seq)); err != nil {
		t.Fatal(err)
	}
}

func insertE2EUpload(t *testing.T, source, id, convID, msgID, name, mime, path string, size int) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO uploads(id,conversation_id,message_id,name,mime,size,path,created_at)
		VALUES(?,?,?,?,?,?,?,?)`, id, convID, msgID, name, mime, size, path, 1700000000001); err != nil {
		t.Fatal(err)
	}
}

func writeE2EWorkspace(t *testing.T, source string) {
	t.Helper()
	for name, content := range map[string]string{"notes.txt": "workspace-notes", "data/values.csv": "1,2,3"} {
		path := filepath.Join(source, "workspace", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func writeE2EUploadFile(t *testing.T, source, rel, content string) {
	t.Helper()
	path := filepath.Join(source, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateImportEndToEndConversations(t *testing.T) {
	build := func(t *testing.T, duplicateLabel bool) migrationFixture {
		fixture := newMigrationFixture(t)
		key := writeE2ESecretKey(t, fixture.source)
		insertE2EAgent(t, fixture.source, "ag1", "Alpha", "alpha-cli", "ask", sealE2ESecret(t, key, [][2]string{{"TOKEN", "x"}}), 1)
		writeE2EWorkspace(t, fixture.source)
		writeE2EUploadFile(t, fixture.source, "uploads-files/att1.bin", "upload-bytes-one")
		writeE2EUploadFile(t, fixture.source, "uploads-files/att2.bin", "upload-bytes-two")
		label2 := "otter"
		if duplicateLabel {
			label2 = "fox"
		}
		insertE2EConversation(t, fixture.source, "cv1", "First room", "ag1", "fox", "", 1)
		insertE2EMessage(t, fixture.source, "cv1", "mm1", 1, "user", "text", "hello there", "{}")
		insertE2EMessage(t, fixture.source, "cv1", "mm2", 2, "assistant", "thought", "thinking it over", "{}")
		insertE2EMessage(t, fixture.source, "cv1", "mm3", 3, "assistant", "tool", "", `{"toolCallId":"tc1","name":"read","rawInput":{"path":"x"},"rawOutput":{"bytes":3},"status":"completed"}`)
		insertE2EMessage(t, fixture.source, "cv1", "mm4", 4, "system", "error", "something failed", "{}")
		insertE2EMessage(t, fixture.source, "cv1", "mm5", 5, "system", "notice", "just a notice", "{}")
		insertE2EConversation(t, fixture.source, "cv2", "Second room", "ag1", label2, "", 0)
		insertE2EMessage(t, fixture.source, "cv2", "mm6", 1, "user", "text", "with attachment", "{}")
		insertE2EUpload(t, fixture.source, "up1", "cv2", "mm6", "att1.bin", "application/octet-stream", "uploads-files/att1.bin", len("upload-bytes-one"))
		insertE2EUpload(t, fixture.source, "up2", "cv1", "", "att2.bin", "application/octet-stream", "uploads-files/att2.bin", len("upload-bytes-two"))
		return fixture
	}

	t.Run("complete lifecycle", func(t *testing.T) {
		fixture := build(t, false)
		code, stdout, stderr := migrateArgv(fixture, "--only", "projects,workspace,uploads,conversations,agents,mcp")
		if code != 0 {
			t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		for _, want := range []string{"Result: complete", "conversations: complete (imported 2", "uploads: complete (imported 2", "workspace: complete (imported 2", "messages: complete (imported 6"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("stdout missing %q:\n%s", want, stdout)
			}
		}

		// Rooms readable through the target repository with exact timestamps and order.
		convs := repoconversation.NewConversationRepository(filepath.Join(fixture.target, "conversations"))
		infos, err := convs.List(ctx1())
		if err != nil {
			t.Fatal(err)
		}
		if len(infos) != 2 {
			t.Fatalf("rooms = %d", len(infos))
		}
		var first drepo.ConversationInfo
		for _, info := range infos {
			if info.Title == "First room" {
				first = info
			}
		}
		if first.ID == "" {
			t.Fatal("first room missing")
		}
		if !first.CreatedAt.Equal(time.UnixMilli(1700000000001).UTC()) {
			t.Fatalf("createdAt = %v", first.CreatedAt)
		}
		loaded, err := convs.Load(ctx1(), first.ID)
		if err != nil {
			t.Fatal(err)
		}
		history := loaded.Messages()
		if len(history) != 5 {
			t.Fatalf("first room messages = %d", len(history))
		}
		if history[0].Content() != "hello there" || history[0].Role().String() != "user" {
			t.Fatalf("first message mismatch")
		}
		if !history[0].CreatedAt().Equal(time.UnixMilli(1700000000002).UTC()) {
			t.Fatalf("message timestamp = %v", history[0].CreatedAt())
		}
		// error/notice became system text messages.
		if history[3].Role().String() != "system" || history[3].Content() != "something failed" {
			t.Fatalf("error message mapping wrong: %+v", history[3].Content())
		}
		// pinned preserved.
		if !loaded.Pinned() {
			t.Fatal("pinned not preserved")
		}

		// Upload files exist with meta and matching content.
		uploadDirs, err := filepath.Glob(filepath.Join(fixture.target, "uploads", "u_*"))
		if err != nil || len(uploadDirs) != 2 {
			t.Fatalf("upload dirs = %v err %v", uploadDirs, err)
		}
		// The attachment on cv2/mm6 resolves to upload://.
		var second string
		for _, info := range infos {
			if info.Title == "Second room" {
				second = info.ID
			}
		}
		loaded2, err := convs.Load(ctx1(), second)
		if err != nil {
			t.Fatal(err)
		}
		attMsg := loaded2.Messages()[0]
		if len(attMsg.Attachments()) != 1 || !strings.HasPrefix(attMsg.Attachments()[0].URI(), "upload://u_") {
			t.Fatalf("attachments = %+v", attMsg.Attachments())
		}

		// Workspace files copied with source bytes.
		for name, content := range map[string]string{"notes.txt": "workspace-notes", "data/values.csv": "1,2,3"} {
			raw, err := os.ReadFile(filepath.Join(fixture.workspaceRoot, "source", name))
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != content {
				t.Fatalf("workspace file %s = %q", name, raw)
			}
		}

		// Second run: idempotent no-op; verify passes.
		code, stdout, stderr = migrateArgv(fixture, "--only", "projects,workspace,uploads,conversations,agents,mcp")
		if code != 0 || !strings.Contains(stdout, "Result: idempotent no-op") {
			t.Fatalf("second run code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		code, stdout, stderr = migrateArgv(fixture, "--only", "projects,workspace,uploads,conversations,agents,mcp", "--verify")
		if code != 0 || !strings.Contains(stdout, "Result: verified complete") {
			t.Fatalf("verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}

		// Tamper one message line: verify fails, receipt goes failed, no repair.
		activePath := filepath.Join(fixture.target, "conversations", first.ID, "active.jsonl")
		raw, err := os.ReadFile(activePath)
		if err != nil {
			t.Fatal(err)
		}
		tampered := bytes.Replace(raw, []byte("hello there"), []byte("hello THERE"), 1)
		if bytes.Equal(tampered, raw) {
			t.Fatal("tamper no-op")
		}
		if err := os.WriteFile(activePath, tampered, 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, stderr = migrateArgv(fixture, "--only", "projects,workspace,uploads,conversations,agents,mcp", "--verify")
		if code != 1 || !strings.Contains(stderr, "VERIFY_FAILED") {
			t.Fatalf("tampered verify code=%d stderr=%s", code, stderr)
		}
		receiptRaw, err := os.ReadFile(filepath.Join(fixture.target, "migrations", "nusamation", "receipt.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(receiptRaw), `"status":"failed"`) && !strings.Contains(string(receiptRaw), `"status": "failed"`) {
			t.Fatal("receipt not failed after tamper verify")
		}
		// No repair: the tampered content is still there.
		after, _ := os.ReadFile(activePath)
		if !bytes.Equal(after, tampered) {
			t.Fatal("verify repaired target data")
		}
	})

	t.Run("duplicate label is partial and resumes", func(t *testing.T) {
		fixture := build(t, true)
		code, stdout, stderr := migrateArgv(fixture, "--only", "projects,workspace,uploads,conversations,agents,mcp")
		if code != 3 {
			t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "LABEL_RENAMED") || !strings.Contains(stdout, "labels: partial") {
			t.Fatalf("stdout missing label partial:\n%s", stdout)
		}
		// Second run resumes rather than no-op.
		code, stdout, stderr = migrateArgv(fixture, "--only", "projects,workspace,uploads,conversations,agents,mcp")
		if code != 3 || strings.Contains(stdout, "idempotent no-op") {
			t.Fatalf("resume code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
	})
}

func ctx1() context.Context { return context.Background() }

func insertE2ESetting(t *testing.T, source, key, value string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO settings(key,value,updated_at) VALUES(?,?,1700000000000)`, key, value); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateImportEndToEndPhaseB(t *testing.T) {
	fixture := newMigrationFixture(t)
	writeE2ESecretKey(t, fixture.source)
	insertE2EAgent(t, fixture.source, "ag1", "Alpha", "alpha-cli", "ask", "", 1)
	insertE2EConversation(t, fixture.source, "cv1", "Linked room", "ag1", "fox", "", 0)
	insertE2EMessage(t, fixture.source, "cv1", "mm1", 1, "user", "text", "hi", "{}")
	// settings: both channel documents, a plaintext telegram token canary, one
	// unknown key excluded from the mappable run by being absent here.
	insertE2ESetting(t, fixture.source, "channel.whatsapp.settings", `{"enabled":true,"sendTyping":false}`)
	insertE2ESetting(t, fixture.source, "channel.telegram.settings", `{"enabled":true}`)
	insertE2ESetting(t, fixture.source, "channel.telegram.token", "telegram-token-canary-zzt")
	db, err := sql.Open("sqlite", filepath.Join(fixture.source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Hour).UnixMilli()
	if _, err := db.Exec(`INSERT INTO automations(id,name,prompt,agent_id,conversation_id,schedule,cron,run_at,timezone,session_mode,expires_at,enabled,next_run_at,notify_channel,notify_target,created_at,updated_at)
		VALUES('au1','Nightly','summarize','ag1','cv1','cron','0 3 * * *',0,'UTC','isolated',0,1,1111111111111,'','',1700000000000,1700000001000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO automation_runs(id,automation_id,scheduled_at,started_at,ended_at,conversation_id,turn_id,status,error)
		VALUES('ru1','au1',1700000000000,1700000000100,1700000000200,'cv1','tt1','completed','')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO approval_rules(id,scope,agent_id,conversation_id,tool_name,tool_kind,action,created_at)
		VALUES('ar1','conversation','','cv1','','read','allow',1700000000000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO channel_links(id,conversation_id,channel,external_id,thread_id,display_name,is_group,created_at)
		VALUES('cl1','cv1','whatsapp','628123@s.whatsapp.net','','Family',1,1700000000000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO whatsapp_messages(chat_jid,message_id,sender_jid,sender_name,chat_name,timestamp_ms,from_me,is_group,text,raw_json,is_live,receipt)
		VALUES('628123@s.whatsapp.net','wm1','628999@s.whatsapp.net','Budi','Family',1700000000000,0,1,'hello migration canary text','{"k":1}',0,'')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO whatsapp_messages(chat_jid,message_id,sender_jid,timestamp_ms,from_me,is_group,text,raw_json)
		VALUES('628123@s.whatsapp.net','wm2','me@s.whatsapp.net',1700000001000,1,1,'second message','{}')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_ = future

	code, stdout, stderr := migrateArgv(fixture, "--only", "agents,settings,conversations,automations,automation-runs,approval-rules,channel-links,channel-history")
	if code != 0 {
		t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"Result: complete",
		"automations: complete (imported 1",
		"automation-runs: complete (imported 1",
		"approval-rules: complete (imported 1",
		"channel-links: complete (imported 1",
		"channel-history: complete (imported 2",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("missing %q in:\n%s", want, stdout)
		}
	}

	// The automation row exists with a recomputed next_run_at — never the
	// source value 1111111111111.
	targetDB, err := sql.Open("sqlite", filepath.Join(fixture.target, "nusashell.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer targetDB.Close()
	var nextRun int64
	var schedKind, tz string
	if err := targetDB.QueryRow(`SELECT schedule_kind, timezone, next_run_at FROM automations`).Scan(&schedKind, &tz, &nextRun); err != nil {
		t.Fatalf("automation row: %v", err)
	}
	if schedKind != "cron" || tz != "UTC" {
		t.Fatalf("schedule = %q %q", schedKind, tz)
	}
	if nextRun == 1111111111111*1000000 || nextRun == 1111111111111 {
		t.Fatalf("next_run_at was copied from source: %d", nextRun)
	}
	if nextRun == 0 {
		t.Fatalf("next_run_at not recomputed")
	}

	// The exact approval rule exists; the run landed with terminal status.
	var ruleCount, runCount int
	targetDB.QueryRow(`SELECT COUNT(*) FROM approval_rules`).Scan(&ruleCount)
	targetDB.QueryRow(`SELECT COUNT(*) FROM automation_runs WHERE status = 'completed'`).Scan(&runCount)
	if ruleCount != 1 || runCount != 1 {
		t.Fatalf("rules=%d runs=%d", ruleCount, runCount)
	}

	// Channel link row and wa history rows exist; FTS finds the canary text.
	var linkCount, msgCount, ftsCount int
	targetDB.QueryRow(`SELECT COUNT(*) FROM channel_links WHERE channel = 'whatsapp'`).Scan(&linkCount)
	targetDB.QueryRow(`SELECT COUNT(*) FROM chat_messages`).Scan(&msgCount)
	targetDB.QueryRow(`SELECT COUNT(*) FROM chat_messages WHERE text LIKE '%hello migration canary text%'`).Scan(&ftsCount)
	if linkCount != 1 || msgCount != 2 || ftsCount != 1 {
		t.Fatalf("links=%d messages=%d fts=%d", linkCount, msgCount, ftsCount)
	}

	// The telegram token canary is in the vault, never in plaintext files.
	secretsPath := filepath.Join(fixture.target, "secrets.db")
	if _, err := os.Stat(secretsPath); err != nil {
		t.Fatalf("secrets.db: %v", err)
	}
	scanTarget := treeManifest(t, fixture.target)
	for path := range scanTarget {
		if strings.HasSuffix(path, "secrets.db") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(fixture.target, path))
		if err == nil && strings.Contains(string(raw), "telegram-token-canary-zzt") {
			t.Fatalf("canary leaked into %s", path)
		}
	}
	if strings.Contains(stdout+stderr, "telegram-token-canary-zzt") {
		t.Fatalf("canary leaked into output")
	}

	// Second run is an idempotent no-op; verify passes.
	code, stdout, stderr = migrateArgv(fixture, "--only", "agents,settings,conversations,automations,automation-runs,approval-rules,channel-links,channel-history")
	if code != 0 || !strings.Contains(stdout, "Result: idempotent no-op") {
		t.Fatalf("second run code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	code, stdout, stderr = migrateArgv(fixture, "--only", "agents,settings,conversations,automations,automation-runs,approval-rules,channel-links,channel-history", "--verify")
	if code != 0 || !strings.Contains(stdout, "verified") {
		t.Fatalf("verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}

func sealE2ERaw(t *testing.T, key []byte, plaintext string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	sealed := aead.Seal(nil, nonce, []byte(plaintext), nil)
	return base64.RawStdEncoding.EncodeToString(append(nonce, sealed...))
}

func TestMigrateImportEndToEndBrowser(t *testing.T) {
	fixture := newMigrationFixture(t)
	key := writeE2ESecretKey(t, fixture.source)
	insertE2EAgent(t, fixture.source, "ag1", "Alpha", "alpha-cli", "ask", "", 1)
	insertE2EConversation(t, fixture.source, "cv1", "Browsing room", "ag1", "fox", "", 0)
	insertE2EMessage(t, fixture.source, "cv1", "mm1", 1, "user", "text", "hi", "{}")
	db, err := sql.Open("sqlite", filepath.Join(fixture.source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO browser_history(profile,url,title,visits,visited_at) VALUES('default','https://example.com','Example',3,1700000000000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO browser_credentials(id,profile,origin,username,password_enc,created_at,updated_at) VALUES('bc1','default','https://example.com','user@example.com',?,1700000000000,1700000001000)`,
		sealE2ERaw(t, key, "browser-password-canary-qpl")); err != nil {
		t.Fatal(err)
	}
	db.Close()
	// One recording: meta + events + one artifact.
	recDir := filepath.Join(fixture.source, "browser-recordings", "rec1")
	if err := os.MkdirAll(filepath.Join(recDir, "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	meta := `{"id":"rec1","sessionId":"s1","conversationId":"cv1","profile":"default","status":"recording","env":"local","createdAt":1700000000000,"startedAt":1700000000000,"lastSeq":2,"counts":{"events":2}}`
	if err := os.WriteFile(filepath.Join(recDir, "meta.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	events := "{\"seq\":1,\"ts\":1700000000000,\"origin\":\"cdp\",\"type\":\"navigate\",\"data\":{}}\n{\"seq\":2,\"ts\":1700000000100,\"origin\":\"cdp\",\"type\":\"click\",\"data\":{}}\n"
	if err := os.WriteFile(filepath.Join(recDir, "events.jsonl"), []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "artifacts", "shot.txt"), []byte("artifact-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Full default selection — every surface is implemented now.
	code, stdout, stderr := migrateArgv(fixture)
	if code != 0 {
		t.Fatalf("import code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"Result: complete",
		"browser-history: complete (imported 1",
		"browser-logins: complete (imported 1",
		"browser-recordings: complete (imported 1",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("missing %q in:\n%s", want, stdout)
		}
	}

	// History row: exact visits, never incremented.
	targetDB, err := sql.Open("sqlite", filepath.Join(fixture.target, "nusashell.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer targetDB.Close()
	var visits, visitedAt int64
	var title string
	if err := targetDB.QueryRow(`SELECT title, visits, visited_at FROM browser_history WHERE profile = 'default' AND url = 'https://example.com'`).Scan(&title, &visits, &visitedAt); err != nil {
		t.Fatalf("history row: %v", err)
	}
	if visits != 3 || title != "Example" || visitedAt != 1700000000000 {
		t.Fatalf("history = %q %d %d", title, visits, visitedAt)
	}

	// Login: password reads back through the target repository.
	vault, err := reposecret.New(filepath.Join(fixture.target, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	logins := repobrowserlogin.New(targetDB, vault)
	var loginID string
	if err := targetDB.QueryRow(`SELECT id FROM browser_logins WHERE profile = 'default'`).Scan(&loginID); err != nil {
		t.Fatalf("login row: %v", err)
	}
	password, err := logins.Password(context.Background(), loginID)
	if err != nil {
		t.Fatalf("password read: %v", err)
	}
	if password != "browser-password-canary-qpl" {
		t.Fatalf("password mismatch")
	}

	// Recording: directory exists, events/artifact byte-identical, meta rewritten.
	targetRec := filepath.Join(fixture.target, "recordings", "rec1")
	eventsRaw, err := os.ReadFile(filepath.Join(targetRec, "events.jsonl"))
	if err != nil || string(eventsRaw) != events {
		t.Fatalf("events not byte-identical: %v", err)
	}
	artifactRaw, err := os.ReadFile(filepath.Join(targetRec, "artifacts", "shot.txt"))
	if err != nil || string(artifactRaw) != "artifact-bytes" {
		t.Fatalf("artifact not byte-identical: %v", err)
	}
	metaRaw, err := os.ReadFile(filepath.Join(targetRec, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var metaDoc struct {
		ConversationID    string `json:"conversationId"`
		Status            string `json:"status"`
		InterruptedReason string `json:"interruptedReason"`
	}
	if err := json.Unmarshal(metaRaw, &metaDoc); err != nil {
		t.Fatal(err)
	}
	// The conversation id must be the mapped room id — rooms live as
	// directories, so read it from the conversations store.
	rooms, _ := filepath.Glob(filepath.Join(fixture.target, "conversations", "c_*"))
	if len(rooms) != 1 {
		t.Fatalf("rooms = %v", rooms)
	}
	mappedRoom := filepath.Base(rooms[0])
	if metaDoc.ConversationID != mappedRoom {
		t.Fatalf("meta conversationId = %q, want mapped room %q", metaDoc.ConversationID, mappedRoom)
	}
	if metaDoc.Status != "interrupted" || metaDoc.InterruptedReason == "" {
		t.Fatalf("meta status = %q reason %q", metaDoc.Status, metaDoc.InterruptedReason)
	}

	// Canary scan: the password never appears outside secrets.db.
	for path := range treeManifest(t, fixture.target) {
		if strings.HasSuffix(path, "secrets.db") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(fixture.target, path))
		if err == nil && strings.Contains(string(raw), "browser-password-canary-qpl") {
			t.Fatalf("canary leaked into %s", path)
		}
	}
	if strings.Contains(stdout+stderr, "browser-password-canary-qpl") {
		t.Fatalf("canary leaked into output")
	}

	// Second run: idempotent no-op. Verify passes.
	code, stdout, stderr = migrateArgv(fixture)
	if code != 0 || !strings.Contains(stdout, "Result: idempotent no-op") {
		t.Fatalf("second run code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	code, stdout, stderr = migrateArgv(fixture, "--verify")
	if code != 0 || !strings.Contains(stdout, "verified") {
		t.Fatalf("verify code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}

	// Tamper the recording: verify fails.
	eventsFile := filepath.Join(targetRec, "events.jsonl")
	if err := os.WriteFile(eventsFile, append(eventsRaw, 'x'), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, _ = migrateArgv(fixture, "--verify")
	if code != 1 {
		t.Fatalf("tampered verify code=%d", code)
	}
}

func TestMigrateImportArchivedAndRoomUploadIssues(t *testing.T) {
	fixture := newMigrationFixture(t)
	writeE2ESecretKey(t, fixture.source)
	insertE2EAgent(t, fixture.source, "ag1", "Alpha", "alpha-cli", "ask", "", 1)
	insertE2EConversation(t, fixture.source, "cv1", "Archived room", "ag1", "fox", "", 0)
	insertE2EMessage(t, fixture.source, "cv1", "mm1", 1, "user", "text", "hi", "{}")
	db, err := sql.Open("sqlite", filepath.Join(fixture.source, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE conversations SET archived = 1 WHERE id = 'cv1'`); err != nil {
		t.Fatal(err)
	}
	// Room-level upload: message_id empty.
	writeE2EUploadFile(t, fixture.source, "uploads-files/room.bin", "room-level-bytes")
	if _, err := db.Exec(`INSERT INTO uploads(id,conversation_id,message_id,name,mime,size,path,created_at) VALUES('up-room','cv1','','room.bin','application/octet-stream',16,'uploads-files/room.bin',1700000000000)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	code, stdout, stderr := migrateArgv(fixture)
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "FIELD_NOT_PORTABLE") {
		t.Fatalf("missing FIELD_NOT_PORTABLE in:\n%s", stdout)
	}
	// Both issues are exit-neutral warnings: the run still completes.
	if !strings.Contains(stdout, "Result: complete") {
		t.Fatalf("archived/room-upload issues must not flip the run partial:\n%s", stdout)
	}
}

func TestMigrationReportPrintsWhatsAppDeviceNote(t *testing.T) {
	report := appmigration.Report{
		Mode:        appmigration.ModeImport,
		Result:      "complete",
		ReceiptPath: "/target/migrations/receipt.json",
		Selection: domain.Selection{
			Requested: []domain.SurfaceID{domain.SurfaceWhatsAppDevice},
			Effective: []domain.SurfaceID{domain.SurfaceWhatsAppDevice},
		},
		Surfaces: domain.NewSurfaceResults(),
	}
	report.Surfaces[domain.SurfaceWhatsAppDevice] = domain.SurfaceResult{State: domain.SurfaceComplete, Counts: domain.Counts{Source: 1, Imported: 1}}
	var out strings.Builder
	renderMigrationReport(&out, report)
	if !strings.Contains(out.String(), "Note: the WhatsApp device store was copied. Stop NusaMation before starting NusaShell; if WhatsApp rejects the copied device, re-pair it from the web UI.") {
		t.Fatalf("note missing from report:\n%s", out.String())
	}

	report.Mode = appmigration.ModeDryRun
	out.Reset()
	renderMigrationReport(&out, report)
	if strings.Contains(out.String(), "Note: the WhatsApp device store was copied.") {
		t.Fatalf("dry-run unexpectedly printed copy note:\n%s", out.String())
	}
}
