package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	"github.com/jahrulnr/nusashell/infrastructure/service/core/text/catalog"
)

// fakes satisfy the consumer-defined interfaces, not the app.
type fakeReader struct{ infos []appprovider.ProviderInfo }

func (f *fakeReader) List(context.Context) ([]appprovider.ProviderInfo, error) {
	return f.infos, nil
}

func (f *fakeReader) Get(_ context.Context, id string) (appprovider.ProviderInfo, error) {
	for _, i := range f.infos {
		if i.ID == id {
			return i, nil
		}
	}
	return appprovider.ProviderInfo{}, nil
}

func (f *fakeReader) ModelList(context.Context, string) (appprovider.ModelList, error) {
	return appprovider.ModelList{}, nil
}

func (f *fakeReader) DiscoverUpstreams(context.Context, string, string) ([]dservice.Upstream, error) {
	return nil, nil
}

type fakeWriter struct {
	deleted       []string
	lastInput     appprovider.ProviderInput
	outcome       appprovider.UpsertOutcome
	err           error
	importOutcome appprovider.UpsertOutcome
	importErr     error
	// media records the last SetMediaOptions call.
	media struct {
		provider, model string
		opts            valueobject.MediaOptions
	}
}

func (f *fakeWriter) SetMediaOptions(_ context.Context, providerID, modelID string, opts valueobject.MediaOptions) error {
	f.media.provider, f.media.model, f.media.opts = providerID, modelID, opts
	return f.err
}

func (f *fakeWriter) Upsert(_ context.Context, in appprovider.ProviderInput) (appprovider.UpsertOutcome, error) {
	f.lastInput = in
	return f.outcome, f.err
}

func (f *fakeWriter) ImportModels(context.Context, string) (appprovider.UpsertOutcome, error) {
	return f.importOutcome, f.importErr
}

func (f *fakeWriter) Delete(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeWriter) ClearCredential(context.Context, string) error {
	return f.err
}

func router(d Deps) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), d)
	return r
}

func do(r *gin.Engine, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func doJSON(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	return rec
}

func TestNilReadsLeavesReadRoutesUnregistered(t *testing.T) {
	// Writes alone mount nothing readable — NoRoute answers the GETs.
	r := router(Deps{Writes: &fakeWriter{}})
	for _, p := range []string{
		"/api/providers",
		"/api/providers/g",
		"/api/providers/g/upstreams",
	} {
		if rec := do(r, "GET", p); rec.Code != 404 {
			t.Fatalf("GET %s: want 404, got %d", p, rec.Code)
		}
	}
}

func TestNilWritesLeavesWriteRoutesUnregistered(t *testing.T) {
	// The path exists for GET; the mutations still stay unregistered.
	r := router(Deps{Reads: &fakeReader{}})
	for _, m := range []string{"PUT", "DELETE"} {
		if rec := do(r, m, "/api/providers/g"); rec.Code != 404 {
			t.Fatalf("%s /api/providers/g: want 404, got %d", m, rec.Code)
		}
	}
}

func TestListProviders(t *testing.T) {
	r := router(Deps{Reads: &fakeReader{infos: []appprovider.ProviderInfo{
		{ID: "openrouter", Name: "OpenRouter", Style: enum.StyleCompletion,
			Endpoint: "https://openrouter.ai/api/v1", Stream: true},
	}}})
	rec := do(r, "GET", "/api/providers")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var page providerPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].ID != "openrouter" ||
		page.Data[0].Style != "completion" ||
		page.Data[0].Credential.Kind != "none" || page.Data[0].Credential.State != "unset" {
		t.Fatalf("unexpected list projection: %+v", page.Data)
	}
}

