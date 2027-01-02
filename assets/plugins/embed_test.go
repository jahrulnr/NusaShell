package plugins

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/migration"
)

func openEmbeddedApp(t *testing.T, root string) (*appplugin.App, *repoplugin.Repository, *reposecret.Store, func()) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(root, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := reposecret.New(filepath.Join(root, "secrets.db"))
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	files := repoplugin.New(db, filepath.Join(root, "plugins"))
	app := appplugin.New(appplugin.Deps{
		Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files,
		Fetcher: serviceplugin.NewFetcher(Recommended()), Secrets: secrets,
		Recommended: Recommended(), LookPath: exec.LookPath, GOOS: runtime.GOOS,
	})
	return app, files, secrets, func() { secrets.Close(); db.Close() }
}

func TestRecommendedEntriesAreInstallableAndPinned(t *testing.T) {
	ctx := context.Background()
	_, entries, suggested, diags, err := repoplugin.New(nil, t.TempDir()).ReadMarketplace(ctx, Recommended(), "", valueobject.PluginSource{Kind: enum.PluginSourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 0 {
		t.Fatalf("embedded marketplace diags = %+v", diags)
	}
	if len(entries) == 0 {
		t.Fatal("embedded marketplace has no entries")
	}
	for _, entry := range entries {
		if !entry.Source.Pinned() {
			t.Fatalf("entry %s source is not pinned: %+v", entry.Name, entry.Source)
		}
		if err := entry.Source.Validate(); err != nil {
			t.Fatalf("entry %s source invalid: %v", entry.Name, err)
		}
	}
	for _, s := range suggested {
		if !strings.HasPrefix(s.URL, "https://") {
			t.Fatalf("suggested marketplace %s url is not https: %q", s.Name, s.URL)
		}
	}

	// Red: an unpinned git source fails the pin check a recommended entry needs.
	unpinned := valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: "https://example.test/x.git", Ref: "main"}
	if unpinned.Pinned() {
		t.Fatal("a git ref source reported pinned")
	}
	if (valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: "https://example.test/x.git", SHA: "0123456789abcdef0123456789abcdef01234567"}).Pinned() != true {
		t.Fatal("a full-SHA git source reported unpinned")
	}
}

// TestEmbeddedProgramsValidate proves every nusashell block shipped in the
// recommended marketplace parses cleanly and pins a build for each supported
// platform — a malformed block would surface as AppProblem at install time.
func TestEmbeddedProgramsValidate(t *testing.T) {
	ctx := context.Background()
	fetcher := serviceplugin.NewFetcher(Recommended())
	files := repoplugin.New(nil, t.TempDir())
	_, entries, _, _, err := files.ReadMarketplace(ctx, Recommended(), "", valueobject.PluginSource{Kind: enum.PluginSourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	platforms := []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64"}
	blocks := 0
	for _, entry := range entries {
		dir, _, cleanup, err := fetcher.Fetch(ctx, entry.Source)
		if err != nil {
			t.Fatalf("fetch %s: %v", entry.Name, err)
		}
		manifest, err := files.Read(ctx, dir, entry.Name, "")
		cleanup()
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name, err)
		}
		if manifest.App == nil {
			continue
		}
		blocks++
		if manifest.AppProblem != "" {
			t.Fatalf("%s nusashell block invalid: %s", entry.Name, manifest.AppProblem)
		}
		if manifest.App.Program == nil {
			t.Fatalf("%s nusashell block has no program", entry.Name)
		}
		for _, platform := range platforms {
			if _, ok := manifest.App.Build(strings.Split(platform, "/")[0], strings.Split(platform, "/")[1]); !ok {
				t.Fatalf("%s has no build for %s", entry.Name, platform)
			}
		}
	}
	if blocks == 0 {
		t.Fatal("no embedded plugin declares a nusashell block")
	}
}

func TestRecommendedEndToEnd(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	app, _, _, closeAll := openEmbeddedApp(t, root)

	// Listing shows the recommended catalog first, built in, with entries.
	list, err := app.Marketplaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 || list[0].Name != valueobject.RecommendedMarketplace || !list[0].Builtin {
		t.Fatalf("marketplaces = %+v", list)
	}
	var ha *appplugin.MarketplaceEntryView
	for i := range list[0].Entries {
		if list[0].Entries[i].Name == "home-assistant" {
			ha = &list[0].Entries[i]
		}
	}
	if ha == nil || ha.Title != "Home Assistant" || len(ha.Needs) != 2 {
		t.Fatalf("home-assistant entry = %+v", ha)
	}

	// Install by name@marketplace, configure, enable.
	view, err := app.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "home-assistant", appplugin.InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.ParsePluginID(view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if id.Name() != "home-assistant" || id.Marketplace() != valueobject.RecommendedMarketplace {
		t.Fatalf("installed id = %q", view.ID)
	}
	if _, err := app.Configure(ctx, id, map[string]string{"url": "http://ha.test:8123", "token": "tok-secret"}, nil); err != nil {
		t.Fatal(err)
	}
	enabled, err := app.Enable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(enabled.MCPAddresses) != 1 || enabled.MCPAddresses[0].Name != "home-assistant" {
		t.Fatalf("mcpAddresses = %+v", enabled.MCPAddresses)
	}
	if enabled.MCPAddresses[0].Address != "http://ha.test:8123/api/mcp/assist" {
		t.Fatalf("address = %q", enabled.MCPAddresses[0].Address)
	}
	if strings.Contains(enabled.MCPAddresses[0].Address, "tok-secret") {
		t.Fatal("address leaked the token")
	}

	// The runtime projection carries the expanded URL and the auth header.
	servers, err := app.MCPServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range servers {
		if s.Name() == "home-assistant_home-assistant" || strings.Contains(s.Name(), "home-assistant") {
			found = true
			if s.URL() != "http://ha.test:8123/api/mcp/assist" {
				t.Fatalf("server url = %q", s.URL())
			}
			if s.Headers()["Authorization"] != "Bearer tok-secret" {
				t.Fatalf("server headers = %+v", s.Headers())
			}
		}
	}
	if !found {
		t.Fatalf("no home-assistant MCP server in %+v", servers)
	}
	closeAll()

	// Move the whole data dir: a fresh App over the moved root still sees a
	// healthy plugin, and Update re-installs from the embedded source.
	moved := root + "-moved"
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	app2, files2, _, closeAll2 := openEmbeddedApp(t, moved)
	defer closeAll2()
	list2, err := app2.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list2) != 1 || !list2[0].Enabled || list2[0].Problem != "" {
		t.Fatalf("moved plugin = %+v", list2)
	}
	id2, _ := valueobject.ParsePluginID(list2[0].ID)
	p0, err := files2.Get(ctx, id2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p0.Dir(), moved) {
		t.Fatalf("plugin dir did not move with data: %q", p0.Dir())
	}
	if _, _, err := app2.Update(ctx, id2); err != nil {
		t.Fatalf("update after move: %v", err)
	}
	p, err := files2.Get(ctx, id2)
	if err != nil {
		t.Fatal(err)
	}
	if p.Source() != (valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: "home-assistant"}) {
		t.Fatalf("stored source after update = %+v", p.Source())
	}
	if p.Version() != "1.0.0" || !p.Enabled() {
		t.Fatalf("plugin after update = %+v", p)
	}
}
