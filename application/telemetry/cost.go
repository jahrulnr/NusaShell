package apptelemetry

import (
	"context"
	"log/slog"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ProviderList reads the configured providers. drepo.Provider satisfies it.
type ProviderList interface {
	List(ctx context.Context) ([]aggregate.Provider, error)
}

// RunCostEstimates keeps the public price catalog fresh and prices calls
// whose provider or agent reported no cost. It fetches the list at start,
// runs one estimate pass, then waits 24 hours; a failed fetch keeps the
// previous catalog, logs, and waits 1 hour instead. It returns at once
// when any of Costs, Providers, or Prices is nil, and when ctx ends.
func (a *App) RunCostEstimates(ctx context.Context) {
	if a.costs == nil || a.providers == nil || a.prices == nil {
		return
	}
	wait := 24 * time.Hour
	for {
		fetchCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		models, err := a.prices(fetchCtx)
		cancel()
		if err != nil {
			slog.Warn("model price list", "err", err)
			wait = time.Hour
		} else {
			prices := map[string]valueobject.Pricing{}
			for _, m := range models {
				if m.Pricing != nil {
					prices[m.ID] = *m.Pricing
				}
			}
			a.catalogMu.Lock()
			a.priceCatalog = valueobject.NewPriceCatalog(prices)
			a.hasCatalog = true
			a.catalogMu.Unlock()
			wait = 24 * time.Hour
		}
		a.estimateCosts(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// estimateCosts prices every unpriced call the catalog can price. It does
// nothing before the first catalog arrives, waits for a pass already
// running so its caller reads priced rows, and logs failures without failing the caller — the ledger read that
// triggered it answers regardless.
func (a *App) estimateCosts(ctx context.Context) {
	if a.costs == nil {
		return
	}
	a.estimateMu.Lock()
	defer a.estimateMu.Unlock()
	a.catalogMu.Lock()
	catalog, ok := a.priceCatalog, a.hasCatalog
	a.catalogMu.Unlock()
	if !ok {
		return
	}
	models, err := a.costs.UnpricedModels(ctx)
	if err != nil {
		slog.Warn("cost estimate", "err", err)
		return
	}
	// Harness rows price only through a configured provider that is not
	// OpenRouter itself and not on this machine; agent rows have no such
	// check. The provider list is read once, and only when a harness row
	// needs it.
	var providers map[string]aggregate.Provider
	providersLoaded := false
	for _, m := range models {
		if m.Runtime == enum.RuntimeHarness {
			if !providersLoaded {
				providersLoaded = true
				providers = map[string]aggregate.Provider{}
				if a.providers != nil {
					if list, lerr := a.providers.List(ctx); lerr != nil {
						slog.Warn("cost estimate", "err", lerr)
					} else {
						for _, p := range list {
							providers[p.ID()] = p
						}
					}
				}
			}
			p, found := providers[m.RuntimeID]
			if !found || enum.OpenRouter.MatchesEndpoint(p.Endpoint()) || p.OnThisMachine() {
				continue
			}
		}
		card, ok := catalog.Estimate(m.Model)
		if !ok {
			continue
		}
		if _, err := a.costs.EstimateCost(ctx, m, card); err != nil {
			slog.Warn("cost estimate", "err", err)
		}
	}
}
