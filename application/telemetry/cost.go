package apptelemetry

import (
	"context"
	"log/slog"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// RunCostEstimates keeps the public price catalog fresh and prices calls
// whose provider or agent reported no cost. It fetches the list at start,
// runs one estimate pass, then waits 24 hours; a failed fetch keeps the
// previous catalog, logs, and waits 1 hour instead. It returns at once
// when either Costs or Prices is nil, and when ctx ends.
func (a *App) RunCostEstimates(ctx context.Context) {
	if a.costs == nil || a.prices == nil {
		return
	}
	var wait time.Duration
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

// estimateCosts prices every unpriced call the catalog can price. Which
// rows may be priced was decided when each call was recorded — the
// repository's shared condition reads the row's saved eligibility, so a
// provider edited after the call was captured never rewrites what it
// could have been priced by. It does nothing before the first catalog
// arrives, waits for a pass already running so its caller reads priced
// rows, and logs failures without failing the caller — the ledger read
// that triggered it answers regardless.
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
	for _, m := range models {
		card, ok := catalog.Estimate(m.Model)
		if !ok {
			continue
		}
		if _, err := a.costs.EstimateCost(ctx, m, card); err != nil {
			slog.Warn("cost estimate", "err", err)
		}
	}
}
