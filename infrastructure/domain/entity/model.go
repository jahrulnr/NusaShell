package entity

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// DefaultUnknownContextWindow and DefaultUnknownMaxOutputTokens are assumed
// catalog totals when contextWindow is zero — a 2026-era floor for budgeting
// and wire defaults until the provider declares real limits.
const (
	DefaultUnknownContextWindow   = 256_000
	DefaultUnknownMaxOutputTokens = 64_000
)

// Model is one entry of a provider's catalog: the model id, the generation
// parameters to apply, and the catalog metadata the provider publishes.
// The owning provider declares the default wire style the model may
// override. Models are
// switchable — the service layer may substitute another Model on fallback
// without touching conversation state.
type Model struct {
	id string

	// Generation parameters. nil means unset — adapters must not send unset
	// parameters and must let the provider default apply, since parameter
	// support differs per provider and per model.
	temperature      *float64
	topP             *float64
	topK             *int
	maxOutputTokens  *int
	presencePenalty  *float64
	frequencyPenalty *float64
	seed             *int64
	stopSequences    []string

	// effort uses the enum's IsUnset sentinel instead of a pointer.
	effort          enum.Effort
	upstream        string     // upstream pin inside the provider (an aggregator's backend, e.g. DeepInfra behind OpenRouter); empty = the provider decides
	style           enum.Style // wire-surface override — empty inherits the provider's style
	optionalContent map[string]string
	// mediaOptions are the owner's generation defaults for an image or
	// video model — an upstream pin and typed values; zero sends none.
	mediaOptions valueobject.MediaOptions

	// Catalog metadata, hydrated from the provider's model list — descriptive,
	// not request parameters. Empty means unknown.
	name             string // display name the provider publishes
	canonical        string // stable base id the catalog declares (survives id churn); "" = undeclared
	aliasOf          string // target id when the entry is a pure alias; "" = not an alias
	outputLimit      int    // max completion tokens the provider declares, 0 = unknown
	supportedEfforts []enum.Effort
	mtype            enum.ModelType
	pricing          valueobject.Pricing
	// usableContextWindow is the owner's usable window — the total below the
	// physical maximum at which the model is still trusted. nil means unset:
	// budgeting follows contextWindow. It never rewrites contextWindow, which
	// stays the capacity every read displays and validates against.
	usableContextWindow *int
	contextWindow       int // total context window in tokens, 0 = unknown
	inputModalities     []enum.Modality
	outputModalities    []enum.Modality
	// refusedInputs are the input modalities this model's provider proved it
	// refuses — learned per conversation by a resend probe, never part of
	// the catalog. AcceptsInput honors them even when the catalog declared
	// nothing.
	refusedInputs []enum.Modality
	maxImages     int // per-request image cap the serving enforces, 0 = none declared
	// reasoningSummary and verbosity are the owner's per-model reply settings
	// on OpenAI surfaces; unset sends the adapter's default.
	reasoningSummary enum.ReasoningSummary
	verbosity        enum.Verbosity
	// promptCacheDeclared is the TTL vocabulary this model's catalog entry
	// declares — `capabilities.prompt_cache.ttl`, one or more
	// enum.PromptCacheTTL tokens. Empty means the catalog did not declare
	// prompt caching for this model. A token outside the vocabulary is
	// ignored wherever it is read. Declaring a lifetime never puts it on a
	// wire: only the Requestable tokens can be asked for, and only through
	// conversation.prompt_cache_ttl.
	promptCacheDeclared []string
	// promptCacheTTL is the TTL this call asked for, copied from
	// conversation.prompt_cache_ttl when the turn was prepared. It is a request
	// parameter for one call, not room state: the caller sets it per call.
	promptCacheTTL string

	// addedBy is the provenance flag: api when the provider's catalog
	// import discovered the entry, owner when the owner typed it in. A
	// catalog refresh may prune api entries the provider stopped
	// listing; owner entries are never pruned.
	addedBy enum.ModelOrigin

	// typeSource is who last wrote mtype: owner through the provider
	// write, catalog through a refresh. Empty with a set type predates
	// provenance and reads as owner.
	typeSource enum.TypeSource

	// pricingOwned records that the owner wrote the rate card through
	// the provider write — a catalog refresh then leaves the card alone.
	// Records written before the flag existed carry none and read as the
	// catalog's: no screen or command ever wrote a price before it.
	pricingOwned bool
}

