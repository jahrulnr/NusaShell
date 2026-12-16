package setting

import (
	"encoding/json"
	"path/filepath"
	"testing"

	appsetting "github.com/jahrulnr/nusashell/application/setting"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
)

// memory.learn is an "on"/"off" leaf like memory.enabled: it round-trips
// through the settings document and refuses anything else.
func TestMemoryLearnRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	get := func() string {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		memory, _ := doc["memory"].(map[string]any)
		learn, _ := memory["learn"].(string)
		return learn
	}
	patch := func(body string) int {
		t.Helper()
		return doBody(t, r, "PATCH", "/api/settings", body).Code
	}

	if got := get(); got != "on" {
		t.Fatalf("default memory.learn = %q, want on", got)
	}
	if code := patch(`{"values":{"memory.learn":"off"}}`); code != 200 {
		t.Fatalf("memory.learn off = %d", code)
	}
	if got := get(); got != "off" {
		t.Fatalf("after PATCH memory.learn = %q, want off", got)
	}
	// Only "on"/"off" are accepted; a refusal writes nothing.
	for _, body := range []string{
		`{"values":{"memory.learn":"auto"}}`,
		`{"values":{"memory.learn":true}}`,
		`{"values":{"memory.learn":null}}`,
	} {
		if code := patch(body); code != 400 {
			t.Fatalf("%s: want 400, got %d", body, code)
		}
	}
	if got := get(); got != "off" {
		t.Fatalf("a refused write changed memory.learn to %q", got)
	}
}
