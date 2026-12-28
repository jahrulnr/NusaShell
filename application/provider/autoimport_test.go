package appprovider

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type fakeCatalog struct {
	ids  []string
	list []dservice.CatalogModel
	err  error
	// nilList answers (nil, nil) — a provider with no catalog surface.
	nilList bool
}

func (f fakeCatalog) ListModels(_ context.Context, _ *aggregate.Provider, _ string, _ string) ([]dservice.CatalogModel, error) {
	if f.nilList {
		return nil, f.err
	}
	if f.list != nil {
		return f.list, f.err
	}
	out := make([]dservice.CatalogModel, 0, len(f.ids))
	for _, id := range f.ids {
		out = append(out, dservice.CatalogModel{ID: id})
	}
	return out, f.err
}

func (f fakeCatalog) ListUpstreams(_ context.Context, _ *aggregate.Provider, _ string, _ string) ([]dservice.Upstream, error) {
	return nil, nil
}

// A refresh merges only unknown ids into the record — tuned entries keep
// their parameters, and the apiKey ref survives verbatim (Save writes it
// back, so Inspect must be the read path, not Load's resolved material).
func TestRefreshModelsMergesDiscovered(t *testing.T) {
	app, _, dir := newApp(t)
	in := ProviderInput{
		ID:       "or",
		Style:    enum.StyleCompletion,
		Endpoint: "https://openrouter.ai/api",
		ApiKey:   new("sk-or-literal"),
		Models:   []ModelInput{{ID: "a", ContextWindow: 64_000}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{ids: []string{"a", "b", "c"}}

	got := app.RefreshModels(t.Context())
	if len(got) != 1 || got[0].Provider != "or" || got[0].Error != "" {
		t.Fatalf("result mismatch: %+v", got)
	}
	if len(got[0].Added) != 2 || got[0].Added[0] != "b" || got[0].Added[1] != "c" {
		t.Fatalf("added mismatch: %+v", got[0].Added)
	}

	info, err := app.Get(t.Context(), "or")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 3 || info.Models[0].ContextWindow() != 64_000 {
		t.Fatalf("models mismatch: %+v", info.Models)
	}
	raw, _ := os.ReadFile(dir + "/or.json")
	if strings.Contains(string(raw), "sk-or-literal") ||
		!strings.Contains(string(raw), "secret:provider/or/api_key") {
		t.Fatalf("refresh must not leak key material into the record: %s", raw)
	}

	// Idempotent — a second pass over the same catalog adds nothing.
	got = app.RefreshModels(t.Context())
	if len(got) != 1 || len(got[0].Added) != 0 || got[0].Error != "" {
		t.Fatalf("second pass must be a no-op: %+v", got)
	}
}

// A refresh backfills provider-declared metadata: unknown fields on an
// existing entry fill in, explicit values stay authoritative, and newly
// discovered ids arrive with their full declared metadata.
func TestRefreshModelsMergesCatalogMetadata(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID:       "or",
		Style:    enum.StyleCompletion,
		Endpoint: "https://openrouter.ai/api",
		Models:   []ModelInput{{ID: "a", ContextWindow: 64_000, Style: enum.StyleMessages}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{list: []dservice.CatalogModel{
		{
			ID:               "a",
			Name:             "Model A",
			ContextWindow:    200_000, // declared — but the record's 64K is explicit
			OutputLimit:      32_000,
			SupportedEfforts: []enum.Effort{enum.EffortLow, enum.EffortHigh},
		},
		{
			ID:              "b",
			ContextWindow:   1_000_000,
			AliasOf:         "vendor/base",
			InputModalities: []enum.Modality{enum.ModalityText, enum.ModalityImage},
		},
	}}

	got := app.RefreshModels(t.Context())
	if len(got) != 1 || len(got[0].Added) != 1 || got[0].Added[0] != "b" {
		t.Fatalf("result mismatch: %+v", got)
	}

	info, err := app.Get(t.Context(), "or")
	if err != nil {
		t.Fatal(err)
	}
	a, b := info.Models[0], info.Models[1]
	if a.ContextWindow() != 64_000 {
		t.Fatalf("explicit contextWindow must win over the declaration: %d", a.ContextWindow())
	}
	if a.Name() != "Model A" || a.OutputLimit() != 32_000 ||
		len(a.SupportedEfforts()) != 2 || a.SupportedEfforts()[0] != enum.EffortLow {
		t.Fatalf("undeclared fields must backfill: %+v", a)
	}
	// The wire-style pin is user-set and server-owned — the catalog has
	// no notion of it, so a merge must never clear it.
	if a.Style() != enum.StyleMessages {
		t.Fatalf("merge must preserve the style pin: %q", a.Style())
	}
	if b.ContextWindow() != 1_000_000 || b.AliasOf() != "vendor/base" ||
		len(b.InputModalities()) != 2 || b.InputModalities()[1] != enum.ModalityImage {
		t.Fatalf("new entry must carry declared metadata: %+v", b)
	}
}

// The usable window is owner knowledge no catalog advertises: a refresh that
// fills the maximum leaves it untouched, and a declared window below it is
// skipped rather than paired into the record the write path rejects.
func TestRefreshModelsPreservesUsableWindow(t *testing.T) {
	app, _, _ := newApp(t)
	usable := 256_000
	in := ProviderInput{
		ID:       "or",
		Style:    enum.StyleCompletion,
		Endpoint: "https://openrouter.ai/api",
		Models: []ModelInput{
			{ID: "a", UsableContextWindow: &usable}, // maximum unknown — the catalog declares one
			{ID: "b", UsableContextWindow: &usable}, // catalog declares less than the owner allows
		},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{list: []dservice.CatalogModel{
		{ID: "a", ContextWindow: 1_000_000},
		{ID: "b", ContextWindow: 128_000},
	}}

	if got := app.RefreshModels(t.Context()); len(got) != 1 || got[0].Error != "" {
		t.Fatalf("refresh result: %+v", got)
	}

	info, err := app.Get(t.Context(), "or")
	if err != nil {
		t.Fatal(err)
	}
	a, b := info.Models[0], info.Models[1]
	if a.ContextWindow() != 1_000_000 {
		t.Fatalf("refresh must fill an unknown maximum: %d", a.ContextWindow())
	}
	if v, ok := a.UsableContextWindow(); !ok || v != usable {
		t.Fatalf("refresh rewrote the usable window: (%d, %v)", v, ok)
	}
	if b.ContextWindow() != 0 {
		t.Fatalf("a declaration below the usable window must be skipped: %d", b.ContextWindow())
	}
	if v, ok := b.UsableContextWindow(); !ok || v != usable {
		t.Fatalf("skipping the maximum must keep the usable window: (%d, %v)", v, ok)
	}
}

// A provider/catalog failure reports per provider and leaves its record
// untouched — one bad credential never aborts the pass.
func TestRefreshModelsReportsFailures(t *testing.T) {
	app, _, _ := newApp(t)
	for _, in := range []ProviderInput{
		{ID: "ok", Style: enum.StyleCompletion, Endpoint: "https://ok", Models: []ModelInput{{ID: "a"}}},
		{ID: "bad", Style: enum.StyleCompletion, Endpoint: "https://bad"},
	} {
		if _, err := app.Upsert(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	app.catalog = fakeCatalog{err: errors.New("provider unreachable")}

	got := app.RefreshModels(t.Context())
	if len(got) != 2 {
		t.Fatalf("expected one result per provider: %+v", got)
	}
	for _, r := range got {
		if r.Error != "provider unreachable" || len(r.Added) != 0 {
			t.Fatalf("result mismatch: %+v", r)
		}
	}
	info, err := app.Get(t.Context(), "ok")
	if err != nil || len(info.Models) != 1 || info.Models[0].ID() != "a" {
		t.Fatalf("failed refresh must not alter the record: %+v", info)
	}
}

// A save with the catalog wired merges the provider's ids into the
// record: ids the input already carried keep their parameters, unknown
// ids append, and the apiKey still rides as its "secret:" reference —
// the import path re-saves the record and must never leak resolved
// material into the file.
func TestUpsertImportsCatalog(t *testing.T) {
	app, _, dir := newApp(t)
	app.catalog = fakeCatalog{ids: []string{"a", "b"}}
	in := ProviderInput{
		ID:       "or",
		Style:    enum.StyleCompletion,
		Endpoint: "https://openrouter.ai/api",
		ApiKey:   new("sk-or-literal"),
		Models:   []ModelInput{{ID: "a", ContextWindow: 64_000}},
	}
	out, err := app.Upsert(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Added) != 1 || out.Added[0] != "b" || out.CatalogError != "" {
		t.Fatalf("outcome = %+v, want Added [b]", out)
	}
	info, err := app.Get(t.Context(), "or")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 2 || info.Models[0].ID() != "a" ||
		info.Models[0].ContextWindow() != 64_000 || info.Models[1].ID() != "b" {
		t.Fatalf("models mismatch: %+v", info.Models)
	}
	raw, _ := os.ReadFile(dir + "/or.json")
	if strings.Contains(string(raw), "sk-or-literal") ||
		!strings.Contains(string(raw), "secret:provider/or/api_key") {
		t.Fatalf("import must not leak key material into the record: %s", raw)
	}
}

// The catalog's per-model API recommendation fills an unset style pin
// when it differs from the provider's style; a recommendation equal to the
// provider style adds no pin, and an explicit pin is never overridden. The
// declared model type backfills the same way.
func TestUpsertImportsCatalogStyleAndType(t *testing.T) {
	app, _, _ := newApp(t)
	app.catalog = fakeCatalog{list: []dservice.CatalogModel{
		{ID: "gpt", Style: enum.StyleResponses, ModelType: enum.ModelTypeText},
		{ID: "claude", Style: enum.StyleMessages},
		{ID: "glm", Style: enum.StyleCompletion},
		{ID: "pinned", Style: enum.StyleResponses},
		{ID: "decide", ModelType: enum.ModelTypeDecision},
	}}
	in := ProviderInput{
		ID:       "oc",
		Style:    enum.StyleCompletion,
		Endpoint: "https://opencode.ai/zen/go/v1",
		Models:   []ModelInput{{ID: "pinned", Style: enum.StyleMessages}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(t.Context(), "oc")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range info.Models {
		got[m.ID()] = m.Style().String() + "/" + m.ModelType().String()
	}
	want := map[string]string{"pinned": "messages/", "gpt": "responses/text", "claude": "messages/", "glm": "/", "decide": "/decision"}
	for id, w := range want {
		if got[id] != w {
			t.Fatalf("%s = %q, want %q (all: %v)", id, got[id], w, got)
		}
	}
}

// A catalog failure never fails the write — the record stands with the
// input's models and the outcome carries the fetch failure, so callers
// don't retry a write that already succeeded.
func TestUpsertCatalogErrorKeepsRecord(t *testing.T) {
	app, _, _ := newApp(t)
	app.catalog = fakeCatalog{err: errors.New("provider unreachable")}
	in := ProviderInput{
		ID:       "g",
		Style:    enum.StyleCompletion,
		Endpoint: "https://x",
		Models:   []ModelInput{{ID: "a"}},
	}
	out, err := app.Upsert(t.Context(), in)
	if err != nil {
		t.Fatalf("catalog failure must not fail the write: %v", err)
	}
	if out.CatalogError != "provider unreachable" || len(out.Added) != 0 {
		t.Fatalf("outcome = %+v, want CatalogError only", out)
	}
	info, err := app.Get(t.Context(), "g")
	if err != nil || len(info.Models) != 1 || info.Models[0].ID() != "a" {
		t.Fatalf("catalog failure must not alter the record: %+v, %v", info, err)
	}
}

// No catalog wired means no import — the write still succeeds and no
// provider call happens (there is none to make).
func TestUpsertNilCatalogSkipsImport(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID:       "g",
		Style:    enum.StyleCompletion,
		Endpoint: "https://x",
		Models:   []ModelInput{{ID: "a"}},
	}
	out, err := app.Upsert(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Added) != 0 || out.CatalogError != "" {
		t.Fatalf("nil catalog must yield an empty outcome: %+v", out)
	}
}

// ImportModels splits failure by stage at the app layer: a missing
// provider propagates its Load 404 — the record itself is absent — while
// a catalog failure after a successful load reports through
// CatalogError because the record stands untouched.
func TestImportModelsErrorSplit(t *testing.T) {
	app, _, _ := newApp(t)
	app.catalog = fakeCatalog{ids: []string{"a"}}

	if _, err := app.ImportModels(t.Context(), "nope"); err == nil ||
		apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("missing provider → %v, want 404", err)
	}

	in := ProviderInput{
		ID:       "g",
		Style:    enum.StyleCompletion,
		Endpoint: "https://x",
		Models:   []ModelInput{{ID: "a"}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{err: errors.New("provider unreachable")}
	out, err := app.ImportModels(t.Context(), "g")
	if err != nil {
		t.Fatalf("catalog failure must not error the call: %v", err)
	}
	if out.CatalogError != "provider unreachable" || len(out.Added) != 0 {
		t.Fatalf("outcome = %+v, want CatalogError only", out)
	}
	info, err := app.Get(t.Context(), "g")
	if err != nil || len(info.Models) != 1 || info.Models[0].ID() != "a" {
		t.Fatalf("catalog failure must not alter the record: %+v, %v", info, err)
	}
}

// A save's record write and a refresh's inspect→merge→save window hold
// the same mutex, so churn from concurrent Upsert and ImportModels on
// one provider can interleave only at serialized points — no merged id
// is lost and no call reports an error (a CatalogError outcome would
// still be tolerable; the record is always intact).
func TestImportModelsConcurrentMergeWindow(t *testing.T) {
	app, _, _ := newApp(t)
	app.catalog = fakeCatalog{ids: []string{"a", "b"}}
	in := ProviderInput{
		ID:       "g",
		Style:    enum.StyleCompletion,
		Endpoint: "https://x",
		Models:   []ModelInput{{ID: "a"}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}

	const goroutines, iterations = 8, 5
	errs := make(chan error, goroutines*iterations)
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for i := range iterations {
				var err error
				if (n+i)%2 == 0 {
					_, err = app.Upsert(t.Context(), in)
				} else {
					_, err = app.ImportModels(t.Context(), "g")
				}
				if err != nil {
					errs <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent op failed: %v", err)
	}

	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 2 || info.Models[0].ID() != "a" || info.Models[1].ID() != "b" {
		t.Fatalf("merged record lost an id: %+v", info.Models)
	}
}

// gatedCatalog holds the first catalog fetch open so a test can change
// the provider's endpoint while that fetch is in flight. Later fetches
// answer immediately with no models.
type gatedCatalog struct {
	started chan struct{}
	release chan struct{}
	calls   sync.Once
	start   sync.Once
}

func (g *gatedCatalog) ListModels(_ context.Context, _ *aggregate.Provider, _ string, _ string) ([]dservice.CatalogModel, error) {
	first := false
	g.calls.Do(func() {
		first = true
		g.start.Do(func() { close(g.started) })
	})
	if first {
		<-g.release
		return []dservice.CatalogModel{{ID: "stale-model"}}, nil
	}
	return nil, nil
}

func (g *gatedCatalog) ListUpstreams(_ context.Context, _ *aggregate.Provider, _ string, _ string) ([]dservice.Upstream, error) {
	return nil, nil
}

// An auto-import fetches the catalog before it takes the merge lock.
// Replacing the endpoint while that fetch is in flight must not merge
// the old provider's models into the new record — the response is about
// a provider that no longer exists, and the stale ids would make the
// picker offer models the new endpoint cannot serve.
func TestImportModelsDropsCatalogFetchedForReplacedEndpoint(t *testing.T) {
	app, _, _ := newApp(t)
	g := &gatedCatalog{started: make(chan struct{}), release: make(chan struct{})}
	in := ProviderInput{
		ID: "g", Name: "old", Style: enum.StyleCompletion, Endpoint: "https://old.example",
		Models: []ModelInput{{ID: "a"}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = g

	done := make(chan struct{})
	go func() {
		_, _ = app.ImportModels(t.Context(), "g")
		close(done)
	}()
	<-g.started

	replaced := ProviderInput{
		ID: "g", Name: "new", Style: enum.StyleCompletion, Endpoint: "https://new.example",
		Models: []ModelInput{{ID: "a"}},
	}
	// The replacement write must not itself fetch a catalog: the point
	// is the in-flight old fetch landing after this write.
	app.catalog = nil
	if _, err := app.Upsert(t.Context(), replaced); err != nil {
		t.Fatal(err)
	}
	app.catalog = g
	close(g.release)
	<-done

	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 1 || info.Models[0].ID() != "a" {
		t.Fatalf("old provider catalog merged into the replaced endpoint: %+v", info.Models)
	}
}

// A refreshed catalog is a write path too: a provider that declares an
// output ceiling above its own context window is describing an
// impossible request, and storing the pair would bypass the cross-field
// validation every manual provider write applies. The merge must not
// persist a model that can never be sent.
func TestRefreshModelsRejectsOutputLimitAboveContext(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{list: []dservice.CatalogModel{{
		ID: "bad-model", ContextWindow: 8_192, OutputLimit: 16_384,
	}}}
	app.RefreshModels(t.Context())
	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range info.Models {
		if m.ContextWindow() > 0 && m.OutputLimit() > m.ContextWindow() {
			t.Fatalf("impossible catalog entry was stored: %+v", m)
		}
	}
}

// A catalog context declaration must not make an existing request cap
// impossible. A model saved while the window was unknown may carry a
// maxOutputTokens larger than a later-discovered window; filling the
// window blindly would create the exact context/max-output pair write
// validation rejects. Skip or reconcile the declaration.
func TestRefreshModelsKeepsContextCompatibleWithExistingMaxOutput(t *testing.T) {
	app, _, _ := newApp(t)
	maxOut := 8_000
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", MaxOutputTokens: &maxOut}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ContextWindow: 4_096}}}
	app.RefreshModels(t.Context())
	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range info.Models {
		if m.ContextWindow() > 0 && m.MaxOutputTokens() != nil && *m.MaxOutputTokens() > m.ContextWindow() {
			t.Fatalf("refresh created impossible context=%d maxOutput=%d", m.ContextWindow(), *m.MaxOutputTokens())
		}
	}
}

// The converse cross-field gap: a catalog-declared output ceiling below
// an existing request cap (maxOutputTokens) creates maxOutput > output
// limit, which write validation rejects. The merge must not persist
// that pair either.
func TestRefreshModelsKeepsOutputLimitCompatibleWithExistingMaxOutput(t *testing.T) {
	app, _, _ := newApp(t)
	maxOut := 8_000
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "m", ContextWindow: 100_000, MaxOutputTokens: &maxOut}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", OutputLimit: 4_096}}}
	app.RefreshModels(t.Context())
	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range info.Models {
		if m.OutputLimit() > 0 && m.MaxOutputTokens() != nil && *m.MaxOutputTokens() > m.OutputLimit() {
			t.Fatalf("refresh created impossible outputLimit=%d maxOutput=%d", m.OutputLimit(), *m.MaxOutputTokens())
		}
	}
}

// The periodic refresher is a public application entry point; a caller
// that does not want diagnostics can pass a nil report. A per-provider
// result must not turn that nil callback into a process panic.
func TestStartAutoImportNilReportDoesNotPanic(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("StartAutoImport with a nil report panicked: %v", r)
		}
	}()
	app.StartAutoImport(ctx, time.Hour, nil)
}

// The provider catalog is fetched with the credential the record had at
// request time. Rotating the key while that fetch is in flight makes the
// response belong to a different credential's catalog (providers expose
// different models per key); merging it into the new-key record is just
// as wrong as merging across an endpoint replacement.
func TestImportModelsDropsCatalogFetchedForReplacedKey(t *testing.T) {
	app, _, _ := newApp(t)
	oldKey := "old-key"
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		ApiKey: &oldKey, Models: []ModelInput{{ID: "a"}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	g := &gatedCatalog{started: make(chan struct{}), release: make(chan struct{})}
	app.catalog = g
	done := make(chan struct{})
	go func() {
		_, _ = app.ImportModels(t.Context(), "g")
		close(done)
	}()
	<-g.started

	newKey := "new-key"
	replaced := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		ApiKey: &newKey, Models: []ModelInput{{ID: "a"}},
	}
	app.catalog = nil
	if _, err := app.Upsert(t.Context(), replaced); err != nil {
		t.Fatal(err)
	}
	app.catalog = g
	close(g.release)
	<-done

	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range info.Models {
		if m.ID() == "stale-model" {
			t.Fatalf("catalog fetched with the old key merged into the rotated record: %+v", info.Models)
		}
	}
}

// The catalog is the source of truth: a refresh prunes api-provenance
// entries the provider stopped listing, keeps owner-entered ones, and
// never rewrites a flag the merge did not create.
func TestRefreshModelsPrunesStaleAPIModels(t *testing.T) {
	app, _, _ := newApp(t)
	ctx := t.Context()
	in := ProviderInput{
		ID: "g", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "manual"}},
	}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{ids: []string{"cat-a", "cat-b"}}
	got := app.RefreshModels(ctx)
	if len(got) != 1 || got[0].Error != "" || len(got[0].Added) != 2 || len(got[0].Removed) != 0 {
		t.Fatalf("first refresh = %+v, want cat-a and cat-b added", got)
	}

	// The provider drops cat-b and starts listing manual too — the owner
	// flag survives the merge, and only the stale api id is pruned. This
	// pass is removal-only: no added ids, no metadata — it must still
	// commit the save and announce the change.
	app.catalog = fakeCatalog{ids: []string{"cat-a", "manual"}}
	var events []string
	app.OnChange(func(providerID string) { events = append(events, providerID) })
	got = app.RefreshModels(ctx)
	if len(got) != 1 || got[0].Error != "" || len(got[0].Added) != 0 ||
		len(got[0].Removed) != 1 || got[0].Removed[0] != "cat-b" {
		t.Fatalf("second refresh = %+v, want Removed [cat-b]", got)
	}
	if len(events) != 1 || events[0] != "g" {
		t.Fatalf("removal-only merge must announce the committed save: %v", events)
	}

	info, err := app.Get(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	flags := map[string]enum.ModelOrigin{}
	for _, m := range info.Models {
		flags[m.ID()] = m.AddedBy()
	}
	want := map[string]enum.ModelOrigin{
		"manual": enum.ModelOriginOwner,
		"cat-a":  enum.ModelOriginAPI,
	}
	if len(flags) != len(want) {
		t.Fatalf("models = %v, want exactly %v", flags, want)
	}
	for id, origin := range want {
		if flags[id] != origin {
			t.Fatalf("%s addedBy = %q, want %q", id, flags[id], origin)
		}
	}
}

// A provider file written before addedBy existed carries no flag — its
// models read as api and prune like any catalog import.
func TestRefreshModelsPrunesLegacyRecordAsAPI(t *testing.T) {
	app, _, dir := newApp(t)
	rec := `{"id":"g","style":"completion","endpoint":"https://x","stream":true,"models":[{"id":"old"}]}`
	if err := os.WriteFile(dir+"/g.json", []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{ids: []string{"new"}}
	got := app.RefreshModels(t.Context())
	if len(got) != 1 || got[0].Error != "" || len(got[0].Removed) != 1 ||
		got[0].Removed[0] != "old" || len(got[0].Added) != 1 || got[0].Added[0] != "new" {
		t.Fatalf("refresh = %+v, want Added [new] Removed [old]", got)
	}
	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 1 || info.Models[0].ID() != "new" ||
		info.Models[0].AddedBy() != enum.ModelOriginAPI {
		t.Fatalf("models = %+v, want only api-flagged new", info.Models)
	}
}

// A failed or empty catalog fetch, and a provider with no catalog
// surface at all, must leave the record byte-for-byte untouched —
// pruning is only as trustworthy as the answer it prunes against.
func TestRefreshModelsUnsafeCatalogsLeaveRecordUntouched(t *testing.T) {
	app, _, dir := newApp(t)
	in := ProviderInput{
		ID: "g", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "a"}, {ID: "b"}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	// Seed an api-provenance entry through the real import path: owner
	// rows a/b alone would not prove an api row survives an unsafe
	// fetch — the prune guard is what this baseline exercises.
	app.catalog = fakeCatalog{ids: []string{"a", "b", "c"}}
	got := app.RefreshModels(t.Context())
	if len(got) != 1 || got[0].Error != "" || len(got[0].Added) != 1 || got[0].Added[0] != "c" {
		t.Fatalf("seed refresh = %+v, want Added [c]", got)
	}
	info, err := app.Get(t.Context(), "g")
	if err != nil {
		t.Fatal(err)
	}
	seeded := false
	for _, m := range info.Models {
		if m.ID() == "c" {
			seeded = true
			if m.AddedBy() != enum.ModelOriginAPI {
				t.Fatalf("seeded c addedBy = %q, want api", m.AddedBy())
			}
		}
	}
	if !seeded {
		t.Fatalf("seeded c missing from provider models: %+v", info.Models)
	}
	path := dir + "/g.json"
	for _, tc := range []struct {
		name    string
		catalog fakeCatalog
		wantErr string
	}{
		{"catalog error", fakeCatalog{err: errors.New("provider unreachable")}, "provider unreachable"},
		{"empty catalog", fakeCatalog{list: []dservice.CatalogModel{}},
			"provider catalog returned no models; refresh skipped"},
		{"no catalog surface", fakeCatalog{nilList: true}, ""},
	} {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		app.catalog = tc.catalog
		got := app.RefreshModels(t.Context())
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("%s: record changed: %s → %s", tc.name, before, after)
		}
		if len(got) != 1 {
			t.Fatalf("%s: results = %+v, want one", tc.name, got)
		}
		if got[0].Error != tc.wantErr || len(got[0].Added) != 0 || len(got[0].Removed) != 0 {
			t.Fatalf("%s: result = %+v, want Error %q only", tc.name, got[0], tc.wantErr)
		}
	}

	// No catalog wired at all is the same no-op one level up:
	// RefreshModels answers nothing and the record stays byte-identical.
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	app.catalog = nil
	if got := app.RefreshModels(t.Context()); len(got) != 0 {
		t.Fatalf("nil catalog must yield no results: %+v", got)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("nil catalog changed the record: %s → %s", before, after)
	}
}

// ImportModels is the single-provider refresh behind the import
// endpoint: it reports Removed the same way RefreshModels does, and a
// removal-only pass still commits the save and announces the change.
func TestImportModelsReportsRemoved(t *testing.T) {
	app, _, _ := newApp(t)
	ctx := t.Context()
	in := ProviderInput{
		ID: "g", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "a"}},
	}
	if _, err := app.Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{ids: []string{"a", "b"}}
	out, err := app.ImportModels(ctx, "g")
	if err != nil || len(out.Added) != 1 || out.Added[0] != "b" || len(out.Removed) != 0 {
		t.Fatalf("first import = %+v, %v", out, err)
	}

	app.catalog = fakeCatalog{ids: []string{"a"}}
	var events []string
	app.OnChange(func(providerID string) { events = append(events, providerID) })
	out, err = app.ImportModels(ctx, "g")
	if err != nil || len(out.Added) != 0 || len(out.Removed) != 1 || out.Removed[0] != "b" {
		t.Fatalf("second import = %+v, %v, want Removed [b]", out, err)
	}
	if len(events) != 1 || events[0] != "g" {
		t.Fatalf("removal-only merge must announce the committed save: %v", events)
	}
	info, err := app.Get(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 1 || info.Models[0].ID() != "a" {
		t.Fatalf("models = %+v, want only a", info.Models)
	}
}

// A buggy catalog sync stored media-kind entries (video endpoints whose
// placeholder pricing read as zero) with a declared all-zero card, so they
// surfaced as Free. When the corrected catalog declares no pricing for the
// entry, the merge must clear that placeholder card back to unknown — but
// only for media kinds and only when the catalog owns the card: a chat
// model's zero card, an owner-set card, and an owner-set nonzero card
// stay authoritative.
func TestRefreshModelsClearsPlaceholderFreeCardOnMediaKind(t *testing.T) {
	zero, err := valueobject.NewPricing(0, 0, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	paid, err := valueobject.NewPricing(3, 15, 0.3, 3.75, false)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name        string
		stored      *valueobject.Pricing // nil: the PUT carries no card
		storedVia   string               // "put" writes the card through the API; "catalog" lets a first refresh import it
		storedType  enum.ModelType
		catalog     dservice.CatalogModel
		wantFree    bool // stored card must stay declared-zero
		wantUnknown bool // stored card must end undeclared
	}{
		{
			name:        "buggy-sync video card clears",
			stored:      &zero,
			storedVia:   "catalog",
			storedType:  enum.ModelTypeVideo,
			catalog:     dservice.CatalogModel{ID: "vid", ModelType: enum.ModelTypeVideo},
			wantUnknown: true,
		},
		{
			name:       "owner-set zero card on media kind stays",
			stored:     &zero,
			storedVia:  "put",
			storedType: enum.ModelTypeVideo,
			catalog:    dservice.CatalogModel{ID: "vid", ModelType: enum.ModelTypeVideo},
			wantFree:   true,
		},
		{
			name:       "owner-set nonzero card stays",
			stored:     &paid,
			storedVia:  "put",
			storedType: enum.ModelTypeVideo,
			catalog:    dservice.CatalogModel{ID: "vid", ModelType: enum.ModelTypeVideo},
		},
		{
			name:       "chat :free keeps its zero card",
			stored:     &zero,
			storedVia:  "put",
			storedType: enum.ModelTypeText,
			catalog:    dservice.CatalogModel{ID: "chat", ModelType: enum.ModelTypeText, Pricing: &zero},
			wantFree:   true,
		},
		{
			name:       "chat model with silent catalog keeps zero card",
			stored:     &zero,
			storedVia:  "put",
			storedType: enum.ModelTypeText,
			catalog:    dservice.CatalogModel{ID: "chat", ModelType: enum.ModelTypeText},
			wantFree:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _, _ := newApp(t)
			in := ProviderInput{
				ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
				Models: []ModelInput{{
					ID:        tc.catalog.ID,
					ModelType: tc.storedType,
				}},
			}
			if tc.storedVia == "put" {
				in.Models[0].Pricing = tc.stored
			}
			if _, err := app.Upsert(t.Context(), in); err != nil {
				t.Fatal(err)
			}
			if tc.storedVia == "catalog" {
				// The buggy sync's own write: the catalog declared the
				// zero card, so the stored card is the catalog's.
				app.catalog = fakeCatalog{list: []dservice.CatalogModel{{
					ID: tc.catalog.ID, ModelType: tc.storedType, Pricing: tc.stored,
				}}}
				app.RefreshModels(t.Context())
			}
			app.catalog = fakeCatalog{list: []dservice.CatalogModel{tc.catalog}}
			app.RefreshModels(t.Context())
			info, err := app.Get(t.Context(), "g")
			if err != nil {
				t.Fatal(err)
			}
			var m *entity.Model
			for i := range info.Models {
				if info.Models[i].ID() == tc.catalog.ID {
					m = &info.Models[i]
				}
			}
			if m == nil {
				t.Fatalf("model %q missing after refresh", tc.catalog.ID)
			}
			p := m.Pricing()
			switch {
			case tc.wantUnknown && p.Declared():
				t.Fatalf("placeholder card survived: %+v", p)
			case tc.wantFree && !p.IsFree():
				t.Fatalf("zero card disturbed: %+v", p)
			case !tc.wantUnknown && !tc.wantFree && p.InputPerM() != 3:
				t.Fatalf("owner-set card disturbed: %+v", p)
			}
		})
	}
}

// A declared stored card keeps every field on a refresh — the one thing
// the catalog may still teach it is the per-request price it lacks.
// Cards written before the field existed backfill on the next sync;
// cards that already price per request, and catalogs that report none,
// are untouched. An undeclared card still takes the catalog's card
// wholesale, as before.
func TestRefreshModelsBackfillsCatalogRequestRate(t *testing.T) {
	zeroOther, err := valueobject.NewPricing(0, 0, 0, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	paidOther, err := valueobject.NewPricing(3, 15, 0.3, 3.75, true)
	if err != nil {
		t.Fatal(err)
	}
	catalogRated := paidOther.WithRequestRate(0.05)
	catalogBare := paidOther    // a card with token rates and no request rate
	ratelessStored := zeroOther // the pre-#283 shape: declared, zeros, no rate
	ownRated := paidOther.WithRequestRate(0.07)

	cases := []struct {
		name     string
		stored   *valueobject.Pricing
		catalog  *valueobject.Pricing
		wantRate *float64 // nil = card must carry no request rate
		wantCard *valueobject.Pricing
	}{
		{
			name:     "declared card without rate gains the catalog's",
			stored:   &ratelessStored,
			catalog:  &catalogRated,
			wantRate: new(0.05),
			wantCard: &zeroOther, // every other field stays the stored zeros
		},
		{
			name:     "declared card with a rate keeps its own",
			stored:   &ownRated,
			catalog:  &catalogRated,
			wantRate: new(0.07),
			wantCard: &paidOther,
		},
		{
			name:     "declared card keeps every other field",
			stored:   &paidOther,
			catalog:  &catalogRated,
			wantRate: new(0.05),
			wantCard: &paidOther,
		},
		{
			name:     "undeclared card takes the catalog card wholesale",
			stored:   nil, // no pricing on the model input = undeclared
			catalog:  &catalogRated,
			wantRate: new(0.05),
			wantCard: &catalogRated,
		},
		{
			name:     "catalog without a rate changes nothing",
			stored:   &ratelessStored,
			catalog:  &catalogBare,
			wantRate: nil,
			wantCard: &zeroOther,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _, _ := newApp(t)
			in := ProviderInput{
				ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
				Models: []ModelInput{{
					ID:        "m",
					ModelType: enum.ModelTypeMusic,
					Pricing:   tc.stored,
				}},
			}
			if _, err := app.Upsert(t.Context(), in); err != nil {
				t.Fatal(err)
			}
			app.catalog = fakeCatalog{list: []dservice.CatalogModel{{
				ID: "m", ModelType: enum.ModelTypeMusic, Pricing: tc.catalog,
			}}}
			app.RefreshModels(t.Context())
			info, err := app.Get(t.Context(), "g")
			if err != nil {
				t.Fatal(err)
			}
			m := info.Models[0]
			p := m.Pricing()
			if tc.wantRate == nil {
				if p.RequestRate() != nil {
					t.Fatalf("rate filled from a catalog that declares none: %+v", p)
				}
			} else if p.RequestRate() == nil || *p.RequestRate() != *tc.wantRate {
				t.Fatalf("request rate = %v, want %v", p.RequestRate(), *tc.wantRate)
			}
			if tc.wantCard != nil {
				if p.InputPerM() != tc.wantCard.InputPerM() || p.OutputPerM() != tc.wantCard.OutputPerM() ||
					p.CacheReadPerM() != tc.wantCard.CacheReadPerM() || p.CacheWritePerM() != tc.wantCard.CacheWritePerM() ||
					p.Declared() != tc.wantCard.Declared() || p.HasOtherCharges() != tc.wantCard.HasOtherCharges() {
					t.Fatalf("card fields disturbed: got %+v want %+v", p, *tc.wantCard)
				}
			}
		})
	}
}

// The refresh decides a stored model type by its provenance: a type the
// catalog set is corrected when the catalog's answer changes, a type the
// owner set is never rewritten, and a pre-provenance record — a type with
// no typeSource — reads as owner and is kept the same way.
func TestRefreshModelsModelTypeProvenance(t *testing.T) {
	t.Run("catalog-set wrong type is corrected", func(t *testing.T) {
		app, _, _ := newApp(t)
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ModelType: enum.ModelTypeSpeech}}}
		in := ProviderInput{ID: "p", Style: enum.StyleCompletion, Endpoint: "https://x", Models: []ModelInput{{ID: "m"}}}
		if _, err := app.Upsert(t.Context(), in); err != nil {
			t.Fatal(err)
		}
		info, _ := app.Get(t.Context(), "p")
		if info.Models[0].ModelType() != enum.ModelTypeSpeech || info.Models[0].TypeSource() != enum.TypeSourceCatalog {
			t.Fatalf("first fill = %q/%q, want speech/catalog", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
		// The catalog now reports a different type for the same id.
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ModelType: enum.ModelTypeMusic}}}
		app.RefreshModels(t.Context())
		info, _ = app.Get(t.Context(), "p")
		if info.Models[0].ModelType() != enum.ModelTypeMusic || info.Models[0].TypeSource() != enum.TypeSourceCatalog {
			t.Fatalf("after refresh = %q/%q, want music/catalog", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
	})

	t.Run("owner-set type survives a differing catalog", func(t *testing.T) {
		app, _, _ := newApp(t)
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ModelType: enum.ModelTypeMusic}}}
		in := ProviderInput{ID: "p", Style: enum.StyleCompletion, Endpoint: "https://x",
			Models: []ModelInput{{ID: "m", ModelType: enum.ModelTypeVideo}}}
		if _, err := app.Upsert(t.Context(), in); err != nil {
			t.Fatal(err)
		}
		app.RefreshModels(t.Context())
		info, _ := app.Get(t.Context(), "p")
		if info.Models[0].ModelType() != enum.ModelTypeVideo || info.Models[0].TypeSource() != enum.TypeSourceOwner {
			t.Fatalf("owner type overwritten: %q/%q", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
	})

	t.Run("pre-provenance record is kept", func(t *testing.T) {
		app, _, dir := newApp(t)
		rec := `{"id":"old","style":"completion","endpoint":"https://x","stream":true,
			"models":[{"id":"m","modelType":"video"}]}`
		if err := os.WriteFile(dir+"/old.json", []byte(rec), 0o600); err != nil {
			t.Fatal(err)
		}
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ModelType: enum.ModelTypeMusic}}}
		app.RefreshModels(t.Context())
		info, err := app.Get(t.Context(), "old")
		if err != nil {
			t.Fatal(err)
		}
		if info.Models[0].ModelType() != enum.ModelTypeVideo || info.Models[0].TypeSource() != enum.TypeSourceOwner {
			t.Fatalf("unprovenanced type must read owner and be kept: %q/%q", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
	})

	t.Run("empty stored type takes the catalog type", func(t *testing.T) {
		app, _, _ := newApp(t)
		in := ProviderInput{ID: "p", Style: enum.StyleCompletion, Endpoint: "https://x", Models: []ModelInput{{ID: "m"}}}
		if _, err := app.Upsert(t.Context(), in); err != nil {
			t.Fatal(err)
		}
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", ModelType: enum.ModelTypeMusic}}}
		app.RefreshModels(t.Context())
		info, _ := app.Get(t.Context(), "p")
		if info.Models[0].ModelType() != enum.ModelTypeMusic || info.Models[0].TypeSource() != enum.TypeSourceCatalog {
			t.Fatalf("empty type = %q/%q, want music/catalog", info.Models[0].ModelType(), info.Models[0].TypeSource())
		}
	})
}

// The catalog owns the rate card unless the owner wrote one: a stored
// card the catalog filled is replaced whenever the catalog's declared
// price differs — stale prices follow the catalog — while an
// owner-written card keeps today's behaviour (only a missing per-request
// rate is filled). A refresh whose catalog card equals the stored one
// saves nothing.
func TestRefreshModelsCatalogOwnsTheRateCard(t *testing.T) {
	card := func(in, out float64) *valueobject.Pricing {
		p, err := valueobject.NewPricing(in, out, 0, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		return &p
	}
	zero := card(0, 0)
	paidA, paidB := card(1, 2), card(3, 4)

	t.Run("stale catalog card is replaced", func(t *testing.T) {
		app, _, _ := newApp(t)
		if _, err := app.Upsert(t.Context(), ProviderInput{
			ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
			Models: []ModelInput{{ID: "m"}},
		}); err != nil {
			t.Fatal(err)
		}
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", Pricing: paidA}}}
		app.RefreshModels(t.Context())
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", Pricing: paidB}}}
		app.RefreshModels(t.Context())
		info, err := app.Get(t.Context(), "g")
		if err != nil {
			t.Fatal(err)
		}
		p := info.Models[0].Pricing()
		if p.InputPerM() != 3 || p.OutputPerM() != 4 {
			t.Fatalf("stale card kept: %+v", p)
		}
		if info.Models[0].PricingOwned() {
			t.Fatal("catalog-filled card must not read owner")
		}
	})

	t.Run("owner card is kept", func(t *testing.T) {
		app, _, _ := newApp(t)
		if _, err := app.Upsert(t.Context(), ProviderInput{
			ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
			Models: []ModelInput{{ID: "m", Pricing: paidA}},
		}); err != nil {
			t.Fatal(err)
		}
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", Pricing: paidB}}}
		app.RefreshModels(t.Context())
		info, err := app.Get(t.Context(), "g")
		if err != nil {
			t.Fatal(err)
		}
		p := info.Models[0].Pricing()
		if p.InputPerM() != 1 || p.OutputPerM() != 2 {
			t.Fatalf("owner card replaced: %+v", p)
		}
		if !info.Models[0].PricingOwned() {
			t.Fatal("written card must read owner")
		}
	})

	t.Run("paid and zero cards swap both ways", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			first    *valueobject.Pricing
			second   *valueobject.Pricing
			wantIn   float64
			wantOut  float64
			wantFree bool
		}{
			{"paid becomes free", paidA, zero, 0, 0, true},
			{"free becomes paid", zero, paidB, 3, 4, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				app, _, _ := newApp(t)
				if _, err := app.Upsert(t.Context(), ProviderInput{
					ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
					Models: []ModelInput{{ID: "m"}},
				}); err != nil {
					t.Fatal(err)
				}
				app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", Pricing: tc.first}}}
				app.RefreshModels(t.Context())
				app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", Pricing: tc.second}}}
				app.RefreshModels(t.Context())
				info, err := app.Get(t.Context(), "g")
				if err != nil {
					t.Fatal(err)
				}
				m := info.Models[0]
				if !m.Pricing().Declared() || m.Pricing().InputPerM() != tc.wantIn ||
					m.Pricing().OutputPerM() != tc.wantOut || m.IsFree() != tc.wantFree {
					t.Fatalf("card = %+v free=%v, want %v/%v free=%v",
						m.Pricing(), m.IsFree(), tc.wantIn, tc.wantOut, tc.wantFree)
				}
			})
		}
	})

	t.Run("unchanged refresh saves nothing", func(t *testing.T) {
		app, _, _ := newApp(t)
		if _, err := app.Upsert(t.Context(), ProviderInput{
			ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
			Models: []ModelInput{{ID: "m"}},
		}); err != nil {
			t.Fatal(err)
		}
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", Pricing: paidA}}}
		app.RefreshModels(t.Context())
		changes := 0
		app.OnChange(func(string) { changes++ })
		app.RefreshModels(t.Context())
		if changes != 0 {
			t.Fatalf("unchanged refresh notified %d changes, want 0", changes)
		}
	})

	t.Run("round trip keeps catalog ownership", func(t *testing.T) {
		app, _, _ := newApp(t)
		if _, err := app.Upsert(t.Context(), ProviderInput{
			ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
			Models: []ModelInput{{ID: "m"}},
		}); err != nil {
			t.Fatal(err)
		}
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", Pricing: paidA}}}
		app.RefreshModels(t.Context())
		// A client reads the provider and writes the same document back —
		// the resent card equals the stored one, so it must not become
		// the owner's.
		info, err := app.Get(t.Context(), "g")
		if err != nil {
			t.Fatal(err)
		}
		p := info.Models[0].Pricing()
		app.catalog = nil // isolate the write path from a second import
		if _, err := app.Upsert(t.Context(), ProviderInput{
			ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
			Models: []ModelInput{{ID: "m", Pricing: &p}},
		}); err != nil {
			t.Fatal(err)
		}
		info, err = app.Get(t.Context(), "g")
		if err != nil {
			t.Fatal(err)
		}
		if info.Models[0].PricingOwned() {
			t.Fatal("echoed catalog card became owner")
		}
		app.catalog = fakeCatalog{list: []dservice.CatalogModel{{ID: "m", Pricing: paidB}}}
		app.RefreshModels(t.Context())
		info, err = app.Get(t.Context(), "g")
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Models[0].Pricing().InputPerM(); got != 3 {
			t.Fatalf("catalog card no longer replaces: input = %v", got)
		}
	})
}