// NewModel creates a catalog entry for model id. The entry defaults to
// api provenance — the catalog import is the common creator; the owner
// write path stamps owner explicitly.
func NewModel(id string) (Model, error) {
	m := Model{id: id, addedBy: enum.ModelOriginAPI}
	return m, m.validate()
}

func (m Model) validate() error {
	if m.id == "" {
		return errors.New("id is required")
	}
	return nil
}

func (m Model) ID() string { return m.id }

func (m Model) Temperature() *float64      { return m.temperature }
func (m Model) TopP() *float64             { return m.topP }
func (m Model) TopK() *int                 { return m.topK }
func (m Model) MaxOutputTokens() *int      { return m.maxOutputTokens }
func (m Model) PresencePenalty() *float64  { return m.presencePenalty }
func (m Model) FrequencyPenalty() *float64 { return m.frequencyPenalty }
func (m Model) Seed() *int64               { return m.seed }
func (m Model) StopSequences() []string    { return m.stopSequences }
func (m Model) Effort() enum.Effort        { return m.effort }

// Generation-param setters take the pointer verbatim — nil leaves the
// param unset, and the pointed-to value is the caller's to own.
func (m *Model) SetTemperature(v *float64)      { m.temperature = v }
func (m *Model) SetTopP(v *float64)             { m.topP = v }
func (m *Model) SetTopK(v *int)                 { m.topK = v }
func (m *Model) SetMaxOutputTokens(v *int)      { m.maxOutputTokens = v }
func (m *Model) SetPresencePenalty(v *float64)  { m.presencePenalty = v }
func (m *Model) SetFrequencyPenalty(v *float64) { m.frequencyPenalty = v }
func (m *Model) SetSeed(v *int64)               { m.seed = v }
func (m *Model) SetStopSequences(v []string)    { m.stopSequences = v }

// SetEffort sets the reasoning effort for this request. EffortDefault and
// unset mean the field is omitted from the wire.
func (m *Model) SetEffort(v enum.Effort) { m.effort = v }

func (m Model) ReasoningSummary() enum.ReasoningSummary      { return m.reasoningSummary }
func (m *Model) SetReasoningSummary(v enum.ReasoningSummary) { m.reasoningSummary = v }
func (m Model) Verbosity() enum.Verbosity                    { return m.verbosity }
func (m *Model) SetVerbosity(v enum.Verbosity)               { m.verbosity = v }

func (m Model) Upstream() string { return m.upstream }

// Style is the wire surface this model explicitly speaks — "" means it
// inherits the provider's declared style. One endpoint may host models
// that only exist on their native surface (zen/go fronts claude-* on
// messages only, gpt-*-luna on responses only); the override lets a
// mixed catalog ride one provider record.
func (m Model) Style() enum.Style { return m.style }

// SetStyle pins the adapter surface for this model; "" restores the
// provider default.
func (m *Model) SetStyle(v enum.Style) { m.style = v }

// WireStyle is the adapter key — the model's own style when set, else
// the provider's. Every caller resolving a TextModelService must use it
// so an override holds for send, edit, and compaction alike.
func (m Model) WireStyle(provStyle enum.Style) enum.Style {
	if m.style != "" {
		return m.style
	}
	return provStyle
}

// SetUpstream pins which upstream provider inside the provider serves this
// request — aggregator providers (OpenRouter-style) fan a model id out to
// several backends and the pin picks one; direct providers ignore it.
// Empty restores the provider's own routing.
func (m *Model) SetUpstream(v string) { m.upstream = v }

func (m Model) OptionalContent() map[string]string { return m.optionalContent }

// SetOptionalContent stores a provider-specific generation parameter under
// an adapter-namespaced key (e.g. "openai.reasoning_effort",
// "gemini.thinking_budget") for params without a common field.
func (m *Model) SetOptionalContent(key, value string) {
	if m.optionalContent == nil {
		m.optionalContent = map[string]string{}
	}
	m.optionalContent[key] = value
}

// MediaOptions are the owner's generation defaults for this model when it
// makes images or video. They are request policy the application checks
// against the provider's reported capabilities before any paid call.
func (m Model) MediaOptions() valueobject.MediaOptions      { return m.mediaOptions }
func (m *Model) SetMediaOptions(v valueobject.MediaOptions) { m.mediaOptions = v }

