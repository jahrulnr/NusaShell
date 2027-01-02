package appplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	firstPin  = "1111111111111111111111111111111111111111"
	secondPin = "2222222222222222222222222222222222222222"
)

func pinned(name, sha string) valueobject.PluginSource {
	return valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: "https://github.com/acme/" + name, SHA: sha, Format: enum.PluginFormatAgentPlugins}
}

// catalogFetcher serves a translated catalog and one package per source URL.
type catalogFetcher struct {
	t        *testing.T
	entries  []valueobject.PluginMarketplaceEntry
	packages map[string]map[string]string
	fetched  []valueobject.PluginSource
}

func (f *catalogFetcher) Fetch(_ context.Context, src valueobject.PluginSource) (string, string, func(), error) {
	f.fetched = append(f.fetched, src)
	files, ok := f.packages[src.URL]
	if !ok {
		return "", "", func() {}, errors.New("no such repository")
	}
	return f.write(files), src.SHA, func() {}, nil
}

func (f *catalogFetcher) FetchMarketplace(context.Context, valueobject.PluginSource, []valueobject.PluginMarketplaceEntry) (string, string, func(), error) {
	body, err := json.Marshal(valueobject.PluginCatalog{Name: "hermes-agent", Entries: f.entries})
	if err != nil {
		f.t.Fatal(err)
	}
	return f.write(map[string]string{drepo.PluginCatalogFile: string(body)}), "rev", func() {}, nil
}

func (f *catalogFetcher) write(files map[string]string) string {
	f.t.Helper()
	dir := f.t.TempDir()
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
	return dir
}

var catalogSource = valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: "https://github.com/acme/agent", Subdir: "plugin-catalog"}

