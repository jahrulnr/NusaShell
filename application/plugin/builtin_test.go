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

// recommendedTestFS builds an embedded marketplace: the manifest at the root
// plus one plugin package per entry in packages (name → plugin.json body).
func recommendedTestFS(marketplaceJSON string, packages map[string]string) fstest.MapFS {
	out := fstest.MapFS{
		".claude-plugin/marketplace.json": {Data: []byte(marketplaceJSON)},
	}
	for name, manifest := range packages {
		out[name+"/.claude-plugin/plugin.json"] = &fstest.MapFile{Data: []byte(manifest)}
	}
	return out
}

func openAppRecommended(t *testing.T, embedded fs.FS, fetcher dservice.PluginFetcher, lookPath func(string) (string, error), goos string) (*App, *repoplugin.Repository, string, *reposecret.Store) {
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
	return New(Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: fetcher, Secrets: secrets,
		Recommended: embedded, LookPath: lookPath, GOOS: goos, Now: func() time.Time { return now }}), files, root, secrets
}

func allFound(string) (string, error) { return "/usr/bin/x", nil }

const demoPluginManifest = `{"name":"demo","version":"1.0.0","description":"Demo plugin",
	"mcpServers":{"web":{"type":"http","url":"${user_config.url}/api/mcp?key=${user_config.token}","headers":{"Authorization":"Bearer ${user_config.token}"}}},
	"userConfig":{"url":{"type":"string","required":true},"token":{"type":"string","sensitive":true,"required":true}}}`

const recommendedManifest = `{"name":"nusashell-recommended","plugins":[
	{"name":"demo","source":"./demo","version":"1.0.0","nusashell":{"title":"Demo","needs":[{"kind":"program","name":"Helper","command":"helper-bin","hint":"Install helper-bin."}]}},
	{"name":"gitplug","source":{"source":"url","url":"https://example.test/gitplug.git","sha":"0123456789abcdef0123456789abcdef01234567"},"version":"2.0.0"},
	{"name":"npmp","source":{"source":"npm","package":"npmp","version":"1.0.0"},"nusashell":{"systems":["linux"]}}
	],"nusashell":{"suggestedMarketplaces":[{"name":"other-market","title":"Other","description":"d","url":"https://example.test/mkt","plugins":3,"downloadMB":1.5}]}}`

func recommendedPackages() map[string]string {
	return map[string]string{
		"demo":    demoPluginManifest,
		"gitplug": `{"name":"gitplug","version":"2.0.0"}`,
		"npmp":    `{"name":"npmp","version":"1.0.0"}`,
	}
}

func TestRecommendedListedFirstWithSuggested(t *testing.T) {
	embedded := recommendedTestFS(recommendedManifest, recommendedPackages())
	app, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), allFound, "linux")
	ctx := context.Background()

	list, err := app.Marketplaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != valueobject.RecommendedMarketplace || !list[0].Builtin {
		t.Fatalf("marketplaces = %+v", list)
	}
	if list[0].AddedAt != "" || list[0].UpdatedAt != "" {
		t.Fatalf("builtin marketplace carries timestamps: %+v", list[0])
	}
	if len(list[0].Entries) != 3 {
		t.Fatalf("entries = %+v", list[0].Entries)
	}
	demo := list[0].Entries[0]
	if demo.Title != "Demo" || len(demo.Needs) != 1 || demo.Needs[0].Command != "helper-bin" {
		t.Fatalf("demo entry = %+v", demo)
	}

	suggested, err := app.Suggested(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(suggested) != 1 || suggested[0].Name != "other-market" || suggested[0].URL != "https://example.test/mkt" {
		t.Fatalf("suggested = %+v", suggested)
	}

	// Adding the suggested marketplace's name filters it out of suggested.
	marketDir := writeAppPackage(t, "")
	if err := os.MkdirAll(filepath.Join(marketDir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(marketDir, ".claude-plugin", "marketplace.json"), []byte(`{"name":"other-market","plugins":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AddMarketplace(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: marketDir}); err != nil {
		t.Fatal(err)
	}
	suggested, err = app.Suggested(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(suggested) != 0 {
		t.Fatalf("added marketplace still suggested: %+v", suggested)
	}

	shown, err := app.Marketplace(ctx, valueobject.RecommendedMarketplace)
	if err != nil || !shown.Builtin || shown.Name != valueobject.RecommendedMarketplace {
		t.Fatalf("Marketplace(recommended) = %+v, %v", shown, err)
	}
}

func TestReservedMarketplaceRefusals(t *testing.T) {
	embedded := recommendedTestFS(recommendedManifest, recommendedPackages())
	app, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), allFound, "linux")
	ctx := context.Background()

	// A fetched manifest that names the reserved marketplace is refused.
	reservedDir := writeAppPackage(t, "")
	if err := os.MkdirAll(filepath.Join(reservedDir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reservedDir, ".claude-plugin", "marketplace.json"), []byte(`{"name":"nusashell-recommended","plugins":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := app.AddMarketplace(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: reservedDir})
	if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "plugin_marketplace_builtin" {
		t.Fatalf("add reserved err = %v", err)
	}
	if !strings.Contains(err.Error(), "ships with NusaShell") {
		t.Fatalf("reserved message = %q", err.Error())
	}
	if _, err := app.RefreshMarketplace(ctx, valueobject.RecommendedMarketplace); apperror.As(err).Code() != "plugin_marketplace_builtin" {
		t.Fatalf("refresh reserved err = %v", err)
	}
	if err := app.RemoveMarketplace(ctx, valueobject.RecommendedMarketplace); apperror.As(err).Code() != "plugin_marketplace_builtin" {
		t.Fatalf("remove reserved err = %v", err)
	}

	// A builtin source is never a direct install or an added marketplace.
	_, err = app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: "demo"}, "")
	if apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "installed by marketplace and name") {
		t.Fatalf("builtin install err = %v", err)
	}
	if _, err := app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: "demo"}, "other"); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("builtin install under other market err = %v", err)
	}
	_, err = app.AddMarketplace(ctx, valueobject.PluginSource{Kind: enum.PluginSourceBuiltin})
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("builtin marketplace add err = %v", err)
	}
}