// PUT answers the projection plus the import outcome — `added` and
// `removed` are always present, `catalogError` absent when the merge
// succeeded.
func TestPutProviderCarriesImportOutcome(t *testing.T) {
	r := router(Deps{
		Reads: &fakeReader{infos: []appprovider.ProviderInfo{{ID: "or", Endpoint: "https://x"}}},
		Writes: &fakeWriter{outcome: appprovider.UpsertOutcome{
			Added:   []string{"m2"},
			Removed: []string{"m0"},
		}},
	})
	rec := doJSON(r, "PUT", "/api/providers/or",
		`{"name":"OR","style":"completion","endpoint":"https://x","models":[{"id":"m1"}]}`)
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	added, ok := doc["added"].([]any)
	if !ok || len(added) != 1 || added[0] != "m2" {
		t.Fatalf("added = %v, want [m2]", doc["added"])
	}
	removed, ok := doc["removed"].([]any)
	if !ok || len(removed) != 1 || removed[0] != "m0" {
		t.Fatalf("removed = %v, want [m0]", doc["removed"])
	}
	if _, present := doc["catalogError"]; present {
		t.Fatal("catalogError must be omitted when empty")
	}
}

// A catalog failure still answers 200 — the record saved — with the
// failure text in catalogError and the stored catalog in models.
func TestPutProviderCatalogErrorStill200(t *testing.T) {
	stored, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	r := router(Deps{
		Reads: &fakeReader{infos: []appprovider.ProviderInfo{
			{ID: "or", Endpoint: "https://x", Models: []entity.Model{stored}},
		}},
		Writes: &fakeWriter{outcome: appprovider.UpsertOutcome{CatalogError: "provider unreachable"}},
	})
	rec := doJSON(r, "PUT", "/api/providers/or",
		`{"name":"OR","style":"completion","endpoint":"https://x","models":[{"id":"m1"}]}`)
	if rec.Code != 200 {
		t.Fatalf("catalog failure must stay 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["catalogError"] != "provider unreachable" {
		t.Fatalf("catalogError = %v", doc["catalogError"])
	}
	if added, ok := doc["added"].([]any); !ok || len(added) != 0 {
		t.Fatalf("added must serialize as an empty array: %v", doc["added"])
	}
	if removed, ok := doc["removed"].([]any); !ok || len(removed) != 0 {
		t.Fatalf("removed must serialize as an empty array: %v", doc["removed"])
	}
	if models, ok := doc["models"].([]any); !ok || len(models) != 1 {
		t.Fatalf("stored models must ride along: %v", doc["models"])
	}
}

// A model-level style pin rides the write body into the input and the
// read projection back out; an absent pin stays absent.
func TestModelStyleRoundTrip(t *testing.T) {
	pinned, err := entity.NewModel("claude-x")
	if err != nil {
		t.Fatal(err)
	}
	pinned.SetStyle(enum.StyleMessages)
	plain, err := entity.NewModel("deepseek-x")
	if err != nil {
		t.Fatal(err)
	}
	w := &fakeWriter{}
	r := router(Deps{
		Reads: &fakeReader{infos: []appprovider.ProviderInfo{
			{ID: "g", Endpoint: "https://x", Models: []entity.Model{pinned, plain}},
		}},
		Writes: w,
	})
	rec := doJSON(r, "PUT", "/api/providers/g",
		`{"name":"G","style":"completion","endpoint":"https://x","models":[{"id":"claude-x","style":"messages"},{"id":"deepseek-x"}]}`)
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(w.lastInput.Models) != 2 || w.lastInput.Models[0].Style != enum.StyleMessages ||
		w.lastInput.Models[1].Style != "" {
		t.Fatalf("style must parse per model: %+v", w.lastInput.Models)
	}
	var doc struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Models[0]["style"] != "messages" {
		t.Fatalf("pinned style must project: %v", doc.Models[0])
	}
	if _, present := doc.Models[1]["style"]; present {
		t.Fatalf("inheriting model must omit style: %v", doc.Models[1])
	}
}

// usableContextWindow is a real per-model limit on the wire, not a read-only
// display field: the PUT body carries it into the application, GET projects it,
// and a full-replace PUT that omits (or nulls) it clears it. A present zero or
// a value above the known maximum is not coerced to unset — it reaches the
// application's validation and answers the 400 it already raises.
func TestUsableContextWindowRoundTrip(t *testing.T) {
	app := appprovider.New(repoprovider.NewProviderRepository(t.TempDir(), nil), nil, nil, nil, nil, nil, nil)
	r := router(Deps{Reads: app, Writes: app})

	put := func(models string) *httptest.ResponseRecorder {
		return doJSON(r, "PUT", "/api/providers/g",
			`{"name":"G","style":"completion","stream":false,"endpoint":"https://x","models":[`+models+`]}`)
	}
	readModels := func(t *testing.T) []map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/providers/g")
		if rec.Code != 200 {
			t.Fatalf("get = %d: %s", rec.Code, rec.Body.String())
		}
		var doc struct {
			Models []map[string]any `json:"models"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Models
	}

	// Set: the projection carries the usable window beside the maximum.
	if rec := put(`{"id":"m","contextWindow":1000000,"usableContextWindow":256000}`); rec.Code != 200 {
		t.Fatalf("set = %d: %s", rec.Code, rec.Body.String())
	}
	model := readModels(t)[0]
	if model["usableContextWindow"] != float64(256_000) || model["contextWindow"] != float64(1_000_000) {
		t.Fatalf("set projection = %v", model)
	}

	// Full replace without the field clears it; the maximum stays.
	if rec := put(`{"id":"m","contextWindow":1000000}`); rec.Code != 200 {
		t.Fatalf("clear = %d: %s", rec.Code, rec.Body.String())
	}
	model = readModels(t)[0]
	if _, present := model["usableContextWindow"]; present {
		t.Fatalf("a PUT without the field must clear it: %v", model)
	}
	if model["contextWindow"] != float64(1_000_000) {
		t.Fatalf("clearing the usable window must not touch the maximum: %v", model)
	}

	// null is the same unset spelling.
	if rec := put(`{"id":"m","contextWindow":1000000,"usableContextWindow":null}`); rec.Code != 200 {
		t.Fatalf("null = %d: %s", rec.Code, rec.Body.String())
	}
	if _, present := readModels(t)[0]["usableContextWindow"]; present {
		t.Fatal("a null usable window must read as unset")
	}

	// A present zero is invalid, not unset: the application's 400 answers.
	if rec := put(`{"id":"m","contextWindow":1000000,"usableContextWindow":0}`); rec.Code != 400 {
		t.Fatalf("zero = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	// Above a known maximum is the same impossible pair.
	if rec := put(`{"id":"m","contextWindow":1000000,"usableContextWindow":2000000}`); rec.Code != 400 {
		t.Fatalf("above the maximum = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	// The rejected writes left the stored record as it was.
	if _, present := readModels(t)[0]["usableContextWindow"]; present {
		t.Fatal("a rejected write changed the stored record")
	}

	// With no known maximum the usable window stands alone.
	if rec := put(`{"id":"u","usableContextWindow":200000}`); rec.Code != 200 {
		t.Fatalf("unknown maximum = %d: %s", rec.Code, rec.Body.String())
	}
	alone := readModels(t)[0]
	if alone["id"] != "u" || alone["usableContextWindow"] != float64(200_000) || alone["contextWindow"] != float64(0) {
		t.Fatalf("unknown-maximum projection = %v", alone)
	}
}

// The refresh endpoint answers the same write shape — here the merged
// and pruned ids.
func TestImportModelsRoute(t *testing.T) {
	r := router(Deps{
		Reads: &fakeReader{infos: []appprovider.ProviderInfo{{ID: "or", Endpoint: "https://x"}}},
		Writes: &fakeWriter{importOutcome: appprovider.UpsertOutcome{
			Added:   []string{"m3"},
			Removed: []string{"m1"},
		}},
	})
	rec := do(r, "POST", "/api/providers/or/import-models")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	added, ok := doc["added"].([]any)
	if !ok || len(added) != 1 || added[0] != "m3" {
		t.Fatalf("added = %v, want [m3]", doc["added"])
	}
	removed, ok := doc["removed"].([]any)
	if !ok || len(removed) != 1 || removed[0] != "m1" {
		t.Fatalf("removed = %v, want [m1]", doc["removed"])
	}
}

// addedBy is read-only: the projection carries each model's provenance,
// and a client echoing it back in a PUT is tolerated by the strict
// decoder but never becomes input — ModelInput has no field for it, so
// the server derives the flag itself.
func TestModelAddedByReadOnlyRoundTrip(t *testing.T) {
	owner, err := entity.NewModel("manual")
	if err != nil {
		t.Fatal(err)
	}
	owner.SetAddedBy(enum.ModelOriginOwner)
	cataloged, err := entity.NewModel("from-catalog")
	if err != nil {
		t.Fatal(err)
	}
	w := &fakeWriter{}
	r := router(Deps{
		Reads: &fakeReader{infos: []appprovider.ProviderInfo{
			{ID: "g", Endpoint: "https://x", Models: []entity.Model{owner, cataloged}},
		}},
		Writes: w,
	})
	rec := doJSON(r, "PUT", "/api/providers/g",
		`{"name":"G","style":"completion","endpoint":"https://x","models":[{"id":"manual","addedBy":"owner"},{"id":"from-catalog","addedBy":"api"}]}`)
	if rec.Code != 200 {
		t.Fatalf("addedBy in the write body must be tolerated: %d: %s", rec.Code, rec.Body.String())
	}
	if len(w.lastInput.Models) != 2 {
		t.Fatalf("models must parse: %+v", w.lastInput.Models)
	}
	var doc struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Models[0]["addedBy"] != "owner" || doc.Models[1]["addedBy"] != "api" {
		t.Fatalf("addedBy must project per model: %v", doc.Models)
	}
}

// An absent provider is a plain 404 — the import outcome never applies.
func TestImportModelsMissingProvider404(t *testing.T) {
	r := router(Deps{
		Reads:  &fakeReader{},
		Writes: &fakeWriter{importErr: apperror.NewNotFoundError("provider nope", nil)},
	})
	rec := do(r, "POST", "/api/providers/nope/import-models")
	if rec.Code != 404 {
		t.Fatalf("missing provider: want 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

// Reads and Writes are documented as independently optional: a nil
// surface leaves its routes unregistered. The PUT and import responses
// are built from the write outcome plus a fresh read projection, so a
// Writes-only composition cannot serve them — it must leave them
// unregistered rather than mounting a handler that dereferences a nil
// reader.
func TestWritesOnlyLeavesProjectionRoutesUnregistered(t *testing.T) {
	r := router(Deps{Writes: &fakeWriter{}})
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/api/providers/g", `{"name":"G","style":"completion","endpoint":"https://x","models":[]}`},
		{"POST", "/api/providers/g/import-models", ""},
	} {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					t.Fatalf("%s %s panicked on a writes-only composition: %v", tc.method, tc.path, rec)
				}
			}()
			rec := doJSON(r, tc.method, tc.path, tc.body)
			if rec.Code != 404 {
				t.Fatalf("%s %s: want 404 for an unregistered projection route, got %d", tc.method, tc.path, rec.Code)
			}
		}()
	}
}

type cancelAwareWriter struct {
	fakeWriter
	deleteCtxErr error
}

func (w *cancelAwareWriter) Delete(ctx context.Context, id string) error {
	w.deleteCtxErr = ctx.Err()
	if w.deleteCtxErr != nil {
		return w.deleteCtxErr
	}
	w.deleted = append(w.deleted, id)
	return nil
}

// DELETE is destructive: a browser that navigates away or a proxy that
// drops the connection mid-request must not cancel the record/vault
// removal halfway. The conversation boundary already detaches accepted
// deletes from the request context; the provider boundary must do the same.
func TestDeleteProviderSurvivesRequestCancellation(t *testing.T) {
	w := &cancelAwareWriter{}
	r := router(Deps{Reads: &fakeReader{}, Writes: w})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("DELETE", "/api/providers/g", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 204 {
		t.Fatalf("DELETE with a canceled request context = %d: %s", rec.Code, rec.Body.String())
	}
	if w.deleteCtxErr != nil {
		t.Fatalf("delete ran on the request's canceled context: %v", w.deleteCtxErr)
	}
}

// The catalog's raw rate map survives the whole path: a declared all-zero
// card reads free:true with a non-nil zero pricing, a charge outside the
// four token fields keeps otherCharges, and a missing, empty, or invalid
// card stays undeclared — no pricing key; on this loopback endpoint the
// undeclared ones still read free:true because a model on this machine
// costs nothing. A read→write round-trip of those stored states preserves
// each.
func TestProviderCatalogPricingSurvivesSaveAndRead(t *testing.T) {
	// catalogEmpty makes the upstream answer an empty catalog, so the
	// rewrite below cannot re-derive a pricing state a broken write lost.
	var catalogEmpty atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("unexpected catalog path %q", r.URL.Path)
		}
		if catalogEmpty.Load() {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"fixture/free","pricing":{"prompt":"0","completion":"0","request":"0","discount":"0.1"}},
			{"id":"fixture/other-charge","pricing":{"prompt":"0","completion":"0","request":"0.01"}},
			{"id":"fixture/paid","pricing":{"prompt":"0.001"}},
			{"id":"fixture/paid-with-unknown-addon","pricing":{"prompt":"0.001","image":"-1"}},
			{"id":"fixture/zero-with-unknown-addon","pricing":{"prompt":"0","completion":"0","image":"-1"}},
			{"id":"fixture/unknown"},
			{"id":"fixture/empty","pricing":{}},
			{"id":"fixture/invalid","pricing":{"prompt":"not-a-number"}},
			{"id":"fixture/suffix-free:free"},
			{"id":"fixture/suffix-high:free-high"}
		]}`))
	}))
	defer upstream.Close()

	app := appprovider.New(repoprovider.NewProviderRepository(t.TempDir(), nil), nil, catalog.New(nil), nil, nil, nil, nil)
	r := router(Deps{Reads: app, Writes: app})

	rec := doJSON(r, "PUT", "/api/providers/fx",
		`{"name":"FX","style":"completion","stream":false,"endpoint":"`+upstream.URL+`","models":[]}`)
	if rec.Code != 200 {
		t.Fatalf("put = %d: %s", rec.Code, rec.Body.String())
	}

	type want struct {
		free         bool
		pricing      bool // a pricing object is present
		zeroCard     bool // a declared card with all four token rates zero
		otherCharges bool
		inputPerM    float64
	}
	wants := map[string]want{
		"fixture/free":                    {free: true, pricing: true, zeroCard: true},
		"fixture/other-charge":            {pricing: true, otherCharges: true},
		"fixture/paid":                    {pricing: true, inputPerM: 1000},
		"fixture/paid-with-unknown-addon": {pricing: true, inputPerM: 1000},
		// The endpoint is loopback, so an undeclared card reads free —
		// a model on this machine costs nothing (ModelFree).
		"fixture/zero-with-unknown-addon": {free: true},
		"fixture/unknown":                 {free: true},
		"fixture/empty":                   {free: true},
		"fixture/invalid":                 {free: true},
		// No declared card: the id's ":free"/"-free" suffix decides —
		// "free-high" ends in neither, and the loopback endpoint makes
		// it free anyway.
		"fixture/suffix-free:free":      {free: true},
		"fixture/suffix-high:free-high": {free: true},
	}
	readModels := func(t *testing.T) []map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/providers/fx")
		if rec.Code != 200 {
			t.Fatalf("get = %d: %s", rec.Code, rec.Body.String())
		}
		var doc struct {
			Models []map[string]any `json:"models"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Models
	}
	assertPricing := func(t *testing.T, models []map[string]any) {
		t.Helper()
		if len(models) != len(wants) {
			t.Fatalf("models = %v", models)
		}
		byID := map[string]map[string]any{}
		for _, m := range models {
			byID[m["id"].(string)] = m
		}
		for id, w := range wants {
			m, ok := byID[id]
			if !ok {
				t.Fatalf("model %s missing: %v", id, models)
			}
			if m["free"] != w.free {
				t.Fatalf("%s free = %v, want %v", id, m["free"], w.free)
			}
			pr, present := m["pricing"]
			if present != w.pricing {
				t.Fatalf("%s pricing present = %v, want %v: %v", id, present, w.pricing, m)
			}
			if !present {
				continue
			}
			pm, ok := pr.(map[string]any)
			if !ok {
				t.Fatalf("%s pricing is not an object: %v", id, pr)
			}
			if pm["inputPerMillionUsd"] != w.inputPerM {
				t.Fatalf("%s inputPerMillionUsd = %v, want %v", id, pm["inputPerMillionUsd"], w.inputPerM)
			}
			if w.zeroCard {
				for _, k := range []string{"inputPerMillionUsd", "outputPerMillionUsd",
					"cacheReadPerMillionUsd", "cacheWritePerMillionUsd"} {
					if pm[k] != float64(0) {
						t.Fatalf("%s %s = %v, want a zero rate card", id, k, pm[k])
					}
				}
			}
			if (pm["otherCharges"] == true) != w.otherCharges {
				t.Fatalf("%s otherCharges = %v, want %v", id, pm["otherCharges"], w.otherCharges)
			}
		}
	}
	models := readModels(t)
	assertPricing(t, models)

	// requestUsd is the read side of the stored per-request rate: the
	// catalog's request charge projects it, a card without one omits it.
	byID := map[string]map[string]any{}
	for _, m := range models {
		byID[m["id"].(string)] = m
	}
	ocPricing := byID["fixture/other-charge"]["pricing"].(map[string]any)
	if ocPricing["requestUsd"] != 0.01 {
		t.Fatalf("fixture/other-charge requestUsd = %v, want 0.01", ocPricing["requestUsd"])
	}
	for _, id := range []string{"fixture/free", "fixture/paid", "fixture/unknown"} {
		m := byID[id]
		if pr, ok := m["pricing"].(map[string]any); ok {
			if _, present := pr["requestUsd"]; present {
				t.Fatalf("%s requestUsd present without a catalog request rate", id)
			}
		}
	}

	// A read→write round-trip: each stored model goes back as id+pricing
	// only, and every declared state — zero card, other charge, paid rate —
	// must survive unchanged while the undeclared ones stay undeclared.
	var writeModels []map[string]any
	for _, m := range models {
		wm := map[string]any{"id": m["id"]}
		if pr, ok := m["pricing"].(map[string]any); ok {
			// requestUsd is read-only: the write schema rejects it, so a
			// round-trip strips it the way the client does for free/listed.
			pricing := map[string]any{}
			for k, v := range pr {
				if k != "requestUsd" {
					pricing[k] = v
				}
			}
			wm["pricing"] = pricing
		}
		writeModels = append(writeModels, wm)
	}
	body, err := json.Marshal(map[string]any{
		"name": "FX", "style": "completion", "stream": false,
		"endpoint": upstream.URL, "models": writeModels,
	})
	if err != nil {
		t.Fatal(err)
	}
	catalogEmpty.Store(true)
	rec = doJSON(r, "PUT", "/api/providers/fx", string(body))
	if rec.Code != 200 {
		t.Fatalf("rewrite = %d: %s", rec.Code, rec.Body.String())
	}
	assertPricing(t, readModels(t))
}

// A pricing object on write is a declaration and must carry all four
// token rates: {} or a partial card is a 400 that writes nothing, while
// an omitted or null pricing stays undeclared and a full card — even an
// all-zero one — declares.
func TestProviderRejectsIncompletePricingCard(t *testing.T) {
	w := &fakeWriter{}
	r := router(Deps{Reads: &fakeReader{}, Writes: w})
	for _, tc := range []struct {
		name    string
		pricing string
	}{
		{"empty object", `"pricing":{}`},
		{"partial card", `"pricing":{"inputPerMillionUsd":0,"outputPerMillionUsd":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := `{"name":"Bad","style":"completion","stream":false,"endpoint":"https://x","models":[{"id":"fixture/bad",` + tc.pricing + `}]}`
			rec := doJSON(r, "PUT", "/api/providers/bad", doc)
			if rec.Code != 400 {
				t.Fatalf("put = %d: %s", rec.Code, rec.Body.String())
			}
			// The wire detail is the public "invalid model"; the cause
			// names the model and the rule it broke.
			var body upsertBody
			if err := json.Unmarshal([]byte(doc), &body); err != nil {
				t.Fatal(err)
			}
			_, err := body.toInput("bad")
			if err == nil {
				t.Fatal("toInput accepted an incomplete pricing card")
			}
			cause := errors.Unwrap(err)
			if cause == nil || !strings.Contains(cause.Error(), "fixture/bad") ||
				!strings.Contains(cause.Error(), "pricing must include all four token rates") {
				t.Fatalf("cause does not name the model and the rule: %v", err)
			}
		})
	}
	if len(w.lastInput.Models) != 0 {
		t.Fatalf("rejected writes still reached Upsert: %+v", w.lastInput.Models)
	}

	// null and absent are not declarations — the same model writes fine.
	rec := doJSON(r, "PUT", "/api/providers/good",
		`{"name":"Good","style":"completion","stream":false,"endpoint":"https://x","models":[{"id":"fixture/undeclared","pricing":null},{"id":"fixture/absent"}]}`)
	if rec.Code != 200 {
		t.Fatalf("put undeclared = %d: %s", rec.Code, rec.Body.String())
	}
	if len(w.lastInput.Models) != 2 || w.lastInput.Models[0].Pricing != nil || w.lastInput.Models[1].Pricing != nil {
		t.Fatalf("undeclared pricing became a card: %+v", w.lastInput.Models)
	}
}

