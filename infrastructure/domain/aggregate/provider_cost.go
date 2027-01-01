package aggregate

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// BillsByPlan reports a provider whose calls draw on a subscription: a
// ChatGPT plan bills flat, so a price worked out for one of its calls is
// what the same call would cost on the API, never what it was charged.
func (p *Provider) BillsByPlan() bool {
	return enum.ChatGPT.MatchesEndpoint(p.Endpoint())
}

// AllowsCatalogCostEstimate reports whether a public price list may price
// this provider's unpriced calls. OpenRouter publishes its own prices, so a
// price missing there stays unknown. A ChatGPT plan and a model on this
// machine charge nothing per call; their estimate is the public API price of
// the same model, for the owner to compare with.
func (p *Provider) AllowsCatalogCostEstimate() bool {
	return !enum.OpenRouter.MatchesEndpoint(p.Endpoint())
}
