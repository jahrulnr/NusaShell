package valueobject

import "testing"

func priceCard(in, out, cr, cw float64) Pricing {
	p, err := NewPricing(in, out, cr, cw, false)
	if err != nil {
		panic(err)
	}
	return p
}

// testCatalog is the price list the estimate tests run against: one card
// per vendor spelling, aliases, router entries, variants, and a free row.
func testCatalog(t *testing.T) PriceCatalog {
	t.Helper()
	return NewPriceCatalog(map[string]Pricing{
		"deepseek/deepseek-v4.1-flash": priceCard(0.10, 0.40, 0.02, 0.10),
		"openai/gpt-6-luna":            priceCard(1.0, 4.0, 0.10, 1.25),
		"openai/gpt-6-luna:batch":      priceCard(0.5, 2.0, 0.05, 0.60),
		"z-ai/glm-5.3-flash":           priceCard(0.06, 0.20, 0, 0),
		"z-ai/glm-5.3":                 priceCard(0.30, 1.10, 0.03, 0),
		"google/gemini-4-hydrogen":     priceCard(0.80, 3.20, 0.08, 0.80),
		"qwen/qwen3.7-max":             priceCard(0.50, 2.00, 0.05, 0.50),
		"anthropic/claude-haiku-5.5":   priceCard(0.80, 4.00, 0.08, 1.00),
		"openrouter/auto":              priceCard(9.9, 9.9, 9.9, 9.9),
		"~openai/gpt-luna-latest":      priceCard(7.7, 7.7, 7.7, 7.7),
		"free-model/m0":                priceCard(0, 0, 0, 0),
		"vendor-a/shared-name":         priceCard(1, 2, 0, 0),
		"vendor-b/shared-name":         priceCard(3, 4, 0, 0),
		"vendor-c/shared-name":         priceCard(5, 6, 0, 0),
		"same-a/twin-model":            priceCard(2, 4, 0.2, 0.4),
		"same-b/twin-model":            priceCard(2, 4, 0.2, 0.4),
	})
}

func TestPriceCatalogEstimate(t *testing.T) {
	c := testCatalog(t)
	cases := []struct {
		model string
		want  Pricing
		ok    bool
	}{
		{"deepseek/deepseek-v4.1-flash", priceCard(0.10, 0.40, 0.02, 0.10), true},
		{"deepseek-v4.1-flash", priceCard(0.10, 0.40, 0.02, 0.10), true},
		{"deepseek/deepseek-v4.1-flash-free", priceCard(0.10, 0.40, 0.02, 0.10), true},
		// The batch variant is skipped at index time, so the full price wins.
		{"a/b/gpt-6-luna", priceCard(1.0, 4.0, 0.10, 1.25), true},
		{"zhipu/glm-5.3-flash", priceCard(0.06, 0.20, 0.06, 0.06), true},
		{"glm-5-3-max", priceCard(0.30, 1.10, 0.03, 0.30), true},
		{"gemini-4-hydrogen-high", priceCard(0.80, 3.20, 0.08, 0.80), true},
		{"gemini-4-hydrogen-free-high", priceCard(0.80, 3.20, 0.08, 0.80), true},
		{"gemini-4-high-hydrogen", priceCard(0.80, 3.20, 0.08, 0.80), true},
		// The exact name wins over stripping its own "-max" marker.
		{"qwen3.7-max", priceCard(0.50, 2.00, 0.05, 0.50), true},
		{"claude-haiku-5-5-medium", priceCard(0.80, 4.00, 0.08, 1.00), true},
		{"", Pricing{}, false},
		{"auto", Pricing{}, false},
		{"free", Pricing{}, false},
		{"gemma4:e2b", Pricing{}, false},
		{"swe-2-flash-medium", Pricing{}, false},
		{"gpt-luna-latest", Pricing{}, false},
		// Two vendors spell one name at different prices: never a match.
		{"shared-name", Pricing{}, false},
		// Same rates from two vendors: the name still resolves.
		{"twin-model", priceCard(2, 4, 0.2, 0.4), true},
	}
	for _, tc := range cases {
		got, ok := c.Estimate(tc.model)
		if ok != tc.ok {
			t.Fatalf("Estimate(%q) ok = %v, want %v", tc.model, ok, tc.ok)
		}
		if !ok {
			continue
		}
		for _, pair := range [][2]float64{
			{got.InputPerM(), tc.want.InputPerM()},
			{got.OutputPerM(), tc.want.OutputPerM()},
			{got.CacheReadPerM(), tc.want.CacheReadPerM()},
			{got.CacheWritePerM(), tc.want.CacheWritePerM()},
		} {
			if pair[0] != pair[1] {
				t.Fatalf("Estimate(%q) rate = %v, want %v", tc.model, got, tc.want)
			}
		}
	}
}

