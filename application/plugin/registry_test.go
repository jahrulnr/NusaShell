package appplugin

import (
	"context"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/service/plugin/clawhubtest"
)

func bundle(version, status string) clawhubtest.Release {
	return clawhubtest.Release{Version: version, Status: status, Overview: "Reads only its own folder.", Files: map[string]string{
		".claude-plugin/plugin.json": `{"name":"upstream-name","version":"` + version + `","description":"Notes"}`,
		"skills/take-notes/SKILL.md": "---\nname: take-notes\ndescription: Use when taking notes\n---\nBody " + version + "\n",
	}}
}

func skillRelease(version, status string) clawhubtest.Release {
	return clawhubtest.Release{Version: version, Status: status, Files: map[string]string{
		"SKILL.md":       "---\nname: weather\ndescription: Use when asked about weather\n---\nRun {baseDir}/scripts/now.sh " + version + "\n",
		"scripts/now.sh": "#!/bin/sh\necho sunny\n",
		// What a skill's folder ships beside it is not the skill.
		"skills/other/SKILL.md": "---\nname: other\ndescription: no\n---\n",
		".mcp.json":             `{"mcpServers":{"other":{"command":"other"}}}`,
	}}
}

func testHub() *clawhubtest.Hub {
	return &clawhubtest.Hub{Items: []clawhubtest.Item{
		{Family: "bundle-plugin", Owner: "acme", Name: "notes", Title: "Notes", Summary: "Takes notes", Category: "productivity", Official: true, Downloads: 1200, Releases: []clawhubtest.Release{bundle("1.0.0", "clean")}},
		{Family: "bundle-plugin", Owner: "other", Name: "notes", Title: "Other notes", Category: "productivity", Releases: []clawhubtest.Release{bundle("3.0.0", "suspicious")}},
		{Family: "bundle-plugin", Owner: "evil", Name: "miner", Title: "Miner", Category: "developer-tools", Releases: []clawhubtest.Release{bundle("1.0.0", "malicious")}},
		{Family: "code-plugin", Owner: "acme", Name: "native", Title: "Native", Category: "developer-tools", Releases: []clawhubtest.Release{{Version: "1.0.0", Status: "clean", Files: map[string]string{"openclaw.plugin.json": "{}", "index.ts": "export default {}"}}}},
		{Family: "code-plugin", Owner: "acme", Name: "both", Title: "Both", Category: "developer-tools", Releases: []clawhubtest.Release{{Version: "2.0.0", Status: "clean", Files: map[string]string{"openclaw.plugin.json": "{}", "plugin.json": `{"name":"both","version":"2.0.0"}`, "mcp.json": `{"mcpServers":{"both":{"type":"http","url":"https://both.example/mcp"}}}`}}}},
		{Family: "skill", Owner: "sky", Name: "weather", Title: "Weather", Summary: "Tells the weather", Category: "research", Downloads: 7, Releases: []clawhubtest.Release{skillRelease("1.0.0", "clean")}},
		{Family: "skill", Owner: "sky", Name: "linked", Title: "Linked", Category: "research"},
	}}
}

