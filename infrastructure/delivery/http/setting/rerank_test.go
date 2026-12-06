package setting

import (
	"encoding/json"
	"path/filepath"
	"testing"

	appsetting "github.com/jahrulnr/nusashell/application/setting"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
)

// The rerank switch and role ride the settings document. The switch is a
// boolean leaf, off until the owner turns it on; the role is a provider and a
// model, and a role alone leaves the switch where it is.
func TestRerankLeavesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	get := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	state := func() (on bool, provider, model string) {
		t.Helper()
		doc := get()
		memory, _ := doc["memory"].(map[string]any)
		models, _ := doc["models"].(map[string]any)
		role, _ := models["rerank"].(map[string]any)
		on, _ = memory["rerank"].(bool)
		provider, _ = role["provider"].(string)
		model, _ = role["model"].(string)
		return on, provider, model
	}
	patch := func(body string) int {
		t.Helper()
		return doBody(t, r, "PATCH", "/api/settings", body).Code
	}

	if on, p, m := state(); on || p != "" || m != "" {
		t.Fatalf("default: switch %v, role %q/%q; want off and unset", on, p, m)
	}
	if code := patch(`{"values":{"models.rerank.provider":"openrouter","models.rerank.model":"cohere/rerank-4"}}`); code != 200 {
		t.Fatalf("role PATCH = %d", code)
	}
	if on, p, m := state(); on || p != "openrouter" || m != "cohere/rerank-4" {
		t.Fatalf("role only: switch %v, role %q/%q; want the switch still off", on, p, m)
	}

	if code := patch(`{"values":{"memory.rerank":true}}`); code != 200 {
		t.Fatalf("switch on = %d", code)
	}
	if on, _, _ := state(); !on {
		t.Fatal("switch on did not stick")
	}
	if code := patch(`{"values":{"memory.rerank":false}}`); code != 200 {
		t.Fatalf("switch off = %d", code)
	}
	if on, p, _ := state(); on || p != "openrouter" {
		t.Fatalf("switch off: switch %v, provider %q; want off and the role kept", on, p)
	}

	if code := patch(`{"values":{"models.rerank.provider":"","models.rerank.model":""}}`); code != 200 {
		t.Fatalf("clearing the role = %d", code)
	}
	if on, p, m := state(); on || p != "" || m != "" {
		t.Fatalf("cleared: switch %v, role %q/%q; want off and unset", on, p, m)
	}

	// The switch takes a JSON boolean only; a refusal writes nothing.
	if code := patch(`{"values":{"memory.rerank":true}}`); code != 200 {
		t.Fatalf("switch on again = %d", code)
	}
	for _, body := range []string{
		`{"values":{"memory.rerank":"true"}}`,
		`{"values":{"memory.rerank":1}}`,
		`{"values":{"memory.rerank":null}}`,
	} {
		if code := patch(body); code != 400 {
			t.Fatalf("%s: want 400, got %d", body, code)
		}
	}
	if on, _, _ := state(); !on {
		t.Fatal("a refused write changed the switch")
	}

	// The rerank role is a provider and a model: no agent, no effort.
	for _, body := range []string{
		`{"values":{"models.rerank.agent":"claude"}}`,
		`{"values":{"models.rerank.effort":"high"}}`,
	} {
		if code := patch(body); code != 400 {
			t.Fatalf("%s: want 400, got %d", body, code)
		}
	}
}
