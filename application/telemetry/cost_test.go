package apptelemetry

import (
	"context"
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeCosts records the estimate passes and answers canned unpriced models.
type fakeCosts struct {
	unpriced []valueobject.UnpricedModel
	err      error
	priced   []valueobject.UnpricedModel
	tokens   []valueobject.Pricing
	media    []float64
	units    []valueobject.UnitPrice
}

func (f *fakeCosts) UnpricedModels(context.Context) ([]valueobject.UnpricedModel, error) {
	return f.unpriced, f.err
}

func (f *fakeCosts) EstimateCost(_ context.Context, m valueobject.UnpricedModel, p valueobject.Pricing, mediaInputPerM float64) (int64, error) {
	f.priced, f.tokens, f.media = append(f.priced, m), append(f.tokens, p), append(f.media, mediaInputPerM)
	return 1, nil
}

func (f *fakeCosts) EstimateUnitCost(_ context.Context, _ valueobject.UnpricedModel, price valueobject.UnitPrice) (int64, error) {
	f.units = append(f.units, price)
	return 1, nil
}

// catalogWith is a small price list covering the test models.
func catalogWith(t *testing.T) *valueobject.PriceCatalog {
	t.Helper()
	card := func(in, out float64) valueobject.Pricing {
		p, err := valueobject.NewPricing(in, out, 0, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	catalog := valueobject.NewPriceCatalog(map[string]valueobject.Pricing{
		"deepseek/deepseek-v4.1-flash": card(0.1, 0.4),
		"anthropic/claude-haiku-5.5":   card(0.8, 4.0),
		"qwen/qwen3.7-max":             card(0.5, 2.0),
		"openai/gpt-6-luna":            card(1.0, 4.0),
	})
	return &catalog
}

// estimateCosts prices every unpriced model the store reports when the
// catalog knows it. Which rows the store reports is the eligibility each
// writer saved when the call was recorded — this layer never re-derives
// it from the provider's current endpoint, so a provider edited after
// capture never changes what it could have been priced by.
func TestEstimateCostsThroughUsage(t *testing.T) {
	costs := &fakeCosts{unpriced: []valueobject.UnpricedModel{
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov-ok", Model: "deepseek-v4.1-flash"},
		{Runtime: enum.RuntimeAgent, RuntimeID: "claude", Model: "claude-haiku-5-5"},
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov-local", Model: "qwen3-7-max"},
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov-gone", Model: "gpt-6-luna"},
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov-x", Model: "not-in-catalog"},
	}}
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	app.costs = costs
	app.lists.text = catalogWith(t)

	if _, err := app.Usage(t.Context(), "7d", drepo.ModelCallFilter{}); err != nil {
		t.Fatal(err)
	}
	if len(costs.priced) != 4 {
		t.Fatalf("priced = %+v, want the four catalog-known rows", costs.priced)
	}
	if costs.priced[0].RuntimeID != "prov-ok" || costs.priced[1].Runtime != enum.RuntimeAgent {
		t.Fatalf("priced rows = %+v", costs.priced)
	}
}

// A call that is not plain text is priced from the unit list: its tokens with
// media input at its own rate, and what the maker bills for where the call
// counted no tokens.
func TestEstimateCostsFromTheUnitList(t *testing.T) {
	tokens, err := valueobject.NewPricing(5, 30, 1, 5, false)
	if err != nil {
		t.Fatal(err)
	}
	list := valueobject.NewUnitPriceList([]valueobject.UnitPriceEntry{{
		ID: "gpt-image-2", Purpose: enum.CallPurposeImage,
		Rate: valueobject.UnitRate{Tokens: &tokens, MediaInputPerM: 8, Image: map[string]float64{"": 0.05, "2k": 0.1}},
	}})
	costs := &fakeCosts{unpriced: []valueobject.UnpricedModel{
		{Runtime: enum.RuntimeHarness, RuntimeID: "oai", Model: "gpt-image-2", Purpose: enum.CallPurposeImage, Resolution: "2k"},
		// The same name asked for text is another model; the text list decides.
		{Runtime: enum.RuntimeHarness, RuntimeID: "oai", Model: "gpt-image-2", Purpose: enum.CallPurposeTurn},
	}}
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	app.costs = costs
	app.lists = priceLists{text: catalogWith(t), unit: &list}
	app.estimateCosts(t.Context())
	if len(costs.priced) != 1 || costs.tokens[0].OutputPerM() != 30 || costs.media[0] != 8 {
		t.Fatalf("token estimates = %+v at %+v, media input %v", costs.priced, costs.tokens, costs.media)
	}
	if len(costs.units) != 1 || costs.units[0] != (valueobject.UnitPrice{Unit: enum.CallUnitImage, USD: 0.1}) {
		t.Fatalf("unit estimates = %+v, want the 2K image price", costs.units)
	}
}

// A search service is priced by the search; a text model that searched by
// itself is priced by its tokens.
func TestEstimateCostsOfSearches(t *testing.T) {
	list := valueobject.NewUnitPriceList([]valueobject.UnitPriceEntry{{
		ID: "tavily/search", Purpose: enum.CallPurposeSearch, Rate: valueobject.UnitRate{Search: 0.008},
	}})
	costs := &fakeCosts{unpriced: []valueobject.UnpricedModel{
		{Runtime: enum.RuntimeHarness, RuntimeID: "tavily", Model: "tavily/search", Purpose: enum.CallPurposeSearch},
		{Runtime: enum.RuntimeHarness, RuntimeID: "zen", Model: "deepseek-v4.1-flash", Purpose: enum.CallPurposeSearch},
		{Runtime: enum.RuntimeHarness, RuntimeID: "brave", Model: "brave/search", Purpose: enum.CallPurposeSearch},
	}}
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	app.costs = costs
	app.lists = priceLists{text: catalogWith(t), unit: &list}
	app.estimateCosts(t.Context())
	if len(costs.units) != 1 || costs.units[0] != (valueobject.UnitPrice{Unit: enum.CallUnitSearch, USD: 0.008}) {
		t.Fatalf("unit estimates = %+v, want Tavily's search price", costs.units)
	}
	if len(costs.priced) != 1 || costs.priced[0].RuntimeID != "zen" {
		t.Fatalf("token estimates = %+v, want only the text model's search", costs.priced)
	}
}

// Each list is read on its own: one that fails leaves the other's estimates
// working, and keeps its earlier copy.
func TestFetchPricesKeepsWhatArrived(t *testing.T) {
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	app.costs = &fakeCosts{}
	app.prices = func(context.Context) ([]dservice.CatalogModel, error) { return nil, errors.New("down") }
	app.unitPrices = func(context.Context) (valueobject.UnitPriceList, error) {
		return valueobject.NewUnitPriceList(nil), nil
	}
	old := catalogWith(t)
	app.lists.text = old
	if app.fetchPrices(t.Context()) {
		t.Fatal("a failed list must ask for an early retry")
	}
	if app.lists.text != old || app.lists.unit == nil {
		t.Fatalf("lists = %+v, want the old text list and the new unit list", app.lists)
	}
}

// Before the first catalog arrives nothing is priced; a failing Costs or a
// missing Prices leaves the ledger reads working.
func TestEstimateCostsFailuresAreSilent(t *testing.T) {
	costs := &fakeCosts{unpriced: []valueobject.UnpricedModel{
		{Runtime: enum.RuntimeAgent, RuntimeID: "claude", Model: "claude-haiku-5-5"},
	}}
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	app.costs = costs
	// No catalog yet: the pass is a no-op.
	if _, err := app.Usage(t.Context(), "7d", drepo.ModelCallFilter{}); err != nil {
		t.Fatal(err)
	}
	if len(costs.priced) != 0 {
		t.Fatalf("priced before catalog = %+v", costs.priced)
	}

	// A failing Costs read never fails Usage.
	app.lists.text = catalogWith(t)
	costs.err = errors.New("db gone")
	if _, err := app.Calls(t.Context(), "7d", 0, 10, drepo.ModelCallFilter{}); err != nil {
		t.Fatal(err)
	}

	// Estimates off entirely (nil options) still read fine.
	plain := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	if _, err := plain.Usage(t.Context(), "7d", drepo.ModelCallFilter{}); err != nil {
		t.Fatal(err)
	}
}

// RunCostEstimates returns at once when any option is nil.
func TestRunCostEstimatesNilOptions(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	done := make(chan struct{})
	go func() { app.RunCostEstimates(ctx); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("RunCostEstimates did not return")
	}
}