func (m Model) Name() string                       { return m.name }
func (m *Model) SetName(v string)                  { m.name = v }
func (m Model) Canonical() string                  { return m.canonical }
func (m *Model) SetCanonical(v string)             { m.canonical = v }
func (m Model) AliasOf() string                    { return m.aliasOf }
func (m *Model) SetAliasOf(v string)               { m.aliasOf = v }
func (m Model) OutputLimit() int                   { return m.outputLimit }
func (m *Model) SetOutputLimit(v int)              { m.outputLimit = v }
func (m Model) SupportedEfforts() []enum.Effort    { return m.supportedEfforts }
func (m Model) PromptCacheDeclared() []string      { return m.promptCacheDeclared }
func (m *Model) SetPromptCacheDeclared(v []string) { m.promptCacheDeclared = v }
func (m Model) PromptCacheTTL() string             { return m.promptCacheTTL }
func (m *Model) SetPromptCacheTTL(v string)        { m.promptCacheTTL = v }

// DefaultPromptCacheLifetime is the lifetime assumed when nothing earlier
// in PromptCacheLifetime's order answers — the shortest TTL providers
// publish (Anthropic's ephemeral cache).
const DefaultPromptCacheLifetime = 5 * time.Minute

// SentPromptCacheTTL is the completion prompt_cache_options ttl a
// chat-completions call sends: the token the turn asked for, when it is one
// the contract admits (the enum.PromptCacheTTL tokens a request may carry —
// "5m", "1h"), the model's catalog declares it, and the room's provider has
// not refused the option (rejected). ok is false when nothing is sent. Only
// the completion surface carries this option.
func (m Model) SentPromptCacheTTL(rejected bool) (ttl string, ok bool) {
	token, valid := enum.ParsePromptCacheTTL(m.PromptCacheTTL())
	if !valid || !token.Requestable() {
		return "", false
	}
	if rejected || !slices.Contains(m.PromptCacheDeclared(), token.String()) {
		return "", false
	}
	return token.String(), true
}

// MessagesPromptCacheTTL is the ttl of the cache_control a messages call
// carries by default: the token the owner configured when the model declares
// it (SentPromptCacheTTL), else the shortest token the model declares, when a
// request may carry it. "" leaves the ttl out, which is the wire's own 5m.
// Caching on this wire is opt-in, so the object itself is always sent; only
// its ttl is decided here.
func (m Model) MessagesPromptCacheTTL() string {
	if ttl, ok := m.SentPromptCacheTTL(false); ok {
		return ttl
	}
	if t, ok := m.shortestDeclaredPromptCache(); ok && t.Requestable() {
		return t.String()
	}
	return ""
}

// shortestDeclaredPromptCache is the declared token that expires first; ok is
// false when the model declares none that parses.
func (m Model) shortestDeclaredPromptCache() (shortest enum.PromptCacheTTL, ok bool) {
	for _, token := range m.PromptCacheDeclared() {
		if t, valid := enum.ParsePromptCacheTTL(token); valid && (!ok || t.Lifetime() < shortest.Lifetime()) {
			shortest, ok = t, true
		}
	}
	return shortest, ok
}

// PromptCacheLifetime is how long the provider keeps warm the prefix a call
// on wire style cached, measured from the call's start. The first match
// wins: on messages, the "ttl" inside the model's own messages.cache_control
// option when it is a Requestable token, else the default; the ttl a
// completion or messages call sends (SentPromptCacheTTL,
// MessagesPromptCacheTTL); the shortest declared token that
// parses, unless the provider refused the option this turn (rejected); the
// lifetime the provider publishes for the endpoint and model
// (enum.PublishedPromptCacheTTL); and finally DefaultPromptCacheLifetime.
// style is the surface the call speaks — WireStyle of the serving provider —
// and endpoint the provider's, "" when there is none.
func (m Model) PromptCacheLifetime(style enum.Style, endpoint string, rejected bool) time.Duration {
	if style == enum.StyleMessages {
		if raw, ok := m.OptionalContent()["messages.cache_control"]; ok {
			var control map[string]any
			_ = json.Unmarshal([]byte(raw), &control) // malformed reads as no ttl
			ttl, _ := control["ttl"].(string)
			if token, valid := enum.ParsePromptCacheTTL(ttl); valid && token.Requestable() {
				return token.Lifetime()
			}
			return DefaultPromptCacheLifetime
		}
	}
	if style == enum.StyleCompletion || style == enum.StyleMessages {
		if sent, ok := m.SentPromptCacheTTL(rejected); ok {
			return enum.PromptCacheTTL(sent).Lifetime()
		}
	}
	if !rejected {
		if t, ok := m.shortestDeclaredPromptCache(); ok {
			return t.Lifetime()
		}
	}
	if ttl, ok := enum.PublishedPromptCacheTTL(endpoint, m.ID()); ok {
		return ttl.Lifetime()
	}
	return DefaultPromptCacheLifetime
}