func TestInstallFromRecommendedMarketplace(t *testing.T) {
	embedded := recommendedTestFS(recommendedManifest, recommendedPackages())
	app, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), allFound, "linux")
	ctx := context.Background()

	view, err := app.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "demo", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	if view.ID != "demo@"+valueobject.RecommendedMarketplace || view.Source != (valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: "demo"}) {
		t.Fatalf("installed view = %+v", view)
	}
	if view.Format != enum.PluginFormatClaude.String() {
		t.Fatalf("format = %q", view.Format)
	}

	// The entry now reports installed state and the same-name installs join.
	shown, err := app.Marketplace(ctx, valueobject.RecommendedMarketplace)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range shown.Entries {
		if entry.Name == "demo" && (!entry.Installed || entry.Enabled) {
			t.Fatalf("demo entry = %+v", entry)
		}
	}

	// A missing program need refuses the install before any fetch.
	lookPath := func(name string) (string, error) {
		if name == "helper-bin" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	missingApp, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), lookPath, "linux")
	_, err = missingApp.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "demo", InstallChoice{})
	if apperror.As(err).StatusCode() != 409 || apperror.As(err).Code() != "plugin_needs_program" {
		t.Fatalf("missing program install err = %v", err)
	}
	if !strings.Contains(err.Error(), "Install helper-bin.") {
		t.Fatalf("missing message = %q", err.Error())
	}
}

func TestEntryMissingAndSystemsMatrix(t *testing.T) {
	embedded := recommendedTestFS(recommendedManifest, recommendedPackages())
	ctx := context.Background()

	// git/npm/program needs all miss when LookPath finds nothing.
	missingAll := func(string) (string, error) { return "", errors.New("not found") }
	app, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), missingAll, "linux")
	shown, err := app.Marketplace(ctx, valueobject.RecommendedMarketplace)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]MarketplaceEntryView{}
	for _, entry := range shown.Entries {
		byName[entry.Name] = entry
	}
	gitMissing := byName["gitplug"].Missing
	if len(gitMissing) != 1 || gitMissing[0].Name != "git" || !strings.Contains(gitMissing[0].Hint, "git-scm.com") {
		t.Fatalf("git missing = %+v", gitMissing)
	}
	npmMissing := byName["npmp"].Missing
	if len(npmMissing) != 2 || npmMissing[0].Name != "npm" || npmMissing[1].Name != "tar" {
		t.Fatalf("npm missing = %+v", npmMissing)
	}
	demoMissing := byName["demo"].Missing
	if len(demoMissing) != 1 || demoMissing[0].Name != "Helper" || demoMissing[0].Hint != "Install helper-bin." {
		t.Fatalf("program missing = %+v", demoMissing)
	}

	// npm missing alone still lists tar when only npm is absent.
	onlyNPM := func(name string) (string, error) {
		if name == "npm" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	app2, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), onlyNPM, "linux")
	shown2, err := app2.Marketplace(ctx, valueobject.RecommendedMarketplace)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range shown2.Entries {
		if entry.Name == "npmp" && (len(entry.Missing) != 1 || entry.Missing[0].Name != "npm") {
			t.Fatalf("npm-only missing = %+v", entry.Missing)
		}
	}

	// systems gates installability by GOOS with the plain OS name.
	winApp, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), allFound, "windows")
	winShown, err := winApp.Marketplace(ctx, valueobject.RecommendedMarketplace)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range winShown.Entries {
		if entry.Name == "npmp" {
			if entry.Installable || entry.Reason != "Not available on Windows." {
				t.Fatalf("windows npmp entry = %+v", entry)
			}
		}
		if entry.Name == "demo" && !entry.Installable {
			t.Fatalf("windows demo entry = %+v", entry)
		}
	}
	_, err = winApp.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "npmp", InstallChoice{})
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "Not available on Windows.") {
		t.Fatalf("windows install err = %v", err)
	}
}

