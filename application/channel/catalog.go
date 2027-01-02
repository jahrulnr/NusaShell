package appchannel

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Agents lists configured agents. *appagent.AgentApp satisfies it.
type Agents interface {
	List(ctx context.Context) ([]appagent.View, error)
}

// Providers lists configured providers. *appprovider.ProviderApp satisfies it.
type Providers interface {
	List(ctx context.Context) ([]appprovider.ProviderInfo, error)
}

// ConfiguredCatalog is the Catalog over the configured agents and
// providers. Preferred returns the Chat channels setting as a runtime, its
// kind included, read on each new thread so a change applies at once. When it
// is nil or names no runtime (an empty kind) the first agent wins, then the
// first usable provider's first listed model.
type ConfiguredCatalog struct {
	Agents    Agents
	Providers Providers
	// Combos are the names of the model combos by id; nil lists none.
	Combos    func(ctx context.Context) (map[string]string, error)
	Preferred func() Runtime
}

var _ Catalog = ConfiguredCatalog{}

// Default is the runtime a new chat room starts on: the Chat channels
// setting when it names an agent or a provider model, otherwise the first
// choice.
func (c ConfiguredCatalog) Default(ctx context.Context) (Runtime, error) {
	if c.Preferred != nil {
		if r := c.Preferred(); !r.empty() {
			return r, nil
		}
	}
	choices, err := c.Choices(ctx)
	if err != nil {
		return Runtime{}, err
	}
	if len(choices) == 0 {
		return Runtime{}, errors.New("no agent or provider is configured")
	}
	return choices[0].Runtime, nil
}

// Choices lists agents first, then each usable provider's listed models, then
// the model combos by name.
func (c ConfiguredCatalog) Choices(ctx context.Context) ([]Choice, error) {
	var out []Choice
	if c.Agents != nil {
		agents, err := c.Agents.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, a := range agents {
			out = append(out, Choice{Runtime: Runtime{Kind: enum.RuntimeAgent, AgentID: a.ID}, Name: a.Name + " (ACP)"})
		}
	}
	if c.Providers != nil {
		providers, err := c.Providers.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range providers {
			if p.Broken {
				continue
			}
			for _, m := range p.ListedModels() {
				label := m.Name()
				if label == "" {
					label = m.ID()
				}
				out = append(out, Choice{Runtime: Runtime{Kind: enum.RuntimeHarness, ProviderID: p.ID, ModelID: m.ID()}, Name: label + " (API)"})
			}
		}
	}
	if c.Combos != nil {
		names, err := c.Combos(ctx)
		if err != nil {
			return nil, err
		}
		ids := slices.SortedFunc(maps.Keys(names), func(a, b string) int {
			return cmp.Or(strings.Compare(strings.ToLower(names[a]), strings.ToLower(names[b])), strings.Compare(a, b))
		})
		for _, id := range ids {
			out = append(out, Choice{Runtime: Runtime{Kind: enum.RuntimeHarness, ProviderID: valueobject.ComboProviderID, ModelID: id, Combo: names[id]}, Name: names[id] + " (model combo)"})
		}
	}
	return out, nil
}
