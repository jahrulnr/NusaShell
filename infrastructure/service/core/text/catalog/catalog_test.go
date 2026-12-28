package catalog

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

func newProvider(t *testing.T, endpoint string, style enum.Style) *aggregate.Provider {
	t.Helper()
	g, err := aggregate.NewProvider("g", "G", endpoint, style)
	if err != nil {
		t.Fatal(err)
	}
	return &g
}

// The OpenRouter-shaped payload carries the metadata the record imports:
// limits, modalities, effort levels, identity (canonical/alias), and
// per-token USD pricing normalized to the per-1M rate card.
func TestListModelsCompletionMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Error("api key must ride as a bearer token")
		}
		if got := r.Header.Get("User-Agent"); got != wire.UserAgent() {
			t.Errorf("User-Agent = %q, want %q", got, wire.UserAgent())
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":             "z-ai/glm-5.2",
					"name":           "Z.ai: GLM 5.2",
					"canonical_slug": "z-ai/glm-5.2-20260301",
					"context_length": 1000000,
					"architecture": map[string]any{
						"input_modalities":  []string{"text", "image"},
						"output_modalities": []string{"text"},
					},
					"top_provider": map[string]any{"context_length": 1000000, "max_completion_tokens": 131072},
					"reasoning":    map[string]any{"supported_efforts": []string{"max", "high", "low"}},
					"pricing":      map[string]any{"prompt": "0.0000028", "completion": "0.0000088", "input_cache_read": "0.00000056"},
				},
				{
					"id":             "z-ai/glm-5.2:free",
					"context_length": 200_000, // variant entries carry their own limits
				},
				{
					"id":           "~z-ai/glm-latest",
					"alias_target": map[string]any{"name": "Z.ai: GLM", "slug": "z-ai/glm-5.2"},
				},
				{
					"id":      "bad/pricing",
					"pricing": map[string]any{"prompt": "not-a-number"},
				},
			},
		})
	}))
	defer srv.Close()

	g := newProvider(t, srv.URL, enum.StyleCompletion)
	g.SetCredential(valueobject.NewAPIKeyCredential("k"))
	models, err := New(nil).ListModels(t.Context(), g, "k", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 4 {
		t.Fatalf("models = %+v", models)
	}
	m := models[0]
	if m.Name != "Z.ai: GLM 5.2" || m.Canonical != "z-ai/glm-5.2-20260301" ||
		m.ContextWindow != 1_000_000 || m.OutputLimit != 131_072 {
		t.Fatalf("identity/limits mismatch: %+v", m)
	}
	if len(m.InputModalities) != 2 || m.InputModalities[1] != enum.ModalityImage ||
		len(m.OutputModalities) != 1 || m.OutputModalities[0] != enum.ModalityText {
		t.Fatalf("modalities mismatch: %+v", m)
	}
	if len(m.SupportedEfforts) != 3 || m.SupportedEfforts[0] != enum.EffortMax {
		t.Fatalf("efforts mismatch: %+v", m)
	}
	if m.Pricing == nil || m.Pricing.InputPerM() != 2.8 || m.Pricing.OutputPerM() != 8.8 ||
		m.Pricing.CacheReadPerM() != 0.56 || m.Pricing.CacheWritePerM() != 0 {
		t.Fatalf("pricing must convert per-token to per-1M: %+v", m.Pricing)
	}
	free := models[1]
	if free.ContextWindow != 200_000 || free.OutputLimit != 0 {
		t.Fatalf("variant entry keeps its own limits: %+v", free)
	}
	alias := models[2]
	if alias.AliasOf != "z-ai/glm-5.2" {
		t.Fatalf("alias target lost: %+v", alias)
	}
	if models[3].Pricing != nil {
		t.Fatal("malformed pricing must drop, not zero-fill")
	}
}

// catalogPricing reads the provider's raw rate map whole: the four token
// fields feed the rate card and an unreadable one makes the card unknown,
// while an unreadable rate outside them only blocks a free verdict — a
// card with known paid rates keeps them. A discount is metadata, not a
// rate, and a missing or empty card is unknown — never "free". The free
// verdict is wire-aware: zero token legs prove free only when they price
// the wire the model is served on, so a media-only endpoint list turns an
// all-zero card into unknown price.
func TestCatalogPricing(t *testing.T) {
	rates := func(kv map[string]any) map[string]json.RawMessage {
		out := map[string]json.RawMessage{}
		for k, v := range kv {
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			out[k] = raw
		}
		return out
	}
	for name, tc := range map[string]struct {
		rates                             map[string]json.RawMessage
		out                               []string // output_modalities, for fixture fidelity
		endpoints                         []string // the wire paths the catalog declares
		want                              bool     // a card is declared
		free, otherCharges                bool
		input, output, cacheRead, cacheWr float64
	}{
		"missing":             {rates: nil},
		"empty":               {rates: rates(map[string]any{})},
		"discount only":       {rates: rates(map[string]any{"discount": "0.5"})},
		"null fields":         {rates: rates(map[string]any{"prompt": nil, "completion": nil})},
		"quoted null literal": {rates: rates(map[string]any{"prompt": "null"})},
		"bad rate":            {rates: rates(map[string]any{"prompt": "not-a-number"})},
		"negative rate":       {rates: rates(map[string]any{"prompt": "-1"})},
		"non-scalar rate":     {rates: rates(map[string]any{"prompt": map[string]any{"x": 1}})},
		"empty string rate":   {rates: rates(map[string]any{"prompt": ""})},
		// An unreadable rate outside the token fields cannot prove a card
		// free, but it does not erase rates that are known.
		"invalid other alone":       {rates: rates(map[string]any{"image": "-1"})},
		"zero tokens invalid other": {rates: rates(map[string]any{"prompt": "0", "completion": "0", "image": "-1"})},
		"declared zero": {
			rates: rates(map[string]any{"prompt": "0", "completion": "0", "request": "0", "discount": "0.1"}),
			want:  true, free: true,
		},
		"other charge": {
			rates: rates(map[string]any{"prompt": "0", "completion": "0", "request": "0.01"}),
			want:  true, otherCharges: true,
		},
		"zero other charge": {
			rates: rates(map[string]any{"prompt": "0", "request": "0"}),
			want:  true, free: true,
		},
		"token rates": {
			rates: rates(map[string]any{"prompt": "0.0000028", "completion": "0.0000088",
				"input_cache_read": "0.00000056", "input_cache_write": "0.0000035"}),
			want: true, input: 2.8, output: 8.8, cacheRead: 0.56, cacheWr: 3.5,
		},
		"bare number": {rates: rates(map[string]any{"prompt": 0}), want: true, free: true},
		"paid tokens invalid other": {
			rates: rates(map[string]any{"prompt": "0.001", "image": "-1"}),
			want:  true, input: 1000,
		},
		"charged other invalid other": {
			rates: rates(map[string]any{"request": "0.01", "image": "-1"}),
			want:  true, otherCharges: true,
		},
		// OpenRouter's video-only models (live shape: alibaba/happywan-prime)
		// are served on /api/v1/videos alone and carry placeholder zero
		// token legs — the per-second price lives outside this payload,
		// so the card is unknown, never free.
		"video-only placeholder zeros": {
			out:       []string{"video"},
			endpoints: []string{"/api/v1/videos"},
			rates:     rates(map[string]any{"prompt": "0", "completion": "0"}),
		},
		"video-only paid stays declared": {
			out:       []string{"video"},
			endpoints: []string{"/api/v1/videos"},
			rates:     rates(map[string]any{"prompt": "0.000001", "completion": "0"}),
			want:      true, input: 1,
		},
		// A :free chat variant is served on chat wires — its zero legs
		// are the real price.
		"free chat variant": {
			endpoints: []string{"/api/v1/chat/completions", "/api/v1/completions", "/api/v1/messages", "/api/v1/responses"},
			rates:     rates(map[string]any{"prompt": "0", "completion": "0"}),
			want:      true, free: true,
		},
		// Image models bill outside the token legs; a nonzero image rate
		// is a real charge, not a free verdict.
		"image other charge": {
			out:       []string{"image", "text"},
			endpoints: []string{"/api/v1/images"},
			rates:     rates(map[string]any{"prompt": "0", "completion": "0", "image_token": "0.00001"}),
			want:      true, otherCharges: true,
		},
		// gemini-omni serves chat and video on one id; its nonzero token
		// card is the real verdict.
		"dual endpoint priced": {
			out: []string{"text", "video"},
			endpoints: []string{
				"/api/v1/chat/completions", "/api/v1/completions",
				"/api/v1/messages", "/api/v1/responses", "/api/v1/videos",
			},
			rates: rates(map[string]any{"prompt": "0.0000015", "completion": "0.000009", "web_search": "0.014"}),
			want:  true, input: 1.5, output: 9, otherCharges: true,
		},
	} {
		p := (catalogEntry{OutputModalities: optional[[]string]{value: tc.out}, Endpoints: optional[[]string]{value: tc.endpoints}, Pricing: optional[map[string]json.RawMessage]{value: tc.rates}}).toCatalogModel().Pricing
		if !tc.want {
			if p != nil {
				t.Errorf("%s: want unknown, got %+v", name, p)
			}
			continue
		}
		if p == nil {
			t.Errorf("%s: want a declared card, got nil", name)
			continue
		}
		if !p.Declared() || p.IsFree() != tc.free || p.HasOtherCharges() != tc.otherCharges ||
			p.InputPerM() != tc.input || p.OutputPerM() != tc.output ||
			p.CacheReadPerM() != tc.cacheRead || p.CacheWritePerM() != tc.cacheWr {
			t.Errorf("%s: got declared=%v free=%v other=%v in=%v out=%v cache=%v/%v",
				name, p.Declared(), p.IsFree(), p.HasOtherCharges(),
				p.InputPerM(), p.OutputPerM(), p.CacheReadPerM(), p.CacheWritePerM())
		}
	}
}