// A card with no cache rates prices cache tokens at the input rate.
func TestPriceCatalogCacheFallback(t *testing.T) {
	c := NewPriceCatalog(map[string]Pricing{
		"a/model": priceCard(1, 2, 0, 0),
	})
	p, ok := c.Estimate("model")
	if !ok {
		t.Fatal("Estimate found no card")
	}
	if p.CacheReadPerM() != 1 || p.CacheWritePerM() != 1 {
		t.Fatalf("cache rates = %v/%v, want input rate 1", p.CacheReadPerM(), p.CacheWritePerM())
	}
}

// The same key reached through different iteration orders must answer the
// same: conflicting names stay out, agreeing names stay in.
func TestPriceCatalogConflictIsOrderIndependent(t *testing.T) {
	forward := NewPriceCatalog(map[string]Pricing{
		"v1/name": priceCard(1, 1, 0, 0),
		"v2/name": priceCard(2, 2, 0, 0),
		"v3/name": priceCard(3, 3, 0, 0),
	})
	if _, ok := forward.Estimate("name"); ok {
		t.Fatal("conflicting name resolved")
	}
	agree := NewPriceCatalog(map[string]Pricing{
		"v1/name": priceCard(1, 1, 0, 0),
		"v2/name": priceCard(1, 1, 0, 0),
		"v3/name": priceCard(9, 9, 0, 0),
	})
	if _, ok := agree.Estimate("name"); ok {
		t.Fatal("a later conflict let the name resolve")
	}
}

// A local runtime names a copy of a public model its own way: an Ollama tag,
// a quantized GGUF file, a path. It is priced as the public model when the
// size and edition agree, and never as another size.
func TestPriceCatalogMatchesLocalNames(t *testing.T) {
	c := NewPriceCatalog(map[string]Pricing{
		"meta-llama/llama-3.1-8b-instruct": priceCard(0.02, 0.03, 0, 0),
		"qwen/qwen3-8b":                    priceCard(0.05, 0.40, 0, 0),
		"qwen/qwen2.5-coder-7b-instruct":   priceCard(0.03, 0.09, 0, 0),
		"google/gemma-3-27b-it":            priceCard(0.08, 0.16, 0, 0),
		"openai/gpt-oss-20b":               priceCard(0.03, 0.14, 0, 0),
		"anthropic/claude-opus-5":          priceCard(5, 25, 0.5, 6.25),
	})
	for model, want := range map[string]float64{
		"llama3.1:8b":                               0.02,
		"llama3.1:8b-instruct-q4_K_M":               0.02,
		"Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf":    0.02,
		"/models/Llama-3.1-8B-Instruct-IQ4_XS.gguf": 0.02,
		"qwen3:8b":               0.05,
		"unsloth/Qwen3-8B-GGUF":  0.05,
		"qwen3:latest":           0, // no size: nobody can say which
		"qwen3:14b":              0,
		"qwen2.5-coder:7b":       0.03,
		"gemma3:27b-it-qat":      0.08,
		"gpt-oss:20b":            0.03,
		"claude-opus-5[1m]":      5,
		"claude-opus-5-20260301": 5,
		"claude-opus-4-8":        0,
		"Qwen2.5-Coder-7B-Instruct-UD-Q5_K_XL.gguf": 0.03,
		"qwen3-8b-4bit":                     0.05,
		"C:\\models\\gpt-oss-20b-Q8_0.gguf": 0.03,
	} {
		got, ok := c.Estimate(model)
		if ok != (want > 0) || got.InputPerM() != want {
			t.Errorf("Estimate(%q) = %v, %v; want input rate %v", model, got.InputPerM(), ok, want)
		}
	}
}
