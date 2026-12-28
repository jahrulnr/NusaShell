package provider

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
)

// declaredProvider is the app behind the real routes: a real repository and
// vault, no catalog (an import is not this test's subject).
func declaredProvider(t *testing.T) (*appprovider.ProviderApp, drepo.Provider) {
	t.Helper()
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secrets.Close() })
	return appprovider.New(providers, secrets, nil, nil, nil, nil, nil), providers
}

// readModels is the read projection's model list, as a client receives it.
func readModels(t *testing.T, r interface {
	ServeHTTP(w http.ResponseWriter, req *http.Request)
}, providerID string) []map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers/"+providerID, nil))
	if rec.Code != 200 {
		t.Fatalf("read %s = %d: %s", providerID, rec.Code, rec.Body.String())
	}
	var doc struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Models
}

// The declaration door: promptCacheTtl rides the provider model write, comes
// back on every read (empty when not declared), and lives in exactly one place —
// the record the encoder's gate reads.
func TestPromptCacheDeclarationThroughPut(t *testing.T) {
	app, _ := declaredProvider(t)
	r := router(Deps{Reads: app, Writes: app})

	rec := doJSON(r, "PUT", "/api/providers/g", `{"name":"G","style":"completion","stream":false,`+
		`"endpoint":"https://x","models":[{"id":"m","promptCacheTtl":"1h"},{"id":"plain"}]}`)
	if rec.Code != 200 {
		t.Fatalf("declare = %d: %s", rec.Code, rec.Body.String())
	}
	models := readModels(t, r, "g")
	if models[0]["promptCacheTtl"] != "1h" {
		t.Fatalf("declared model reads back %v", models[0]["promptCacheTtl"])
	}
	if got, present := models[1]["promptCacheTtl"]; !present || got != "" {
		t.Fatalf("an undeclared model must read \"\" and still carry the field: %v (present=%v)", got, present)
	}
	// The declaration is the record's, not a side channel.
	if _, has := models[0]["promptCacheTtl"]; !has {
		t.Fatal("promptCacheTtl must always be present on read")
	}

	// "" clears it, and so does an absent field: a PUT replaces the document.
	rec = doJSON(r, "PUT", "/api/providers/g", `{"name":"G","style":"completion","stream":false,`+
		`"endpoint":"https://x","models":[{"id":"m","promptCacheTtl":""}]}`)
	if rec.Code != 200 {
		t.Fatalf("clear = %d: %s", rec.Code, rec.Body.String())
	}
	if models = readModels(t, r, "g"); models[0]["promptCacheTtl"] != "" {
		t.Fatalf("after clearing, promptCacheTtl = %v", models[0]["promptCacheTtl"])
	}
	rec = doJSON(r, "PUT", "/api/providers/g", `{"name":"G","style":"completion","stream":false,`+
		`"endpoint":"https://x","models":[{"id":"m","promptCacheTtl":"5m"}]}`)
	if rec.Code != 200 {
		t.Fatalf("declare 5m = %d: %s", rec.Code, rec.Body.String())
	}
	if models = readModels(t, r, "g"); models[0]["promptCacheTtl"] != "5m" {
		t.Fatalf("5m reads back %v", models[0]["promptCacheTtl"])
	}
	rec = doJSON(r, "PUT", "/api/providers/g", `{"name":"G","style":"completion","stream":false,`+
		`"endpoint":"https://x","models":[{"id":"m"}]}`)
	if rec.Code != 200 {
		t.Fatalf("absent = %d: %s", rec.Code, rec.Body.String())
	}
	if models = readModels(t, r, "g"); models[0]["promptCacheTtl"] != "" {
		t.Fatalf("an absent field must clear the declaration, reads %v", models[0]["promptCacheTtl"])
	}
}

// The whole declaration vocabulary round-trips: 30m, 12h, and 24h are
// lifetimes the owner can declare even though no wire may request them.
func TestPromptCacheDeclarationRoundTripsTheFullVocabulary(t *testing.T) {
	app, _ := declaredProvider(t)
	r := router(Deps{Reads: app, Writes: app})
	for _, token := range []string{"30m", "12h", "24h"} {
		rec := doJSON(r, "PUT", "/api/providers/g", `{"name":"G","style":"completion","stream":false,`+
			`"endpoint":"https://x","models":[{"id":"m","promptCacheTtl":"`+token+`"}]}`)
		if rec.Code != 200 {
			t.Fatalf("%q = %d: %s", token, rec.Code, rec.Body.String())
		}
		if models := readModels(t, r, "g"); models[0]["promptCacheTtl"] != token {
			t.Fatalf("%q reads back %v", token, models[0]["promptCacheTtl"])
		}
	}
}