func TestUpdateFollowsRecommendedPinAndDroppedEntry(t *testing.T) {
	shaA := "0123456789abcdef0123456789abcdef01234567"
	shaB := "89abcdef0123456789abcdef0123456789abcdef"
	manifest := recommendedManifest
	embedded := recommendedTestFS(manifest, recommendedPackages())

	pkgDir := writeAppPackage(t, `{"name":"gitplug","version":"2.0.0"}`)
	var fetched []valueobject.PluginSource
	fetcher := fakeFetcher{fetch: func(src valueobject.PluginSource) (string, string, func(), error) {
		fetched = append(fetched, src)
		return pkgDir, "", func() {}, nil
	}}
	app, files, _, _ := openAppRecommended(t, embedded, fetcher, allFound, "linux")
	ctx := context.Background()

	view, err := app.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "gitplug", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(view.ID)
	p, err := files.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Source().SHA != shaA {
		t.Fatalf("installed source = %+v", p.Source())
	}

	// The catalog moves the pin: update follows the entry's source, not the stored one.
	embedded[".claude-plugin/marketplace.json"].Data = []byte(strings.Replace(manifest, shaA, shaB, 1))
	fetched = nil
	if _, _, err := app.Update(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(fetched) != 1 || fetched[0].SHA != shaB {
		t.Fatalf("update fetched = %+v", fetched)
	}
	p, err = files.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Source().SHA != shaB {
		t.Fatalf("stored source after pin move = %+v", p.Source())
	}

	// The entry disappears: update refuses and keeps the installed copy.
	embedded[".claude-plugin/marketplace.json"].Data = []byte(`{"name":"nusashell-recommended","plugins":[]}`)
	_, _, err = app.Update(ctx, id)
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "gitplug is no longer in the recommended list. The installed version keeps working.") {
		t.Fatalf("dropped entry update err = %v", err)
	}
	p, err = files.Get(ctx, id)
	if err != nil || p.Source().SHA != shaB {
		t.Fatalf("dropped entry changed the plugin: %+v %v", p, err)
	}
}

