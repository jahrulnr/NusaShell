package valueobject

import (
	"errors"
	"math"
)

// Pricing is the per-1M-token USD rate card a provider publishes for a
// model. Rates are catalog metadata — informational, never authoritative
// for billing; the provider's invoice is. declared separates a rate card
// the provider actually published from the absent one: a declared card of
// all zeros is a free model, an undeclared one is unknown.
type Pricing struct {
	inputPerM      float64 // USD per 1M uncached input tokens
	outputPerM     float64 // USD per 1M output tokens
	cacheReadPerM  float64 // USD per 1M cache-read tokens
	cacheWritePerM float64 // USD per 1M cache-write tokens
	declared       bool    // the provider published a rate card at all
	otherCharges   bool    // a declared rate outside the four token fields is nonzero
	// requestRate is the catalog's per-request price in USD — what media
	// generation endpoints bill per item. nil means the card declares none;
	// stored records written before the field existed read as nil.
	requestRate *float64
}

func NewPricing(inputPerM, outputPerM, cacheReadPerM, cacheWritePerM float64, otherCharges bool) (Pricing, error) {
	p := Pricing{
		inputPerM:      inputPerM,
		outputPerM:     outputPerM,
		cacheReadPerM:  cacheReadPerM,
		cacheWritePerM: cacheWritePerM,
		declared:       true,
		otherCharges:   otherCharges,
	}
	return p, p.validate()
}

func (p Pricing) validate() error {
	// Rates persist as JSON — NaN and ±Inf have no JSON spelling, so a
	// non-finite value would make the whole record unmarshalable. NaN
	// also fails every ordered comparison, including the < 0 check.
	for _, r := range []float64{p.inputPerM, p.outputPerM, p.cacheReadPerM, p.cacheWritePerM} {
		if r < 0 || math.IsNaN(r) || math.IsInf(r, 0) {
			return errors.New("rates must be finite and non-negative")
		}
	}
	return nil
}

func (p Pricing) InputPerM() float64      { return p.inputPerM }
func (p Pricing) OutputPerM() float64     { return p.outputPerM }
func (p Pricing) CacheReadPerM() float64  { return p.cacheReadPerM }
func (p Pricing) CacheWritePerM() float64 { return p.cacheWritePerM }

func (p Pricing) Declared() bool        { return p.declared }
func (p Pricing) HasOtherCharges() bool { return p.otherCharges }

// RequestRate is the declared USD price per generated request/item, or nil
// when the rate card carries none — media calls price per item, not per
// token, so this is the only leg their cost can come from.
func (p Pricing) RequestRate() *float64 { return p.requestRate }

// WithRequestRate returns the card carrying a per-request USD rate. A
// non-positive or non-finite rate declares nothing and returns p unchanged.
func (p Pricing) WithRequestRate(rate float64) Pricing {
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return p
	}
	v := rate
	p.requestRate = &v
	return p
}

// WithCatalogRequestRate returns the card carrying the catalog card's
// per-request price and true — the refresh backfill for a stored card
// written before the field existed. A card that already prices per
// request keeps its own value even when the catalog's differs, and a
// catalog card without one fills nothing: every other field stays
// exactly as stored.
func (p Pricing) WithCatalogRequestRate(catalog Pricing) (Pricing, bool) {
	if p.requestRate != nil || catalog.requestRate == nil {
		return p, false
	}
	filled := p.WithRequestRate(*catalog.requestRate)
	return filled, filled.requestRate != nil
}

// maxCachePings bounds a keep-alive whatever the prices say.
const maxCachePings = 12

// unknownCacheReadShare is the cache-read price assumed for a card that
// names none, as a share of the input price: what most providers charge.
const unknownCacheReadShare = 0.1

// IsFree reports a declared rate card with no charges.
func (p Pricing) IsFree() bool {
	return p.declared && !p.otherCharges && p.inputPerM == 0 && p.outputPerM == 0 && p.cacheReadPerM == 0 && p.cacheWritePerM == 0
}

// CachePings is how many times an idle prompt cache may be read again, only
// to keep it warm, before the reads cost as much as caching the prompt once
// more. A free model has nothing to save and answers zero.
func (p Pricing) CachePings() int {
	if p.IsFree() {
		return 0
	}
	read, rewrite := p.cacheReadPerM, max(p.inputPerM, p.cacheWritePerM)
	if read == 0 || rewrite == 0 {
		read, rewrite = unknownCacheReadShare, 1
	}
	// The epsilon keeps an exact ratio from landing one short in floats.
	return max(0, min(int((rewrite-read)/read+1e-9), maxCachePings))
}

// Equal reports whether two cards declare the same price: the four token
// rates, the other-charges flag, and the per-request rate. The declared
// flag itself is not compared — every card this compares is declared.
func (p Pricing) Equal(o Pricing) bool {
	if p.inputPerM != o.inputPerM || p.outputPerM != o.outputPerM ||
		p.cacheReadPerM != o.cacheReadPerM || p.cacheWritePerM != o.cacheWritePerM ||
		p.otherCharges != o.otherCharges {
		return false
	}
	if p.requestRate == nil || o.requestRate == nil {
		return p.requestRate == nil && o.requestRate == nil
	}
	return *p.requestRate == *o.requestRate
}

// Cost estimates the USD cost of usage against this rate card.
func (p Pricing) Cost(u Usage) float64 {
	const perM = 1_000_000
	return (float64(u.InputTokens())*p.inputPerM +
		float64(u.CacheReadTokens())*p.cacheReadPerM +
		float64(u.CacheWriteTokens())*p.cacheWritePerM +
		float64(u.OutputTokens())*p.outputPerM) / perM
}
