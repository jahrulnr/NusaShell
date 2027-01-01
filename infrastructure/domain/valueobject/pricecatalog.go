package valueobject

import (
	"regexp"
	"strings"
)

// PriceCatalog is a public price list keyed by bare model name. It prices a
// model whose own provider publishes no rate card: the same model usually
// appears on the list under another vendor prefix.
type PriceCatalog struct {
	byName map[string]Pricing
	// byLooseName holds the same cards under localName, for the spellings
	// local runtimes use.
	byLooseName map[string]Pricing
}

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
	return strings.ReplaceAll(strings.ToLower(contextSuffix.ReplaceAllString(id, "")), ".", "-")
}

// contextSuffix is the window an agent appends to a model id,
// "claude-opus-5[1m]"; the price is the model's.
var contextSuffix = regexp.MustCompile(`\[[0-9a-zA-Z]+\]$`)

// fileMarkers are the name tokens of a local copy that say how it was packed
// or tuned for chat, not which model it is.
var fileMarkers = map[string]bool{
	"gguf": true, "ggml": true, "gptq": true, "awq": true, "mlx": true, "exl2": true, "safetensors": true,
	"bf16": true, "fp16": true, "f16": true, "f32": true, "fp8": true, "int4": true, "int8": true, "4bit": true, "8bit": true,
	"qat": true, "imatrix": true, "latest": true, "instruct": true, "it": true, "chat": true,
	"meta": true, // the maker in "Meta-Llama-3.1-8B", which lists leave out
}

// quantTag is a llama.cpp quantization, "q4_k_m", "iq4_xs", "ud-q5_k_xl".
var quantTag = regexp.MustCompile(`[-_:.](ud[-_])?i?q[0-9]+([-_][0-9a-z]{1,3})*$`)

// nameToken is one run of letters or digits.
var nameToken = regexp.MustCompile(`[a-z]+|[0-9]+`)

// localName spells a model name the way local runtimes and public lists can
// agree on: no packaging, and one separator between every word and number,
// so Ollama's "llama3.1:8b", a "Llama-3.1-8B-Instruct-Q4_K_M.gguf" file, and
// the list's "llama-3.1-8b-instruct" are one name. A size or edition stays,
// so "gemma4:e2b" never becomes "gemma4".
func localName(id string) string {
	if i := strings.LastIndexAny(id, `/\\`); i >= 0 {
		id = id[i+1:]
	}
	id = strings.ToLower(id)
	id = strings.TrimSuffix(id, ".gguf")
	id = quantTag.ReplaceAllString(id, "")
	var words []string
	for _, tok := range strings.FieldsFunc(id, func(r rune) bool { return strings.ContainsRune("-_:. @", r) }) {
		if !fileMarkers[tok] {
			words = append(words, nameToken.FindAllString(tok, -1)...)
		}
	}
	return strings.Join(words, "-")
}

// NewPriceCatalog indexes a price list given as full model id -> rate card.
func NewPriceCatalog(prices map[string]Pricing) PriceCatalog {
	c := PriceCatalog{byName: map[string]Pricing{}, byLooseName: map[string]Pricing{}}
	conflicted, looseConflicted := map[string]bool{}, map[string]bool{}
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
		addPrice(c.byName, conflicted, priceKey(id), normalized)
		addPrice(c.byLooseName, looseConflicted, localName(id), normalized)
	}
	return c
}

// addPrice files a card under a name. Two cards at different prices leave the
// name ambiguous: it stays unmatched, whatever a third id says.
func addPrice(names map[string]Pricing, conflicted map[string]bool, name string, card Pricing) {
	if name == "" || conflicted[name] {
		return
	}
	prev, ok := names[name]
	if ok && (prev.InputPerM() != card.InputPerM() || prev.OutputPerM() != card.OutputPerM() ||
		prev.CacheReadPerM() != card.CacheReadPerM() || prev.CacheWritePerM() != card.CacheWritePerM()) {
		delete(names, name)
		conflicted[name] = true
		return
	}
	if !ok {
		names[name] = card
	}
}

// Estimate answers the rate card for a model id as another provider, an
// agent, or a local runtime spells it.
func (c PriceCatalog) Estimate(modelID string) (Pricing, bool) {
	key := priceKey(modelID)
	if key == "" {
		return Pricing{}, false
	}
	if p, ok := c.byName[key]; ok {
		return p, true
	}
	if p, ok := c.byName[modelDate.ReplaceAllString(key, "")]; ok {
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
	p, ok := c.byLooseName[localName(modelID)]
	return p, ok
}