// The catalog's "request" rate is the per-item price media calls bill —
// catalogPricing keeps its value on the card so the media use case can
// price a generation; every other folded rate stays a boolean.
func TestCatalogPricingRequestRate(t *testing.T) {
	rates := func(kv map[string]any) map[string]json.RawMessage {
		out := map[string]json.RawMessage{}
		for k, v := range kv {
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			out[k] = raw
		}
		return out
	}
	p := (catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{"request": "0.05"})}}).toCatalogModel().Pricing
	if p == nil || p.RequestRate() == nil || *p.RequestRate() != 0.05 {
		t.Fatalf("request rate = %+v, want 0.05", p)
	}
	// Zero, negative, and absent request rates declare nothing.
	for name, kv := range map[string]map[string]any{
		"zero":     {"prompt": "0", "request": "0"},
		"negative": {"prompt": "0", "request": "-1"},
		"absent":   {"prompt": "0"},
	} {
		p := (catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(kv)}}).toCatalogModel().Pricing
		if p != nil && p.RequestRate() != nil {
			t.Errorf("%s: RequestRate = %v, want nil", name, *p.RequestRate())
		}
	}
}

// Every catalog spells its rate card differently and the field names —
// never the host — decide the unit: Vercel's per-token strings under
// input/output, PPQ's *_per_1M_tokens numbers, NanoGPT's
// per_million_tokens unit with per-1K cache names, Venice's {usd, diem}
// pairs under model_spec, and the per-1M numbers a host like Chutes puts
// under per-token names, which the sanity bound reads as unknown rather
// than as USD 100+ per token.
func TestCatalogPricingSpellings(t *testing.T) {
	rates := func(kv map[string]any) map[string]json.RawMessage {
		out := map[string]json.RawMessage{}
		for k, v := range kv {
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			out[k] = raw
		}
		return out
	}
	for name, tc := range map[string]struct {
		entry                                      catalogEntry
		want                                       bool
		free, otherCharges                         bool
		input, output, cacheRead, cacheWr, request float64
	}{
		// Vercel: USD per token as strings; *_tiers and web_search are
		// charges outside the token legs.
		"vercel per-token": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"input": "0.00000125", "output": "0.00001",
				"input_cache_read": "0.00000013", "input_cache_write": "0.00000125",
				"input_cache_read_tiers": []any{map[string]any{"cost": "0.0000001", "min": 0, "max": 1000}},
				"web_search":             "14",
			})}},
			want: true, input: 1.25, output: 10, cacheRead: 0.13, cacheWr: 1.25, otherCharges: true,
		},
		"vercel free": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"input": "0", "output": "0",
			})}},
			want: true, free: true,
		},
		// PPQ: already per-1M numbers; type/currency describe the card,
		// reasoning_per_1M_tokens is a charge outside the four slots.
		"ppq per-1M": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"type": "per_token", "currency": "USD",
				"input_per_1M_tokens": 4.22, "output_per_1M_tokens": 21.1,
				"cache_read_per_1M_tokens": 0.211, "cache_write_per_1M_tokens": 5.275,
				"reasoning_per_1M_tokens": 21.1,
			})}},
			want: true, input: 4.22, output: 21.1, cacheRead: 0.211, cacheWr: 5.275, otherCharges: true,
		},
		"ppq free": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"type": "per_token", "currency": "USD", "input_per_1M_tokens": 0,
			})}},
			want: true, free: true,
		},
		// NanoGPT detailed: unit says the prompt/completion numbers are
		// already per 1M; the camelCase cache names are per 1K.
		"nanogpt detailed": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": 0.25, "completion": 1, "cacheReadInputPer1kTokens": 0.00003,
				"currency": "USD", "unit": "per_million_tokens",
			})}},
			want: true, input: 0.25, output: 1, cacheRead: 0.03,
		},
		"nanogpt free": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": 0, "completion": 0, "cacheReadInputPer1kTokens": 0,
				"currency": "USD", "unit": "per_million_tokens",
			})}},
			want: true, free: true,
		},
		// Chutes: per-1M numbers under per-token names — above the
		// per-token sanity bound, so the card is unknown, never a price.
		"per-1M under token names": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": 0.1, "completion": 0.32, "input_cache_read": 0.05,
			})}},
		},
		// The same bound is per field: a card that also spells a valid
		// per-token rate keeps it, and the unreadable field only blocks
		// a free verdict.
		"mixed units keep the readable rate": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": "0.000001", "input": 1.5,
			})}},
			want: true, input: 1,
		},
		"mixed units on a zero base stay unknown": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": "0", "input": 0.5,
			})}},
		},
		// OpenRouter's -1 sentinel and a non-USD currency are unknown.
		"negative sentinel": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": "-1", "completion": "-1",
			})}},
		},
		"non-USD currency": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": "0", "completion": "0", "currency": "EUR",
			})}},
		},
		// A positive rate inside tiers counts only when every base token
		// rate is zero — it is a charge the card cannot call free.
		"tier rate on zero base": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": "0", "completion": "0",
				"tiers": []any{map[string]any{"min_tokens": 1000, "price": "0.5"}},
			})}},
			want: true, free: false, otherCharges: true,
		},
		"tier rate on paid base": {
			entry: catalogEntry{Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
				"prompt": "0.000001", "completion": "0",
				"tiers": []any{map[string]any{"min_tokens": 1000, "price": "0.5"}},
			})}},
			want: true, input: 1,
		},
		// Venice's model_spec.pricing: {usd, diem} pairs per 1M; the
		// generation leg is the per-request rate.
		"venice spec pricing": {
			entry: catalogEntry{ModelSpec: optional[catalogModelSpec]{value: catalogModelSpec{
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"input":       map[string]any{"usd": 5, "diem": 5},
					"cache_input": map[string]any{"usd": 0.25, "diem": 0.25},
					"output":      map[string]any{"usd": 25, "diem": 25},
				})},
			}}},
			want: true, input: 5, output: 25, cacheRead: 0.25,
		},
		"venice generation is a request rate": {
			entry: catalogEntry{ModelSpec: optional[catalogModelSpec]{value: catalogModelSpec{
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"input": map[string]any{"usd": 0}, "output": map[string]any{"usd": 0},
					"generation": map[string]any{"usd": 0.01},
				})},
			}}},
			want: true, otherCharges: true, request: 0.01,
		},
	} {
		p := tc.entry.toCatalogModel().Pricing
		if !tc.want {
			if p != nil {
				t.Errorf("%s: want unknown, got %+v", name, p)
			}
			continue
		}
		if p == nil {
			t.Errorf("%s: want a declared card, got nil", name)
			continue
		}
		close := func(a, b float64) bool {
			d := math.Abs(a - b)
			return d <= 1e-9 || d <= 1e-9*math.Max(math.Abs(a), math.Abs(b))
		}
		if p.IsFree() != tc.free || p.HasOtherCharges() != tc.otherCharges ||
			!close(p.InputPerM(), tc.input) || !close(p.OutputPerM(), tc.output) ||
			!close(p.CacheReadPerM(), tc.cacheRead) || !close(p.CacheWritePerM(), tc.cacheWr) {
			t.Errorf("%s: got free=%v other=%v in=%v out=%v cache=%v/%v",
				name, p.IsFree(), p.HasOtherCharges(),
				p.InputPerM(), p.OutputPerM(), p.CacheReadPerM(), p.CacheWritePerM())
		}
		if tc.request != 0 && (p.RequestRate() == nil || !close(*p.RequestRate(), tc.request)) {
			t.Errorf("%s: request rate = %v, want %v", name, p.RequestRate(), tc.request)
		}
	}
}