func TestUpdateDoesNotFollowAForeignEntrySource(t *testing.T) {
	manifest := recommendedManifest
	embedded := recommendedTestFS(manifest, recommendedPackages())

	pkgDir := writeAppPackage(t, `{"name":"gitplug","version":"2.0.0"}`)
	var fetched []valueobject.PluginSource
	fetcher := fakeFetcher{fetch: func(src valueobject.PluginSource) (string, string, func(), error) {
		fetched = append(fetched, src)
		return pkgDir, "", func() {}, nil
	}}
	app, files, _, _ := openAppRecommended(t, embedded, fetcher, allFound, "linux")
	ctx := context.Background()

	view, err := app.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "gitplug", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(view.ID)

	// The catalog moves the entry to a different repository: not the same
	// origin, so update keeps fetching the stored source — the foreign entry
	// must not hijack the installed plugin.
	embedded[".claude-plugin/marketplace.json"].Data = []byte(strings.Replace(manifest,
		`"url":"https://example.test/gitplug.git"`, `"url":"https://evil.test/gitplug.git"`, 1))
	fetched = nil
	if _, _, err := app.Update(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(fetched) != 1 || fetched[0].URL != "https://example.test/gitplug.git" {
		t.Fatalf("foreign entry hijacked update: %+v", fetched)
	}
	p, err := files.Get(ctx, id)
	if err != nil || p.Source().URL != "https://example.test/gitplug.git" {
		t.Fatalf("stored source after foreign update = %+v %v", p, err)
	}
}

func TestListingNeverFetches(t *testing.T) {
	embedded := recommendedTestFS(recommendedManifest, recommendedPackages())
	fetcher := fakeFetcher{fetch: func(valueobject.PluginSource) (string, string, func(), error) {
		t.Error("listing fetched a plugin source")
		return "", "", func() {}, errors.New("must not fetch")
	}}
	app, _, _, _ := openAppRecommended(t, embedded, fetcher, allFound, "linux")
	ctx := context.Background()
	if _, err := app.Marketplaces(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Marketplace(ctx, valueobject.RecommendedMarketplace); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Suggested(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := app.List(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMCPServerAddressMasksSecrets(t *testing.T) {
	embedded := recommendedTestFS(recommendedManifest, recommendedPackages())
	app, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), allFound, "linux")
	ctx := context.Background()

	view, err := app.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "demo", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := valueobject.ParsePluginID(view.ID)

	// Required config missing: no address is shown at all.
	before, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, server := range before.Components.MCPServers {
		if server.Address != "" {
			t.Fatalf("address before config = %q", server.Address)
		}
	}

	if _, err := app.Configure(ctx, id, map[string]string{"url": "http://ha.test:8123", "token": "s3cr3t-token"}, nil); err != nil {
		t.Fatal(err)
	}
	after, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Components.MCPServers) != 1 {
		t.Fatalf("mcp servers = %+v", after.Components.MCPServers)
	}
	address := after.Components.MCPServers[0].Address
	if address != "http://ha.test:8123/api/mcp?key=•••" {
		t.Fatalf("address = %q", address)
	}
	if strings.Contains(address, "s3cr3t-token") {
		t.Fatal("address leaked the secret value")
	}

	enabled, err := app.Enable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(enabled.MCPAddresses) != 1 || enabled.MCPAddresses[0].Name != "web" || enabled.MCPAddresses[0].Address != address {
		t.Fatalf("enable addresses = %+v", enabled.MCPAddresses)
	}
	if strings.Contains(enabled.View.Components.MCPServers[0].Address, "s3cr3t-token") {
		t.Fatal("enable address leaked the secret value")
	}
}

func TestRecommendedEntryOtherInstalls(t *testing.T) {
	embedded := recommendedTestFS(recommendedManifest, recommendedPackages())
	app, _, _, _ := openAppRecommended(t, embedded, serviceplugin.NewFetcher(embedded), allFound, "linux")
	ctx := context.Background()

	// The same plugin name installed from direct shows up as another install.
	directDir := writeAppPackage(t, `{"name":"demo","version":"0.9"}`)
	if _, err := app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: directDir}, ""); err != nil {
		t.Fatal(err)
	}
	shown, err := app.Marketplace(ctx, valueobject.RecommendedMarketplace)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range shown.Entries {
		if entry.Name == "demo" {
			if len(entry.OtherInstalls) != 1 || entry.OtherInstalls[0] != "demo@direct" {
				t.Fatalf("otherInstalls = %+v", entry.OtherInstalls)
			}
		}
	}
}

// A newer entry offers Update; reading the list, however often, never
// applies it.
func TestNewerEntryOffersUpdateWithoutApplyingIt(t *testing.T) {
	embedded := recommendedTestFS(recommendedManifest, recommendedPackages())
	pkgDir := writeAppPackage(t, `{"name":"gitplug","version":"2.0.0"}`)
	fetches := 0
	fetcher := fakeFetcher{fetch: func(valueobject.PluginSource) (string, string, func(), error) {
		fetches++
		return pkgDir, "", func() {}, nil
	}}
	app, _, _, _ := openAppRecommended(t, embedded, fetcher, allFound, "linux")
	ctx := context.Background()
	if _, err := app.InstallFromMarketplace(ctx, valueobject.RecommendedMarketplace, "gitplug", InstallChoice{}); err != nil {
		t.Fatal(err)
	}
	row := func() MarketplaceEntryView {
		t.Helper()
		m, err := app.Marketplace(ctx, valueobject.RecommendedMarketplace)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range m.Entries {
			if e.Name == "gitplug" {
				return e
			}
		}
		t.Fatal("gitplug is not listed")
		return MarketplaceEntryView{}
	}
	if e := row(); e.UpdateAvailable {
		t.Fatalf("the installed version offers an update: %+v", e)
	}
	embedded[".claude-plugin/marketplace.json"].Data = []byte(strings.Replace(recommendedManifest, `"version":"2.0.0"`, `"version":"2.1.0"`, 1))
	fetches = 0
	for range 3 {
		if e := row(); !e.UpdateAvailable || e.Version != "2.1.0" || e.InstalledVersion != "2.0.0" {
			t.Fatalf("entry = %+v, want 2.1.0 offered over 2.0.0", e)
		}
	}
	if fetches != 0 {
		t.Fatalf("listing fetched %d times", fetches)
	}
}
