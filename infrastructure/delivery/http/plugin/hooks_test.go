package httpplugin

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/migration"
)

// hooksRouter is the plugin HTTP boundary over a fresh storage.
func hooksRouter(t *testing.T) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(root, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	secrets, err := reposecret.New(filepath.Join(root, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	files := repoplugin.New(db, filepath.Join(root, "plugins"))
	app := appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: serviceplugin.NewFetcher(nil), Secrets: secrets})
	r := gin.New()
	Register(r.Group("/api"), app)
	return r
}

func writeHookPackageDir(t *testing.T, name, hooksText string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + name + `","version":"1"}`
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks", "hooks.json"), []byte(hooksText), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

type hooksViewBody struct {
	ID    string `json:"id"`
	Hooks *struct {
		State   string `json:"state"`
		Digest  string `json:"digest"`
		Problem string `json:"problem"`
		Items   []struct {
			Event   string `json:"event"`
			Matcher string `json:"matcher"`
			Command string `json:"command"`
		} `json:"items"`
		Ignored []map[string]any `json:"ignored"`
	} `json:"hooks"`
}

func decodeHooksView(t *testing.T, body string) hooksViewBody {
	t.Helper()
	var v hooksViewBody
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("body %q: %v", body, err)
	}
	return v
}

// TestPluginHooksOverHTTP pins the plugin hooks boundary (ADR-0023 §9): the
// view carries the hooks object, allow takes the digest the owner read the
// commands for, block withdraws it, and the refusals keep their codes.
func TestPluginHooksOverHTTP(t *testing.T) {
	r := hooksRouter(t)
	const hooksText = `{"hooks":{"PreToolUse":[{"matcher":"exec","hooks":[{"type":"command","command":"\"${CLAUDE_PLUGIN_ROOT}/hooks/check.sh\""}]}]}}`
	pkg := writeHookPackageDir(t, "hooky", hooksText)
	body, _ := json.Marshal(map[string]any{"source": map[string]any{"kind": "path", "path": pkg}})
	res := request(t, r, http.MethodPost, "/api/plugins", string(body))
	if res.status != http.StatusCreated {
		t.Fatalf("install = %d %s", res.status, res.body)
	}
	view := decodeHooksView(t, res.body)
	if view.ID != "hooky@direct" || view.Hooks == nil {
		t.Fatalf("install view = %s", res.body)
	}
	if view.Hooks.State != "off" || len(view.Hooks.Digest) != 64 || len(view.Hooks.Items) != 1 || view.Hooks.Items[0].Event != "PreToolUse" || view.Hooks.Items[0].Matcher != "exec" {
		t.Fatalf("hooks view = %+v", view.Hooks)
	}
	if view.Hooks.Ignored == nil {
		t.Fatal("ignored is null, want an array")
	}
	digest := view.Hooks.Digest
	allow := func(payload string) roundTrip {
		return request(t, r, http.MethodPost, "/api/plugins/hooky%40direct/hooks/allow", payload)
	}
	if got := allow(`{"digest":""}`); got.status != 400 {
		t.Fatalf("empty digest = %d %s", got.status, got.body)
	}
	got := allow(`{"digest":"not-the-current-digest"}`)
	if got.status != 409 || !strings.Contains(got.body, "plugin_hooks_changed") || !strings.Contains(got.body, "The plugin's files changed since you opened this. Read the commands again.") {
		t.Fatalf("stale digest = %d %s", got.status, got.body)
	}
	got = allow(`{"digest":"` + digest + `"}`)
	if got.status != 200 {
		t.Fatalf("allow = %d %s", got.status, got.body)
	}
	if v := decodeHooksView(t, got.body); v.Hooks == nil || v.Hooks.State != "allowed" {
		t.Fatalf("allowed view = %s", got.body)
	}
	got = request(t, r, http.MethodPost, "/api/plugins/hooky%40direct/hooks/block", ``)
	if got.status != 200 {
		t.Fatalf("block = %d %s", got.status, got.body)
	}
	if v := decodeHooksView(t, got.body); v.Hooks == nil || v.Hooks.State != "off" {
		t.Fatalf("blocked view = %s", got.body)
	}
	// Block is idempotent.
	if got = request(t, r, http.MethodPost, "/api/plugins/hooky%40direct/hooks/block", ``); got.status != 200 {
		t.Fatalf("second block = %d %s", got.status, got.body)
	}
	// A plugin without hooks refuses the allow with plugin_hooks_none.
	quietPkg := t.TempDir()
	if err := os.MkdirAll(filepath.Join(quietPkg, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(quietPkg, ".claude-plugin", "plugin.json"), []byte(`{"name":"quiet","version":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := request(t, r, http.MethodPost, "/api/plugins", string(mustJSON(t, map[string]any{"source": map[string]any{"kind": "path", "path": quietPkg}}))); res.status != http.StatusCreated {
		t.Fatalf("install quiet = %d %s", res.status, res.body)
	}
	got = request(t, r, http.MethodPost, "/api/plugins/quiet%40direct/hooks/allow", `{"digest":"x"}`)
	if got.status != 409 || !strings.Contains(got.body, "plugin_hooks_none") || !strings.Contains(got.body, "This plugin has no hooks NusaShell can run.") {
		t.Fatalf("allow without hooks = %d %s", got.status, got.body)
	}
	// An unknown plugin is 404 on both endpoints.
	if got := request(t, r, http.MethodPost, "/api/plugins/missing%40direct/hooks/allow", `{"digest":"x"}`); got.status != 404 {
		t.Fatalf("unknown allow = %d %s", got.status, got.body)
	}
	if got := request(t, r, http.MethodPost, "/api/plugins/missing%40direct/hooks/block", ``); got.status != 404 {
		t.Fatalf("unknown block = %d %s", got.status, got.body)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