// The provider projection carries the owner's warn/bad pair as
// balanceThresholds:{warn,bad} when set and omits the key when unset.
func TestMarshalProviderBalanceThresholds(t *testing.T) {
	bt, err := valueobject.NewBalanceThresholds("5", "1")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(toProvider(appprovider.ProviderInfo{ID: "or", BalanceThresholds: bt}))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	pair, ok := doc["balanceThresholds"].(map[string]any)
	if !ok || pair["warn"] != "5" || pair["bad"] != "1" {
		t.Fatalf("balanceThresholds = %v in %s", doc["balanceThresholds"], raw)
	}

	raw, err = json.Marshal(toProvider(appprovider.ProviderInfo{ID: "or"}))
	if err != nil {
		t.Fatal(err)
	}
	doc = map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if _, present := doc["balanceThresholds"]; present {
		t.Fatalf("unset thresholds must omit the key: %s", raw)
	}
}

// The write side takes the same {warn,bad} shape: a valid pair stores and
// projects, a document that omits the field keeps the stored pair, the
// both-empty pair clears it, and a bad pair is the application's 400 with
// the domain's exact refusal text.
func TestProviderBalanceThresholdsValidation(t *testing.T) {
	app := appprovider.New(repoprovider.NewProviderRepository(t.TempDir(), nil), nil, nil, nil, nil, nil, nil)
	r := router(Deps{Reads: app, Writes: app})

	put := func(thresholds string) *httptest.ResponseRecorder {
		body := `{"name":"OR","style":"completion","endpoint":"https://openrouter.ai/api"`
		if thresholds != "" {
			body += `,"balanceThresholds":` + thresholds
		}
		return doJSON(r, "PUT", "/api/providers/or", body+`}`)
	}
	getPair := func(t *testing.T) (map[string]any, bool) {
		t.Helper()
		rec := do(r, "GET", "/api/providers/or")
		if rec.Code != 200 {
			t.Fatalf("get = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		pair, present := doc["balanceThresholds"].(map[string]any)
		return pair, present
	}

	if rec := put(`{"warn":"5","bad":"1"}`); rec.Code != 200 {
		t.Fatalf("valid pair = %d: %s", rec.Code, rec.Body.String())
	}
	if pair, present := getPair(t); !present || pair["warn"] != "5" || pair["bad"] != "1" {
		t.Fatalf("stored pair = %v present=%v", pair, present)
	}

	// A bad pair is a 400 carrying the domain's refusal text.
	rec := put(`{"warn":"1","bad":"5"}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "bad must be less than or equal to warn") {
		t.Fatalf("bad pair = %d: %s", rec.Code, rec.Body.String())
	}
	rec = put(`{"warn":"5"}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "set both warn and bad, or neither") {
		t.Fatalf("half pair = %d: %s", rec.Code, rec.Body.String())
	}

	// A document that omits the field keeps the stored pair.
	if rec := put(""); rec.Code != 200 {
		t.Fatalf("omit = %d: %s", rec.Code, rec.Body.String())
	}
	if pair, present := getPair(t); !present || pair["warn"] != "5" || pair["bad"] != "1" {
		t.Fatalf("omitted pair lost: %v present=%v", pair, present)
	}

	// {"warn":"","bad":""} is the unset spelling — the key leaves the wire.
	if rec := put(`{"warn":"","bad":""}`); rec.Code != 200 {
		t.Fatalf("clear = %d: %s", rec.Code, rec.Body.String())
	}
	if _, present := getPair(t); present {
		t.Fatal("cleared pair still projects")
	}
}

// A model on this machine with no declared card reads free — local
// inference costs nothing — while the same models behind an aggregator
// or under a cloud tag do not. The dead loopback catalog only proves the
// record commits; the verdict is read-side (ModelFree over the local
// verdict the DTO computes once for away and free).
func TestProviderLocalModelsReadFree(t *testing.T) {
	app := appprovider.New(repoprovider.NewProviderRepository(t.TempDir(), nil), nil, catalog.New(nil), nil, nil, nil, nil)
	r := router(Deps{Reads: app, Writes: app})

	models := `[{"id":"qwen3:8b"},{"id":"llama3.2:3b"},{"id":"gpt-oss:120b-cloud"}]`
	put := func(aggregator string) {
		t.Helper()
		doc := `{"name":"Ollama","style":"completion","stream":false,` +
			`"endpoint":"http://127.0.0.1:11434/v1","aggregator":"` + aggregator + `","models":` + models + `}`
		rec := doJSON(r, "PUT", "/api/providers/ollama", doc)
		if rec.Code != 200 {
			t.Fatalf("put aggregator %q = %d: %s", aggregator, rec.Code, rec.Body.String())
		}
	}
	read := func(id string) map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/providers/ollama")
		if rec.Code != 200 {
			t.Fatalf("get = %d: %s", rec.Code, rec.Body.String())
		}
		var doc struct {
			Models []map[string]any `json:"models"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		for _, m := range doc.Models {
			if m["id"] == id {
				return m
			}
		}
		t.Fatalf("model %s missing: %v", id, doc.Models)
		return nil
	}

	put("")
	for _, id := range []string{"qwen3:8b", "llama3.2:3b"} {
		m := read(id)
		if m["free"] != true {
			t.Fatalf("%s free = %v, want true on this machine", id, m["free"])
		}
		if _, present := m["pricing"]; present {
			t.Fatalf("%s pricing present: %v", id, m["pricing"])
		}
		if a, _ := m["away"].(string); a != "" {
			t.Fatalf("%s away = %q, want admitted", id, a)
		}
	}
	cloud := read("gpt-oss:120b-cloud")
	if cloud["free"] != false {
		t.Fatalf("gpt-oss:120b-cloud free = %v, want false — a cloud tag is not this machine", cloud["free"])
	}
	if cloud["away"] != "cloud_model" {
		t.Fatalf("gpt-oss:120b-cloud away = %v, want cloud_model", cloud["away"])
	}

	put("omniroute")
	m := read("qwen3:8b")
	if m["free"] != false {
		t.Fatalf("aggregator qwen3:8b free = %v, want false — an aggregator forwards", m["free"])
	}
	if m["away"] != "forwards" {
		t.Fatalf("aggregator qwen3:8b away = %v, want forwards", m["away"])
	}
}
