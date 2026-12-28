package repoprovider

import (
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type providerRecord struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Style    string `json:"style"`
	Endpoint string `json:"endpoint"`
	ApiKey   string `json:"apiKey,omitempty"` // literal, "env:NAME", or "secret:<key>" ref
	Stream   bool   `json:"stream"`
	// Aggregator is the self-hosted aggregator software; absent = none.
	Aggregator string `json:"aggregator,omitempty"`
	// BalanceThresholds is the owner's warn/bad balance levels; absent =
	// unset. Written only when configured — a file without the key reads
	// as unset, so no migration is owed.
	BalanceThresholds *balanceThresholdsRecord `json:"balanceThresholds,omitempty"`
	Models            []modelRecord            `json:"models,omitempty"`
}

// balanceThresholdsRecord stores the owner's warn/bad levels as the
// canonical decimal strings the domain validated.
type balanceThresholdsRecord struct {
	Warn string `json:"warn"`
	Bad  string `json:"bad"`
}

// modelRecord mirrors every Model field — request params and catalog
// metadata — so a catalog entry round-trips losslessly.
type modelRecord struct {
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
	ReasoningSummary string   `json:"reasoningSummary,omitempty"`
	Verbosity        string   `json:"verbosity,omitempty"`
	ModelType        string   `json:"modelType,omitempty"`
	TypeSource       string   `json:"typeSource,omitempty"`
	// PricingSource is "owner" only when the owner wrote the rate card
	// through the provider write; absent means the catalog's — records
	// written before the flag existed carry none and count as catalog.
	PricingSource    string              `json:"pricingSource,omitempty"`
	Style            string              `json:"style,omitempty"`
	ContextWindow    int                 `json:"contextWindow,omitempty"`
	Pricing          *pricingRecord      `json:"pricing,omitempty"`
	InputModalities  []string            `json:"inputModalities,omitempty"`
	OutputModalities []string            `json:"outputModalities,omitempty"`
	OptionalContent  map[string]string   `json:"optionalContent,omitempty"`
	MediaOptions     *mediaOptionsRecord `json:"mediaOptions,omitempty"`
	// UsableContextWindow is the owner's usable window below the maximum —
	// the total budgeting derives from. Absent means unset.
	UsableContextWindow *int `json:"usableContextWindow,omitempty"`

	// Catalog-declared metadata — what the provider's model list last
	// advertised; zero values mean the provider stayed silent.
	Name             string   `json:"name,omitempty"`
	Canonical        string   `json:"canonical,omitempty"`
	AliasOf          string   `json:"aliasOf,omitempty"`
	OutputLimit      int      `json:"outputLimit,omitempty"`
	MaxImages        int      `json:"maxImages,omitempty"`
	SupportedEfforts []string `json:"supportedEfforts,omitempty"`
	// PromptCacheTTL is the catalog's prompt-cache vocabulary for this model —
	// capabilities.prompt_cache.ttl. Absent means the catalog declared nothing.
	PromptCacheTTL []string `json:"promptCacheTtl,omitempty"`
	// AddedBy is the provenance flag — "api" for catalog imports, "owner"
	// for hand-entered models. Absent on records written before the flag
	// existed; those read as api.
	AddedBy string `json:"addedBy,omitempty"`
}

// mediaOptionsRecord stores a media model's generation defaults: the
// upstream pin, top-level values, and provider options per upstream slug.
// Absent means none.
type mediaOptionsRecord struct {
	Endpoint        string                    `json:"endpoint,omitempty"`
	Options         map[string]any            `json:"options,omitempty"`
	ProviderOptions map[string]map[string]any `json:"providerOptions,omitempty"`
}

type pricingRecord struct {
	// Declared marks a rate card the writer saw published — released
	// writers omitted all-zero cards, so an unmarked zero card is not a
	// declaration and may still be backfilled from the catalog.
	Declared       bool    `json:"declared,omitempty"`
	InputPerM      float64 `json:"inputPerM"`
	OutputPerM     float64 `json:"outputPerM"`
	CacheReadPerM  float64 `json:"cacheReadPerM"`
	CacheWritePerM float64 `json:"cacheWritePerM"`
	// OtherCharges marks a declared rate outside the four token fields —
	// the amount is not kept, only that the card charges for something.
	OtherCharges bool `json:"otherCharges,omitempty"`
	// RequestRate is the per-request USD price media generation bills per
	// item. Absent on records written before the field existed — those
	// read as undeclared, never as free.
	RequestRate *float64 `json:"requestRate,omitempty"`
}

