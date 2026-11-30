package provider

import (
	"strings"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type pricingDTO struct {
	InputPerMillionUsd      float64 `json:"inputPerMillionUsd"`
	OutputPerMillionUsd     float64 `json:"outputPerMillionUsd"`
	CacheReadPerMillionUsd  float64 `json:"cacheReadPerMillionUsd"`
	CacheWritePerMillionUsd float64 `json:"cacheWritePerMillionUsd"`
}

// modelDTO is the readable catalog entry — optionalContent is
// server-owned and never projected.
type modelDTO struct {
	ID               string   `json:"id"`
	Temperature      *float64 `json:"temperature,omitempty"`
	TopP             *float64 `json:"topP,omitempty"`
	TopK             *int     `json:"topK,omitempty"`
	MaxOutputTokens  *int     `json:"maxOutputTokens,omitempty"`
	PresencePenalty  *float64 `json:"presencePenalty,omitempty"`
	FrequencyPenalty *float64 `json:"frequencyPenalty,omitempty"`
	Seed             *int64   `json:"seed,omitempty"`
	StopSequences    []string `json:"stopSequences,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	ModelType        string   `json:"modelType,omitempty"`
	// Listed marks the entries the chat picker offers — the shared
	// ModelListedInPicker floor, so every client surface applies the
	// same rule. Management views still show the full catalog.
	Listed           bool       `json:"listed"`
	Style            string     `json:"style,omitempty"`
	ContextWindow    int        `json:"contextWindow"`
	Pricing          pricingDTO `json:"pricing"`
	InputModalities  []string   `json:"inputModalities,omitempty"`
	OutputModalities []string   `json:"outputModalities,omitempty"`

	// Catalog-declared metadata, as imported or written.
	Name             string   `json:"name,omitempty"`
	Canonical        string   `json:"canonical,omitempty"`
	AliasOf          string   `json:"aliasOf,omitempty"`
	OutputLimit      int      `json:"outputLimit,omitempty"`
	MaxImages        int      `json:"maxImages,omitempty"`
	SupportedEfforts []string `json:"supportedEfforts,omitempty"`
	// PromptCacheTtl is the model's prompt-cache declaration: "" (not
	// declared), 5m, or 1h. It is always written — a client must be able to see
	// "not declared" without guessing from an absent field.
	PromptCacheTtl string `json:"promptCacheTtl"`
	// MediaOptions are an image or video model's generation defaults;
	// absent means none — most catalog entries carry none, so the field is
	// not written for them.
	MediaOptions *mediaOptionsDTO `json:"mediaOptions,omitempty"`
}

// mediaOptionsDTO is a media model's generation defaults on the wire:
// the upstream pin, top-level values, and provider options per exact
// upstream slug. Every value is a string, number, or boolean.
type mediaOptionsDTO struct {
	Endpoint        string                    `json:"endpoint"`
	Options         map[string]any            `json:"options"`
	ProviderOptions map[string]map[string]any `json:"providerOptions"`
}

func toMediaOptions(o valueobject.MediaOptions) *mediaOptionsDTO {
	if o.IsZero() {
		return nil
	}
	d := &mediaOptionsDTO{Endpoint: o.Endpoint(), Options: o.Values(), ProviderOptions: o.ProviderOptions()}
	if d.Options == nil {
		d.Options = map[string]any{}
	}
	if d.ProviderOptions == nil {
		d.ProviderOptions = map[string]map[string]any{}
	}
	return d
}

func toModel(m entity.Model) modelDTO {
	p := m.Pricing()
	out := modelDTO{
		ID:               m.ID(),
		Temperature:      m.Temperature(),
		TopP:             m.TopP(),
		TopK:             m.TopK(),
		MaxOutputTokens:  m.MaxOutputTokens(),
		PresencePenalty:  m.PresencePenalty(),
		FrequencyPenalty: m.FrequencyPenalty(),
		Seed:             m.Seed(),
		ModelType:        m.ModelType().String(),
		Listed:           appprovider.ModelListedInPicker(m),
		ContextWindow:    m.ContextWindow(),
		Name:             m.Name(),
		Canonical:        m.Canonical(),
		AliasOf:          m.AliasOf(),
		OutputLimit:      m.OutputLimit(),
		MaxImages:        m.MaxImages(),
		MediaOptions:     toMediaOptions(m.MediaOptions()),
		Pricing: pricingDTO{
			InputPerMillionUsd:      p.InputPerM(),
			OutputPerMillionUsd:     p.OutputPerM(),
			CacheReadPerMillionUsd:  p.CacheReadPerM(),
			CacheWritePerMillionUsd: p.CacheWritePerM(),
		},
	}
	// "Unset ≠ zero": absent effort never serializes as a value — same
	// for a style override, which only exists as an explicit pin.
	if e := m.Effort(); !e.IsUnset() {
		out.Effort = e.String()
	}
	if s := m.Style(); s != "" {
		out.Style = s.String()
	}
	for _, mod := range m.InputModalities() {
		out.InputModalities = append(out.InputModalities, mod.String())
	}
	for _, mod := range m.OutputModalities() {
		out.OutputModalities = append(out.OutputModalities, mod.String())
	}
	for _, e := range m.SupportedEfforts() {
		out.SupportedEfforts = append(out.SupportedEfforts, e.String())
	}
	out.PromptCacheTtl = promptCacheDeclarationOf(m)
	return out
}

// promptCacheDeclarationOf reports the one prompt-cache token this model
// declares, "" when it declares none. The wire carries a single token by
// contract; a catalog that declared more than one (no importer fills this yet)
// answers the first admitted one, and one outside the vocabulary answers
// nothing.
func promptCacheDeclarationOf(m entity.Model) string {
	for _, token := range m.PromptCacheDeclared() {
		if token == "5m" || token == "1h" {
			return token
		}
	}
	return ""
}

type providerDTO struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Style    string `json:"style"`
	Endpoint string `json:"endpoint"`
	KeySet   bool   `json:"keySet"`
	KeyState string `json:"keyState"`
	Broken   bool   `json:"broken"`
	Stream   bool   `json:"stream"`
	// Aggregator is the self-hosted aggregator software: "" (none),
	// omniroute, or 9router.
	Aggregator string     `json:"aggregator"`
	Models     []modelDTO `json:"models"`
}

// keyState flattens the credential projection: the raw KeyRef string
// ("env:NAME"/"secret:<key>") never crosses the wire, only its class.
// Broken dominates — a record that can't decode may be hiding anything.
func toProvider(i appprovider.ProviderInfo) providerDTO {
	state := "unset"
	switch {
	case i.Broken:
		state = "broken"
	case strings.HasPrefix(i.KeyRef, valueobject.KeyRefEnv):
		state = "env"
	case i.KeySet:
		state = "vaulted"
	}
	out := providerDTO{
		ID:         i.ID,
		Name:       i.Name,
		Style:      i.Style.String(),
		Endpoint:   i.Endpoint,
		KeySet:     i.KeySet,
		KeyState:   state,
		Broken:     i.Broken,
		Stream:     i.Stream,
		Aggregator: i.Aggregator.String(),
		Models:     make([]modelDTO, 0, len(i.Models)),
	}
	for _, m := range i.Models {
		out.Models = append(out.Models, toModel(m))
	}
	return out
}

// providerWriteDTO is the mutation response — the sanitized projection
// plus the import outcome of the write that just ran. `added` always
// serializes (an empty array when nothing merged); `catalogError`
// appears only when the post-write catalog merge failed — the record
// itself saved, so the status stays 200.
type providerWriteDTO struct {
	providerDTO
	Added        []string `json:"added"`
	CatalogError string   `json:"catalogError,omitempty"`
}

func toProviderWrite(i appprovider.ProviderInfo, out appprovider.UpsertOutcome) providerWriteDTO {
	d := providerWriteDTO{
		providerDTO:  toProvider(i),
		Added:        out.Added,
		CatalogError: out.CatalogError,
	}
	if d.Added == nil {
		d.Added = []string{}
	}
	return d
}