// models.dev's cost block prices per modality leg in USD per 1M: the
// text input/output legs are the token rates with cache read/write
// inside input, cache write as an object of lifetimes takes its lowest
// value, and every other leg — or a text leg that names a billing unit —
// is a charge outside the token rates. Tier structures (overrides,
// multipliers) count only on an all-zero base card.
func TestCatalogCostPricing(t *testing.T) {
	cost := func(v any) json.RawMessage {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for name, tc := range map[string]struct {
		cost                              any
		pricing                           map[string]any // a flat card wins over cost
		want                              bool
		free, otherCharges                bool
		input, output, cacheRead, cacheWr float64
	}{
		"opencode free": {
			cost: map[string]any{"text": map[string]any{
				"input":  map[string]any{"price": 0, "cache": map[string]any{"read": 0, "write": 0}},
				"output": map[string]any{"price": 0},
			}},
			want: true, free: true,
		},
		"opencode paid with cache": {
			cost: map[string]any{
				"text": map[string]any{
					"input":  map[string]any{"price": 0.15, "cache": map[string]any{"read": 0.003}},
					"output": map[string]any{"price": 0.6},
				},
				"multipliers": []any{map[string]any{"when": map[string]any{"utc_days": map[string]any{"in": []string{"mon"}}}, "factor": 2}},
			},
			want: true, input: 0.15, output: 0.6, cacheRead: 0.003,
		},
		"cache write lifetimes take the lowest": {
			cost: map[string]any{"text": map[string]any{
				"input": map[string]any{"price": 0.1, "cache": map[string]any{
					"read":  0.01,
					"write": map[string]any{"30m": 0.125, "12h": 0.25},
				}},
				"output": map[string]any{"price": 0.5},
			}},
			want: true, input: 0.1, output: 0.5, cacheRead: 0.01, cacheWr: 0.125,
		},
		// Context overrides are tier rates: on this paid base they do
		// not add a charge.
		"overrides on paid base": {
			cost: map[string]any{"text": map[string]any{
				"input": map[string]any{"price": 0.1, "cache": map[string]any{
					"read":  0.01,
					"write": map[string]any{"30m": 0.125},
				}, "overrides": []any{map[string]any{
					"when":  map[string]any{"context": map[string]any{"gt": 272000}},
					"price": 0.2, "cache": map[string]any{"read": 0.02},
				}}},
				"output": map[string]any{"price": 0.5, "overrides": []any{map[string]any{"price": 0.75}}},
			}},
			want: true, input: 0.1, output: 0.5, cacheRead: 0.01, cacheWr: 0.125,
		},
		// A per-minute transcription leg is a charge, not a token rate:
		// declared, not free, token legs zero.
		"audio minute leg": {
			cost:         map[string]any{"audio": map[string]any{"input": map[string]any{"unit": "minute", "price": 0.0045}}},
			want:         true,
			otherCharges: true,
		},
		// A text leg that names its billing unit is not a token rate.
		"text leg with unit": {
			cost: map[string]any{"text": map[string]any{
				"input":  map[string]any{"unit": "character", "price": 0.001},
				"output": map[string]any{"price": 0},
			}},
			want: true, otherCharges: true,
		},
		// Overrides on an all-zero base are the only price the card
		// has — they make it a charge, not free.
		"zero base with override price": {
			cost: map[string]any{"text": map[string]any{
				"input":  map[string]any{"price": 0, "overrides": []any{map[string]any{"price": 0.2}}},
				"output": map[string]any{"price": 0},
			}},
			want: true, otherCharges: true,
		},
		// The flat pricing map wins over cost when both are present.
		"flat pricing beats cost": {
			cost:    map[string]any{"text": map[string]any{"input": map[string]any{"price": 9}, "output": map[string]any{"price": 9}}},
			pricing: map[string]any{"prompt": "0.000001", "completion": "0"},
			want:    true, input: 1,
		},
	} {
		entry := catalogEntry{Cost: optional[json.RawMessage]{value: cost(tc.cost)}}
		if tc.pricing != nil {
			raw := map[string]json.RawMessage{}
			for k, v := range tc.pricing {
				b, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				raw[k] = b
			}
			entry.Pricing = optional[map[string]json.RawMessage]{value: raw}
		}
		p := entry.toCatalogModel().Pricing
		if !tc.want {
			if p != nil {
				t.Errorf("%s: want unknown, got %+v", name, p)
			}
			continue
		}
		if p == nil {
			t.Errorf("%s: want a declared card, got nil", name)
			continue
		}
		if p.IsFree() != tc.free || p.HasOtherCharges() != tc.otherCharges ||
			p.InputPerM() != tc.input || p.OutputPerM() != tc.output ||
			p.CacheReadPerM() != tc.cacheRead || p.CacheWritePerM() != tc.cacheWr {
			t.Errorf("%s: got free=%v other=%v in=%v out=%v cache=%v/%v",
				name, p.IsFree(), p.HasOtherCharges(),
				p.InputPerM(), p.OutputPerM(), p.CacheReadPerM(), p.CacheWritePerM())
		}
	}
}

// An all-zero card is "free" only when it prices the surface the model
// is billed on. PPQ's zeros on Lyria models and decision models mean
// "not billed by tokens" — the media wire and the decision wire bill
// elsewhere — so the card is dropped unless the provider also states a
// $0 outside the token slots, the way Vercel's request:"0" or a
// per-second transcription cost does. A zero inside another token-unit
// field (reasoning_per_1M_tokens) vouches for nothing.
func TestCatalogZeroCardNeedsASettledSurface(t *testing.T) {
	rates := func(kv map[string]any) map[string]json.RawMessage {
		out := map[string]json.RawMessage{}
		for k, v := range kv {
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			out[k] = raw
		}
		return out
	}
	ppqZero := map[string]any{
		"type": "per_token", "currency": "USD",
		"input_per_1M_tokens": 0, "output_per_1M_tokens": 0,
		"reasoning_per_1M_tokens": 0, "image_input_per_1M_tokens": 0,
	}
	for name, tc := range map[string]struct {
		entry    catalogEntry
		wantCard bool
		free     bool
	}{
		// PPQ's Lyria models answer audio: token zeros cannot price
		// the audio leg, and no non-token zero is stated.
		"ppq chat model with audio output": {
			entry: catalogEntry{
				Type: optional[string]{value: "chat"},
				Architecture: optional[catalogArchitecture]{value: catalogArchitecture{
					OutputModalities: []string{"text", "audio"},
				}},
				Pricing: optional[map[string]json.RawMessage]{value: rates(ppqZero)},
			},
		},
		// The same card on a decision model: per_token prices a wire
		// the model never takes.
		"ppq decision model per_token": {
			entry: catalogEntry{
				Type:    optional[string]{value: "decision"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(ppqZero)},
			},
		},
		// Without the per_token declaration the same zeros on a
		// decision model keep the free verdict.
		"decision zero card without per_token": {
			entry: catalogEntry{
				Type: optional[string]{value: "decision"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"input_per_1M_tokens": 0, "output_per_1M_tokens": 0,
				})},
			},
			wantCard: true, free: true,
		},
		// Vercel's speech model states its non-token leg at $0 —
		// the zeros price every wire, so free stands.
		"vercel speech with character cost zero": {
			entry: catalogEntry{
				Type: optional[string]{value: "speech"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"input": "0", "speech_input_character_cost": "0",
				})},
			},
			wantCard: true, free: true,
		},
		"vercel transcription with per-second zero": {
			entry: catalogEntry{
				Type: optional[string]{value: "transcription"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"input": "0", "output": "0", "request": "0",
					"transcription_duration_cost_per_second": "0",
				})},
			},
			wantCard: true, free: true,
		},
		// Vercel's evaluation kind maps to decision, but the card
		// never says per_token and request:"0" states the non-token
		// leg anyway.
		"vercel evaluation request zero": {
			entry: catalogEntry{
				Type: optional[string]{value: "evaluation"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"input": "0", "output": "0", "request": "0",
				})},
			},
			wantCard: true, free: true,
		},
		// A plain language-kind zero card has no media surface to
		// doubt.
		"vercel language zero card": {
			entry: catalogEntry{
				Type: optional[string]{value: "language"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"input": "0", "output": "0",
				})},
			},
			wantCard: true, free: true,
		},
		// models.dev's all-zero cost block on a chat model stays free.
		"opencode cost zeros on chat": {
			entry: catalogEntry{
				Type: optional[string]{value: "chat"},
				Cost: optional[json.RawMessage]{value: json.RawMessage(
					`{"text":{"input":{"price":0,"cache":{"read":0,"write":0}},"output":{"price":0}}}`)},
			},
			wantCard: true, free: true,
		},
		// An image-kind model whose card states no non-token zero:
		// the zeros cannot price the image wire.
		"image kind zero card": {
			entry: catalogEntry{
				Type: optional[string]{value: "image"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"prompt": "0", "completion": "0",
				})},
			},
		},
		// The same card with request:"0" states the image leg is $0.
		"image kind zero card with request zero": {
			entry: catalogEntry{
				Type: optional[string]{value: "image"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"prompt": "0", "completion": "0", "request": "0",
				})},
			},
			wantCard: true, free: true,
		},
		// A chat model that also outputs audio is in the same
		// position as PPQ's Lyria entries.
		"chat model with audio output": {
			entry: catalogEntry{
				Architecture: optional[catalogArchitecture]{value: catalogArchitecture{
					OutputModalities: []string{"text", "audio"},
				}},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"prompt": "0", "completion": "0",
				})},
			},
		},
		"chat audio output with request zero": {
			entry: catalogEntry{
				Architecture: optional[catalogArchitecture]{value: catalogArchitecture{
					OutputModalities: []string{"text", "audio"},
				}},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"prompt": "0", "completion": "0", "request": "0",
				})},
			},
			wantCard: true, free: true,
		},
		// Token-unit zeros are not non-token evidence: a speech model
		// whose card only zeroes token fields stays unknown.
		"speech kind token zeros only": {
			entry: catalogEntry{
				Type: optional[string]{value: "speech"},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"input": "0", "output": "0", "reasoning_per_1M_tokens": "0",
				})},
			},
		},
		// The mediaOnly endpoint rule keeps no escape: placeholder
		// zeros on media-only wires drop even with request:"0".
		"media-only endpoints still drop": {
			entry: catalogEntry{
				Endpoints: optional[[]string]{value: []string{"/api/v1/videos"}},
				Pricing: optional[map[string]json.RawMessage]{value: rates(map[string]any{
					"prompt": "0", "completion": "0", "request": "0",
				})},
			},
		},
	} {
		p := tc.entry.toCatalogModel().Pricing
		if !tc.wantCard {
			if p != nil {
				t.Errorf("%s: want unknown, got %+v", name, p)
			}
			continue
		}
		if p == nil {
			t.Errorf("%s: want a declared card, got nil", name)
			continue
		}
		if p.IsFree() != tc.free {
			t.Errorf("%s: IsFree = %v, want %v", name, p.IsFree(), tc.free)
		}
	}
}

