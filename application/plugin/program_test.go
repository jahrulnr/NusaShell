package appplugin

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/migration"
)

// fakePrograms is the PluginProgramInstaller test double: installs flip a
// map, nothing touches the network.
type fakePrograms struct {
	supported  bool
	installed  map[string]string
	installErr error
	installs   int
	removed    []string
	swept      []string
}

func newFakePrograms() *fakePrograms {
	return &fakePrograms{supported: true, installed: map[string]string{}}
}

func (f *fakePrograms) Build(app *valueobject.PluginApp) (valueobject.PluginProgramBuild, bool) {
	if app == nil || app.Program == nil {
		return valueobject.PluginProgramBuild{}, false
	}
	return valueobject.PluginProgramBuild{Command: "bin/mailprog"}, f.supported
}
func (f *fakePrograms) Supported(app *valueobject.PluginApp) bool { _, ok := f.Build(app); return ok }

// CommandPath answers only the pinned version — a different staged version
// does not count, matching the real installer.
func (f *fakePrograms) CommandPath(id valueobject.PluginID, app *valueobject.PluginApp) string {
	if app == nil || app.Program == nil || f.installed[id.Name()] != app.Program.Version {
		return ""
	}
	return filepath.Join("/programs", id.Name(), app.Program.Version, "bin/mailprog")
}
func (f *fakePrograms) FoundVersion(id valueobject.PluginID, app *valueobject.PluginApp) string {
	return f.installed[id.Name()]
}
func (f *fakePrograms) Install(_ context.Context, id valueobject.PluginID, app *valueobject.PluginApp, report func(dservice.ProgramProgress)) error {
	f.installs++
	if f.installErr != nil {
		return f.installErr
	}
	if report != nil {
		report(dservice.ProgramProgress{Phase: dservice.ProgramPhaseDone})
	}
	f.installed[id.Name()] = app.Program.Version
	return nil
}
func (f *fakePrograms) Prune(valueobject.PluginID, string) error { return nil }
func (f *fakePrograms) Remove(id valueobject.PluginID) error {
	f.removed = append(f.removed, id.Name())
	delete(f.installed, id.Name())
	return nil
}
func (f *fakePrograms) Sweep(keep []string) error { f.swept = keep; return nil }

var programPluginManifest = `{"name":"mailtest","version":"1.0.0","description":"Mail test",
	"mcpServers":{"mail":{"command":"${NUSASHELL_PROGRAM}","args":["mcp"],"env":{"PW":"${user_config.password}"}}},
	"userConfig":{
		"address":{"type":"string","required":true},
		"password":{"type":"string","sensitive":true,"required":true},
		"imap_server":{"type":"string"},
		"allow_write":{"type":"boolean","default":false}},
	"nusashell":{
		"program":{"name":"mailprog","title":"Mail Program","version":"1.0.0","base":"https://example.test/v1/",
			"builds":{"linux/amd64":{"file":"mail.tgz","sha256":"` + strings.Repeat("a", 64) + `","size":10,"command":"bin/mailprog"}}},
		"files":{"mail.toml":"mail.toml.tmpl"},
		"argsWhen":[{"server":"mail","setting":"allow_write","args":["--allow-write"]}],
		"requiredWhen":[{"setting":"allow_write","requires":"imap_server"}],
		"check":{"server":"mail","settings":["address","password","imap_server"],"args":["check"],
			"failures":[{"match":"LOGIN","text":"bad login"}]},
		"presets":{"setting":"address","options":[{"title":"Gmail","domains":["gmail.com"],"values":{"imap_server":"imap.gmail.com"}}]}}}`

const programMarketplace = `{"name":"nusashell-recommended","plugins":[
	{"name":"mailtest","source":"./mailtest","version":"1.0.0"}]}`

// fakeChecker adapts a check function to the PluginChecker port.
type fakeChecker func(ctx context.Context, command string, args []string, env []string) (string, error)

func (f fakeChecker) Check(ctx context.Context, command string, args []string, env []string) (string, error) {
	return f(ctx, command, args, env)
}

