package appprovider

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestModelVariantOf(t *testing.T) {
	m, err := entity.NewModel("cu/claude-opus-5-5-high")
	if err != nil {
		t.Fatal(err)
	}
	v, ok := ModelVariantOf(enum.AggregatorOmniRoute, m)
	if !ok || v.Route != "cu" || v.Canonical != "claude-opus-5-5" ||
		v.Effort != enum.EffortHigh || v.Fast {
		t.Fatalf("omniroute variant = %+v, %v", v, ok)
	}
	if _, ok := ModelVariantOf(enum.AggregatorNineRouter, m); !ok {
		t.Fatal("9router is an aggregator too — the parse must not be omniroute-only")
	}
	if _, ok := ModelVariantOf(enum.AggregatorNone, m); ok {
		t.Fatal("a non-aggregator provider has no variant ids")
	}
}

// An aggregator refresh derives canonical and the declared effort from
// the catalog id itself; AliasOf stays empty — a route variant is not a
// proven alias.
func TestRefreshModelsFillsAggregatorVariant(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "omni", Style: enum.StyleCompletion, Endpoint: "http://localhost:20128/v1",
		Aggregator: enum.AggregatorOmniRoute,
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{list: []dservice.CatalogModel{
		{ID: "cu/claude-opus-5-5-high"},
		{ID: "cursor/claude-opus-5-5-high-fast"},
		{ID: "cu/claude-opus-5-5-max-low"}, // two markers — stays its own row
	}}
	got := app.RefreshModels(t.Context())
	if len(got) != 1 || got[0].Error != "" {
		t.Fatalf("refresh = %+v", got)
	}
	info, err := app.Get(t.Context(), "omni")
	if err != nil {
		t.Fatal(err)
	}
	models := map[string]entity.Model{}
	for _, m := range info.Models {
		models[m.ID()] = m
	}
	hi := models["cu/claude-opus-5-5-high"]
	if hi.Canonical() != "claude-opus-5-5" || hi.AliasOf() != "" ||
		len(hi.SupportedEfforts()) != 1 || hi.SupportedEfforts()[0] != enum.EffortHigh {
		t.Fatalf("variant fields = canonical %q aliasOf %q efforts %v",
			hi.Canonical(), hi.AliasOf(), hi.SupportedEfforts())
	}
	fast := models["cursor/claude-opus-5-5-high-fast"]
	if fast.Canonical() != "claude-opus-5-5" ||
		len(fast.SupportedEfforts()) != 1 || fast.SupportedEfforts()[0] != enum.EffortHigh {
		t.Fatalf("fast variant = canonical %q efforts %v", fast.Canonical(), fast.SupportedEfforts())
	}
	if m := models["cu/claude-opus-5-5-max-low"]; m.Canonical() != "" {
		t.Fatalf("unparsed id gained canonical %q", m.Canonical())
	}
}

// The same id on a provider that is not an aggregator is an ordinary
// slug — the variant fill never runs.
func TestRefreshModelsSkipsVariantOnPlainProvider(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "or", Style: enum.StyleCompletion, Endpoint: "https://openrouter.ai/api",
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{ids: []string{"cu/claude-opus-5-5-high"}}
	if got := app.RefreshModels(t.Context()); len(got) != 1 || got[0].Error != "" {
		t.Fatalf("refresh = %+v", got)
	}
	info, err := app.Get(t.Context(), "or")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 1 || info.Models[0].Canonical() != "" {
		t.Fatalf("non-aggregator models = %+v", info.Models)
	}
}

// A canonical the catalog itself declares stays authoritative — the
// variant fill only writes while the field is unknown.
func TestRefreshModelsKeepsDeclaredCanonical(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "omni", Style: enum.StyleCompletion, Endpoint: "http://localhost:20128/v1",
		Aggregator: enum.AggregatorOmniRoute,
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{list: []dservice.CatalogModel{{
		ID:        "cu/claude-opus-5-5-high",
		Canonical: "claude-opus-5-5-custom",
	}}}
	if got := app.RefreshModels(t.Context()); len(got) != 1 || got[0].Error != "" {
		t.Fatalf("refresh = %+v", got)
	}
	info, err := app.Get(t.Context(), "omni")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 1 || info.Models[0].Canonical() != "claude-opus-5-5-custom" {
		t.Fatalf("declared canonical overwritten: %+v", info.Models)
	}
}

// Once canonical and efforts are filled, a repeat pass over the same
// catalog changes nothing and commits no save — the merge stays a
// no-op and announces nothing.
func TestRefreshModelsVariantFillIsIdempotent(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "omni", Style: enum.StyleCompletion, Endpoint: "http://localhost:20128/v1",
		Aggregator: enum.AggregatorOmniRoute,
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{ids: []string{"cu/claude-opus-5-5-high"}}
	var events []string
	app.OnChange(func(providerID string) { events = append(events, providerID) })

	app.RefreshModels(t.Context())
	app.RefreshModels(t.Context())
	if len(events) != 1 {
		t.Fatalf("second pass must not save again: events = %v", events)
	}
}
