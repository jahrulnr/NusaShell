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
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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
	if res.status != 200 || !strings.Contains(res.body, `"total":1`) {
		t.Fatalf("marketplace show = %d %s", res.status, res.body)
	}
	res = call(http.MethodGet, "/api/plugin-entries?marketplace=local-market&q=dem&limit=5", ``)
	if res.status != 200 || !strings.Contains(res.body, `"name":"demo"`) || !strings.Contains(res.body, `"total":1`) {
		t.Fatalf("entries = %d %s", res.status, res.body)
	}
	for path, want := range map[string]int{"/api/plugin-entries?marketplace=nope": 404, "/api/plugin-entries?limit=x": 400, "/api/plugin-tools/node": 503} {
		if res = call(http.MethodGet, path, ``); res.status != want {
			t.Fatalf("%s = %d %s", path, res.status, res.body)
		}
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

// accountManifest is a minimal account-scoped builtin package: the opt-in
// rules require a pinned program, a sensitive password setting, a check,
// and exactly one stdio server.
var accountManifest = `{"name":"mailacct","version":"1.0.0",
	"mcpServers":{"mail":{"command":"${NUSASHELL_PROGRAM}","args":["mcp","--config","${CLAUDE_PLUGIN_DATA}/mail.toml"],"env":{"PW":"${user_config.password}"}}},
	"userConfig":{
		"address":{"type":"string","required":true},
		"password":{"type":"string","sensitive":true,"required":true},
		"imap_server":{"type":"string","required":true},
		"username":{"type":"string"}},
	"nusashell":{
		"accountScoped":true,
		"program":{"name":"mailprog","title":"Mail Program","version":"1.0.0","base":"https://example.test/v1/",
			"builds":{"linux/amd64":{"file":"mail.tgz","sha256":"` + strings.Repeat("a", 64) + `","size":10,"command":"bin/mailprog"}}},
		"files":{"mail.toml":"mail.toml.tmpl"},
		"check":{"server":"mail","settings":["address","password","imap_server"],"args":["check"]}}}`

func TestPluginAccountsOverHTTP(t *testing.T) {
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
			{"name":"mailacct","source":"./mailacct","version":"1.0.0"},
			{"name":"plain","source":"./plain","version":"1.0.0"}]}`)},
		"mailacct/.claude-plugin/plugin.json": {Data: []byte(accountManifest)},
		"mailacct/mail.toml.tmpl":             {Data: []byte("addr = {{q .address}}\n")},
		"plain/.claude-plugin/plugin.json":    {Data: []byte(`{"name":"plain","version":"1.0.0"}`)},
	}
	app := appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files,
		Fetcher: serviceplugin.NewFetcher(embedded), Secrets: secrets, Accounts: files,
		Recommended: embedded, LookPath: func(string) (string, error) { return "", os.ErrNotExist }, GOOS: "linux"})
	r := gin.New()
	Register(r.Group("/api"), app)

	res := request(t, r, http.MethodPost, "/api/plugins", `{"marketplace":"nusashell-recommended","name":"mailacct"}`)
	if res.status != 201 {
		t.Fatalf("install = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPost, "/api/plugins", `{"marketplace":"nusashell-recommended","name":"plain"}`)
	if res.status != 201 {
		t.Fatalf("install plain = %d %s", res.status, res.body)
	}
	const base = "/api/plugins/mailacct%40nusashell-recommended/accounts"

	// A pending account: metadata only, no password, no check, no runtime.
	res = request(t, r, http.MethodPost, base, `{"id":"work","set":{"address":"me@example.com","imap_server":"imap.example.com"}}`)
	if res.status != 201 || !strings.Contains(res.body, `"state":"needs_password"`) || strings.Contains(res.body, "runtimeName") {
		t.Fatalf("create pending = %d %s", res.status, res.body)
	}
	if strings.Contains(res.body, `"password"`) && strings.Contains(res.body, "hunter") {
		t.Fatalf("response leaked a password: %s", res.body)
	}
	res = request(t, r, http.MethodPost, base, `{"id":"work","set":{"address":"me@example.com","imap_server":"imap.example.com"}}`)
	if res.status != 409 {
		t.Fatalf("duplicate = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPost, base, `{"set":{"address":"me@example.com"}}`)
	if res.status != 400 {
		t.Fatalf("missing id = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPost, base, `{"id":"bad","set":{"password":"x","address":"a@b.c","imap_server":"i"}}`)
	if res.status != 400 {
		t.Fatalf("sensitive key in set = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPost, base, `{"id":"Bad Alias","set":{"address":"a@b.c","imap_server":"i"}}`)
	if res.status != 400 {
		t.Fatalf("bad alias = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPost, base, `{"id":"work2","set":{"address":"me@example.com"}}`)
	if res.status != 400 || !strings.Contains(res.body, "imap_server") {
		t.Fatalf("missing required = %d %s", res.status, res.body)
	}

	// Listing: default page, query filter, and pagination bounds.
	res = request(t, r, http.MethodGet, base, "")
	if res.status != 200 || !strings.Contains(res.body, `"id":"work"`) || !strings.Contains(res.body, `"address"`) {
		t.Fatalf("list = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodGet, base+"?q=WORK", "")
	if res.status != 200 || !strings.Contains(res.body, `"id":"work"`) {
		t.Fatalf("query = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodGet, base+"?q=nobody", "")
	if res.status != 200 || strings.Contains(res.body, `"id":"work"`) {
		t.Fatalf("query miss = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodGet, base+"?limit=-1", "")
	if res.status != 400 {
		t.Fatalf("negative limit = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodGet, base+"?limit=abc", "")
	if res.status != 400 {
		t.Fatalf("bad limit = %d %s", res.status, res.body)
	}

	// Edits: the path names the account; a body id is rejected, unknown
	// aliases 404, and a pending account stays pending without a password.
	res = request(t, r, http.MethodPatch, base+"/work", `{"id":"other","set":{"address":"x@y.z"}}`)
	if res.status != 400 {
		t.Fatalf("patch id = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPatch, base+"/ghost", `{"set":{"address":"x@y.z","imap_server":"i"}}`)
	if res.status != 404 {
		t.Fatalf("patch missing = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodPatch, base+"/work", `{"set":{"username":"me"}}`)
	if res.status != 200 || !strings.Contains(res.body, `"username"`) {
		t.Fatalf("patch = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodDelete, base+"/ghost", "")
	if res.status != 404 {
		t.Fatalf("delete missing = %d %s", res.status, res.body)
	}

	// A ready account written straight through the port — the vault key is
	// what makes it ready — serializes with its runtime name and never its
	// password.
	ctx := context.Background()
	id, err := valueobject.ParsePluginID("mailacct@" + valueobject.RecommendedMarketplace)
	if err != nil {
		t.Fatal(err)
	}
	key := drepo.PluginSecretKey(id, "accounts/work/pw")
	if err := secrets.Set(ctx, key, "hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := files.SaveAccount(ctx, id, valueobject.PluginAccount{ID: "work",
		Config:      valueobject.PluginConfigValues{"address": "me@example.com", "imap_server": "imap.example.com", "username": "me"},
		PasswordRef: key}, false); err != nil {
		t.Fatal(err)
	}
	res = request(t, r, http.MethodGet, base, "")
	if res.status != 200 || !strings.Contains(res.body, `"state":"ready"`) || !strings.Contains(res.body, `"runtimeName":"mailacct_work"`) {
		t.Fatalf("ready list = %d %s", res.status, res.body)
	}
	if strings.Contains(res.body, "hunter2") {
		t.Fatalf("response leaked the password: %s", res.body)
	}
	res = request(t, r, http.MethodGet, base+"/work", "")
	if res.status != 404 {
		t.Fatalf("single account route = %d %s", res.status, res.body)
	}

	// Account routes refuse plugins that never opted in, and unknown ids.
	res = request(t, r, http.MethodGet, "/api/plugins/plain%40nusashell-recommended/accounts", "")
	if res.status != 400 {
		t.Fatalf("non-scoped accounts = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodGet, "/api/plugins/ghost%40nusashell-recommended/accounts", "")
	if res.status != 404 {
		t.Fatalf("missing plugin accounts = %d %s", res.status, res.body)
	}

	res = request(t, r, http.MethodDelete, base+"/work", "")
	if res.status != 204 {
		t.Fatalf("delete = %d %s", res.status, res.body)
	}
	res = request(t, r, http.MethodDelete, base+"/work", "")
	if res.status != 404 {
		t.Fatalf("delete again = %d %s", res.status, res.body)
	}
}
