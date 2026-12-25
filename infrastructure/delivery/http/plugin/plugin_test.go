package httpplugin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/migration"
)

type roundTrip struct {
	status int
	body   string
}

func request(t *testing.T, handler http.Handler, method, path, body string) roundTrip {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return roundTrip{status: res.Code, body: res.Body.String()}
}

func TestPluginHTTPFlowUsesRealApplicationAndNeverLeaksSecrets(t *testing.T) {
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
	files := repoplugin.New(db, filepath.Join(root, "plugins"))
	app := appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: serviceplugin.NewFetcher(nil), Secrets: secrets})
	r := gin.New()
	Register(r.Group("/api"), app)

	pluginDir := t.TempDir()
	manifest := `{"name":"demo","version":"1","userConfig":{"api_token":{"type":"string","sensitive":true,"required":true},"region":{"type":"string","default":"us"}}}`
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	source, _ := json.Marshal(map[string]any{"source": map[string]any{"kind": "path", "path": pluginDir}})
	var bodies []string
	call := func(method, path, body string) roundTrip {
		res := request(t, r, method, path, body)
		bodies = append(bodies, res.body)
		return res
	}
	res := call(http.MethodPost, "/api/plugins", `{"source":{"kind":"git","url":"not-a-url"}}`)
	if res.status != 400 {
		t.Fatalf("invalid direct source = %d %s", res.status, res.body)
	}
	res = call(http.MethodPost, "/api/plugin-marketplaces", `{"source":{"kind":"path","path":"relative"}}`)
	if res.status != 400 {
		t.Fatalf("invalid marketplace source = %d %s", res.status, res.body)
	}
	res = call(http.MethodPost, "/api/plugins", string(source))
	if res.status != 201 || !strings.Contains(res.body, "demo@direct") {
		t.Fatalf("install = %d %s", res.status, res.body)
	}
	res = call(http.MethodPost, "/api/plugins/demo%40direct/enable", `{}`)
	if res.status != 409 {
		t.Fatalf("enable before required config = %d %s", res.status, res.body)
	}
	res = call(http.MethodPatch, "/api/plugins/demo%40direct/config", `{"set":{"api_token":"secret-token","region":"eu"}}`)
	if res.status != 200 {
		t.Fatalf("configure = %d %s", res.status, res.body)
	}
	res = call(http.MethodPost, "/api/plugins/demo%40direct/enable", `{}`)
	if res.status != 200 || !strings.Contains(res.body, "demo@direct") {
		t.Fatalf("enable = %d %s", res.status, res.body)
	}
	res = call(http.MethodGet, "/api/plugins", ``)
	if res.status != 200 || !strings.Contains(res.body, "demo@direct") {
		t.Fatalf("list = %d %s", res.status, res.body)
	}
	res = call(http.MethodGet, "/api/plugins/demo%40direct", ``)
	if res.status != 200 || !strings.Contains(res.body, `"sensitive":true`) {
		t.Fatalf("get = %d %s", res.status, res.body)
	}

	marketDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(marketDir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	marketManifest := `{"name":"local-market","plugins":[{"name":"demo","source":"./demo"}]}`
	if err := os.WriteFile(filepath.Join(marketDir, ".claude-plugin", "marketplace.json"), []byte(marketManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	marketSource, _ := json.Marshal(map[string]any{"source": map[string]any{"kind": "path", "path": marketDir}})
	res = call(http.MethodPost, "/api/plugin-marketplaces", string(marketSource))
	if res.status != 201 || !strings.Contains(res.body, "local-market") {
		t.Fatalf("marketplace add = %d %s", res.status, res.body)
	}
	res = call(http.MethodGet, "/api/plugin-marketplaces/local-market", ``)
	if res.status != 200 || !strings.Contains(res.body, `"name":"demo"`) {
		t.Fatalf("marketplace show = %d %s", res.status, res.body)
	}

	res = call(http.MethodDelete, "/api/plugins/demo%40direct?keepData=false", ``)
	if res.status != 204 {
		t.Fatalf("delete = %d %s", res.status, res.body)
	}
	for i, body := range bodies {
		if strings.Contains(body, "secret-token") {
			t.Fatalf("response %d leaked the sensitive value: %s", i, body)
		}
	}
	var rowConfig string
	if err := db.QueryRow(`SELECT config FROM plugins WHERE id='demo@direct'`).Scan(&rowConfig); err == nil && strings.Contains(rowConfig, "secret-token") {
		t.Fatalf("database row leaked sensitive value: %s", rowConfig)
	}
}

func TestPluginMarketplaceRecommendedOverHTTP(t *testing.T) {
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
	files := repoplugin.New(db, filepath.Join(root, "plugins"))
	embedded := fstest.MapFS{
		".claude-plugin/marketplace.json": {Data: []byte(`{"name":"nusashell-recommended","plugins":[
			{"name":"demo","source":"./demo","version":"1.0.0","nusashell":{"title":"Demo","needs":[{"kind":"program","name":"Helper","command":"helper-bin","hint":"Install helper-bin."}]}}
		],"nusashell":{"suggestedMarketplaces":[{"name":"other-market","title":"Other","description":"d","url":"https://example.test/mkt","plugins":3,"downloadMB":1.5}]}}`)},
		"demo/.claude-plugin/plugin.json": {Data: []byte(`{"name":"demo","version":"1.0.0"}`)},
	}
	app := appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files,
		Fetcher: serviceplugin.NewFetcher(embedded), Secrets: secrets, Recommended: embedded,
		LookPath: func(string) (string, error) { return "", os.ErrNotExist }, GOOS: "linux"})
	r := gin.New()
	Register(r.Group("/api"), app)

	res := request(t, r, http.MethodGet, "/api/plugin-marketplaces", "")
	if res.status != 200 {
		t.Fatalf("list = %d %s", res.status, res.body)
	}
	var list struct {
		Data      []map[string]any `json:"data"`
		Suggested []map[string]any `json:"suggested"`
	}
	if err := json.Unmarshal([]byte(res.body), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0]["name"] != "nusashell-recommended" || list.Data[0]["builtin"] != true {
		t.Fatalf("data = %s", res.body)
	}
	entries, _ := list.Data[0]["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("entries = %s", res.body)
	}
	entry, _ := entries[0].(map[string]any)
	if entry["title"] != "Demo" || entry["missing"] == nil {
		t.Fatalf("entry view = %v", entry)
	}
	if len(list.Suggested) != 1 || list.Suggested[0]["name"] != "other-market" {
		t.Fatalf("suggested = %s", res.body)
	}

	res = request(t, r, http.MethodGet, "/api/plugin-marketplaces/nusashell-recommended", "")
	if res.status != 200 || !strings.Contains(res.body, `"builtin":true`) {
		t.Fatalf("show recommended = %d %s", res.status, res.body)
	}

	res = request(t, r, http.MethodPost, "/api/plugin-marketplaces", `{"source":{"kind":"builtin"}}`)
	if res.status != 400 {
		t.Fatalf("builtin marketplace add = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodDelete, "/api/plugin-marketplaces/nusashell-recommended", "")
	if res.status != 409 || !strings.Contains(res.body, "plugin_marketplace_builtin") {
		t.Fatalf("remove recommended = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPost, "/api/plugins", `{"source":{"kind":"builtin","path":"demo"}}`)
	if res.status != 400 {
		t.Fatalf("builtin plugin install = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPost, "/api/plugins", `{"marketplace":"nusashell-recommended","name":"demo"}`)
	if res.status != 409 {
		t.Fatalf("install missing program = %d %s", res.status, res.body)
	}
}