// opencode's zen/go catalogs use the models.dev shape: a model kind,
// MIME-typed modality lists, token limits, and reasoning efforts under
// capabilities. The kind and modalities are what keep decision, image,
// realtime, and embedding entries out of the chat picker.
func TestListModelsModelsDevShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]any{
			{
				"id": "deepseek-v4.1-flash", "name": "DeepSeek V4.1 Flash", "type": "chat", "recommended_api": "chat-completions",
				"canonical_id": "deepseek/deepseek-v4.1-flash-1017",
				"modalities":   map[string]any{"input": []string{"text", "image/jpeg", "image/png", "application/pdf"}, "output": []string{"text"}},
				"limit":        map[string]any{"context": 1000000, "output": 384000},
				"capabilities": map[string]any{"reasoning": map[string]any{"supported": true, "effort": []string{"low", "high", "max"}}},
			},
			{"id": "gemini-decision-1", "type": "decision", "modalities": map[string]any{"input": []string{"text"}, "output": []string{"decision"}}},
			{"id": "gpt-image-2.5", "type": "image", "modalities": map[string]any{"input": []string{"text"}, "output": []string{"image/png"}}},
			{"id": "gpt-live-1", "type": "realtime", "modalities": map[string]any{"input": []string{"text", "audio/pcm"}, "output": []string{"text", "audio/pcm"}}},
			{"id": "embed-untyped", "modalities": map[string]any{"input": []string{"text"}, "output": []string{"embedding"}}},
			{"id": "gpt-6-luna", "type": "chat", "recommended_api": "responses"},
			{"id": "claude-haiku-5-5", "type": "chat", "recommended_api": "messages"},
			{"id": "gemini-4-argon", "type": "chat", "recommended_api": "interactions"},
		}})
	}))
	defer srv.Close()

	models, err := New(nil).ListModels(t.Context(), newProvider(t, srv.URL, enum.StyleCompletion), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 8 {
		t.Fatalf("models = %+v", models)
	}
	// recommended_api pins the wire style only for APIs the provider's own
	// base URL serves; Google surfaces stay unpinned.
	for i, want := range []enum.Style{enum.StyleCompletion, enum.StyleResponses, enum.StyleMessages, ""} {
		idx := []int{0, 5, 6, 7}[i]
		if got := models[idx].Style; got != want {
			t.Fatalf("%s style = %q, want %q", models[idx].ID, got, want)
		}
	}
	chat := models[0]
	if chat.ModelType != enum.ModelTypeText || chat.Canonical != "deepseek/deepseek-v4.1-flash-1017" ||
		chat.ContextWindow != 1_000_000 || chat.OutputLimit != 384_000 {
		t.Fatalf("chat entry mismatch: %+v", chat)
	}
	if got := chat.InputModalities; len(got) != 3 || got[0] != enum.ModalityText || got[1] != enum.ModalityImage || got[2] != enum.ModalityFile {
		t.Fatalf("MIME modalities must collapse to families: %+v", got)
	}
	if len(chat.SupportedEfforts) != 3 || chat.SupportedEfforts[2] != enum.EffortMax {
		t.Fatalf("efforts from capabilities.reasoning: %+v", chat.SupportedEfforts)
	}
	for i, want := range []enum.ModelType{enum.ModelTypeDecision, enum.ModelTypeImage, enum.ModelTypeRealtime, enum.ModelTypeEmbedding} {
		if got := models[i+1].ModelType; got != want {
			t.Fatalf("%s type = %q, want %q", models[i+1].ID, got, want)
		}
	}
	if out := models[2].OutputModalities; len(out) != 1 || out[0] != enum.ModalityImage {
		t.Fatalf("image output modalities: %+v", out)
	}
}

// Anthropic's /v1/models declares only id + display_name — everything
// else stays zero so the merge reads "the provider did not say". The
// Anthropic wire is the API family's, not the style's: only Anthropic's
// own host answers it.
func TestListModelsMessagesThinMetadata(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "k" || r.Header.Get("anthropic-version") == "" {
			t.Error("messages-style headers missing")
		}
		pages = append(pages, r.URL.Query().Get("after_id"))
		if len(pages) == 1 {
			json.NewEncoder(w).Encode(map[string]any{
				"data":     []map[string]any{{"id": "claude-a", "display_name": "Claude A"}},
				"has_more": true, "last_id": "claude-a",
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": "claude-b", "display_name": "Claude B"}},
		})
	}))
	defer srv.Close()

	target, _ := url.Parse(srv.URL)
	g := newProvider(t, "https://api.anthropic.com/v1", enum.StyleMessages)
	g.SetCredential(valueobject.NewAPIKeyCredential("k"))
	models, err := New(&http.Client{Transport: reroute{target}}).ListModels(t.Context(), g, "k", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "claude-a" || models[0].Name != "Claude A" ||
		models[1].ID != "claude-b" {
		t.Fatalf("models = %+v", models)
	}
	if models[0].ContextWindow != 0 || len(models[0].SupportedEfforts) != 0 {
		t.Fatalf("thin catalog must stay zero: %+v", models[0])
	}
}

// An OpenAI-compatible aggregator serves its catalog in its own shape
// whatever text wire its turns take. Asking it for the Anthropic-compatible
// view answers another id space — OpenRouter's prefixes every id
// ("anthropic/openai/gpt-…") and its own /chat/completions rejects those as
// invalid model ids.
func TestListModelsKeepsTheProvidersOwnIdsOnAMessagesStyle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("anthropic-version") != "" {
			t.Error("an OpenAI-family catalog must not ask for the Anthropic view")
		}
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Error("api key must ride as a bearer token")
		}
		if r.URL.Query().Get("output_modalities") != "all" {
			t.Error("OpenRouter must still be asked for every output")
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{
				"id": "meta/muse-ember-1.1:free", "canonical_slug": "meta/muse-ember-1.1",
				"name": "Meta: Muse Ember 1.1 (free)",
			}},
		})
	}))
	defer srv.Close()

	target, _ := url.Parse(srv.URL)
	g := newProvider(t, "https://openrouter.ai/api/v1", enum.StyleMessages)
	g.SetCredential(valueobject.NewAPIKeyCredential("k"))
	models, err := New(&http.Client{Transport: reroute{target}}).ListModels(t.Context(), g, "k", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "meta/muse-ember-1.1:free" {
		t.Fatalf("models = %+v — the provider's own id space must come back unprefixed", models)
	}
}

// Gemini's models[] carries token limits under its own field names and
// filters out entries without generateContent.
func TestListModelsGenerateContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "k" {
			t.Error("generatecontent-style key header missing")
		}
		json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{
				{
					"name": "models/gemini-3-pro", "displayName": "Gemini 3 Pro",
					"inputTokenLimit": 1_048_576, "outputTokenLimit": 65_536,
					"supportedGenerationMethods": []string{"generateContent"},
				},
				{
					"name":                       "models/embedding-1",
					"supportedGenerationMethods": []string{"embedContent"},
				},
			},
		})
	}))
	defer srv.Close()

	g := newProvider(t, srv.URL, enum.StyleGenerateContent)
	g.SetCredential(valueobject.NewAPIKeyCredential("k"))
	models, err := New(nil).ListModels(t.Context(), g, "k", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "gemini-3-pro" {
		t.Fatalf("models = %+v", models)
	}
	if models[0].Name != "Gemini 3 Pro" || models[0].ContextWindow != 1_048_576 ||
		models[0].OutputLimit != 65_536 {
		t.Fatalf("gemini limits mismatch: %+v", models[0])
	}
}

// Provider discovery places the model id in the URL path. An id
// containing a query delimiter must not rewrite the request: the
// `/endpoints` suffix otherwise lands in the query and the provider
// fetches the wrong resource. Escape the id or reject it before the
// request; never interpolate raw URL syntax.
func TestListUpstreamsEscapesModelIDPath(t *testing.T) {
	var rawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		if got := r.Header.Get("User-Agent"); got != wire.UserAgent() {
			t.Errorf("User-Agent = %q, want %q", got, wire.UserAgent())
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"endpoints": []map[string]any{{"provider_name": "Alpha"}}},
		})
	}))
	defer srv.Close()
	g := newProvider(t, srv.URL+"/openrouter.ai", enum.StyleCompletion)
	g.SetCredential(valueobject.NewAPIKeyCredential("k"))
	if _, err := New(nil).ListUpstreams(t.Context(), g, "k", "vendor/model?x=1"); err != nil {
		return // rejecting the unsafe id is safe
	}
	if rawQuery != "" {
		t.Fatalf("model id leaked into provider-discovery query: %q", rawQuery)
	}
}

// Provider discovery puts a model id's path segments into the outbound
// URL. PathEscape deliberately leaves "." and ".." alone, so a catalog
// id with a parent segment can climb out of /models/ and fetch a
// different provider resource. Reject or escape traversal segments
// before issuing the request.
func TestListUpstreamsRejectsTraversalModelID(t *testing.T) {
	var seenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.EscapedPath()
		json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"endpoints": []map[string]any{{"provider_name": "Alpha"}}},
		})
	}))
	defer srv.Close()
	g := newProvider(t, srv.URL+"/openrouter.ai", enum.StyleCompletion)
	g.SetCredential(valueobject.NewAPIKeyCredential("k"))
	if _, err := New(nil).ListUpstreams(t.Context(), g, "k", "../admin"); err != nil {
		return // rejecting the unsafe id is safe
	}
	if strings.Contains(seenPath, "..") {
		t.Fatalf("model id escaped the provider model path: %q", seenPath)
	}
}

