package aggregate

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// AllowsModelRateCost reports whether the provider's calls may carry a
// rate-card cost. A ChatGPT-plan subscription bills flat, not per token,
// so its calls record no calculated cost. A cost the provider or agent
// reports itself is not a rate estimate and is never gated by this.
func (p *Provider) AllowsModelRateCost() bool {
	return !enum.ChatGPT.MatchesEndpoint(p.Endpoint())
}

// AllowsCatalogCostEstimate reports whether a later catalog estimate may
// price this provider's unpriced calls. ChatGPT bills a plan, OpenRouter
// reports its own prices, and a model on this machine has no public rate
// card — none of them is estimable from a catalog.
func (p *Provider) AllowsCatalogCostEstimate() bool {
	return !enum.ChatGPT.MatchesEndpoint(p.Endpoint()) &&
		!enum.OpenRouter.MatchesEndpoint(p.Endpoint()) &&
		!p.OnThisMachine()
}
