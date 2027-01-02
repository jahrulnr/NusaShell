package httpplugin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/service/plugin/clawhubtest"
	"github.com/jahrulnr/nusashell/migration"
)

func TestPluginRegistryOverHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(root, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := reposecret.New(filepath.Join(root, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	hub := httptest.NewServer(&clawhubtest.Hub{Items: []clawhubtest.Item{{Family: "bundle-plugin", Owner: "acme", Name: "notes", Title: "Notes", Releases: []clawhubtest.Release{{Version: "1.0.0", Status: "suspicious", Overview: "It reads notes.", Files: map[string]string{
		".claude-plugin/plugin.json": `{"name":"notes","version":"1.0.0"}`, "skills/n/SKILL.md": "---\nname: n\ndescription: d\n---\n"}}}}}})
	defer hub.Close()
	files := repoplugin.New(db, filepath.Join(root, "plugins"))
	fetcher := serviceplugin.NewFetcher(nil)
	r := gin.New()
	Register(r.Group("/api"), appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: fetcher, Registry: fetcher, Secrets: secrets}))

	for _, step := range []struct {
		method, path, body string
		status             int
		want               string
	}{
		{http.MethodPost, "/api/plugin-marketplaces", `{"source":{"kind":"clawhub","url":"http://registry.example"}}`, 400, "invalid"},
		{http.MethodPost, "/api/plugin-marketplaces", `{"source":{"kind":"clawhub","url":"` + hub.URL + `"}}`, 201, `"live":true`},
		{http.MethodGet, "/api/plugin-entries?marketplace=clawhub&kind=plugin", "", 200, `"ref":"@acme/notes"`},
		{http.MethodGet, "/api/plugin-entries?marketplace=clawhub&kind=tool", "", 400, "kind"},
		{http.MethodGet, "/api/plugin-releases?marketplace=clawhub", "", 400, "required"},
		{http.MethodGet, "/api/plugin-releases?marketplace=clawhub&ref=@acme/notes", "", 200, `"summary":"It reads notes."`},
		{http.MethodGet, "/api/plugin-releases?marketplace=clawhub&ref=@acme/..%2Fnotes", "", 400, "publisher"},
		{http.MethodPost, "/api/plugins", `{"source":{"kind":"clawhub","url":"` + hub.URL + `","package":"@acme/notes"}}`, 400, "marketplace and name"},
		{http.MethodPost, "/api/plugins", `{"marketplace":"clawhub","name":"@acme/notes","version":"1.0.0"}`, 409, `"plugin_scan_review"`},
		{http.MethodPost, "/api/plugins", `{"marketplace":"clawhub","name":"@acme/notes","version":"1.0.0","acceptScan":true}`, 201, `"id":"notes@clawhub"`},
	} {
		if res := request(t, r, step.method, step.path, step.body); res.status != step.status || !strings.Contains(res.body, step.want) {
			t.Errorf("%s %s = %d %s", step.method, step.path, res.status, res.body)
		}
	}
}