// A catalog with no kind field still says what a model makes: the media it
// outputs. Images and video are never chat models even when the model also
// answers in text; audio is speech only as the sole output — beside text
// it is a chat model that also speaks. A declared kind word still wins.
func TestListModelsKindFromOutputModalities(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arch := func(in, out []string) map[string]any {
			return map[string]any{"architecture": map[string]any{"input_modalities": in, "output_modalities": out}}
		}
		entry := func(id string, in, out []string) map[string]any {
			e := arch(in, out)
			e["id"] = id
			return e
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
			entry("vendor/chat", []string{"text", "image"}, []string{"text"}),
			entry("vendor/picture", []string{"image", "text"}, []string{"image", "text"}),
			entry("vendor/clip", []string{"text", "image", "audio"}, []string{"video"}),
			entry("vendor/voice", []string{"text"}, []string{"text", "audio"}),
			entry("vendor/tts", []string{"text"}, []string{"audio"}),
			entry("openai/gpt-audio", []string{"text", "audio"}, []string{"text", "audio"}),
			{"id": "openai/gpt-4o-audio-preview", "architecture": arch([]string{"text", "audio"}, []string{"text", "audio"})},
			{"id": "vendor/realtime", "type": "audio", "architecture": arch([]string{"text", "audio"}, []string{"text", "audio"})},
			{"id": "vendor/plain"},
		}})
	}))
	defer srv.Close()
	models, err := New(nil).ListModels(t.Context(), newProvider(t, srv.URL, enum.StyleCompletion), "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]enum.ModelType{
		"vendor/chat": "", "vendor/picture": enum.ModelTypeImage, "vendor/clip": enum.ModelTypeVideo,
		"vendor/voice": "", "vendor/tts": enum.ModelTypeSpeech, "vendor/plain": "",
		"openai/gpt-audio": "", "vendor/realtime": enum.ModelTypeAudio,
		// text+audio output is a chat model that also speaks — the speech
		// wire cannot serve it, so it keeps the chat kind.
		"openai/gpt-4o-audio-preview": "",
	}
	for _, m := range models {
		if m.ModelType != want[m.ID] {
			t.Errorf("%s type = %q, want %q", m.ID, m.ModelType, want[m.ID])
		}
	}
}

// Music is name-blind: audio output plus a rate card that bills per
// request with no token price (OpenRouter's Lyria previews) classifies
// as music. Token-priced audio chat stays chat, a zero request price is
// not "priced", and no pricing declaration proves nothing.
func TestListModelsMusicClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arch := func(in, out []string) map[string]any {
			return map[string]any{"architecture": map[string]any{"input_modalities": in, "output_modalities": out}}
		}
		entry := func(id string, in, out []string, pricing map[string]any) map[string]any {
			e := arch(in, out)
			e["id"] = id
			if pricing != nil {
				e["pricing"] = pricing
			}
			return e
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
			entry("google/lyria-3-pro-preview", []string{"text"}, []string{"text", "audio"},
				map[string]any{"request": "0.08"}),
			entry("google/lyria-3-clip-preview", []string{"text", "image"}, []string{"text", "audio"},
				map[string]any{"request": "0.04"}),
			entry("openai/gpt-audio", []string{"text", "audio"}, []string{"text", "audio"},
				map[string]any{"prompt": "0.0000025", "completion": "0.00001", "audio": "0.0002"}),
			entry("vendor/track", []string{"text"}, []string{"audio"},
				map[string]any{"request": "0.05"}),
			entry("vendor/free-track", []string{"text"}, []string{"text", "audio"},
				map[string]any{"request": "0", "prompt": "0", "completion": "0"}),
			entry("vendor/unpriced-audio", []string{"text"}, []string{"text", "audio"}, nil),
			{"id": "vendor/plain"},
		}})
	}))
	defer srv.Close()
	models, err := New(nil).ListModels(t.Context(), newProvider(t, srv.URL, enum.StyleCompletion), "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]enum.ModelType{
		"google/lyria-3-pro-preview":  enum.ModelTypeMusic,
		"google/lyria-3-clip-preview": enum.ModelTypeMusic,
		// Token-priced audio chat keeps the chat kind — the music rule
		// needs a per-request price and no token legs.
		"openai/gpt-audio": "",
		// Audio alone priced per request is still music, not speech.
		"vendor/track": enum.ModelTypeMusic,
		// A zero request price is not a price; token+audio stays chat.
		"vendor/free-track": "",
		// No rate card at all: audio beside text is a chat model.
		"vendor/unpriced-audio": "",
		"vendor/plain":          "",
	}
	for _, m := range models {
		if m.ModelType != want[m.ID] {
			t.Errorf("%s type = %q, want %q", m.ID, m.ModelType, want[m.ID])
		}
	}
}

// With no kind and no modalities (OpenAI and Ollama list that little), the
// name is what there is to go on.
func TestTypeFromID(t *testing.T) {
	for id, want := range map[string]enum.ModelType{
		"text-embedding-3-small":      enum.ModelTypeEmbedding,
		"nomic-embed-text:latest":     enum.ModelTypeEmbedding,
		"gemini-embedding-001":        enum.ModelTypeEmbedding,
		"mxbai-embed-large":           enum.ModelTypeEmbedding,
		"BAAI/bge-reranker-v2":        enum.ModelTypeRerank,
		"rerank-v3.5":                 enum.ModelTypeRerank,
		"whisper-1":                   enum.ModelTypeTranscription,
		"gpt-4o-transcribe":           enum.ModelTypeTranscription,
		"tts-1-hd":                    enum.ModelTypeSpeech,
		"gpt-4o-mini-tts":             enum.ModelTypeSpeech,
		"dall-e-3":                    enum.ModelTypeImage,
		"gpt-image-1":                 enum.ModelTypeImage,
		"black-forest-labs/flux-pro":  enum.ModelTypeImage,
		"sora-2":                      enum.ModelTypeVideo,
		"veo-3.1":                     enum.ModelTypeVideo,
		"gpt-4o":                      "",
		"llama3.1:8b":                 "",
		"embedder-chat":               "",
		"claude-sonnet-5-5":           "",
		"deepseek-v4.1-flash":         "",
		"qwen3-coder-next:cloud":      "",
		"mistral-small-latest":        "",
		"gpt-4o-audio-preview":        "",                          // "audio" is no kind word; declared modalities decide (TestListModelsKindFromOutputModalities)
		"vendor/stt-but-chat-no":      enum.ModelTypeTranscription, // a word of the id is enough
		"o4-mini-deep-research":       "",
		"text-moderation-latest":      "",
		"grok-4-fast-non-reasoning":   "",
		"gemini-2.5-flash-native-tts": enum.ModelTypeSpeech,
		"gpt-6-luna-decisions":        enum.ModelTypeDecision,
		"microsoft-decision-1":        enum.ModelTypeDecision,
		"pplx-decider-flash-v1.3":     enum.ModelTypeDecision,
		"solar-decide-flash":          enum.ModelTypeDecision,
		"heygen-decision-1-turbo":     enum.ModelTypeDecision,
		"lingdt-decision-fast-1.0":    enum.ModelTypeDecision,
		"decide":                      enum.ModelTypeDecision,
		"jev-1.14":                    "",
		"d1.2":                        "",
		"decisionmaker-chat":          "",
		"indecisive-7b":               "",
	} {
		if got := typeFromID(id); got != want {
			t.Errorf("typeFromID(%q) = %q, want %q", id, got, want)
		}
	}
	// An undeclared catalog entry takes the kind from its id; a declared one
	// does not.
	if got := (catalogEntry{ID: optional[string]{value: "text-embedding-3-large"}}).toCatalogModel().ModelType; got != enum.ModelTypeEmbedding {
		t.Errorf("undeclared embedding model typed %q", got)
	}
	if got := (catalogEntry{ID: optional[string]{value: "text-embedding-3-large"}, Type: optional[string]{value: "chat"}}).toCatalogModel().ModelType; got != enum.ModelTypeText {
		t.Errorf("a declared kind must win, got %q", got)
	}
}

// An OmniRoute-shaped aggregator answer used to void the whole catalog:
// capabilities.reasoning is a bool there where models.dev sends an
// object, and one undecodable field discarded all 2333 entries. The
// same entries spell effort tiers as effort_tiers, modalities at the
// top level (with a bare "pdf"), and a per-model wire pin as api_format.
func TestListModelsAggregatorShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []map[string]any{
			{
				"id": "auto/best-coding", "object": "model", "owned_by": "combo",
				"context_length": 1050000, "max_input_tokens": 1050000, "max_output_tokens": 1048576,
				"input_modalities":  []string{"text", "image", "pdf"},
				"output_modalities": []string{"text"},
				"type":              nil,
				"capabilities": map[string]any{
					"tool_calling": true, "reasoning": true, "thinking": true, "temperature": true,
				},
				"effort_tiers": []string{"low", "medium", "high", "xhigh", "max"},
				"pricing":      map[string]any{"prompt": "0.0000015", "completion": "0.0000075", "input": 1.5, "output": 7.5, "reasoning": 7.5},
			},
			{
				"id": "x/top-level-flag", "reasoning": true,
				"output_modalities": []string{"text"},
			},
			{
				"id": "cx/codex-auto-review", "api_format": "responses",
				"output_modalities": []string{"text"},
			},
		}})
	}))
	defer srv.Close()

	g := newProvider(t, srv.URL, enum.StyleCompletion)
	g.SetCredential(valueobject.NewAPIKeyCredential("k"))
	models, err := New(nil).ListModels(t.Context(), g, "k", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %+v", models)
	}
	m := models[0]
	if m.ContextWindow != 1_050_000 {
		t.Fatalf("context window = %d, want 1050000", m.ContextWindow)
	}
	if got := m.InputModalities; len(got) != 3 || got[0] != enum.ModalityText || got[1] != enum.ModalityImage || got[2] != enum.ModalityFile {
		t.Fatalf("input modalities = %+v", got)
	}
	if got := m.OutputModalities; len(got) != 1 || got[0] != enum.ModalityText {
		t.Fatalf("output modalities = %+v", got)
	}
	// An untyped entry is the chat kind — ServesChat accepts an empty type,
	// and a text-only output list does not stamp one.
	if m.ModelType != "" {
		t.Fatalf("model type = %q, want undeclared", m.ModelType)
	}
	if len(m.SupportedEfforts) != 5 || m.SupportedEfforts[0] != enum.EffortLow {
		t.Fatalf("efforts = %+v", m.SupportedEfforts)
	}
	if m.Pricing == nil || m.Pricing.InputPerM() != 1.5 || m.Pricing.OutputPerM() != 7.5 {
		t.Fatalf("pricing = %+v", m.Pricing)
	}
	if m.OutputLimit != 0 {
		t.Fatalf("output limit = %d, want 0 (max_output_tokens is the aggregator's, not a wire limit)", m.OutputLimit)
	}
	flag := models[1]
	if len(flag.SupportedEfforts) != 0 {
		t.Fatalf("a bare reasoning flag declares no tiers: %+v", flag.SupportedEfforts)
	}
	if models[2].Style != enum.StyleResponses {
		t.Fatalf("api_format must pin the wire style: %+v", models[2].Style)
	}
}

