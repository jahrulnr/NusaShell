package provider

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

// The catalog route answers one ModelCatalog document over the stored
// records: what a thread can run on, which row new threads start on, and
// "unknown" only for a record that cannot be read.
func TestProviderModelCatalog(t *testing.T) {
	t.Setenv("NUSASHELL_TEST_CATALOG_KEY", "")
	dir := t.TempDir()
	app := appprovider.New(repoprovider.NewProviderRepository(dir, nil), nil, nil, nil, nil, nil, nil)
	var provider, model string
	var unread error
	app.UseThreadDefault(func() (string, string, error) { return provider, model, unread })
	r := router(Deps{Reads: app, Writes: app})
	for id, body := range map[string]string{
		"gw": `{"name":"G","style":"completion","stream":false,"endpoint":"https://x","models":[
			{"id":"big","name":"Big","contextWindow":200000},{"id":"plain"},
			{"id":"small","name":"Small","contextWindow":8000},{"id":"draw","modelType":"image"}]}`,
		"empty": `{"name":"E","style":"completion","stream":false,"endpoint":"https://x","models":[]}`,
		"nokey": `{"name":"N","style":"completion","stream":false,"endpoint":"https://x","apiKey":"env:NUSASHELL_TEST_CATALOG_KEY","models":[{"id":"m"}]}`,
	} {
		if rec := doJSON(r, "PUT", "/api/providers/"+id, body); rec.Code != 200 {
			t.Fatalf("put %s = %d: %s", id, rec.Code, rec.Body.String())
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"id":`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, id, provider, model, want string
	}{
		{"listed models and the default", "gw", "gw", "plain",
			`{"status":"known","source":"config","data":[{"id":"big","name":"Big","current":false},{"id":"plain","name":"plain","current":true}]}`},
		{"a default under the picker floor marks no row", "gw", "gw", "small",
			`{"status":"known","source":"config","data":[{"id":"big","name":"Big","current":false},{"id":"plain","name":"plain","current":false}]}`},
		{"another provider's default marks no row", "gw", "other", "plain",
			`{"status":"known","source":"config","data":[{"id":"big","name":"Big","current":false},{"id":"plain","name":"plain","current":false}]}`},
		{"no models is a known empty catalog", "empty", "", "", `{"status":"known","source":"config","data":[]}`},
		{"a broken credential keeps the catalog", "nokey", "", "",
			`{"status":"known","source":"config","data":[{"id":"m","name":"m","current":false}],"broken":true}`},
		{"an unreadable record is unknown and names the default", "bad", "bad", "m",
			`{"status":"unknown","source":"config","default":{"id":"m","by":"settings"},"reason":"provider record cannot be read"}`},
		{"an unreadable record without a default", "bad", "gw", "plain",
			`{"status":"unknown","source":"config","default":{"id":"","by":"unset"},"reason":"provider record cannot be read"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, model = tc.provider, tc.model
			rec := do(r, "GET", "/api/providers/"+tc.id+"/models")
			if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != tc.want {
				t.Fatalf("got %d %s\nwant 200 %s", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}

	t.Run("a default that cannot be read is an error, not unset", func(t *testing.T) {
		unread = errors.New("config: bad document")
		defer func() { unread = nil }()
		for _, id := range []string{"gw", "bad"} {
			rec := do(r, "GET", "/api/providers/"+id+"/models")
			if rec.Code != 503 || !strings.Contains(rec.Body.String(), "the default model for threads cannot be read") {
				t.Fatalf("%s = %d %s", id, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("a missing provider is 404", func(t *testing.T) {
		if rec := do(r, "GET", "/api/providers/nope/models"); rec.Code != 404 {
			t.Fatalf("got %d %s", rec.Code, rec.Body.String())
		}
	})
}
