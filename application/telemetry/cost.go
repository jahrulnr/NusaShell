package apptelemetry

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// priceLists are the public prices estimates come from; a nil list has not
// arrived yet.
type priceLists struct {
	text *valueobject.PriceCatalog
	unit *valueobject.UnitPriceList
}

// RunCostEstimates keeps the public price lists fresh and prices calls whose
// provider or agent reported no cost. It fetches both lists at start, runs
// one estimate pass, then waits 24 hours; a failed fetch keeps that list's
// previous copy, logs, and waits 1 hour instead. It returns at once when
// Costs or both sources are nil, and when ctx ends.
func (a *App) RunCostEstimates(ctx context.Context) {
	if a.costs == nil || (a.prices == nil && a.unitPrices == nil) {
		return
	}
	for {
		wait := 24 * time.Hour
		if !a.fetchPrices(ctx) {
			wait = time.Hour
		}
		a.estimateCosts(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// fetchPrices reads each list in turn and answers whether both arrived. One
// list that fails leaves the other's estimates working.
func (a *App) fetchPrices(ctx context.Context) bool {
	ok := true
	if a.prices != nil {
		fetchCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		models, err := a.prices(fetchCtx)
		cancel()
		if err != nil {
			slog.Warn("model price list", "err", err)
			ok = false
		} else {
			prices := map[string]valueobject.Pricing{}
			for _, m := range models {
				if m.Pricing != nil {
					prices[m.ID] = *m.Pricing
				}
			}
			catalog := valueobject.NewPriceCatalog(prices)
			a.listsMu.Lock()
			a.lists.text = &catalog
			a.listsMu.Unlock()
		}
	}
	if a.unitPrices != nil {
		fetchCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		list, err := a.unitPrices(fetchCtx)
		cancel()
		if err != nil {
			slog.Warn("unit price list", "err", err)
			ok = false
		} else {
			a.listsMu.Lock()
			a.lists.unit = &list
			a.listsMu.Unlock()
		}
	}
	return ok
}

// estimateCosts prices every unpriced call the lists can price. Which rows
// may be priced was decided when each call was recorded — the repository's
// shared condition reads the row's saved eligibility, so a provider edited
// after the call was captured never rewrites what it could have been priced
// by. It does nothing before the first list arrives, waits for a pass already
// running so its caller reads priced rows, and logs failures without failing
// the caller — the ledger read that triggered it answers regardless.
func (a *App) estimateCosts(ctx context.Context) {
	if a.costs == nil {
		return
	}
	a.estimateMu.Lock()
	defer a.estimateMu.Unlock()
	a.listsMu.Lock()
	lists := a.lists
	a.listsMu.Unlock()
	if lists == (priceLists{}) {
		return
	}
	models, err := a.costs.UnpricedModels(ctx)
	if err != nil {
		slog.Warn("cost estimate", "err", err)
		return
	}
	for _, m := range models {
		if err := a.estimateModel(ctx, m, lists); err != nil {
			slog.Warn("cost estimate", "err", err)
		}
	}
}

// estimateModel prices one group: a text model by the token, any other kind
// by its tokens where the call has them and by the unit its maker bills for
// the calls that are left. A search that a text model ran itself is priced
// by that model's tokens.
func (a *App) estimateModel(ctx context.Context, m valueobject.UnpricedModel, lists priceLists) error {
	rate, listed := valueobject.UnitRate{}, false
	if lists.unit != nil {
		rate, listed = lists.unit.Rate(m.Purpose, m.Model)
	}
	if !slices.Contains(enum.UnitPurposes, m.Purpose) || (m.Purpose == enum.CallPurposeSearch && !listed) {
		if lists.text == nil {
			return nil
		}
		card, ok := lists.text.Estimate(m.Model)
		if !ok {
			return nil
		}
		_, err := a.costs.EstimateCost(ctx, m, card, card.InputPerM())
		return err
	}
	if !listed {
		return nil
	}
	if rate.Tokens != nil {
		if _, err := a.costs.EstimateCost(ctx, m, *rate.Tokens, rate.MediaInputRate()); err != nil {
			return err
		}
	}
	for _, price := range rate.UnitPrices(m.Purpose, m.Resolution) {
		if _, err := a.costs.EstimateUnitCost(ctx, m, price); err != nil {
			return err
		}
	}
	return nil
}