// catalogEfforts accepts the effort vocabularies catalogs spell and
// ignores every other shape instead of failing the decode that carries
// it: a bool, a string, a bare array, null — all contribute nothing.
func TestCatalogEfforts(t *testing.T) {
	for name, tc := range map[string]struct {
		raw  any
		want int
	}{
		"supported_efforts": {raw: map[string]any{"supported_efforts": []string{"high", "low"}}, want: 2},
		"effort":            {raw: map[string]any{"effort": []string{"medium"}}, want: 1},
		"true":              {raw: true},
		"false":             {raw: false},
		"string":            {raw: "high"},
		"null":              {raw: nil},
		"array":             {raw: []string{"low"}},
	} {
		b, err := json.Marshal(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		var e catalogEfforts
		if err := json.Unmarshal(b, &e); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(e) != tc.want {
			t.Errorf("%s: efforts = %v, want %d entries", name, e, tc.want)
		}
	}
	var e catalogEfforts
	if err := json.Unmarshal([]byte(`{"supported_efforts":["high","low"]}`), &e); err != nil {
		t.Fatal(err)
	}
	if len(e) != 2 || e[0] != "high" || e[1] != "low" {
		t.Fatalf("supported_efforts order lost: %v", e)
	}
}

// reroute sends every request to one test server, whatever host it names.
type reroute struct{ to *url.URL }

func (r reroute) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

// OpenRouter leaves every model that does not answer in text out of /models
// unless asked for all outputs, and names the kind of the rest as their
// output: "speech", "transcription", "embeddings", "decisions", "rerank".
func TestListModelsOpenRouterAsksForEveryOutput(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		entry := func(id string, in, out []string) map[string]any {
			return map[string]any{"id": id, "architecture": map[string]any{"input_modalities": in, "output_modalities": out}}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
			entry("openai/gpt-5", []string{"text"}, []string{"text"}),
			entry("recraft/recraft-v4.1-flash-v2:free", []string{"text"}, []string{"image"}),
			entry("heygen/heygen-voice-1-turbo:free", []string{"text"}, []string{"speech"}),
			entry("openai/whisper-1", []string{"audio"}, []string{"transcription"}),
			entry("cohere/embed-5-fast", []string{"text", "image"}, []string{"embeddings"}),
			entry("heygen/heygen-decision-1", []string{"text"}, []string{"decisions"}),
			entry("cohere/rerank-4", []string{"text"}, []string{"rerank"}),
			entry("heygen/heygen-video-1", []string{"text", "image"}, []string{"video"}),
		}})
	}))
	defer srv.Close()
	target, _ := url.Parse(srv.URL)
	c := New(&http.Client{Transport: reroute{target}})

	models, err := c.ListModels(t.Context(), newProvider(t, "https://openrouter.ai/api/v1", enum.StyleCompletion), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if query != "output_modalities=all" {
		t.Fatalf("query = %q, want output_modalities=all", query)
	}
	want := map[string]enum.ModelType{
		"openai/gpt-5": "", "recraft/recraft-v4.1-flash-v2:free": enum.ModelTypeImage,
		"heygen/heygen-voice-1-turbo:free": enum.ModelTypeSpeech, "openai/whisper-1": enum.ModelTypeTranscription,
		"cohere/embed-5-fast": enum.ModelTypeEmbedding, "heygen/heygen-decision-1": enum.ModelTypeDecision,
		"cohere/rerank-4": enum.ModelTypeRerank, "heygen/heygen-video-1": enum.ModelTypeVideo,
	}
	if len(models) != len(want) {
		t.Fatalf("models = %+v", models)
	}
	for _, m := range models {
		if m.ModelType != want[m.ID] {
			t.Errorf("%s type = %q, want %q", m.ID, m.ModelType, want[m.ID])
		}
	}

	// Another provider is not asked for what only OpenRouter understands.
	query = "unset"
	if _, err := New(nil).ListModels(t.Context(), newProvider(t, srv.URL, enum.StyleCompletion), "", ""); err != nil {
		t.Fatal(err)
	}
	if query != "" {
		t.Fatalf("a provider that is not OpenRouter was sent %q", query)
	}
}

// An OpenAI provider offers its service tiers in the upstream layer without
// asking the network, whatever shape the model id has.
func TestListUpstreamsOffersOpenAIServiceTiers(t *testing.T) {
	g := newProvider(t, "https://api.openai.com/v1", enum.StyleResponses)
	got, err := New(nil).ListUpstreams(t.Context(), g, "k", "gpt-6.1-sol")
	if err != nil {
		t.Fatal(err)
	}
	var slugs []string
	for _, u := range got {
		slugs = append(slugs, u.Slug)
	}
	if want := "default,flex,priority,ultrafast"; strings.Join(slugs, ",") != want {
		t.Fatalf("tiers = %v, want %s", slugs, want)
	}
}

// mustEntry decodes one catalog entry the way ListModels does.
func mustEntry(t *testing.T, raw string) catalogEntry {
	t.Helper()
	var e catalogEntry
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

// Kilo sends alias_target as a bare string on some models, Pollinations
// sends capabilities as an array, and Requesty sends pricing as an array.
// Each odd field reads as undeclared and the model still imports — one
// foreign shape never costs the rest of the list.
func TestListModelsToleratesForeignFieldShapes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": []any{
				map[string]any{"id": "kilo/model", "alias_target": "google/gemini-helium"},
				map[string]any{"id": "polli/model", "capabilities": []string{"tool_calling", "reasoning"}},
				map[string]any{"id": "req/model", "pricing": []any{0.1, 0.2}},
				map[string]any{"id": "plain/model"},
			},
		})
	}))
	defer srv.Close()

	models, err := New(nil).ListModels(t.Context(), newProvider(t, srv.URL, enum.StyleCompletion), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 4 {
		t.Fatalf("models = %+v", models)
	}
	if models[0].AliasOf != "google/gemini-helium" {
		t.Fatalf("string alias_target lost: %+v", models[0])
	}
	if models[2].Pricing != nil {
		t.Fatal("an array pricing must read as unknown, never as a card")
	}
}

// Every optional field of an entry tolerates a foreign shape: each reads
// as undeclared while the id still imports the model.
func TestCatalogEntryForeignShapesReadAsUndeclared(t *testing.T) {
	e := mustEntry(t, `{
		"id": "m/x", "name": 5, "display_name": [], "canonical_slug": true,
		"context_length": "big", "top_provider": [], "architecture": "x",
		"input_modalities": {}, "output_modalities": 7, "endpoints": "y",
		"supported_endpoints": 0, "effort_tiers": {"a": 1}, "pricing": [],
		"type": [], "canonical_id": 1.5, "recommended_api": false,
		"api_format": {}, "modalities": [], "limit": "z",
		"capabilities": 5, "metadata": "t", "category": [],
		"model_spec": {"name": 1}
	}`)
	zero := func(name string, got, want any) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s = %v, want undeclared", name, got)
		}
	}
	zero("Name", e.Name.value, "")
	zero("DisplayName", e.DisplayName.value, "")
	zero("CanonicalSlug", e.CanonicalSlug.value, "")
	zero("ContextLength", e.ContextLength.value, 0)
	zero("TopProvider", e.TopProvider.value.MaxCompletionTokens, 0)
	zero("Architecture", len(e.Architecture.value.InputModalities)+len(e.Architecture.value.OutputModalities), 0)
	zero("InputModalities", len(e.InputModalities.value), 0)
	zero("OutputModalities", len(e.OutputModalities.value), 0)
	zero("Endpoints", len(e.Endpoints.value), 0)
	zero("SupportedEndpoints", len(e.SupportedEndpoints.value), 0)
	zero("EffortTiers", len(e.EffortTiers.value), 0)
	zero("Pricing", e.Pricing.value, map[string]json.RawMessage(nil))
	zero("Type", e.Type.value, "")
	zero("CanonicalID", e.CanonicalID.value, "")
	zero("RecommendedAPI", e.RecommendedAPI.value, "")
	zero("APIFormat", e.APIFormat.value, "")
	zero("Modalities", len(e.Modalities.value.Input)+len(e.Modalities.value.Output), 0)
	zero("Limit", e.Limit.value.Context+e.Limit.value.Output, 0)
	zero("Capabilities", len(e.Capabilities.value.Reasoning), 0)
	zero("Metadata", len(e.Metadata.value.Tags.value), 0)
	zero("Category", e.Category.value, "")
	zero("ModelSpec", e.ModelSpec.value.Name, "")

	m := e.toCatalogModel()
	if m.ID != "m/x" || m.Name != "" || m.Pricing != nil {
		t.Fatalf("the entry must still import with every odd field undeclared: %+v", m)
	}
}