func (m *Model) SetSupportedEfforts(v []enum.Effort) { m.supportedEfforts = v }
func (m Model) ModelType() enum.ModelType            { return m.mtype }
func (m *Model) SetModelType(v enum.ModelType)       { m.mtype = v }

// TypeSource reports who last wrote the model's type. A set type with no
// recorded source predates provenance and reads as owner — the conservative
// reading, since an older record may have been edited by hand. An empty
// type has no source to report.
func (m Model) TypeSource() enum.TypeSource {
	if m.typeSource != "" {
		return m.typeSource
	}
	if m.mtype != "" {
		return enum.TypeSourceOwner
	}
	return ""
}

func (m *Model) SetTypeSource(v enum.TypeSource) { m.typeSource = v }

// ApplyCatalogModelType applies the catalog's declared type under the
// provenance rule and reports whether the stored type changed: an empty
// type takes the catalog's and becomes catalog-sourced; a catalog-sourced
// type follows a changed catalog value; an owner-sourced or unprovenanced
// type is never rewritten; an empty catalog type clears nothing.
func (m *Model) ApplyCatalogModelType(catalog enum.ModelType) bool {
	if m.mtype == "" {
		if catalog == "" {
			return false
		}
		m.mtype = catalog
		m.typeSource = enum.TypeSourceCatalog
		return true
	}
	if m.TypeSource() == enum.TypeSourceCatalog && catalog != "" && catalog != m.mtype {
		m.mtype = catalog
		return true
	}
	return false
}
func (m Model) Pricing() valueobject.Pricing      { return m.pricing }
func (m *Model) SetPricing(v valueobject.Pricing) { m.pricing = v }

// PricingOwned reports whether the owner wrote the rate card — true only
// for a card set through the provider write. Catalog fills and records
// written before provenance read false, so a refresh may still replace
// them.
func (m Model) PricingOwned() bool { return m.pricingOwned }

func (m *Model) SetPricingOwned(v bool) { m.pricingOwned = v }

// IsFree reports whether calls to the model cost nothing. The declared
// rate card decides; without one, a model is free when its id ends in
// ":free" or "-free", the two spellings providers use for a free tier.
func (m Model) IsFree() bool {
	if m.pricing.Declared() {
		return m.pricing.IsFree()
	}
	id := strings.ToLower(m.id)
	return strings.HasSuffix(id, ":free") || strings.HasSuffix(id, "-free")
}

// CachePings is Pricing.CachePings for the model: a free model has
// nothing to save and answers zero.
func (m Model) CachePings() int {
	if m.IsFree() {
		return 0
	}
	return m.pricing.CachePings()
}
func (m Model) ContextWindow() int      { return m.contextWindow }
func (m *Model) SetContextWindow(v int) { m.contextWindow = v }

// UsableContextWindow is the owner's usable window; false means unset.
func (m Model) UsableContextWindow() (int, bool) {
	if m.usableContextWindow == nil {
		return 0, false
	}
	return *m.usableContextWindow, true
}

// SetUsableContextWindow pins the usable window; nil clears it.
func (m *Model) SetUsableContextWindow(v *int) { m.usableContextWindow = v }

// BudgetWindow is the total the budgeting math derives from — the usable
// window when the owner set one, otherwise the maximum with the
// unknown-catalog fallback. Reading it never writes contextWindow.
func (m Model) BudgetWindow() int {
	if m.usableContextWindow != nil {
		return *m.usableContextWindow
	}
	if m.contextWindow > 0 {
		return m.contextWindow
	}
	return DefaultUnknownContextWindow
}

// SupportsEffort reports whether the catalog lets the model take effort e.
// Unset always passes (nothing is sent); an undeclared list fails open —
// the provider remains the final validator, same rule as AcceptsInput.
func (m Model) SupportsEffort(e enum.Effort) bool {
	if e.IsUnset() || len(m.supportedEfforts) == 0 {
		return true
	}
	return slices.Contains(m.supportedEfforts, e)
}

// Variant returns the catalog-variant suffix the id carries
// ("z-ai/glm:free" → "free"), or "" for the base form. Only the colon
// convention reports one — dash-style variants are indistinguishable
// from ordinary id segments.
func (m Model) Variant() string {
	if i := strings.LastIndexByte(m.id, ':'); i >= 0 {
		return m.id[i+1:]
	}
	return ""
}

