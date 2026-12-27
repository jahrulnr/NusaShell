package valueobject

import (
	"math"
	"testing"
)

func TestNewPricing(t *testing.T) {
	if _, err := NewPricing(2, 12, 0.2, 2.5, false); err != nil {
		t.Fatalf("NewPricing: %v", err)
	}
	if _, err := NewPricing(-1, 0, 0, 0, false); err == nil {
		t.Fatal("expected error for negative rate")
	}
}

// Declared separates a published rate card from none at all: the zero
// value is undeclared (unknown price), a constructed card is declared
// even when every rate is zero, and only a declared card carrying no
// charge anywhere — the four token rates and the flag for rates outside
// them — reads as free.
func TestPricingDeclaredAndFree(t *testing.T) {
	declaredZero, err := NewPricing(0, 0, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	cacheCharged, err := NewPricing(0, 0, 0.5, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	otherCharged, err := NewPricing(0, 0, 0, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		p            Pricing
		declared     bool
		free         bool
		otherCharges bool
	}{
		{"missing", Pricing{}, false, false, false},
		{"declared zero", declaredZero, true, true, false},
		{"nonzero cache charge", cacheCharged, true, false, false},
		{"declared other charges", otherCharged, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.p.Declared() != tc.declared || tc.p.IsFree() != tc.free || tc.p.HasOtherCharges() != tc.otherCharges {
				t.Fatalf("Declared=%v IsFree=%v HasOtherCharges=%v, want %v/%v/%v",
					tc.p.Declared(), tc.p.IsFree(), tc.p.HasOtherCharges(), tc.declared, tc.free, tc.otherCharges)
			}
		})
	}
}

// CachePings counts the cache reads a keep-alive may buy before they cost
// as much as writing the prompt's cache once more: (rewrite − read) / read,
// bounded, with the unknown-rate fallback when the card names no read or
// no rewrite price. A free model saves nothing and a card that reads at
// the rewrite price gains nothing.
func TestPricingCachePings(t *testing.T) {
	card := func(in, read, write float64) Pricing {
		p, err := NewPricing(in, 1, read, write, false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	free, err := NewPricing(0, 0, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		p    Pricing
		want int
	}{
		{"tenth read", card(1, 0.1, 0), 9},
		{"write pricier than input", card(1, 0.1, 1.25), 11},
		{"ratio over the bound", card(1, 0.05, 1.25), 12},
		{"quarter read", card(1, 0.25, 0), 3},
		{"half read", card(1, 0.5, 0), 1},
		{"read at rewrite price", card(1, 1, 0), 0},
		{"undeclared", Pricing{}, 9},
		{"declared without read price", card(1, 0, 0), 9},
		{"declared free", free, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.p.CachePings(); got != tc.want {
				t.Fatalf("CachePings = %d, want %d", got, tc.want)
			}
		})
	}
}

// Cost maps the four rate card entries onto the four Usage counters.
func TestPricingCost(t *testing.T) {
	p, err := NewPricing(2, 12, 0.2, 2.5, false) // USD per 1M tokens
	if err != nil {
		t.Fatal(err)
	}
	u, err := NewUsage(1_000_000, 1_000_000, 1_000_000, 500_000)
	if err != nil {
		t.Fatal(err)
	}
	// 1M*2 + 1M*0.2 + 1M*2.5 + 0.5M*12 = 2 + 0.2 + 2.5 + 6 = 10.7
	got := p.Cost(u)
	if got < 10.69 || got > 10.71 {
		t.Fatalf("Cost = %v, want ~10.7", got)
	}
}

// Rates are JSON-persisted catalog metadata. NaN and ±Inf are not valid
// JSON numbers: json.Marshal rejects them, so a provider catalog that
// spells a rate "NaN" or "Inf" would make the provider record
// unsaveable. Validate finiteness at the value object rather than
// discovering it at the store.
func TestNewPricingRejectsNonFiniteRates(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   float64
	}{
		{"NaN", math.NaN()},
		{"+Inf", math.Inf(1)},
		{"-Inf", math.Inf(-1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewPricing(tc.in, 0, 0, 0, false); err == nil {
				t.Fatalf("NewPricing(%v) accepted a non-finite rate", tc.in)
			}
		})
	}
}

// The catalog-refresh backfill teaches a stored card only the
// per-request price it lacks: a card that already prices per request
// keeps its own value, a catalog card without one fills nothing, and no
// other field moves.
func TestPricingWithCatalogRequestRate(t *testing.T) {
	stored, err := NewPricing(3, 15, 0.3, 3.75, true)
	if err != nil {
		t.Fatal(err)
	}
	catalogWith, err := NewPricing(1, 2, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	catalogWith = catalogWith.WithRequestRate(0.05)
	catalogBare, err := NewPricing(9, 9, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}

	// Declared card without a rate gains the catalog's, nothing else moves.
	filled, ok := stored.WithCatalogRequestRate(catalogWith)
	if !ok || filled.RequestRate() == nil || *filled.RequestRate() != 0.05 {
		t.Fatalf("fill = %+v ok=%v", filled, ok)
	}
	if filled.InputPerM() != 3 || filled.OutputPerM() != 15 ||
		filled.CacheReadPerM() != 0.3 || filled.CacheWritePerM() != 3.75 ||
		!filled.Declared() || !filled.HasOtherCharges() {
		t.Fatalf("fill disturbed the card: %+v", filled)
	}

	// A card that already prices per request keeps its own value.
	own := stored.WithRequestRate(0.07)
	if kept, ok := own.WithCatalogRequestRate(catalogWith); ok || *kept.RequestRate() != 0.07 {
		t.Fatalf("existing rate overwritten: %+v ok=%v", kept, ok)
	}

	// A catalog card without a rate fills nothing.
	if same, ok := stored.WithCatalogRequestRate(catalogBare); ok || same.RequestRate() != nil {
		t.Fatalf("phantom rate filled: %+v ok=%v", same, ok)
	}

	// An undeclared stored card is not this rule's business — the merge
	// replaces it wholesale; here it still fills (harmless, unreachable).
	undeclared := Pricing{}
	if filled, ok := undeclared.WithCatalogRequestRate(catalogWith); !ok || filled.RequestRate() == nil {
		t.Fatalf("undeclared fill = %+v ok=%v", filled, ok)
	}
}
