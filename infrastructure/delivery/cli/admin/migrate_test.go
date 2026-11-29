package admin

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"database/sql"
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
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/control"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation"
	migrationtarget "github.com/jahrulnr/nusashell/infrastructure/repository/migration/target"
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
CREATE TABLE agents(id TEXT PRIMARY KEY,env_enc TEXT NOT NULL DEFAULT '',approval_policy TEXT NOT NULL DEFAULT 'ask',enabled INTEGER NOT NULL DEFAULT 1);
CREATE TABLE mcp_servers(id TEXT PRIMARY KEY,transport TEXT NOT NULL DEFAULT 'stdio',env_enc TEXT NOT NULL DEFAULT '',headers_enc TEXT NOT NULL DEFAULT '');
CREATE TABLE projects(id TEXT PRIMARY KEY,name TEXT NOT NULL,root_paths TEXT NOT NULL);
CREATE TABLE conversations(id TEXT PRIMARY KEY,agent_id TEXT NOT NULL,project_id TEXT NOT NULL DEFAULT '',label TEXT NOT NULL DEFAULT '');
CREATE TABLE messages(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL,seq INTEGER NOT NULL,role TEXT NOT NULL,kind TEXT NOT NULL DEFAULT 'text');
CREATE TABLE uploads(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL DEFAULT '',message_id TEXT NOT NULL DEFAULT '',path TEXT NOT NULL,size INTEGER NOT NULL);
CREATE TABLE automations(id TEXT PRIMARY KEY,agent_id TEXT NOT NULL,conversation_id TEXT NOT NULL DEFAULT '',schedule TEXT NOT NULL,timezone TEXT NOT NULL);
CREATE TABLE automation_runs(id TEXT PRIMARY KEY,automation_id TEXT NOT NULL,conversation_id TEXT NOT NULL DEFAULT '',status TEXT NOT NULL);
CREATE TABLE approval_rules(id TEXT PRIMARY KEY,scope TEXT NOT NULL,agent_id TEXT NOT NULL DEFAULT '',conversation_id TEXT NOT NULL DEFAULT '',tool_name TEXT NOT NULL DEFAULT '',tool_kind TEXT NOT NULL,action TEXT NOT NULL);
CREATE TABLE channel_links(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL,channel TEXT NOT NULL);
CREATE TABLE whatsapp_messages(chat_jid TEXT NOT NULL,message_id TEXT NOT NULL);
CREATE TABLE browser_history(profile TEXT NOT NULL,url TEXT NOT NULL,visits INTEGER NOT NULL);
CREATE TABLE browser_credentials(id TEXT PRIMARY KEY,password_enc TEXT NOT NULL);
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

	request := dryRunRequest(fixture)
	request.Mode = appmigration.ModeImport
	code, _, stderr = runMigrationCLI(t, request)
	if code != 1 || !strings.Contains(stderr, "MIGRATION_INCOMPLETE:") {
		t.Fatalf("default code=%d stderr=%s", code, stderr)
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
		if !strings.Contains(stdout, "Selection: messages\n") || !strings.Contains(stdout, "Effective: agents, secrets, projects, workspace, conversations, uploads, browser-recordings, messages\n") {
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
	if code != 1 || !strings.Contains(stderr, "MIGRATION_INCOMPLETE:") || strings.Contains(stdout, "idempotent no-op") {
		t.Fatalf("partial import code=%d stdout=%s stderr=%s", code, stdout, stderr)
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