// Family is the grouping key for picker/family views: the alias target
// or declared canonical when present, otherwise the id — each minus the
// "~" alias marker, its :variant suffix, and a trailing -YYYYMMDD or
// -MMDD snapshot date (both conventions appear in real catalogs; short
// digit runs like "gpt-4" stay intact).
func (m Model) Family() string {
	base := m.id
	if m.aliasOf != "" {
		base = m.aliasOf
	} else if m.canonical != "" {
		base = m.canonical
	}
	base = strings.TrimPrefix(base, "~")
	if i := strings.LastIndexByte(base, ':'); i >= 0 {
		base = base[:i]
	}
	if i := strings.LastIndexByte(base, '-'); i >= 0 {
		if n := len(base) - i - 1; n == 8 || n == 4 {
			digits := true
			for _, r := range base[i+1:] {
				if r < '0' || r > '9' {
					digits = false
					break
				}
			}
			if digits {
				base = base[:i]
			}
		}
	}
	return base
}

// ApplyUnknownContextDefaults returns a copy with assumed totals when the
// catalog left contextWindow at zero. Persisted provider records stay as-is.
func (m Model) ApplyUnknownContextDefaults() Model {
	if m.contextWindow != 0 {
		return m
	}
	m.SetContextWindow(DefaultUnknownContextWindow)
	if m.maxOutputTokens == nil {
		v := DefaultUnknownMaxOutputTokens
		if m.outputLimit > 0 && m.outputLimit < v {
			v = m.outputLimit
		}
		m.SetMaxOutputTokens(&v)
	}
	return m
}

// CompactionBudgetTokens is the estimated input size that triggers proactive
// compaction — a share of the input allowance after reserving output headroom.
// Every window, however wide, keeps the reply's headroom out: a reasoning
// model's thinking is output too, and a long one fills whatever is left.
func (m Model) CompactionBudgetTokens(budgetPct int) int {
	if budgetPct <= 0 {
		return 0
	}
	allowance := m.compactionInputAllowance()
	if allowance <= 0 {
		return 0
	}
	return allowance * budgetPct / 100
}

// CompactionInputAllowance is the input-side context budget before
// compaction reserves headroom for the reply (matches footer ~estimate/total).
func (m Model) CompactionInputAllowance() int {
	return m.compactionInputAllowance()
}

func (m Model) compactionInputAllowance() int {
	total := m.BudgetWindow()
	if a := total - m.outputReserve(); a > 0 {
		return a
	}
	return 0 // a reserve above the budgeted window is a misconfigured request — not a usable allowance
}

// outputReserve is the reply headroom the input allowance subtracts. A
// request-level maxOutputTokens is binding — clamped to a declared
// outputLimit, since the provider applies that ceiling anyway — then the
// declared catalog limit capped at the default so a provider's ceiling
// (often far above a real reply) cannot starve the input side.
func (m Model) outputReserve() int {
	if m.maxOutputTokens != nil && *m.maxOutputTokens > 0 {
		r := *m.maxOutputTokens
		if m.outputLimit > 0 && m.outputLimit < r {
			r = m.outputLimit
		}
		return r
	}
	if m.outputLimit > 0 && m.outputLimit < DefaultUnknownMaxOutputTokens {
		return m.outputLimit
	}
	return DefaultUnknownMaxOutputTokens
}

func (m Model) InputModalities() []enum.Modality      { return m.inputModalities }
func (m *Model) SetInputModalities(v []enum.Modality) { m.inputModalities = v }
func (m Model) OutputModalities() []enum.Modality     { return m.outputModalities }

func (m *Model) SetOutputModalities(v []enum.Modality) { m.outputModalities = v }

// ServesChat reports whether the model can answer a chat turn: it must take
// text in and give text back. Each declaration the catalog makes has to
// agree — a declared type must be text (image generators, embedding,
// rerank, speech, transcription, video, decision, and realtime models are
// other surfaces even when they also emit some text), and declared input
// and output modality lists must both include text. A model the catalog
// says nothing about stays eligible: the provider is the final validator.
func (m Model) ServesChat() bool {
	if m.mtype != "" && m.mtype != enum.ModelTypeText {
		return false
	}
	if len(m.outputModalities) > 0 && !slices.Contains(m.outputModalities, enum.ModalityText) {
		return false
	}
	if len(m.inputModalities) > 0 && !slices.Contains(m.inputModalities, enum.ModalityText) {
		return false
	}
	return true
}

