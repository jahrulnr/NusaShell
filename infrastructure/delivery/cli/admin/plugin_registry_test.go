package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/service/plugin/clawhubtest"
	"github.com/jahrulnr/nusashell/migration"
)

// registryCLIStorage prepares a storage that has a fake ClawHub added, and
// points CONFIG_PATH at it.
func registryCLIStorage(t *testing.T, hub *clawhubtest.Hub) {
	t.Helper()
	server := httptest.NewServer(hub)
	t.Cleanup(server.Close)
	storageDir := t.TempDir()
	raw, err := json.Marshal(map[string]any{"storage": map[string]string{"dir": storageDir}})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_PATH", cfgPath)
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(storageDir, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := reposecret.New(filepath.Join(storageDir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	files := repoplugin.New(db, filepath.Join(storageDir, "plugins"))
	fetcher := serviceplugin.NewFetcher(nil)
	app := appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: fetcher, Registry: fetcher, Secrets: secrets})
	if _, err := app.AddMarketplace(ctx, valueobject.PluginSource{Kind: enum.PluginSourceClawHub, URL: server.URL}); err != nil {
		t.Fatal(err)
	}
}

func TestPluginRegistryOverCLI(t *testing.T) {
	release := func(version, status string) clawhubtest.Release {
		return clawhubtest.Release{Version: version, Status: status, Overview: "It reads your notes.", Files: map[string]string{
			".claude-plugin/plugin.json": `{"name":"notes","version":"` + version + `"}`, "skills/n/SKILL.md": "---\nname: n\ndescription: Use when noting\n---\nx\n"}}
	}
	hub := &clawhubtest.Hub{Items: []clawhubtest.Item{{Family: "bundle-plugin", Owner: "acme", Name: "notes", Title: "Notes", Releases: []clawhubtest.Release{release("1.0.0", "clean")}},
		{Family: "skill", Owner: "sky", Name: "weather", Title: "Weather", Releases: []clawhubtest.Release{{Version: "1.0.0", Status: "suspicious", Files: map[string]string{"SKILL.md": "---\nname: weather\ndescription: Use when asked\n---\nx\n"}}}}}}
	registryCLIStorage(t, hub)

	code, out, errb := runPluginCLI(t, "", "marketplace", "show", "clawhub")
	if code != 0 || !strings.Contains(out, "asked live at http://127.0.0.1") || !strings.Contains(out, "@acme/notes") {
		t.Fatalf("show = %d %q %q", code, out, errb)
	}
	code, out, errb = runPluginCLI(t, "", "marketplace", "show", "clawhub", "--skills")
	if code != 0 || !strings.Contains(out, "sky/skills/weather") || !strings.Contains(out, "security scan: review") {
		t.Fatalf("skills = %d %q %q", code, out, errb)
	}
	code, out, errb = runPluginCLI(t, "", "install", "@acme/notes@clawhub")
	if code != 0 || !strings.Contains(out, "notes@clawhub") || !strings.Contains(errb, "security scan by ClawHub: clean") || !strings.Contains(errb, "It reads your notes.") {
		t.Fatalf("install = %d %q %q", code, out, errb)
	}
	code, _, errb = runPluginCLI(t, "", "install", "sky/skills/weather@clawhub")
	if code != 1 || !strings.Contains(errb, "--accept-scan") {
		t.Fatalf("unclean = %d %q", code, errb)
	}
	if code, out, errb = runPluginCLI(t, "", "install", "sky/skills/weather@clawhub", "--accept-scan"); code != 0 || !strings.Contains(out, "weather@clawhub") {
		t.Fatalf("accepted = %d %q %q", code, out, errb)
	}
	hub.Update(func(h *clawhubtest.Hub) {
		h.Items[0].Releases = append(h.Items[0].Releases, release("2.0.0", "suspicious"))
	})
	if code, _, errb = runPluginCLI(t, "", "update", "notes@clawhub"); code != 1 || !strings.Contains(errb, "nusashell plugin install @acme/notes@clawhub") {
		t.Fatalf("update = %d %q", code, errb)
	}
}