// A list element that is not an object, and an entry without a usable id,
// are skipped; the rest of the list still imports.
func TestListModelsSkipsUnreadableEntries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": []any{
				42, "text", map[string]any{"id": 7}, map[string]any{},
				map[string]any{"id": "good/model", "name": "Good"},
			},
		})
	}))
	defer srv.Close()
	models, err := New(nil).ListModels(t.Context(), newProvider(t, srv.URL, enum.StyleCompletion), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "good/model" {
		t.Fatalf("models = %+v", models)
	}
}

// An answer without a data array still fails, and a data value that is
// not an array fails the decode — tolerant fields never weaken that.
func TestListModelsRequiresTheDataArray(t *testing.T) {
	for name, body := range map[string]string{
		"missing":      `{"object":"list"}`,
		"not an array": `{"data":"nope"}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		_, err := New(nil).ListModels(t.Context(), newProvider(t, srv.URL, enum.StyleCompletion), "", "")
		srv.Close()
		if err == nil {
			t.Fatalf("%s: want an error", name)
		}
	}
}

// The kind an entry states — type word, declared output modalities,
// endpoints, tags — decides before the name guess, and a stated chat
// surface or tag is never guessed otherwise.
func TestCatalogModelTypeFromStatedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want enum.ModelType
	}{
		{"deepinfra image-gen tag", `{"id":"deepinfra/x","metadata":{"tags":["image-gen"]}}`, enum.ModelTypeImage},
		{"deepinfra chat tag beats whisper id", `{"id":"deepinfra/whisper-large","metadata":{"tags":["chat"]}}`, ""},
		{"deepinfra chat tag beats flux id", `{"id":"black-forest-labs/flux-schnell","metadata":{"tags":["chat"]}}`, ""},
		{"embed tag", `{"id":"a/b","metadata":{"tags":["embed"]}}`, enum.ModelTypeEmbedding},
		{"video-gen tag", `{"id":"a/b","metadata":{"tags":["video-gen"]}}`, enum.ModelTypeVideo},
		{"tts tag", `{"id":"a/b","metadata":{"tags":["tts"]}}`, enum.ModelTypeSpeech},
		{"stt tag", `{"id":"a/b","metadata":{"tags":["stt"]}}`, enum.ModelTypeTranscription},
		{"rerank tag", `{"id":"a/b","metadata":{"tags":["rerank"]}}`, enum.ModelTypeRerank},
		{"reranker tag", `{"id":"a/b","metadata":{"tags":["reranker"]}}`, enum.ModelTypeRerank},
		{"electronhub image endpoint", `{"id":"x/y","supported_endpoints":["/v1/images/generations"]}`, enum.ModelTypeImage},
		{"electronhub chat endpoints", `{"id":"x/y","endpoints":["/v1/chat/completions","/v1/responses"]}`, ""},
		{"endpoint beats name", `{"id":"vendor/whisper-1","endpoints":["/v1/images/generations"]}`, enum.ModelTypeImage},
		{"vercel reranking", `{"id":"x/y","type":"reranking"}`, enum.ModelTypeRerank},
		{"vercel reranker", `{"id":"x/y","type":"reranker"}`, enum.ModelTypeRerank},
		{"vercel evaluation", `{"id":"x/y","type":"evaluation"}`, enum.ModelTypeDecision},
		{"vercel asr", `{"id":"x/y","type":"asr"}`, enum.ModelTypeTranscription},
		{"vercel language with image output", `{"id":"x/y","type":"language","architecture":{"output_modalities":["image"]}}`, enum.ModelTypeImage},
		{"aimlapi image-generations", `{"id":"x/y","type":"openai/image-generations"}`, enum.ModelTypeImage},
		{"aimlapi embeddings", `{"id":"x/y","type":"openai/embeddings"}`, enum.ModelTypeEmbedding},
		{"internal decisions", `{"id":"x/y","type":"internal/decisions"}`, enum.ModelTypeDecision},
		{"internal audio", `{"id":"x/y","type":"internal/audio-generations/submit"}`, enum.ModelTypeAudio},
		{"nothing stated uses the name", `{"id":"openai/text-embedding-3-small"}`, enum.ModelTypeEmbedding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mustEntry(t, tc.raw).toCatalogModel().ModelType; got != tc.want {
				t.Fatalf("ModelType = %q, want %q", got, tc.want)
			}
		})
	}
}

// modelListFixture answers the per-host list shapes the table requests.
func modelListFixture(t *testing.T, hits *[]string) *httptest.Server {
	t.Helper()
	entry := func(m map[string]any) map[string]any { return m }
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("type") + "|" + r.URL.Query().Get("output_modalities")
		*hits = append(*hits, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
		var data []any
		switch {
		case strings.HasSuffix(r.URL.Path, "/images/models"):
			data = []any{entry(map[string]any{"id": "vendor/image-1", "name": "Image One"})}
		case strings.HasSuffix(r.URL.Path, "/embedding-models"):
			data = []any{entry(map[string]any{"id": "vendor/embed-1", "name": "Embed One"})}
		case strings.HasSuffix(r.URL.Path, "/rerank-models"):
			data = []any{entry(map[string]any{"id": "vendor/rerank-1", "name": "Rerank One"})}
		case strings.HasSuffix(r.URL.Path, "/audio-models"):
			data = []any{
				entry(map[string]any{"id": "vendor/tts-1", "category": "audio_tts",
					"architecture": map[string]any{"input_modalities": []string{"text"}, "output_modalities": []string{"audio"}}}),
				entry(map[string]any{"id": "vendor/tts-audio-in", "category": "audio_tts",
					"architecture": map[string]any{"input_modalities": []string{"text", "audio"}}}),
				entry(map[string]any{"id": "vendor/music-1", "category": "audio_music"}),
				entry(map[string]any{"id": "vendor/stt-1", "category": "audio_stt"}),
			}
		case strings.HasSuffix(r.URL.Path, "/models") && r.URL.Query().Get("output_modalities") == "transcription":
			data = []any{entry(map[string]any{"id": "vendor/stt-sync-1", "name": "STT Sync"})}
		case strings.HasSuffix(r.URL.Path, "/models"):
			data = []any{entry(map[string]any{"id": "vendor/chat-1", "name": "Chat One"})}
		default:
			w.WriteHeader(404)
			return
		}
		_ = q
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
}

// NanoGPT keeps its media kinds in separate lists; every one is read, in
// order, and a kind the list declares wins over the entry.
func TestListModelsNanoGPTReadsEveryList(t *testing.T) {
	var hits []string
	srv := modelListFixture(t, &hits)
	defer srv.Close()
	target, _ := url.Parse(srv.URL)

	models, err := New(&http.Client{Transport: reroute{target}}).ListModels(
		t.Context(), newProvider(t, "https://nano-gpt.com/api/v1", enum.StyleCompletion), "", "")
	if err != nil {
		t.Fatal(err)
	}
	wantHits := []string{
		"/api/v1/models?detailed=true",
		"/api/v1/images/models?",
		"/api/v1/embedding-models?",
		"/api/v1/rerank-models?",
		"/api/v1/audio-models?",
		"/api/v1/models?detailed=true&output_modalities=transcription",
	}
	if strings.Join(hits, "\n") != strings.Join(wantHits, "\n") {
		t.Fatalf("requests = %v, want %v", hits, wantHits)
	}
	kinds := map[string]enum.ModelType{}
	for _, m := range models {
		kinds[m.ID] = m.ModelType
	}
	want := map[string]enum.ModelType{
		"vendor/chat-1":     "",
		"vendor/image-1":    enum.ModelTypeImage,
		"vendor/embed-1":    enum.ModelTypeEmbedding,
		"vendor/rerank-1":   enum.ModelTypeRerank,
		"vendor/tts-1":      enum.ModelTypeSpeech,
		"vendor/stt-sync-1": enum.ModelTypeTranscription,
	}
	for id, kind := range want {
		if kinds[id] != kind {
			t.Errorf("%s type = %q, want %q", id, kinds[id], kind)
		}
	}
	for _, dropped := range []string{"vendor/tts-audio-in", "vendor/music-1", "vendor/stt-1"} {
		if _, ok := kinds[dropped]; ok {
			t.Errorf("%s must be dropped", dropped)
		}
	}

	// api.nano-gpt.com is the same provider.
	hits = nil
	if _, err := New(&http.Client{Transport: reroute{target}}).ListModels(
		t.Context(), newProvider(t, "https://api.nano-gpt.com/v1", enum.StyleCompletion), "", ""); err != nil {
		t.Fatal(err)
	}
	if len(hits) != len(wantHits) {
		t.Fatalf("api host requests = %v", hits)
	}
}

// A failing extra list fails the whole import: the merge prunes models
// missing from the catalog, so a partial list would delete them.
func TestListModelsNanoGPTFailingListFailsAll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/images/models") {
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "vendor/chat-1"}}})
	}))
	defer srv.Close()
	target, _ := url.Parse(srv.URL)
	models, err := New(&http.Client{Transport: reroute{target}}).ListModels(
		t.Context(), newProvider(t, "https://nano-gpt.com/api/v1", enum.StyleCompletion), "", "")
	if err == nil || models != nil {
		t.Fatalf("models=%v err=%v, want an error and no models", models, err)
	}
}

// Venice and PPQ keep their media models behind type=all; only the kinds
// an adapter here can run are imported.
func TestListModelsVeniceAndPPQKeepRunnableKinds(t *testing.T) {
	veniceEntry := func(id, typ string) map[string]any {
		return map[string]any{"id": id, "type": typ,
			"model_spec": map[string]any{"name": "Spec " + id, "maxCompletionTokens": 777}}
	}
	for _, tc := range []struct {
		name    string
		host    string
		entries []map[string]any
		want    map[string]enum.ModelType
	}{
		{
			name: "venice", host: "https://api.venice.ai/api/v1",
			entries: []map[string]any{
				veniceEntry("venice/chat-1", "text"), veniceEntry("venice/image-1", "image"),
				veniceEntry("venice/embed-1", "embedding"), veniceEntry("venice/tts-1", "tts"),
				veniceEntry("venice/asr-1", "asr"), veniceEntry("venice/dec-1", "decision"),
				veniceEntry("venice/video-1", "video"), veniceEntry("venice/music-1", "music"),
				veniceEntry("venice/inpaint-1", "inpaint"), veniceEntry("venice/upscale-1", "upscale"),
			},
			want: map[string]enum.ModelType{
				"venice/chat-1": enum.ModelTypeText, "venice/image-1": enum.ModelTypeImage,
				"venice/embed-1": enum.ModelTypeEmbedding, "venice/tts-1": enum.ModelTypeSpeech,
				"venice/asr-1": enum.ModelTypeTranscription, "venice/dec-1": enum.ModelTypeDecision,
			},
		},
		{
			name: "ppq", host: "https://api.ppq.ai/v1",
			entries: []map[string]any{
				{"id": "ppq/chat-1", "type": "chat"}, {"id": "ppq/image-1", "type": "image"},
				{"id": "ppq/embed-1", "type": "embedding"}, {"id": "ppq/dec-1", "type": "decision"},
				{"id": "ppq/video-1", "type": "video"}, {"id": "ppq/audio-1", "type": "audio"},
			},
			want: map[string]enum.ModelType{
				"ppq/chat-1": enum.ModelTypeText, "ppq/image-1": enum.ModelTypeImage, "ppq/embed-1": enum.ModelTypeEmbedding,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var query string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query = r.URL.RawQuery
				json.NewEncoder(w).Encode(map[string]any{"data": tc.entries})
			}))
			defer srv.Close()
			target, _ := url.Parse(srv.URL)
			models, err := New(&http.Client{Transport: reroute{target}}).ListModels(
				t.Context(), newProvider(t, tc.host, enum.StyleCompletion), "", "")
			if err != nil {
				t.Fatal(err)
			}
			if query != "type=all" {
				t.Fatalf("query = %q, want type=all", query)
			}
			if len(models) != len(tc.want) {
				t.Fatalf("models = %+v", models)
			}
			for _, m := range models {
				if m.ModelType != tc.want[m.ID] {
					t.Errorf("%s type = %q, want %q", m.ID, m.ModelType, tc.want[m.ID])
				}
				if tc.name == "venice" && (m.Name != "Spec "+m.ID || m.OutputLimit != 777) {
					t.Errorf("%s model_spec not applied: name=%q limit=%d", m.ID, m.Name, m.OutputLimit)
				}
			}
		})
	}
}

// A host the table does not name — and lookalikes of the named ones — is
// asked for /models only, with no extra query.
func TestListModelsUnknownHostsRequestOnlyModels(t *testing.T) {
	for _, endpoint := range []string{
		"https://models.example.com/v1",
		"https://nano-gpt.com.evil.com/api/v1",
		"https://notnano-gpt.com/api/v1",
		"https://api.venice.ai.evil.com/api/v1",
	} {
		var hits []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits = append(hits, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
			json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "m/1"}}})
		}))
		target, _ := url.Parse(srv.URL)
		if _, err := New(&http.Client{Transport: reroute{target}}).ListModels(
			t.Context(), newProvider(t, endpoint, enum.StyleCompletion), "", ""); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		want := "/v1/models?"
		if strings.Contains(endpoint, "nano-gpt.com/api") || strings.Contains(endpoint, "evil.com/api") {
			want = "/api/v1/models?"
		}
		if len(hits) != 1 || hits[0] != want {
			t.Errorf("%s requests = %v, want only %s", endpoint, hits, want)
		}
	}
}

// Mistral states what a model does in capabilities flags, Kimi in
// supports_*_in, and both feed the same evidence order: endpoints, then
// flags, then tags, then the name.
func TestCatalogModelTypeFromProviderFlags(t *testing.T) {
	for _, tc := range []struct {
		name      string
		raw       string
		want      enum.ModelType
		wantInput []enum.Modality
	}{
		{"mistral chat, vision off", `{"id":"mistral/magistral","capabilities":{"completion_chat":true,"vision":false}}`, "", []enum.Modality{enum.ModalityText}},
		{"mistral chat, vision on", `{"id":"mistral/magistral","capabilities":{"completion_chat":true,"vision":true}}`, "", []enum.Modality{enum.ModalityText, enum.ModalityImage}},
		{"mistral chat, vision and audio", `{"id":"mistral/magistral","capabilities":{"completion_chat":true,"vision":true,"audio":true}}`, "", []enum.Modality{enum.ModalityText, enum.ModalityImage, enum.ModalityAudio}},
		{"voxtral tts", `{"id":"mistral/voxtral-mini-tts","capabilities":{"completion_chat":false,"audio_speech":true}}`, enum.ModelTypeSpeech, nil},
		{"voxtral transcribe", `{"id":"mistral/voxtral-mini-transcribe","capabilities":{"audio_transcription":true}}`, enum.ModelTypeTranscription, nil},
		{"mistral embed", `{"id":"mistral/mistral-embed","capabilities":{"embedding":true}}`, enum.ModelTypeEmbedding, nil},
		{"a string flag disturbs nothing", `{"id":"a/b","capabilities":{"completion_chat":"yes","audio_speech":true}}`, enum.ModelTypeSpeech, nil},
		{"flags lose to a stated endpoint", `{"id":"a/b","endpoints":["/v1/images/generations"],"capabilities":{"audio_speech":true}}`, enum.ModelTypeImage, nil},
		{"flags lose to nothing but beat tags", `{"id":"a/b","metadata":{"tags":["image-gen"]},"capabilities":{"completion_chat":true}}`, "", nil},
		{"kimi image in", `{"id":"kimi/k2","supports_image_in":true,"supports_video_in":false}`, "", []enum.Modality{enum.ModalityText, enum.ModalityImage}},
		{"kimi video in", `{"id":"kimi/k3","supports_image_in":false,"supports_video_in":true}`, "", []enum.Modality{enum.ModalityText, enum.ModalityVideo}},
		{"kimi flags both off", `{"id":"kimi/k4","supports_image_in":false,"supports_video_in":false}`, "", []enum.Modality{enum.ModalityText}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := mustEntry(t, tc.raw).toCatalogModel()
			if m.ModelType != tc.want {
				t.Errorf("ModelType = %q, want %q", m.ModelType, tc.want)
			}
			if tc.wantInput != nil && !slices.Equal(m.InputModalities, tc.wantInput) {
				t.Errorf("InputModalities = %v, want %v", m.InputModalities, tc.wantInput)
			}
		})
	}
}

// max_context_length is Mistral's name for the context window.
func TestCatalogModelMaxContextLength(t *testing.T) {
	m := mustEntry(t, `{"id":"mistral/x","max_context_length":32768,"context_length":100}`).toCatalogModel()
	if m.ContextWindow != 100 {
		t.Fatalf("context_length still wins: %d", m.ContextWindow)
	}
	m = mustEntry(t, `{"id":"mistral/x","max_context_length":32768}`).toCatalogModel()
	if m.ContextWindow != 32768 {
		t.Fatalf("ContextWindow = %d, want 32768", m.ContextWindow)
	}
}

// Names mark the kind only where the list states nothing.
func TestTypeFromIDNewWords(t *testing.T) {
	for id, want := range map[string]enum.ModelType{
		"glm-image":            enum.ModelTypeImage,
		"muse-image-2.0":       enum.ModelTypeImage,
		"MiniMax-H3-Image":     enum.ModelTypeImage,
		"doubao-seedream-5-0":  enum.ModelTypeImage,
		"muse-video-2.0":       enum.ModelTypeVideo,
		"cogvideox-3":          enum.ModelTypeVideo,
		"kling-image-to-video": enum.ModelTypeVideo,
		"glm-asr-2512":         enum.ModelTypeTranscription,
		"gpt-5.6":              "",
		"imagine-chat":         "",
		"glm-5.2":              "",
	} {
		if got := mustEntry(t, `{"id":"`+id+`"}`).toCatalogModel().ModelType; got != want {
			t.Errorf("%s = %q, want %q", id, got, want)
		}
	}
}

// A top-level tags array speaks the same vocabulary as metadata.tags —
// read only when metadata.tags is absent — with the same chat rule and
// the same tolerance for foreign shapes.
func TestCatalogTopLevelTags(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want enum.ModelType
	}{
		{"top-level embed", `{"id":"a/b","tags":["embed"]}`, enum.ModelTypeEmbedding},
		{"top-level rerank", `{"id":"a/b","tags":["rerank"]}`, enum.ModelTypeRerank},
		{"metadata tags win", `{"id":"a/b","metadata":{"tags":["video-gen"]},"tags":["embed"]}`, enum.ModelTypeVideo},
		{"metadata chat wins over top embed", `{"id":"a/b","metadata":{"tags":["chat"]},"tags":["embed"]}`, ""},
		{"top-level chat beats embedding id", `{"id":"openai/text-embedding-3-small","tags":["chat"]}`, ""},
		{"string-shaped tags undeclared", `{"id":"a/b","tags":"embed"}`, ""},
		{"object-shaped tags undeclared", `{"id":"a/b","tags":{"kind":"embed"}}`, ""},
		{"unknown tag", `{"id":"a/b","tags":["frobnicate"]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mustEntry(t, tc.raw).toCatalogModel().ModelType; got != tc.want {
				t.Fatalf("ModelType = %q, want %q", got, tc.want)
			}
		})
	}
}
