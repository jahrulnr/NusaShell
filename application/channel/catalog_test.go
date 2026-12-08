package appchannel

import (
	"context"
	"testing"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

type catalogAgents []appagent.View

func (a catalogAgents) List(context.Context) ([]appagent.View, error) { return a, nil }

type catalogProviders []appprovider.ProviderInfo

func (p catalogProviders) List(context.Context) ([]appprovider.ProviderInfo, error) { return p, nil }

// The Chat channels setting stores fields without the runtime kind; Default
// derives what they mean before falling back to the first configured choice.
func TestConfiguredCatalogDefaultDerivesPreferredRuntimeKind(t *testing.T) {
	ctx := context.Background()
	model, err := entity.NewModel("deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	catalog := ConfiguredCatalog{
		Agents:    catalogAgents{{ID: "cursor", Name: "Cursor"}},
		Providers: catalogProviders{{ID: "opencode", Models: []entity.Model{model}}},
	}

	catalog.Preferred = func() Runtime {
		return Runtime{ProviderID: "opencode", ModelID: "deepseek-v4.1-flash", Effort: enum.EffortMax}
	}
	got, err := catalog.Default(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := Runtime{Kind: enum.RuntimeHarness, ProviderID: "opencode", ModelID: "deepseek-v4.1-flash", Effort: enum.EffortMax}
	if got != want {
		t.Fatalf("provider preference = %+v, want %+v; the first agent must not win", got, want)
	}

	catalog.Preferred = func() Runtime { return Runtime{AgentID: "devin"} }
	got, err = catalog.Default(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Runtime{Kind: enum.RuntimeAgent, AgentID: "devin"}); got != want {
		t.Fatalf("agent preference = %+v, want %+v", got, want)
	}

	for name, preferred := range map[string]Runtime{
		"zero":           {},
		"provider only":  {ProviderID: "opencode"},
		"model only":     {ModelID: "deepseek-v4.1-flash"},
		"unknown effort": {Effort: enum.EffortMax},
	} {
		catalog.Preferred = func() Runtime { return preferred }
		got, err = catalog.Default(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if want := (Runtime{Kind: enum.RuntimeAgent, AgentID: "cursor"}); got != want {
			t.Fatalf("%s preference fallback = %+v, want %+v", name, got, want)
		}
	}
}