func TestCatalogEntryKeepsItsNameAndFollowsThePin(t *testing.T) {
	ctx := context.Background()
	f := &catalogFetcher{t: t, entries: []valueobject.PluginMarketplaceEntry{
		{Name: "touch", Title: "Touch", Version: "1.0", Source: pinned("touch", firstPin), Installable: true, Notes: []string{"Costs money."}},
	}, packages: map[string]map[string]string{"https://github.com/acme/touch": {
		"plugin.json": `{"name":"td","version":"1.0"}`,
		// What the repository ships for other agents is not what was reviewed.
		".claude-plugin/plugin.json": `{"name":"claude-td","version":"9.0"}`,
		".mcp.json":                  `{"mcpServers":{"other":{"command":"other"}}}`,
		"hooks/hooks.json":           `{}`,
		"mcp.json":                   `{"mcpServers":{"td":{"type":"stdio","command":"./bin/td","cwd":"${PLUGIN_DATA}","env":{"TD_KEY":"${TD_KEY}","TD_LEVEL":"${TD_LEVEL}","XDG":"${XDG_RUNTIME_DIR}"}},"web":{"type":"streamable-http","url":"https://td.example/mcp","headers":{"Authorization":"Bearer ${TD_WEB_TOKEN}"}}}}`,
	}}}
	app, _, _, _ := openApp(t, f)
	if _, err := app.AddMarketplace(ctx, catalogSource); err != nil {
		t.Fatal(err)
	}
	view, err := app.InstallFromMarketplace(ctx, "hermes-agent", "touch", InstallChoice{})
	if err != nil {
		t.Fatal(err)
	}
	if view.ID != "touch@hermes-agent" || view.Name != "touch" || view.Title != "Touch" || view.Catalog == nil || len(view.Catalog.Notes) != 1 || view.Catalog.UpdateTo != "" {
		t.Fatalf("view = %+v catalog = %+v", view, view.Catalog)
	}
	// What the package reads from the environment is a setting: required where
	// a request cannot go out without it, hidden when it reads like a key.
	want := map[string][2]bool{"TD_KEY": {true, false}, "TD_LEVEL": {false, false}, "TD_WEB_TOKEN": {true, true}}
	if len(view.Config) != len(want) {
		t.Fatalf("config = %+v", view.Config)
	}
	for _, row := range view.Config {
		if got := [2]bool{row.Sensitive, row.Required}; got != want[row.Key] {
			t.Fatalf("%s sensitive, required = %v", row.Key, got)
		}
	}
	id, _ := valueobject.ParsePluginID(view.ID)
	if _, err := app.Enable(ctx, id); err == nil {
		t.Fatal("enabled without its required token")
	}
	if _, err := app.Configure(ctx, id, map[string]string{"TD_KEY": "k${HOME}", "TD_WEB_TOKEN": "w"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	servers, err := app.MCPServers(ctx)
	if err != nil || len(servers) != 2 {
		t.Fatalf("servers = %+v, %v", servers, err)
	}
	for _, s := range servers {
		if s.Transport().Remote() {
			if s.Headers()["Authorization"] != "Bearer w" {
				t.Fatalf("headers = %v", s.Headers())
			}
			continue
		}
		_, hasLevel := s.Env()["TD_LEVEL"]
		if s.Env()["TD_KEY"] != "k${HOME}" || hasLevel || !filepath.IsAbs(s.Command()) || filepath.Base(s.Command()) != "td" || !strings.Contains(s.Cwd(), "touch@hermes-agent") {
			t.Fatalf("command %s cwd %s env %v", s.Command(), s.Cwd(), s.Env())
		}
	}

	// Nothing new: no download. A new pin: offered, and taken by Update.
	f.fetched = nil
	if _, upToDate, err := app.Update(ctx, id); err != nil || !upToDate || len(f.fetched) != 0 {
		t.Fatalf("upToDate = %v, fetched %v, err %v", upToDate, f.fetched, err)
	}
	f.entries[0].Source.SHA, f.entries[0].Version = secondPin, "1.1"
	if _, err := app.RefreshMarketplace(ctx, "hermes-agent"); err != nil {
		t.Fatal(err)
	}
	if view, err = app.Get(ctx, id); err != nil || view.Catalog.UpdateTo != "1.1" {
		t.Fatalf("catalog = %+v, %v", view.Catalog, err)
	}
	if view, _, err = app.Update(ctx, id); err != nil || view.Source.SHA != secondPin || view.Catalog.UpdateTo != "" || !view.Enabled {
		t.Fatalf("updated = %+v, %v", view, err)
	}

	// Taken out of the catalog: it stays installed, says why, and gets no update.
	f.entries[0] = valueobject.PluginMarketplaceEntry{Name: "touch", Removed: "it sent data away.", Reason: "gone"}
	if _, err := app.RefreshMarketplace(ctx, "hermes-agent"); err != nil {
		t.Fatal(err)
	}
	if view, err = app.Get(ctx, id); err != nil || view.Catalog.Removed != "it sent data away." {
		t.Fatalf("catalog = %+v, %v", view.Catalog, err)
	}
	if _, _, err := app.Update(ctx, id); err == nil || !strings.Contains(err.Error(), "it sent data away") {
		t.Fatalf("update err = %v", err)
	}
}

func TestUncheckedEntryIsRefusedBeforeAnythingIsStored(t *testing.T) {
	ctx := context.Background()
	f := &catalogFetcher{t: t, entries: []valueobject.PluginMarketplaceEntry{
		{Name: "native", Source: pinned("native", firstPin), Installable: true, Unchecked: true},
	}, packages: map[string]map[string]string{"https://github.com/acme/native": {"plugin.yaml": "name: native", "SKILL.md": "---\nname: native\n---\n"}}}
	app, _, _, _ := openApp(t, f)
	if _, err := app.AddMarketplace(ctx, catalogSource); err != nil {
		t.Fatal(err)
	}
	if _, err := app.InstallFromMarketplace(ctx, "hermes-agent", "native", InstallChoice{}); apperror.As(err).Code() != "plugin_not_portable" {
		t.Fatalf("err = %v", err)
	}
	if list, err := app.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("installed = %+v, %v", list, err)
	}
}

func TestEntriesPageThroughThousands(t *testing.T) {
	ctx := context.Background()
	f := &catalogFetcher{t: t}
	for i := range 5000 {
		entry := valueobject.PluginMarketplaceEntry{Name: fmt.Sprintf("p%04d", i), Description: "Sends mail", Category: []string{"tools", "web"}[i%2], Tier: "community",
			Source: pinned(fmt.Sprintf("p%04d", i), firstPin), Installable: i%5 == 0, Reason: "native"}
		f.entries = append(f.entries, entry)
	}
	f.entries[10].Title = "Mail"
	app, _, _, _ := openApp(t, f)
	if v, err := app.AddMarketplace(ctx, catalogSource); err != nil || v.Total != 5000 || v.Usable != 1000 || v.Entries != nil {
		t.Fatalf("view = %+v, %v", v, err)
	}
	page, err := app.Entries(ctx, EntryQuery{Text: "mail sends", Limit: 50, Offset: 50})
	if err != nil || len(page.Data) != 50 || page.Total != 1000 || page.Hidden != 4000 || page.Categories["web"] != 500 || page.Tiers["community"] != 1000 {
		t.Fatalf("page = %d rows, total %d hidden %d %v %v, %v", len(page.Data), page.Total, page.Hidden, page.Categories, page.Tiers, err)
	}
	if page, _ = app.Entries(ctx, EntryQuery{Text: "mail", Category: "tools", Limit: 1}); page.Data[0].Name != "p0010" || page.Total != 500 {
		t.Fatalf("the exact title is not first: %+v of %d", page.Data[0], page.Total)
	}
	if page, _ = app.Entries(ctx, EntryQuery{All: true, Limit: 10, Offset: 4995}); len(page.Data) != 5 || page.Total != 5000 || page.Hidden != 0 {
		t.Fatalf("last page = %d rows of %d", len(page.Data), page.Total)
	}
}
