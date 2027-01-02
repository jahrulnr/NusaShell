package appplugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/migration"
)

type fakeFetcher struct {
	dir      string
	revision string
	fetch    func(valueobject.PluginSource) (string, string, func(), error)
}

func (f fakeFetcher) Fetch(_ context.Context, src valueobject.PluginSource) (string, string, func(), error) {
	if f.fetch != nil {
		return f.fetch(src)
	}
	return f.dir, f.revision, func() {}, nil
}

func (f fakeFetcher) FetchMarketplace(ctx context.Context, src valueobject.PluginSource, _ []valueobject.PluginMarketplaceEntry) (string, string, func(), error) {
	return f.Fetch(ctx, src)
}

func openApp(t *testing.T, fetcher dservice.PluginFetcher) (*App, *repoplugin.Repository, string, *reposecret.Store) {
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
	return New(Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: fetcher, Secrets: secrets, Now: func() time.Time { return now }}), files, root, secrets
}

func writeAppPackage(t *testing.T, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	if manifest != "" {
		if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "skills", "s"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "skills", "s", "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

type staticCommandEnvironment []string

func (e staticCommandEnvironment) Environ() []string { return append([]string(nil), e...) }

func TestPluginLaunchExpandsTheInjectedCommandEnvironment(t *testing.T) {
	dir := writeAppPackage(t, `{"name":"demo","version":"1","description":"demo","mcpServers":{"local":{"command":"${PLUGIN_TEST_BIN}/runme"}}}`)
	app, _, _, _ := openApp(t, fakeFetcher{dir: dir})
	app.environment = staticCommandEnvironment{"PLUGIN_TEST_BIN=/login/bin"}
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
	v, err := app.Install(context.Background(), src, "")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	_, err = app.Enable(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].Command() != "/login/bin/runme" {
		t.Fatalf("expanded command = %+v", servers)
	}
}

func TestInstallStartsDisabledAndReinstallKeepsEnabled(t *testing.T) {
	dir := writeAppPackage(t, `{"name":"demo","version":"1","description":"demo","mcpServers":{"local":{"command":"runme","args":["--x"]}}}`)
	app, _, _, _ := openApp(t, fakeFetcher{dir: dir})
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
	v, err := app.Install(context.Background(), src, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Enabled || v.ID != "demo@direct" || v.Version != "1" || len(v.Components.Skills) != 1 {
		t.Fatalf("install view = %+v", v)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	enabled, err := app.Enable(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled.View.Enabled || len(enabled.MCPCommands) != 1 || enabled.MCPCommands[0].Command != "runme" {
		t.Fatalf("enable = %+v", enabled)
	}
	v, err = app.Install(context.Background(), src, "")
	if err != nil {
		t.Fatal(err)
	}
	if !v.Enabled {
		t.Fatal("reinstall lost enabled state")
	}
}

func TestUpdateRevisionNoopAndUninstallKeepData(t *testing.T) {
	dir := writeAppPackage(t, "")
	revision := "1234567890abcdef1234567890abcdef12345678"
	app, files, _, _ := openApp(t, fakeFetcher{dir: dir, revision: revision})
	src := valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: "https://example.test/repo"}
	v, err := app.Install(context.Background(), src, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != revision[:12] {
		t.Fatalf("version = %q", v.Version)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	updated, noop, err := app.Update(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !noop || updated.Version != v.Version {
		t.Fatalf("updated/noop = %+v/%v", updated, noop)
	}
	data, err := files.DataDir(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "state"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app.Uninstall(context.Background(), id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(data); err != nil {
		t.Fatalf("data removed: %v", err)
	}
	if _, err := app.Get(context.Background(), id); err == nil {
		t.Fatal("plugin still readable after uninstall")
	}
}

func TestInstallFromADifferentSourceConflictsBeforeStore(t *testing.T) {
	first := writeAppPackage(t, `{"name":"demo","version":"1"}`)
	second := writeAppPackage(t, `{"name":"demo","version":"2"}`)
	fetcher := fakeFetcher{fetch: func(src valueobject.PluginSource) (string, string, func(), error) {
		if src.Path == second {
			return second, "", func() {}, nil
		}
		return first, "", func() {}, nil
	}}
	app, _, storageRoot, _ := openApp(t, fetcher)
	ctx := context.Background()
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: first}
	if _, err := app.Install(ctx, src, ""); err != nil {
		t.Fatal(err)
	}
	other := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: second}
	_, err := app.Install(ctx, other, "")
	if apperror.As(err).StatusCode() != 409 || err == nil || !strings.Contains(err.Error(), "already installed from "+first) {
		t.Fatalf("conflicting install err = %v", err)
	}
	cache := filepath.Join(storageRoot, "plugins", "cache", "direct", "demo")
	entries, readErr := os.ReadDir(cache)
	if readErr != nil || len(entries) != 1 || entries[0].Name() != "1" {
		t.Fatalf("cache versions after refused install = %v, %v", entries, readErr)
	}
	if _, err := app.Install(ctx, src, ""); err != nil {
		t.Fatalf("same source is a reinstall: %v", err)
	}
}

func TestUpdateRejectsARenamedSourceBeforeStore(t *testing.T) {
	first := writeAppPackage(t, `{"name":"demo","version":"1"}`)
	renamed := writeAppPackage(t, `{"name":"renamed","version":"2"}`)
	current := first
	fetcher := fakeFetcher{fetch: func(valueobject.PluginSource) (string, string, func(), error) {
		return current, "", func() {}, nil
	}}
	app, _, storageRoot, _ := openApp(t, fetcher)
	ctx := context.Background()
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: first}
	v, err := app.Install(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	current = renamed
	_, _, err = app.Update(ctx, id)
	if apperror.As(err).StatusCode() != 409 || err == nil || !strings.Contains(err.Error(), "the source now names plugin renamed@direct") {
		t.Fatalf("renamed update err = %v", err)
	}
	entries, readErr := os.ReadDir(filepath.Join(storageRoot, "plugins", "cache", "direct", "demo"))
	if readErr != nil || len(entries) != 1 || entries[0].Name() != "1" {
		t.Fatalf("cache versions after refused update = %v, %v", entries, readErr)
	}
}

func TestEnableRefusesAPluginWithAHydrationProblem(t *testing.T) {
	dir := writeAppPackage(t, `{"name":"demo","version":"1"}`)
	app, files, _, _ := openApp(t, fakeFetcher{dir: dir})
	ctx := context.Background()
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
	v, err := app.Install(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	p, err := files.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(p.Dir()); err != nil {
		t.Fatal(err)
	}
	_, err = app.Enable(ctx, id)
	if apperror.As(err).StatusCode() != 409 || err == nil || !strings.Contains(err.Error(), "reinstall or update it first") {
		t.Fatalf("broken enable err = %v", err)
	}
	p, getErr := files.Get(ctx, id)
	if getErr != nil || p.Enabled() {
		t.Fatalf("broken plugin enabled/state = %v/%v", p, getErr)
	}
}

func TestMCPServersProjectionExpansionStableIDsAndSkipping(t *testing.T) {
	longServer := "a very.long/server-name-that-is-far-too-long"
	manifest := `{"name":"demo","version":"1","mcpServers":{
		"runner":{"command":"${CLAUDE_PLUGIN_ROOT}/bin/run","args":["--data=${PLUGIN_DATA}","${NO_SUCH_PLUGIN_ENV:-fallback}"],"env":{"TOKEN":"${user_config.token}"}},
		` + strconv.Quote(longServer) + `:{"command":"run-long"},
		"bad transport":{"type":"weird","command":"run-bad"}
	}}`
	dir := writeAppPackage(t, manifest)
	app, files, _, _ := openApp(t, fakeFetcher{dir: dir})
	ctx := context.Background()
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
	v, err := app.Install(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	if servers, err := app.MCPServers(ctx); err != nil || len(servers) != 0 {
		t.Fatalf("disabled plugin servers = %+v, %v", servers, err)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 2 {
		t.Fatalf("projected servers = %+v", servers)
	}
	byName := map[string]int{}
	for _, s := range servers {
		byName[s.Name()] = 1
		if s.ID() == "" || len(s.ID()) != len("mcp_plg")+20 {
			t.Fatalf("generated id = %q", s.ID())
		}
		if s.Name() == "demo_runner" {
			p, _ := files.Get(ctx, id)
			if s.Command() != p.Dir()+"/bin/run" {
				t.Fatalf("expanded command = %q, root %q", s.Command(), p.Dir())
			}
			if len(s.Args()) != 2 || !strings.HasPrefix(s.Args()[0], "--data=") || s.Args()[1] != "fallback" {
				t.Fatalf("expanded args = %+v", s.Args())
			}
			if s.Env()["TOKEN"] != "" || s.Env()["CLAUDE_PLUGIN_ROOT"] != p.Dir() {
				t.Fatalf("merged env = %+v", s.Env())
			}
		}
	}
	if byName["demo_runner"] != 1 {
		t.Fatalf("missing demo_runner in %+v", byName)
	}
	longFound := false
	for name := range byName {
		if name != "demo_runner" {
			longFound = true
			if len(name) != 32 {
				t.Fatalf("long sanitized name %q length %d", name, len(name))
			}
		}
	}
	if !longFound {
		t.Fatal("long server missing")
	}
	second, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range servers {
		if servers[i].ID() != second[i].ID() || servers[i].Name() != second[i].Name() {
			t.Fatalf("projection not stable: %+v vs %+v", servers, second)
		}
	}

	p, err := files.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(p.Dir()); err != nil {
		t.Fatal(err)
	}
	if servers, err := app.MCPServers(ctx); err != nil || len(servers) != 0 {
		t.Fatalf("problem plugin servers = %+v, %v", servers, err)
	}
}

// A stdio declaration's threadEnv survives verbatim onto the projected
// server; a remote declaration that sets it and a stdio one naming an
// invalid variable are skipped like any other invalid launch.
func TestMCPServersThreadEnvProjectionAndRejection(t *testing.T) {
	manifest := `{"name":"demo","version":"1","mcpServers":{
		"bridge":{"command":"run","args":["serve"],"env":{"BASE":"1"},"threadEnv":"VIRDES_SESSION"},
		"plain":{"command":"run"},
		"remote":{"type":"http","url":"https://example.com/mcp","threadEnv":"VIRDES_SESSION"},
		"badname":{"command":"run","threadEnv":"9BAD-NAME"}
	}}`
	dir := writeAppPackage(t, manifest)
	app, _, _, _ := openApp(t, fakeFetcher{dir: dir})
	ctx := context.Background()
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
	v, err := app.Install(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 2 {
		t.Fatalf("projected servers = %+v, want bridge and plain only", servers)
	}
	byName := map[string]int{}
	for _, s := range servers {
		byName[s.Name()] = 1
		if s.Name() == "demo_bridge" {
			if s.ThreadEnv() != "VIRDES_SESSION" {
				t.Fatalf("bridge threadEnv = %q", s.ThreadEnv())
			}
			if s.Env()["BASE"] != "1" {
				t.Fatalf("bridge env = %+v", s.Env())
			}
		}
		if s.Name() == "demo_plain" && s.ThreadEnv() != "" {
			t.Fatalf("plain threadEnv = %q, want empty", s.ThreadEnv())
		}
	}
	if byName["demo_bridge"] != 1 || byName["demo_plain"] != 1 {
		t.Fatalf("missing projected servers in %+v", byName)
	}
}

func TestSkillDirsProjectionAndSingleSkillRoot(t *testing.T) {
	dir := writeAppPackage(t, `{"name":"demo","version":"1"}`)
	app, files, _, _ := openApp(t, fakeFetcher{dir: dir})
	ctx := context.Background()
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
	v, err := app.Install(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	if roots, err := app.SkillDirs(ctx); err != nil || len(roots) != 0 {
		t.Fatalf("disabled skill roots = %+v, %v", roots, err)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	roots, err := app.SkillDirs(ctx)
	if err != nil || len(roots) != 1 {
		t.Fatalf("skill roots = %+v, %v", roots, err)
	}
	p, _ := files.Get(ctx, id)
	if roots[0].Plugin != "demo" || roots[0].Single || roots[0].Dir != filepath.Join(p.Dir(), "skills") || roots[0].Vars.Root != p.Dir() {
		t.Fatalf("skill root = %+v, plugin dir %q", roots[0], p.Dir())
	}

	singleDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(singleDir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(singleDir, ".claude-plugin", "plugin.json"), []byte(`{"name":"solo","version":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(singleDir, "SKILL.md"), []byte("---\nname: solo\ndescription: solo\n---\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	soloFetcher := fakeFetcher{fetch: func(valueobject.PluginSource) (string, string, func(), error) { return singleDir, "", func() {}, nil }}
	soloApp, _, _, _ := openApp(t, soloFetcher)
	sv, err := soloApp.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: singleDir}, "")
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := valueobject.ParsePluginID(sv.ID)
	if _, err := soloApp.Enable(ctx, sid); err != nil {
		t.Fatal(err)
	}
	roots, err = soloApp.SkillDirs(ctx)
	if err != nil || len(roots) != 1 || !roots[0].Single || roots[0].Dir != filepath.Join(filepath.Dir(roots[0].Dir), filepath.Base(roots[0].Dir)) {
		t.Fatalf("single skill roots = %+v, %v", roots, err)
	}
}

func TestConfigureSecretsValidationEnableExpansionAndUninstall(t *testing.T) {
	manifest := `{"name":"demo","version":"1","userConfig":{
		"api_token":{"type":"string","title":"API token","description":"Token","sensitive":true,"required":true},
		"region":{"type":"string","default":"us"},
		"count":{"type":"number"},
		"enabled_flag":{"type":"boolean"}
	},"mcpServers":{"runner":{"command":"run","args":["--token=${user_config.api_token}","--region=${user_config.region}"],"env":{"TOKEN":"${user_config.api_token}"}}}}`
	dir := writeAppPackage(t, manifest)
	app, files, root, secrets := openApp(t, fakeFetcher{dir: dir})
	ctx := context.Background()
	src := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
	v, err := app.Install(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(v.ID)
	for _, row := range v.Config {
		if row.Key == "api_token" && !row.Missing {
			t.Fatalf("unset required token should be missing: %+v", row)
		}
		if row.Key == "region" && (row.Missing || row.Default != "us") {
			t.Fatalf("defaulted region missing/default wrong: %+v", row)
		}
	}
	if _, err := app.Enable(ctx, id); apperror.As(err).StatusCode() != 409 || err == nil || !strings.Contains(err.Error(), "set api_token first") {
		t.Fatalf("enable without required config err = %v", err)
	}
	if _, err := app.Configure(ctx, id, map[string]string{"unknown": "x"}, nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("unknown config err = %v", err)
	}
	if _, err := app.Configure(ctx, id, map[string]string{"count": "nanx"}, nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("bad number err = %v", err)
	}
	if _, err := app.Configure(ctx, id, map[string]string{"enabled_flag": "yes"}, nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("bad boolean err = %v", err)
	}
	view, err := app.Configure(ctx, id, map[string]string{"api_token": "secret-token", "count": "2.5", "enabled_flag": "true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Config) != 4 {
		t.Fatalf("config view = %+v", view.Config)
	}
	if len(view.Components.MCPServers) != 1 || view.Components.MCPServers[0].RuntimeName != "demo_runner" {
		t.Fatalf("runtime MCP projection = %+v", view.Components.MCPServers)
	}
	for _, row := range view.Config {
		if row.Key == "region" && row.Default != "us" {
			t.Fatalf("region default missing: %+v", row)
		}
		if row.Key == "api_token" && (!row.Set || row.Value != "" || !row.Sensitive || row.Missing || row.Default != "") {
			t.Fatalf("sensitive row leaked or unset: %+v", row)
		}
		if row.Key == "region" && row.Set {
			t.Fatalf("default region is not a stored value: %+v", row)
		}
	}
	if got, err := secrets.Get(ctx, "plugin/demo@direct/api_token"); err != nil || got != "secret-token" {
		t.Fatalf("secret = %q, %v", got, err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rowConfig string
	if err := db.QueryRow(`SELECT config FROM plugins WHERE id='demo@direct'`).Scan(&rowConfig); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rowConfig, "secret-token") || strings.Contains(rowConfig, "api_token") || !strings.Contains(rowConfig, "count") {
		t.Fatalf("row config = %s", rowConfig)
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil || len(servers) != 1 {
		t.Fatalf("servers = %+v, %v", servers, err)
	}
	server := servers[0]
	if server.Args()[0] != "--token=secret-token" || server.Args()[1] != "--region=us" || server.Env()["TOKEN"] != "secret-token" || server.Env()["CLAUDE_PLUGIN_OPTION_API_TOKEN"] != "secret-token" || server.Env()["CLAUDE_PLUGIN_OPTION_REGION"] != "us" {
		t.Fatalf("expanded server = args %+v env %+v", server.Args(), server.Env())
	}
	dirs, err := app.SkillDirs(ctx)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("skill dirs = %+v, %v", dirs, err)
	}
	if got := dirs[0].Vars.Expand("${user_config.api_token}/${user_config.region}"); got != "/us" {
		t.Fatalf("text expansion leaked or missed values: %q", got)
	}
	if err := app.Uninstall(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(ctx, "plugin/demo@direct/api_token"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("secret after uninstall err = %v", err)
	}
	_ = files
}

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestInstallFromNPMMarketplaceEntryRecordsNPMSource(t *testing.T) {
	market := writeAppPackage(t, "")
	if err := os.MkdirAll(filepath.Join(market, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(market, ".claude-plugin", "marketplace.json"), []byte(`{"name":"npm-market","plugins":[{"name":"pkg","source":{"source":"npm","package":"demo-npm","version":"1.0.0"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pkg := writeAppPackage(t, `{"name":"pkg","version":"1.0.0"}`)
	app, _, _, _ := openApp(t, fakeFetcher{fetch: func(src valueobject.PluginSource) (string, string, func(), error) {
		if src.Kind == enum.PluginSourceNPM {
			return pkg, "", func() {}, nil
		}
		return market, "", func() {}, nil
	}})
	ctx := context.Background()
	if _, err := app.AddMarketplace(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: market}); err != nil {
		t.Fatal(err)
	}
	view, err := app.InstallFromMarketplace(ctx, "npm-market", "pkg", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	if want := (valueobject.PluginSource{Kind: enum.PluginSourceNPM, Package: "demo-npm", Version: "1.0.0"}); view.ID != "pkg@npm-market" || view.Source != want {
		t.Fatalf("installed view = %+v", view)
	}
}

func makeMarketplaceGit(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	for _, dir := range []string{filepath.Join(work, ".claude-plugin"), filepath.Join(work, "plugins", "demo")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	testGit(t, "", "init", work)
	testGit(t, work, "config", "user.email", "qa@example.test")
	testGit(t, work, "config", "user.name", "QA")
	manifest := `{"name":"qa-market","metadata":{"pluginRoot":"plugins"},"plugins":[` +
		`{"name":"demo","source":"demo","description":"Demo"},` +
		`{"name":"blocked","source":{"source":"npm","package":"blocked"}}` +
		`]}`
	if err := os.WriteFile(filepath.Join(work, ".claude-plugin", "marketplace.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "plugins", "demo", "plugin.json"), []byte(`{"name":"demo","version":"1.0.0","description":"Demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	testGit(t, work, "add", ".")
	testGit(t, work, "commit", "-m", "marketplace")
	bare := filepath.Join(base, "market.git")
	testGit(t, "", "clone", "--bare", work, bare)
	return "file://" + bare
}

func TestMarketplaceLifecycleAndInstallFromGitRelativeEntry(t *testing.T) {
	url := makeMarketplaceGit(t)
	app, files, root, _ := openApp(t, serviceplugin.NewFetcher(nil))
	ctx := context.Background()
	src := valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url}
	added, err := app.AddMarketplace(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if added.Name != "qa-market" || added.Revision == "" || added.Total != 2 || added.Usable != 1 || len(added.Entries) != 0 {
		t.Fatalf("added marketplace = %+v", added)
	}
	entries := func() []EntryRow {
		t.Helper()
		page, err := app.Entries(ctx, EntryQuery{Marketplace: "qa-market", All: true, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return page.Data
	}
	var demo, blocked MarketplaceEntryView
	for _, entry := range entries() {
		if entry.Name == "demo" {
			demo = entry.MarketplaceEntryView
		}
		if entry.Name == "blocked" {
			blocked = entry.MarketplaceEntryView
		}
	}
	if !demo.Installable || demo.Source.Kind != enum.PluginSourceGit || demo.Source.URL != url || demo.Source.Subdir != "plugins/demo" {
		t.Fatalf("resolved demo entry = %+v", demo)
	}
	if blocked.Installable || blocked.Reason != "an npm plugin source needs an exact version" {
		t.Fatalf("blocked entry = %+v", blocked)
	}
	if _, err := app.AddMarketplace(ctx, src); err != nil {
		t.Fatalf("same-source add is a refresh: %v", err)
	}
	otherDir := writeAppPackage(t, "")
	if err := os.MkdirAll(filepath.Join(otherDir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, ".claude-plugin", "marketplace.json"), []byte(`{"name":"qa-market","plugins":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddMarketplace(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: otherDir}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("same name other source err = %v", err)
	}
	if _, err := app.InstallFromMarketplace(ctx, "qa-market", "blocked", InstallChoice{}); apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "exact version") {
		t.Fatalf("blocked install err = %v", err)
	}
	view, err := app.InstallFromMarketplace(ctx, "qa-market", "demo", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	if view.ID != "demo@qa-market" || view.Source.URL != url || view.Source.Subdir != "plugins/demo" {
		t.Fatalf("installed view = %+v", view)
	}
	for _, entry := range entries() {
		if entry.Name == "demo" && (!entry.Installed || entry.InstalledVersion == "" || entry.Enabled) {
			t.Fatalf("installed join = %+v", entry)
		}
	}
	if err := app.RemoveMarketplace(ctx, "qa-market"); apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "demo@qa-market") {
		t.Fatalf("remove with installed plugin err = %v", err)
	}
	if _, err := app.RefreshMarketplace(ctx, "qa-market"); err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(view.ID)
	if err := app.Uninstall(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if err := app.RemoveMarketplace(ctx, "qa-market"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "plugins", "marketplaces", "qa-market")); !os.IsNotExist(err) {
		t.Fatalf("marketplace files remain: %v", err)
	}
	_ = files
}

// writeMarketplaceRoot builds a bare skill bag (root skills/, no plugin
// manifest) carrying a marketplace manifest at manifestRel — the shape a
// marketplace repository has at its root.
func writeMarketplaceRoot(t *testing.T, manifestRel, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "skills", "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "skills", "a", "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, filepath.FromSlash(manifestRel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDirectInstallRefusesAMarketplaceRoot(t *testing.T) {
	const manifest = `{"name":"cli-anything","plugins":[{"name":"cli-anything","source":"./cli-anything-plugin"}]}`
	for _, rel := range []string{".claude-plugin/marketplace.json", ".cursor-plugin/marketplace.json", ".agents/plugins/marketplace.json"} {
		t.Run(rel, func(t *testing.T) {
			dir := writeMarketplaceRoot(t, rel, manifest)
			app, _, _, _ := openApp(t, fakeFetcher{dir: dir, revision: "rev-1"})
			ctx := context.Background()
			_, err := app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}, "")
			if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "plugin_source_is_marketplace" {
				t.Fatalf("install err = %v, want coded 409 plugin_source_is_marketplace", err)
			}
			for _, want := range []string{"cli-anything", "1 plugin(s)", "not a plugin package"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("message %q misses %q", err.Error(), want)
				}
			}
			if list, lerr := app.List(ctx); lerr != nil || len(list) != 0 {
				t.Fatalf("stored plugins = %v, %v", list, lerr)
			}
		})
	}
}

func TestDirectInstallRefusesMalformedMarketplaceManifest(t *testing.T) {
	dir := writeMarketplaceRoot(t, ".claude-plugin/marketplace.json", `{not json`)
	app, _, _, _ := openApp(t, fakeFetcher{dir: dir})
	ctx := context.Background()
	_, err := app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}, "")
	if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "plugin_source_is_marketplace" {
		t.Fatalf("install err = %v, want coded 409 plugin_source_is_marketplace", err)
	}
	if !strings.Contains(err.Error(), "could not be read") {
		t.Fatalf("message %q misses malformed notice", err.Error())
	}
}

func TestDirectInstallWithPluginAndMarketplaceManifestsInstalls(t *testing.T) {
	dir := writeAppPackage(t, `{"name":"dual","version":"1.0"}`)
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	market := `{"name":"dual-market","plugins":[{"name":"x","source":"./x"}]}`
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "marketplace.json"), []byte(market), 0o600); err != nil {
		t.Fatal(err)
	}
	app, _, _, _ := openApp(t, fakeFetcher{dir: dir})
	v, err := app.Install(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Name != "dual" || v.Format != enum.PluginFormatClaude.String() {
		t.Fatalf("installed view = %+v", v)
	}
}

func TestDirectInstallOfBarePackageStillInstalls(t *testing.T) {
	dir := writeAppPackage(t, "")
	app, _, _, _ := openApp(t, fakeFetcher{dir: dir})
	v, err := app.Install(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Format != enum.PluginFormatBare.String() || len(v.Components.Skills) != 1 || v.Components.Skills[0] != "skills/s" {
		t.Fatalf("installed view = %+v", v)
	}
}

func TestMarketplaceEntryInstallOfBarePackageIsNotRefused(t *testing.T) {
	dir := writeMarketplaceRoot(t, ".claude-plugin/marketplace.json", `{"name":"cli-anything","plugins":[{"name":"cli-anything","source":"./cli-anything-plugin"}]}`)
	app, _, _, _ := openApp(t, fakeFetcher{dir: dir})
	v, err := app.Install(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}, "cli-anything")
	if err != nil {
		t.Fatal(err)
	}
	if v.Marketplace != "cli-anything" || v.Format != enum.PluginFormatBare.String() {
		t.Fatalf("installed view = %+v", v)
	}
}

func TestPluginViewProjectsMissingComponents(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"proj","version":"1","skills":"./skills"}`
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	app, _, _, _ := openApp(t, fakeFetcher{fetch: func(src valueobject.PluginSource) (string, string, func(), error) {
		return src.Path, "", func() {}, nil
	}})
	ctx := context.Background()
	v, err := app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Components.Missing) != 1 || v.Components.Missing[0] != "skills: ./skills" {
		t.Fatalf("missing = %v", v.Components.Missing)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"missing":["skills: ./skills"]`) {
		t.Fatalf("view json = %s", raw)
	}

	full := writeAppPackage(t, `{"name":"full","version":"1"}`)
	v2, err := app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: full}, "")
	if err != nil {
		t.Fatal(err)
	}
	raw2, err := json.Marshal(v2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw2), `"missing":[]`) {
		t.Fatalf("view json = %s", raw2)
	}
}
