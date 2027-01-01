package apptelemetry

import (
	"context"
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeCosts records the estimate passes and answers canned unpriced models.
type fakeCosts struct {
	unpriced []valueobject.UnpricedModel
	err      error
	priced   []valueobject.UnpricedModel
}

func (f *fakeCosts) UnpricedModels(context.Context) ([]valueobject.UnpricedModel, error) {
	return f.unpriced, f.err
}

func (f *fakeCosts) EstimateCost(_ context.Context, m valueobject.UnpricedModel, _ valueobject.Pricing) (int64, error) {
	f.priced = append(f.priced, m)
	return 1, nil
}

// catalogWith is a small price list covering the test models.
func catalogWith(t *testing.T) valueobject.PriceCatalog {
	t.Helper()
	card := func(in, out float64) valueobject.Pricing {
		p, err := valueobject.NewPricing(in, out, 0, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	return valueobject.NewPriceCatalog(map[string]valueobject.Pricing{
		"deepseek/deepseek-v4.1-flash": card(0.1, 0.4),
		"anthropic/claude-haiku-5.5":   card(0.8, 4.0),
		"qwen/qwen3.7-max":             card(0.5, 2.0),
		"openai/gpt-6-luna":            card(1.0, 4.0),
	})
}

// estimateCosts prices every unpriced model the store reports when the
// catalog knows it. Which rows the store reports is the eligibility each
// writer saved when the call was recorded — this layer never re-derives
// it from the provider's current endpoint, so a provider edited after
// capture cannot leak a ChatGPT-plan, OpenRouter, or local row back in.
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
	app.priceCatalog = catalogWith(t)
	app.hasCatalog = true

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
	app.priceCatalog = catalogWith(t)
	app.hasCatalog = true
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
