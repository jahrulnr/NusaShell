package apptelemetry

import (
	"context"
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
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

// fakeProviders answers a fixed provider list.
type fakeProviders struct {
	list []aggregate.Provider
	err  error
}

func (f *fakeProviders) List(context.Context) ([]aggregate.Provider, error) {
	return f.list, f.err
}

func mustProvider(t *testing.T, id, endpoint string) aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider(id, id, endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	return p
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

// Unpriced harness and agent calls price through the catalog; calls on an
// OpenRouter provider, a this-machine provider, and a deleted provider do
// not.
func TestEstimateCostsThroughUsage(t *testing.T) {
	costs := &fakeCosts{unpriced: []valueobject.UnpricedModel{
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov-ok", Model: "deepseek-v4.1-flash"},
		{Runtime: enum.RuntimeAgent, RuntimeID: "claude", Model: "claude-haiku-5-5"},
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov-or", Model: "gpt-6-luna"},
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov-local", Model: "qwen3-7-max"},
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov-gone", Model: "qwen3-7-max"},
	}}
	providers := &fakeProviders{list: []aggregate.Provider{
		mustProvider(t, "prov-ok", "https://api.example.com/v1"),
		mustProvider(t, "prov-or", "https://openrouter.ai/api/v1"),
		mustProvider(t, "prov-local", "http://localhost:11434/v1"),
	}}
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	app.costs = costs
	app.providers = providers
	app.priceCatalog = catalogWith(t)
	app.hasCatalog = true

	if _, err := app.Usage(t.Context(), "7d", drepo.ModelCallFilter{}); err != nil {
		t.Fatal(err)
	}
	if len(costs.priced) != 2 {
		t.Fatalf("priced = %+v, want the ok harness and the agent rows only", costs.priced)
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
	app.providers = &fakeProviders{}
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
