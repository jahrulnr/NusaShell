package service

import (
	"context"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// CatalogModel is one entry a provider advertises, carrying the metadata
// the provider declares for it. Zero values mean "the provider did not
// say" — merge logic fills unknown fields, it never clears set ones.
type CatalogModel struct {
	ID            string
	Name          string // display name the provider publishes
	Canonical     string // stable base id, e.g. a canonical slug
	AliasOf       string // target id when the entry is a pure alias
	ContextWindow int    // total context window in tokens
	OutputLimit   int    // max completion tokens
	ModelType     enum.ModelType
	// Style is the wire API the provider recommends for this model when it
	// differs per model on one endpoint (e.g. GPT on Responses, Claude on
	// Messages). Only a style the provider's own endpoint serves is declared.
	Style            enum.Style
	InputModalities  []enum.Modality
	OutputModalities []enum.Modality
	SupportedEfforts []enum.Effort
	// PromptCacheTTL is the prompt-cache TTL vocabulary this entry declares —
	// `capabilities.prompt_cache.ttl`. Empty means the catalog did not declare
	// prompt caching for this model. The admitted tokens are the
	// enum.PromptCacheTTL vocabulary; a declared token outside it is ignored
	// by the caller.
	PromptCacheTTL []string
	Pricing        *valueobject.Pricing // per-1M USD rates, nil = undeclared
}

// AudioOutputModelType is the model type an audio output declares, for
// catalogs that named no kind: ModelTypeSpeech when audio is the model's
// only output — the shape the dedicated speech endpoints serve — and the
// empty chat kind when any other modality comes back beside it. A chat
// model that also emits audio (OpenRouter's gpt-audio) is not a speech
// model: the speech wire cannot serve it. Outputs without audio, or none
// at all, give the empty kind as well — this answers only what audio
// output implies, never that the model is undeclared.
func AudioOutputModelType(outputs []enum.Modality) enum.ModelType {
	if len(outputs) == 0 {
		return ""
	}
	for _, m := range outputs {
		if m != enum.ModalityAudio {
			return ""
		}
	}
	return enum.ModelTypeSpeech
}

// MusicModelType is the model type an audio output declares when the
// catalog prices the model per request with no token price — the billing
// shape music-generation endpoints use (OpenRouter's Lyria previews).
// perRequest is the adapter's read of the rate card's request leg;
// pricing is the collapsed card, whose token legs must all be zero.
// A nil card proves nothing, so an unreadable or undeclared price never
// classifies as music. Anything else defers to AudioOutputModelType:
// token-priced audio chat (gpt-audio) stays chat, audio-alone stays
// speech. The decision is name-blind — declared modalities and pricing,
// never the model id.
func MusicModelType(outputs []enum.Modality, perRequest bool, pricing *valueobject.Pricing) enum.ModelType {
	if perRequest && pricing != nil && slices.Contains(outputs, enum.ModalityAudio) &&
		pricing.InputPerM() == 0 && pricing.OutputPerM() == 0 &&
		pricing.CacheReadPerM() == 0 && pricing.CacheWritePerM() == 0 {
		return enum.ModelTypeMusic
	}
	return AudioOutputModelType(outputs)
}

// ModelCatalog lists model entries advertised by a configured provider.
// The adapter owns provider-specific URLs, headers, pagination, and how
// much metadata the surface declares — a thin /models list yields id-only
// entries. The wire id is never rewritten: Canonical/AliasOf describe the
// entry, callers keep sending ID verbatim.
type ModelCatalog interface {
	ListModels(ctx context.Context, provider *aggregate.Provider, key string, accountID string) ([]CatalogModel, error)
	// ListUpstreams returns the upstream providers a provider can route a
	// model to — aggregator surfaces (OpenRouter-style) expose several;
	// direct providers return empty. Values are {name, slug} pairs the
	// caller echoes back as the model's upstream pin.
	ListUpstreams(ctx context.Context, provider *aggregate.Provider, key, modelID string) ([]Upstream, error)
}

// Upstream is one routable backend behind a provider surface.
type Upstream struct {
	Name string // display label, e.g. "DeepInfra"
	Slug string // the value a providerID pin carries
}
