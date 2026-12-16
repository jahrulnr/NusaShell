package setting

import (
	"encoding/json"
	"path/filepath"
	"testing"

	appsetting "github.com/jahrulnr/nusashell/application/setting"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
)

// search.backfill is a writable boolean leaf, off until the owner turns it
// on; it takes a JSON boolean only.
func TestSearchBackfillLeafRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	backfill := func() (bool, bool) {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		search, ok := doc["search"].(map[string]any)
		if !ok {
			return false, false
		}
		v, ok := search["backfill"].(bool)
		return v, ok
	}
	patch := func(body string) int {
		t.Helper()
		return doBody(t, r, "PATCH", "/api/settings", body).Code
	}

	if on, ok := backfill(); !ok || on {
		t.Fatalf("default: backfill %v present %v; want off", on, ok)
	}
	if code := patch(`{"values":{"search.backfill":true}}`); code != 200 {
		t.Fatalf("backfill on = %d", code)
	}
	if on, _ := backfill(); !on {
		t.Fatal("backfill on did not stick")
	}
	if code := patch(`{"values":{"search.backfill":"true"}}`); code != 400 {
		t.Fatalf("string value = %d, want 400", code)
	}
	if code := patch(`{"values":{"search.backfill":false}}`); code != 200 {
		t.Fatalf("backfill off = %d", code)
	}
	if on, _ := backfill(); on {
		t.Fatal("backfill off did not stick")
	}
}