// pricingSourceOf is the record spelling of Model.PricingOwned: "owner"
// when the owner wrote the card, absent otherwise — the catalog's is the
// default and needs no key.
func pricingSourceOf(m entity.Model) string {
	if m.PricingOwned() {
		return "owner"
	}
	return ""
}

func encodeProvider(g *aggregate.Provider) providerRecord {
	rec := providerRecord{
		ID:         g.ID(),
		Name:       g.Name(),
		Style:      g.Style().String(),
		Endpoint:   g.Endpoint(),
		Stream:     g.StreamMode(),
		Aggregator: g.Aggregator().String(),
	}
	if bt := g.BalanceThresholds(); !bt.Unset() {
		rec.BalanceThresholds = &balanceThresholdsRecord{Warn: bt.Warn, Bad: bt.Bad}
	}
	for _, m := range g.Models() {
		mr := modelRecord{
			ID:               m.ID(),
			Temperature:      m.Temperature(),
			TopP:             m.TopP(),
			TopK:             m.TopK(),
			MaxOutputTokens:  m.MaxOutputTokens(),
			PresencePenalty:  m.PresencePenalty(),
			FrequencyPenalty: m.FrequencyPenalty(),
			Seed:             m.Seed(),
			StopSequences:    m.StopSequences(),
			Effort:           m.Effort().String(),
			ReasoningSummary: m.ReasoningSummary().String(),
			Verbosity:        m.Verbosity().String(),
			ModelType:        m.ModelType().String(),
			TypeSource:       m.TypeSource().String(),
			PricingSource:    pricingSourceOf(m),
			Style:            m.Style().String(),
			ContextWindow:    m.ContextWindow(),
			OptionalContent:  m.OptionalContent(),
			Name:             m.Name(),
			Canonical:        m.Canonical(),
			AliasOf:          m.AliasOf(),
			OutputLimit:      m.OutputLimit(),
			MaxImages:        m.MaxImages(),
			AddedBy:          m.AddedBy().String(),
		}
		for _, e := range m.SupportedEfforts() {
			mr.SupportedEfforts = append(mr.SupportedEfforts, e.String())
		}
		if v, ok := m.UsableContextWindow(); ok {
			mr.UsableContextWindow = &v
		}
		if declared := m.PromptCacheDeclared(); len(declared) > 0 {
			mr.PromptCacheTTL = append([]string(nil), declared...)
		}
		if mo := m.MediaOptions(); !mo.IsZero() {
			mr.MediaOptions = &mediaOptionsRecord{
				Endpoint: mo.Endpoint(), Options: mo.Values(), ProviderOptions: mo.ProviderOptions(),
			}
		}
		if p := m.Pricing(); p.Declared() {
			mr.Pricing = &pricingRecord{
				Declared:       true,
				InputPerM:      p.InputPerM(),
				OutputPerM:     p.OutputPerM(),
				CacheReadPerM:  p.CacheReadPerM(),
				CacheWritePerM: p.CacheWritePerM(),
				OtherCharges:   p.HasOtherCharges(),
				RequestRate:    p.RequestRate(),
			}
		}
		for _, mod := range m.InputModalities() {
			mr.InputModalities = append(mr.InputModalities, mod.String())
		}
		for _, mod := range m.OutputModalities() {
			mr.OutputModalities = append(mr.OutputModalities, mod.String())
		}
		rec.Models = append(rec.Models, mr)
	}
	return rec
}

