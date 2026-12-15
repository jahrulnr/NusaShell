package valueobject

import (
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ModelVariant is the parse of an aggregator provider's catalog id: the
// route prefix before the single "/", the canonical model slug the
// variant points at, and the effort and fast markers its tail carries.
// An aggregator catalog repeats one model once per route and once per
// effort/fast combination; the variant names which knobs that concrete
// id turns.
type ModelVariant struct {
	Route     string
	Canonical string
	Effort    enum.Effort
	Fast      bool
}

// aggregatorVariantEffort reports whether token is one of the effort
// levels an aggregator id may carry as its trailing marker. "default"
// is the unset sentinel, not a level, so it stays canonical text.
func aggregatorVariantEffort(token string) (enum.Effort, bool) {
	switch e := enum.Effort(token); e {
	case enum.EffortNone, enum.EffortMinimal, enum.EffortLow, enum.EffortMedium,
		enum.EffortHigh, enum.EffortXHigh, enum.EffortMax:
		return e, true
	}
	return "", false
}

// ParseAggregatorVariant reads an aggregator catalog id. The rule, in
// order: more than one "/" is not a variant id; the route is the text
// before the single "/" (empty when there is none); a trailing "fast"
// token sets Fast, then a trailing effort token sets Effort; what
// remains must be a non-empty canonical with no empty token and no
// second trailing marker — two markers like "max-low" or "high-fast-low"
// mean something the grammar does not know, so the id stays its own row.
func ParseAggregatorVariant(id string) (ModelVariant, bool) {
	if strings.Count(id, "/") > 1 {
		return ModelVariant{}, false
	}
	route, rest := "", id
	if i := strings.IndexByte(id, '/'); i >= 0 {
		route, rest = id[:i], id[i+1:]
	}
	tokens := strings.Split(rest, "-")
	variant := ModelVariant{Route: route}
	if tokens[len(tokens)-1] == "fast" {
		variant.Fast = true
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) > 0 {
		if e, ok := aggregatorVariantEffort(tokens[len(tokens)-1]); ok {
			variant.Effort = e
			tokens = tokens[:len(tokens)-1]
		}
	}
	if len(tokens) == 0 {
		return ModelVariant{}, false
	}
	for _, token := range tokens {
		if token == "" {
			return ModelVariant{}, false
		}
	}
	last := tokens[len(tokens)-1]
	if last == "fast" {
		return ModelVariant{}, false
	}
	if _, ok := aggregatorVariantEffort(last); ok {
		return ModelVariant{}, false
	}
	variant.Canonical = strings.Join(tokens, "-")
	return variant, true
}
