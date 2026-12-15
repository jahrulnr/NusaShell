package appprovider

import (
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ModelVariantOf parses an aggregator provider's catalog id into the
// route, canonical model, and effort/fast markers it carries. A provider
// that is not an aggregator has no variant ids — its slugs are already
// canonical — so the answer is always false for it.
func ModelVariantOf(aggregator enum.Aggregator, m entity.Model) (valueobject.ModelVariant, bool) {
	if aggregator == enum.AggregatorNone {
		return valueobject.ModelVariant{}, false
	}
	return valueobject.ParseAggregatorVariant(m.ID())
}