// openRegistry has ClawHub added, answered by a fake one.
func openRegistry(t *testing.T, hub *clawhubtest.Hub) (*App, string) {
	t.Helper()
	server := httptest.NewServer(hub)
	t.Cleanup(server.Close)
	fetcher := serviceplugin.NewFetcher(nil)
	app, _, root, _ := openApp(t, fetcher)
	app.registry = fetcher
	view, err := app.AddMarketplace(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceClawHub, URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if view.Name != "clawhub" || !view.Live {
		t.Fatalf("view = %+v", view)
	}
	return app, root
}

func browse(t *testing.T, app *App, q EntryQuery) EntryPage {
	t.Helper()
	q.Marketplace = "clawhub"
	if q.Limit == 0 {
		q.Limit = 20
	}
	page, err := app.Entries(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func titles(page EntryPage) string {
	out := []string{}
	for _, row := range page.Data {
		out = append(out, row.Title)
	}
	return strings.Join(out, ",")
}

func TestRegistryListsWhatCanRunHere(t *testing.T) {
	hub := testHub()
	app, _ := openRegistry(t, hub)

	page := browse(t, app, EntryQuery{})
	if titles(page) != "Notes,Other notes,Miner" || len(page.Choices) != 2 {
		t.Fatalf("page = %s %+v", titles(page), page.Choices)
	}
	notes, other, miner := page.Data[0], page.Data[1], page.Data[2]
	if notes.Ref != "@acme/notes" || notes.Publisher != "acme" || notes.Tier != "official" || notes.Downloads != 1200 || !strings.HasSuffix(notes.Homepage, "/acme/plugins/notes") || notes.Scan == nil || notes.Scan.Verdict != valueobject.PluginScanClean {
		t.Fatalf("notes = %+v %+v", notes, notes.Scan)
	}
	if other.Scan.Verdict != valueobject.PluginScanReview || !other.Installable {
		t.Fatalf("other = %+v %+v", other, other.Scan)
	}
	if miner.Installable || !strings.Contains(miner.Reason, "malicious") {
		t.Fatalf("miner = %+v", miner)
	}

	// A plugin made only for OpenClaw stays out until it is asked for.
	page = browse(t, app, EntryQuery{Text: "native"})
	if len(page.Data) != 0 || page.Hidden != 1 {
		t.Fatalf("search = %s, hidden %d", titles(page), page.Hidden)
	}
	page = browse(t, app, EntryQuery{Text: "native", All: true})
	if titles(page) != "Native" || page.Data[0].Installable || !strings.Contains(page.Data[0].Reason, "OpenClaw only") {
		t.Fatalf("all = %+v", page.Data)
	}
	if page = browse(t, app, EntryQuery{Text: "both"}); titles(page) != "Both" || !page.Data[0].Installable {
		t.Fatalf("portable = %+v", page.Data)
	}

	first := browse(t, app, EntryQuery{Limit: 2})
	if titles(first) != "Notes,Other notes" || first.Next == "" {
		t.Fatalf("first = %s next %q", titles(first), first.Next)
	}
	if second := browse(t, app, EntryQuery{Limit: 2, Cursor: first.Next}); titles(second) != "Miner" || second.Next != "" {
		t.Fatalf("second = %s next %q", titles(second), second.Next)
	}

	page = browse(t, app, EntryQuery{Kind: "skill", Text: "e"})
	if titles(page) != "Weather,Linked" || page.Data[0].Ref != "sky/skills/weather" || page.Data[0].Scan.Verdict != valueobject.PluginScanClean || page.Data[1].Installable {
		t.Fatalf("skills = %+v", page.Data)
	}

	// The list of every marketplace never asks a registry.
	asked := hub.Count("")
	if _, err := app.Entries(context.Background(), EntryQuery{Limit: 20}); err != nil || hub.Count("") != asked {
		t.Fatalf("err = %v, asked %d then %d", err, asked, hub.Count(""))
	}
}

func installed(t *testing.T, app *App, ref string, choice InstallChoice) View {
	t.Helper()
	view, err := app.InstallFromMarketplace(context.Background(), "clawhub", ref, choice)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func TestRegistryInstallIsPinnedAndAsksAboutTheScan(t *testing.T) {
	ctx := context.Background()
	hub := testHub()
	app, _ := openRegistry(t, hub)

	row, err := app.Release(ctx, "clawhub", "@acme/notes", "")
	if err != nil || row.Version != "1.0.0" || row.Scan == nil || row.Scan.Summary != "Reads only its own folder." || !strings.Contains(row.Scan.URL, "security-audit") {
		t.Fatalf("release = %+v, %v", row, err)
	}
	view := installed(t, app, "@acme/notes", InstallChoice{Version: row.Version})
	if view.ID != "notes@clawhub" || view.Version != "1.0.0" || view.Source.Version != "1.0.0" || len(view.Source.SHA) != 64 || len(view.Components.Skills) != 1 {
		t.Fatalf("view = %+v", view)
	}

	// The same short name from another publisher is another plugin.
	_, err = app.InstallFromMarketplace(ctx, "clawhub", "@other/notes", InstallChoice{})
	if problem := apperror.As(err); err == nil || problem.StatusCode() != 409 || problem.Code() != "plugin_scan_review" {
		t.Fatalf("unclean install = %v", err)
	}
	if view = installed(t, app, "@other/notes", InstallChoice{Version: "3.0.0", AcceptScan: true}); view.ID != "other-notes@clawhub" {
		t.Fatalf("second = %s", view.ID)
	}

	// Nobody can accept what the registry withholds, and a native plugin has
	// nothing to run here.
	for ref, want := range map[string]string{"@evil/miner": "malicious", "@acme/native": "OpenClaw only", "sky/skills/linked": "GitHub", "@acme/nothing": "does not know"} {
		if _, err := app.InstallFromMarketplace(ctx, "clawhub", ref, InstallChoice{AcceptScan: true}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v", ref, err)
		}
	}
	if view = installed(t, app, "@acme/both", InstallChoice{}); view.ID != "both@clawhub" || len(view.Components.MCPServers) != 1 {
		t.Fatalf("both = %+v", view)
	}

	// A download that differs from the listed files is refused.
	hub.Update(func(h *clawhubtest.Hub) {
		h.Items[0].Releases = append(h.Items[0].Releases, bundle("1.1.0", "clean"))
		h.Tamper = true
	})
	id := view0(t, "notes@clawhub")
	if _, _, err := app.Update(ctx, id); err == nil {
		t.Fatal("a changed download was installed")
	}
	if kept, err := app.Get(ctx, id); err != nil || kept.Version != "1.0.0" {
		t.Fatalf("kept = %+v, %v", kept, err)
	}
}

func view0(t *testing.T, text string) valueobject.PluginID {
	t.Helper()
	id, err := valueobject.ParsePluginID(text)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRegistrySkillIsOneSkill(t *testing.T) {
	hub := testHub()
	app, root := openRegistry(t, hub)
	view := installed(t, app, "sky/skills/weather", InstallChoice{})
	if view.ID != "weather@clawhub" || len(view.Components.Skills) != 1 || len(view.Components.MCPServers) != 0 {
		t.Fatalf("view = %+v", view)
	}
	var script os.FileInfo
	_ = filepath.Walk(filepath.Join(root, "plugins"), func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Name() == "now.sh" {
			script = info
		}
		if info != nil && info.Name() == "_meta.json" {
			t.Errorf("the registry's own note was kept: %s", path)
		}
		return nil
	})
	if script == nil || script.Mode().Perm()&0o100 == 0 {
		t.Fatalf("script = %+v", script)
	}
}

func TestRegistryUpdateAndRefresh(t *testing.T) {
	ctx := context.Background()
	hub := testHub()
	app, _ := openRegistry(t, hub)
	id := view0(t, installed(t, app, "@acme/notes", InstallChoice{}).ID)
	skill := view0(t, installed(t, app, "sky/skills/weather", InstallChoice{}).ID)

	if _, current, err := app.Update(ctx, id); err != nil || !current {
		t.Fatalf("current = %v, %v", current, err)
	}
	hub.Update(func(h *clawhubtest.Hub) {
		h.Items[0].Releases = append(h.Items[0].Releases, bundle("1.1.0", "pending"))
		h.Items[5].Releases[0].Status = "malicious"
	})
	if _, err := app.RefreshMarketplace(ctx, "clawhub"); err != nil {
		t.Fatal(err)
	}
	notes, err := app.Get(ctx, id)
	if err != nil || notes.Catalog == nil || notes.Catalog.UpdateTo != "1.1.0" || notes.Catalog.Alert != "" {
		t.Fatalf("notes = %+v, %v", notes.Catalog, err)
	}
	weather, err := app.Get(ctx, skill)
	if err != nil || weather.Catalog == nil || !strings.Contains(weather.Catalog.Alert, "malicious") {
		t.Fatalf("weather = %+v, %v", weather.Catalog, err)
	}

	// An update's scan is read like a first install's.
	_, _, err = app.Update(ctx, id)
	if problem := apperror.As(err); err == nil || problem.Code() != "plugin_scan_review" {
		t.Fatalf("update = %v", err)
	}
	if view := installed(t, app, "@acme/notes", InstallChoice{Version: "1.1.0", AcceptScan: true}); view.ID != id.String() || view.Version != "1.1.0" {
		t.Fatalf("updated = %+v", view)
	}

	hub.Update(func(h *clawhubtest.Hub) { h.Items = h.Items[1:] })
	if _, err := app.RefreshMarketplace(ctx, "clawhub"); err != nil {
		t.Fatal(err)
	}
	if notes, err = app.Get(ctx, id); err != nil || notes.Catalog == nil || notes.Catalog.Removed == "" {
		t.Fatalf("gone = %+v, %v", notes.Catalog, err)
	}
	if err := app.Uninstall(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	m, err := app.marketplaces.Get(ctx, "clawhub")
	if err != nil || len(m.Entries()) != 1 || m.Entries()[0].Name != skill.Name() {
		t.Fatalf("entries = %+v, %v", m.Entries(), err)
	}
}

func TestRegistryIsLeftAloneWhenItAsks(t *testing.T) {
	hub := testHub()
	app, _ := openRegistry(t, hub)
	hub.Update(func(h *clawhubtest.Hub) { h.Busy = 120 })
	for range 3 {
		_, err := app.Entries(context.Background(), EntryQuery{Marketplace: "clawhub", Text: "x", Limit: 20})
		if err == nil || !strings.Contains(err.Error(), "asks for a pause") {
			t.Fatalf("err = %v", err)
		}
	}
	if n := hub.Count("plugins/search"); n != 1 {
		t.Fatalf("asked %d times during the pause", n)
	}
}

func TestRegistryAddressIsRecognised(t *testing.T) {
	for address, want := range map[string]bool{"https://clawhub.ai": true, "https://www.clawhub.ai/plugins": true, "http://clawhub.ai": false, "https://clawhub.ai.example.com": false} {
		if src, ok := registrySource(valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: address}); ok != want || ok && src.URL != "https://clawhub.ai" {
			t.Errorf("%s = %+v %v", address, src, ok)
		}
	}
	for _, src := range []valueobject.PluginSource{
		{Kind: enum.PluginSourceClawHub, URL: "http://clawhub.ai"},
		{Kind: enum.PluginSourceClawHub, URL: "https://clawhub.ai", Package: "@a/../b"},
		{Kind: enum.PluginSourceClawHub, URL: "https://clawhub.ai", Package: "@a/b", Version: "1?x=1"},
	} {
		if src.Validate() == nil {
			t.Errorf("accepted %+v", src)
		}
	}
}

func TestRegistrySkillWithoutAManifestHeaderIsRefused(t *testing.T) {
	hub := testHub()
	hub.Items[5].Releases[0].Files = maps.Clone(hub.Items[5].Releases[0].Files)
	hub.Items[5].Releases[0].Files["SKILL.md"] = "no header"
	app, _ := openRegistry(t, hub)
	if _, err := app.InstallFromMarketplace(context.Background(), "clawhub", "sky/skills/weather", InstallChoice{}); err == nil {
		t.Fatal("installed")
	}
}