func openAppWithPrograms(t *testing.T, embedded fs.FS, programs *fakePrograms, checker dservice.PluginChecker) (*App, *repoplugin.Repository, string, *reposecret.Store) {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(root, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files := repoplugin.New(db, filepath.Join(root, "plugins"))
	secrets, err := reposecret.New(filepath.Join(root, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	now := time.Unix(1000, 0)
	return New(Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files,
		Fetcher: serviceplugin.NewFetcher(embedded), Secrets: secrets, Accounts: files, Recommended: embedded,
		LookPath: allFound, GOOS: "linux", Now: func() time.Time { return now },
		Programs: programs, Checker: checker}), files, root, secrets
}

func programTestFS() fstest.MapFS {
	return fstest.MapFS{
		".claude-plugin/marketplace.json":     {Data: []byte(programMarketplace)},
		"mailtest/.claude-plugin/plugin.json": {Data: []byte(programPluginManifest)},
		"mailtest/mail.toml.tmpl":             {Data: []byte("addr = {{q .address}}\n")},
	}
}

func installMailtest(t *testing.T, app *App) valueobject.PluginID {
	t.Helper()
	v, err := app.InstallFromMarketplace(context.Background(), valueobject.RecommendedMarketplace, "mailtest", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.ParsePluginID(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestProgramLifecycle(t *testing.T) {
	ctx := context.Background()
	programs := newFakePrograms()
	programs.installErr = errors.New("boom")
	var checkEnv []string
	checkRun := func(_ context.Context, _ string, _ []string, env []string) (string, error) {
		checkEnv = env
		return "imap: LOGIN failed", errors.New("exit status 1")
	}
	app, files, root, secrets := openAppWithPrograms(t, programTestFS(), programs, fakeChecker(checkRun))
	id := installMailtest(t, app)

	// The install-time program fetch runs in the background; once it has
	// failed, the view reports missing with the reason, and enabling is
	// refused.
	<-app.programJobSnapshot(id).done
	v, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if v.Program == nil || v.Program.State != valueobject.ProgramMissing {
		t.Fatalf("program view = %+v", v.Program)
	}
	if v.Program.Error == "" {
		t.Fatal("program view lost the install error")
	}
	if _, err := app.Enable(ctx, id); err == nil || apperror.As(err).StatusCode() != 409 {
		t.Fatalf("enable without program: %v", err)
	}

	// The settings check needs the program too.
	if _, err := app.Configure(ctx, id, map[string]string{"address": "a@b.c", "password": "pw"}, nil); err == nil {
		t.Fatal("configure without program succeeded")
	} else if apperror.As(err).Code() != "plugin_program_missing" {
		t.Fatalf("configure error = %v", err)
	}

	// Install the program — the call joins the background job — then a
	// failing check stores nothing, vault included.
	programs.installErr = nil
	if err := app.InstallProgram(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	v, err = app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if v.Program == nil || v.Program.State != valueobject.ProgramReady {
		t.Fatalf("program after install = %+v", v.Program)
	}
	_, err = app.Configure(ctx, id, map[string]string{"address": "a@b.c", "password": "hunter2"}, nil)
	if err == nil || apperror.As(err).Code() != "plugin_check_failed" {
		t.Fatalf("check failure = %v", err)
	}
	if !strings.Contains(apperror.As(err).Error(), "bad login") {
		t.Fatalf("check failure message = %v", err)
	}
	if _, err := secrets.Get(ctx, drepo.PluginSecretKey(id, "password")); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("secret stored despite failed check: %v", err)
	}

	// A passing check stores config; the check saw the secret only through
	// the environment.
	app.checker = fakeChecker(func(_ context.Context, _ string, _ []string, env []string) (string, error) {
		checkEnv = env
		return "", nil
	})
	v, err = app.Configure(ctx, id, map[string]string{"address": "a@b.c", "password": "hunter2", "imap_server": "imap.x", "allow_write": "true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(checkEnv, "\n")
	if !strings.Contains(joined, "PW=hunter2") {
		t.Fatalf("check env missing secret: %q", joined)
	}

	// Enable succeeds; the MCP projection renders the files once, carries
	// the program path and the argsWhen argument.
	enabled, err := app.Enable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled.View.Enabled {
		t.Fatal("plugin not enabled")
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "plugins", "data", id.String())
	rendered, err := os.ReadFile(filepath.Join(dataDir, "mail.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rendered), "hunter2") {
		t.Fatal("rendered file contains the secret")
	}
	if !strings.Contains(string(rendered), `"a@b.c"`) {
		t.Fatalf("rendered file = %q", rendered)
	}
	var mail *aggregate.MCPServer
	for i := range servers {
		if strings.Contains(servers[i].Name(), "mailtest") {
			mail = &servers[i]
		}
	}
	if mail == nil {
		t.Fatalf("no mailtest server in %+v", servers)
	}
	if mail.Command() != "/programs/mailtest/1.0.0/bin/mailprog" {
		t.Fatalf("command = %q", mail.Command())
	}
	found := false
	for _, arg := range mail.Args() {
		if arg == "--allow-write" {
			found = true
		}
	}
	if !found {
		t.Fatalf("args = %v", mail.Args())
	}

	// Uninstall removes the program folder too.
	if err := app.Uninstall(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if len(programs.removed) != 1 || programs.removed[0] != "mailtest" {
		t.Fatalf("programs removed = %v", programs.removed)
	}
	if _, err := files.Get(ctx, id); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("plugin still stored: %v", err)
	}
}

func TestNonBuiltinProgramBlockIgnored(t *testing.T) {
	ctx := context.Background()
	programs := newFakePrograms()
	app, _, _, _ := openAppWithPrograms(t, programTestFS(), programs, nil)

	// Install the same manifest from a plain path source: the block parses
	// but is listed unsupported and nothing program-shaped happens.
	dir := t.TempDir()
	pkg := filepath.Join(dir, "mailtest")
	if err := os.MkdirAll(filepath.Join(pkg, ".claude-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, err := fs.ReadFile(programTestFS(), "mailtest/.claude-plugin/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, ".claude-plugin", "plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	tmpl, _ := fs.ReadFile(programTestFS(), "mailtest/mail.toml.tmpl")
	if err := os.WriteFile(filepath.Join(pkg, "mail.toml.tmpl"), tmpl, 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: pkg}, "")
	if err != nil {
		t.Fatal(err)
	}
	unsupported := false
	for _, item := range v.Components.Unsupported {
		if item == "nusashell" {
			unsupported = true
		}
	}
	if !unsupported {
		t.Fatalf("unsupported = %v", v.Components.Unsupported)
	}
	if v.Program != nil {
		t.Fatalf("non-builtin plugin reports a program: %+v", v.Program)
	}
	if programs.installs != 0 {
		t.Fatal("non-builtin install fetched a program")
	}

	// Its MCP server cannot launch — the program variable stays unresolved
	// and the projection skips it rather than spawning a bogus command.
	id, _ := valueobject.ParsePluginID(v.ID)
	if _, err := app.Configure(ctx, id, map[string]string{"address": "a@b.c", "password": "pw", "imap_server": "i"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range servers {
		if strings.Contains(s.Name(), "mailtest") {
			t.Fatalf("non-builtin program server projected: %+v", s)
		}
	}
}