// decodeProvider hydrates the record; resolved arrives already
// dereferenced — env/secret refs are the repository's job, not mapping's —
// and decodes through the vault credential encoding: a raw string is an
// api key, a "{"-leading JSON object is an account sign-in.
func decodeProvider(rec providerRecord, resolved string) (*aggregate.Provider, error) {
	style, ok := enum.ParseStyle(rec.Style)
	if !ok {
		return nil, fmt.Errorf("provider %q: unknown style %q", rec.ID, rec.Style)
	}
	g, err := aggregate.NewProvider(rec.ID, rec.Name, rec.Endpoint, style)
	if err != nil {
		return nil, err
	}
	cred, err := decodeCredential(rec.ID, resolved)
	if err != nil {
		return nil, err
	}
	g.SetCredential(cred)
	if err := g.SetAggregator(enum.Aggregator(rec.Aggregator)); err != nil {
		return nil, fmt.Errorf("provider %q: %w", rec.ID, err)
	}
	if rec.Stream {
		g.EnableStream()
	} else {
		g.DisableStream()
	}
	if rec.BalanceThresholds != nil {
		bt, err := valueobject.NewBalanceThresholds(rec.BalanceThresholds.Warn, rec.BalanceThresholds.Bad)
		if err != nil {
			return nil, fmt.Errorf("provider %q: balanceThresholds: %w", rec.ID, err)
		}
		g = g.WithBalanceThresholds(bt)
	}
	var models []entity.Model
	seenIDs := map[string]bool{}
	// Generation params persisted before their write-time bounds — or
	// hand-edited past them — are impossible on the wire: hydrate them
	// as unset (provider default) rather than a value every send
	// forwards to a rejection.
	boundedPtr := func(v *float64, lo, hi float64) *float64 {
		if v != nil && (*v < lo || *v > hi) {
			return nil
		}
		return v
	}
	for _, mr := range rec.Models {
		// The catalog is keyed by id — a hand-edited record can carry the
		// same id twice, which leaves the second row unreachable while
		// the picker displays both. Collapse to the first entry, matching
		// the first-match lookup Model(id) applies at read time.
		if seenIDs[mr.ID] {
			continue
		}
		seenIDs[mr.ID] = true
		m, err := entity.NewModel(mr.ID)
		if err != nil {
			return nil, fmt.Errorf("provider %q: %w", rec.ID, err)
		}
		// Negative resource limits carry no meaning a provider accepts:
		// a negative window/limit hides the model or breaks the image
		// gate. Hydrate them as unset (unknown), like the generation
		// params below.
		if mr.ContextWindow < 0 {
			mr.ContextWindow = 0
		}
		if mr.OutputLimit < 0 {
			mr.OutputLimit = 0
		}
		if mr.MaxImages < 0 {
			mr.MaxImages = 0
		}
		if mr.TopK != nil && *mr.TopK <= 0 {
			mr.TopK = nil
		}
		if mr.MaxOutputTokens != nil && *mr.MaxOutputTokens <= 0 {
			mr.MaxOutputTokens = nil
		}
		// The usable window is a positive total below the maximum. A zero,
		// negative, or above-the-window value is the pair buildModel
		// rejects — hydrate it as unset (the maximum still budgets) rather
		// than let a hand-edited record starve or overrun the allowance.
		if mr.UsableContextWindow != nil && *mr.UsableContextWindow <= 0 {
			mr.UsableContextWindow = nil
		}
		if mr.UsableContextWindow != nil && mr.ContextWindow > 0 && *mr.UsableContextWindow > mr.ContextWindow {
			mr.UsableContextWindow = nil
		}
		// The write-time pair rules hold on hydrate too: an output
		// ceiling above the window — or a request cap above either bound
		// — is the impossible pair buildModel rejects, so the lesser
		// claim drops to unset.
		if mr.ContextWindow > 0 && mr.OutputLimit > mr.ContextWindow {
			mr.OutputLimit = 0
		}
		if mr.MaxOutputTokens != nil && mr.ContextWindow > 0 && *mr.MaxOutputTokens > mr.ContextWindow {
			mr.MaxOutputTokens = nil
		}
		if mr.MaxOutputTokens != nil && mr.OutputLimit > 0 && *mr.MaxOutputTokens > mr.OutputLimit {
			mr.MaxOutputTokens = nil
		}
		m.SetTemperature(boundedPtr(mr.Temperature, 0, 2))
		m.SetTopP(boundedPtr(mr.TopP, 0, 1))
		m.SetTopK(mr.TopK)
		m.SetMaxOutputTokens(mr.MaxOutputTokens)
		m.SetPresencePenalty(boundedPtr(mr.PresencePenalty, -2, 2))
		m.SetFrequencyPenalty(boundedPtr(mr.FrequencyPenalty, -2, 2))
		m.SetSeed(mr.Seed)
		m.SetStopSequences(mr.StopSequences)
		if mr.Effort != "" {
			e, ok := enum.ParseEffort(mr.Effort)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown effort %q", rec.ID, mr.ID, mr.Effort)
			}
			m.SetEffort(e)
		}
		if mr.ReasoningSummary != "" {
			v, ok := enum.ParseReasoningSummary(mr.ReasoningSummary)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown reasoningSummary %q", rec.ID, mr.ID, mr.ReasoningSummary)
			}
			m.SetReasoningSummary(v)
		}
		if mr.Verbosity != "" {
			v, ok := enum.ParseVerbosity(mr.Verbosity)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown verbosity %q", rec.ID, mr.ID, mr.Verbosity)
			}
			m.SetVerbosity(v)
		}
		if mr.ModelType != "" {
			t, ok := enum.ParseModelType(mr.ModelType)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown type %q", rec.ID, mr.ID, mr.ModelType)
			}
			m.SetModelType(t)
		}
		if mr.TypeSource != "" {
			ts, ok := enum.ParseTypeSource(mr.TypeSource)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown typeSource %q", rec.ID, mr.ID, mr.TypeSource)
			}
			m.SetTypeSource(ts)
		}
		if mr.PricingSource != "" {
			if mr.PricingSource != "owner" {
				return nil, fmt.Errorf("provider %q: model %q: unknown pricingSource %q", rec.ID, mr.ID, mr.PricingSource)
			}
			m.SetPricingOwned(true)
		}
		if mr.Style != "" {
			s, ok := enum.ParseStyle(mr.Style)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown style %q", rec.ID, mr.ID, mr.Style)
			}
			m.SetStyle(s)
		}
		if mr.AddedBy != "" {
			origin, ok := enum.ParseModelOrigin(mr.AddedBy)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown addedBy %q", rec.ID, mr.ID, mr.AddedBy)
			}
			m.SetAddedBy(origin)
		}
		m.SetContextWindow(mr.ContextWindow)
		m.SetUsableContextWindow(mr.UsableContextWindow)
		m.SetName(mr.Name)
		m.SetCanonical(mr.Canonical)
		m.SetAliasOf(mr.AliasOf)
		m.SetOutputLimit(mr.OutputLimit)
		m.SetMaxImages(mr.MaxImages)
		var efforts []enum.Effort
		for _, v := range mr.SupportedEfforts {
			// A level this build does not know (a newer catalog entry) is
			// dropped, not fatal — the same tolerance the catalog import
			// applies, so one unknown level never takes the provider down.
			if e, ok := enum.ParseEffort(v); ok {
				efforts = append(efforts, e)
			}
		}
		m.SetSupportedEfforts(efforts)
		if len(mr.PromptCacheTTL) > 0 {
			m.SetPromptCacheDeclared(append([]string(nil), mr.PromptCacheTTL...))
		}
		// Released writers omitted all-zero cards. An unmarked zero card is
		// not a declaration; keep the nonzero rates older records did store.
		if r := mr.Pricing; r != nil && (r.Declared || r.InputPerM != 0 || r.OutputPerM != 0 || r.CacheReadPerM != 0 || r.CacheWritePerM != 0 || r.RequestRate != nil) {
			p, err := valueobject.NewPricing(r.InputPerM, r.OutputPerM, r.CacheReadPerM, r.CacheWritePerM, r.OtherCharges)
			if err != nil {
				return nil, fmt.Errorf("provider %q: model %q pricing: %w", rec.ID, mr.ID, err)
			}
			if r.RequestRate != nil {
				p = p.WithRequestRate(*r.RequestRate)
			}
			m.SetPricing(p)
		}
		var in, out []enum.Modality
		for _, v := range mr.InputModalities {
			mod, ok := enum.ParseModality(v)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown modality %q", rec.ID, mr.ID, v)
			}
			in = append(in, mod)
		}
		for _, v := range mr.OutputModalities {
			mod, ok := enum.ParseModality(v)
			if !ok {
				return nil, fmt.Errorf("provider %q: model %q: unknown modality %q", rec.ID, mr.ID, v)
			}
			out = append(out, mod)
		}
		m.SetInputModalities(in)
		m.SetOutputModalities(out)
		for k, v := range mr.OptionalContent {
			m.SetOptionalContent(k, v)
		}
		if mr.MediaOptions != nil {
			mo, err := valueobject.NewMediaOptions(mr.MediaOptions.Endpoint, mr.MediaOptions.Options, mr.MediaOptions.ProviderOptions)
			if err != nil {
				return nil, fmt.Errorf("provider %q: model %q mediaOptions: %w", rec.ID, mr.ID, err)
			}
			m.SetMediaOptions(mo)
		}
		models = append(models, m)
	}
	g.SetModels(models)
	return &g, nil
}