// Anything outside the vocabulary is the caller's typo, and the detail has to
// name both the field and the model or the owner cannot find the row.
func TestPromptCacheDeclarationRejectsAnUnknownToken(t *testing.T) {
	app, providers := declaredProvider(t)
	r := router(Deps{Reads: app, Writes: app})
	for _, token := range []string{"2h", "1d", "5", "1H"} {
		rec := doJSON(r, "PUT", "/api/providers/g", `{"name":"G","style":"completion","stream":false,`+
			`"endpoint":"https://x","models":[{"id":"m","promptCacheTtl":"`+token+`"}]}`)
		if rec.Code != 400 {
			t.Fatalf("%q = %d: %s", token, rec.Code, rec.Body.String())
		}
		var problem struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatal(err)
		}
		if problem.Code != "invalid_argument" {
			t.Fatalf("%q code = %q, want invalid_argument", token, problem.Code)
		}
		if !strings.Contains(problem.Detail, "promptCacheTtl") || !strings.Contains(problem.Detail, `"m"`) {
			t.Fatalf("%q detail does not name the field and the model: %q", token, problem.Detail)
		}
	}
	// Nothing was written by a rejected body.
	if _, err := providers.Load(t.Context(), "g"); err == nil {
		t.Fatal("a rejected declaration still stored the provider")
	}
}

// The row the first report could not show: a declaration written through
// PUT /api/providers/{id} reaches the wire. The same provider's undeclared
// model sends nothing, with the same configured token.
func TestDeclaredModelSendsPromptCacheOptionsOnTheWire(t *testing.T) {
	var bodies []map[string]json.RawMessage
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("posted body is not JSON: %v", err)
		}
		bodies = append(bodies, body)
		_, _ = w.Write([]byte(`{"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer upstream.Close()

	app, providers := declaredProvider(t)
	r := router(Deps{Reads: app, Writes: app})
	rec := doJSON(r, "PUT", "/api/providers/g", `{"name":"G","style":"completion","stream":false,`+
		`"endpoint":"`+upstream.URL+`","models":[{"id":"declared","promptCacheTtl":"1h"},{"id":"plain"}]}`)
	if rec.Code != 200 {
		t.Fatalf("declare = %d: %s", rec.Code, rec.Body.String())
	}

	prov, err := providers.Load(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	svc := textcompletion.New(coretext.Options{FileStore: repoworkspace.NewLocal()})
	send := func(modelID string) map[string]json.RawMessage {
		t.Helper()
		model, ok := prov.Model(modelID)
		if !ok {
			t.Fatalf("provider has no model %q", modelID)
		}
		// The turn's configured token, the same for both models.
		model.SetPromptCacheTTL("1h")
		conv, err := aggregate.NewConversation("c_wire")
		if err != nil {
			t.Fatal(err)
		}
		reply, err := svc.Send(t.Context(), conv, prov, "", "", model, nil)
		conv.ApplyReply(reply)
		if err != nil {
			t.Fatal(err)
		}
		return bodies[len(bodies)-1]
	}

	declared := send("declared")
	option, sent := declared["prompt_cache_options"]
	if !sent {
		t.Fatalf("the declared model sent no prompt_cache_options: %v", declared)
	}
	var parsed struct {
		TTL string `json:"ttl"`
	}
	if err := json.Unmarshal(option, &parsed); err != nil || parsed.TTL != "1h" {
		t.Fatalf("prompt_cache_options = %s (%v), want {ttl:1h}", option, err)
	}
	body, _ := json.Marshal(declared)
	t.Logf("declared model posted: %s", body)
	if string(declared["prompt_cache_key"]) != `"c_wire"` {
		t.Fatalf("prompt_cache_key = %s, want the conversation id", declared["prompt_cache_key"])
	}

	plain := send("plain")
	if option, sent := plain["prompt_cache_options"]; sent {
		t.Fatalf("the undeclared model sent %s", option)
	}
}