// ServesType reports whether the model can do the job of type t — a
// media role (image, speech, transcription, video, …) calls a model of
// that type. A declared type must match; a text type delegates to
// ServesChat. A model whose type is undeclared stays eligible when its
// declared modalities agree with the job (fail open, like ServesChat):
// the provider is the final validator. Rerank, decision, and music are
// the exceptions: rerank and decision have no modality to agree with,
// and what makes a model music is its price shape — no modality
// predicate can re-derive either, so an undeclared model never serves
// them. The role must name one whose type says so.
func (m Model) ServesType(t enum.ModelType) bool {
	if t == enum.ModelTypeText {
		return m.ServesChat()
	}
	if m.mtype != "" {
		return m.mtype == t
	}
	switch t {
	case enum.ModelTypeImage:
		return m.AcceptsOutput(enum.ModalityImage)
	case enum.ModelTypeVideo:
		return m.AcceptsOutput(enum.ModalityVideo)
	case enum.ModelTypeSpeech:
		if !m.AcceptsInput(enum.ModalityText) {
			return false
		}
		// Speech is audio alone: a model that also answers in text is a
		// chat model with audio output, which the speech wire cannot
		// serve. An undeclared output list fails open like
		// AcceptsOutput — the provider stays the final validator.
		for _, mod := range m.outputModalities {
			if mod != enum.ModalityAudio {
				return false
			}
		}
		return true
	case enum.ModelTypeTranscription:
		return m.AcceptsInput(enum.ModalityAudio) && m.AcceptsOutput(enum.ModalityText)
	case enum.ModelTypeRerank, enum.ModelTypeDecision, enum.ModelTypeMusic:
		// No modality declares rerank or decision, and music is proven by
		// pricing rather than a modality list — the catalog's classification
		// is the only place that fact lands, so an undeclared model serves
		// none of them: the role must name a model whose type says so.
		return false
	}
	return true
}

// RefusingInput returns a copy of the model that no longer accepts mods:
// what the provider proved by refusing a request, whatever the catalog
// declared.
func (m Model) RefusingInput(mods []enum.Modality) Model {
	m.refusedInputs = slices.Clone(m.refusedInputs)
	for _, mod := range mods {
		if !slices.Contains(m.refusedInputs, mod) {
			m.refusedInputs = append(m.refusedInputs, mod)
		}
	}
	return m
}

// RefusesInput reports whether mod was refused that way.
func (m Model) RefusesInput(mod enum.Modality) bool {
	return slices.Contains(m.refusedInputs, mod)
}

// AcceptsInput reports whether the model lists mod as an input modality.
// An empty modality list means the catalog did not declare capabilities,
// so predicates fail open — the provider remains the final validator —
// unless the provider already proved it refuses mod, which is knowledge
// no declaration can override.
func (m Model) AcceptsInput(mod enum.Modality) bool {
	if m.RefusesInput(mod) {
		return false
	}
	return accepts(m.inputModalities, mod)
}

// AcceptsOutput reports whether the model lists mod as an output modality.
func (m Model) AcceptsOutput(mod enum.Modality) bool {
	return accepts(m.outputModalities, mod)
}

// HasAudioOutput reports whether the catalog declared audio among the
// model's output modalities — a chat model that also emits audio. Unlike
// AcceptsOutput it does not fail open on an undeclared list: it answers
// only what the provider said.
func (m Model) HasAudioOutput() bool {
	return slices.Contains(m.outputModalities, enum.ModalityAudio)
}

// MaxImages is the serving's per-request image cap — 0 means none was
// declared, so callers fail open (the provider validates).
func (m Model) MaxImages() int      { return m.maxImages }
func (m *Model) SetMaxImages(v int) { m.maxImages = v }

// AddedBy reports who added the entry. A zero field means the record
// predates provenance and reads as api — so a hand-entered pre-flag
// entry can be pruned once on the first successful refresh, until it is
// re-added and stored as owner.
func (m Model) AddedBy() enum.ModelOrigin {
	if m.addedBy == "" {
		return enum.ModelOriginAPI
	}
	return m.addedBy
}

func (m *Model) SetAddedBy(v enum.ModelOrigin) { m.addedBy = v }

func accepts(mods []enum.Modality, mod enum.Modality) bool {
	if len(mods) == 0 {
		return true
	}
	return slices.Contains(mods, mod)
}
