package valueobject

import (
	"strings"
)

// PriceCatalog is a public price list keyed by bare model name. It prices a
// model whose own provider publishes no rate card: the same model usually
// appears on the list under another vendor prefix.
type PriceCatalog struct{ byName map[string]Pricing }

// priceMarkers are the trailing or inline name tokens a catalog id or a
// recorded model id may carry for effort or tier — "-high", ":free" and
// the like. A ":" tag outside this set (Ollama's "gemma4:e2b") is part of
// the name and is never removed.
var priceMarkers = map[string]bool{
	"low": true, "medium": true, "high": true, "xhigh": true,
	"max": true, "minimal": true, "none": true, "fast": true, "free": true,
}

// priceKey reduces a full model id or a bare name to its lookup key: the
// text after the last "/", lower-cased, every "." spelled "-".
func priceKey(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	return strings.ReplaceAll(strings.ToLower(id), ".", "-")
}

// NewPriceCatalog indexes a price list given as full model id -> rate card.
func NewPriceCatalog(prices map[string]Pricing) PriceCatalog {
	c := PriceCatalog{byName: map[string]Pricing{}}
	conflicted := map[string]bool{}
	for id, card := range prices {
		if strings.HasPrefix(id, "~") || strings.HasPrefix(id, "openrouter/") || strings.Contains(id, ":") {
			continue
		}
		if card.InputPerM() == 0 && card.OutputPerM() == 0 {
			continue
		}
		// The list leaves cache rates out when the model has no cache
		// discount; an absent rate reads as the input rate.
		in, out := card.InputPerM(), card.OutputPerM()
		cr, cw := card.CacheReadPerM(), card.CacheWritePerM()
		if cr == 0 {
			cr = in
		}
		if cw == 0 {
			cw = in
		}
		normalized, err := NewPricing(in, out, cr, cw, card.HasOtherCharges())
		if err != nil {
			continue
		}
		if r := card.RequestRate(); r != nil {
			normalized = normalized.WithRequestRate(*r)
		}
		key := priceKey(id)
		if key == "" || conflicted[key] {
			continue
		}
		if prev, ok := c.byName[key]; ok {
			if prev.InputPerM() == normalized.InputPerM() && prev.OutputPerM() == normalized.OutputPerM() &&
				prev.CacheReadPerM() == normalized.CacheReadPerM() && prev.CacheWritePerM() == normalized.CacheWritePerM() {
				continue
			}
			// Two spellings of one name at different prices: the name is
			// ambiguous and stays unmatched, whatever a third id says.
			delete(c.byName, key)
			conflicted[key] = true
			continue
		}
		c.byName[key] = normalized
	}
	return c
}

// Estimate answers the rate card for a model id as another provider spells it.
func (c PriceCatalog) Estimate(modelID string) (Pricing, bool) {
	key := priceKey(modelID)
	if key == "" {
		return Pricing{}, false
	}
	if p, ok := c.byName[key]; ok {
		return p, true
	}
	// Peel trailing marker tokens one at a time — "-free-high" loses
	// "-high" then "-free" — looking up after each removal.
	for k := key; ; {
		sep := strings.LastIndexAny(k, "-:")
		if sep < 0 || !priceMarkers[k[sep+1:]] {
			break
		}
		k = k[:sep]
		if k == "" {
			return Pricing{}, false
		}
		if p, ok := c.byName[k]; ok {
			return p, true
		}
	}
	// Markers anywhere in the name — "gemini-4-high-hydrogen" — come off
	// in one pass; the ":" spelling joins with "-" like every key.
	var b strings.Builder
	for _, tok := range strings.FieldsFunc(key, func(r rune) bool { return r == '-' || r == ':' }) {
		if priceMarkers[tok] {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteString(tok)
	}
	if reduced := b.String(); reduced != "" {
		if p, ok := c.byName[reduced]; ok {
			return p, true
		}
	}
	return Pricing{}, false
}
