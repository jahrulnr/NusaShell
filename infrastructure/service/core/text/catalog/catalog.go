// Package catalog translates provider model-list APIs into catalog entries.
package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/codexcli"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

type Catalog struct{ client *http.Client }

func New(client *http.Client) *Catalog {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Catalog{client: client}
}

// catalogEfforts is a model's declared reasoning tiers. Three vocabularies
// spell it: OpenRouter's {"supported_efforts": [...]}, models.dev's
// {"effort": [...]} inside capabilities, and a bare capability flag
// ("reasoning": true) that says a model reasons without naming tiers. A
// value shaped otherwise contributes no effort instead of voiding the whole
// entry: the merge already reads a zero as "the provider did not say".
type catalogEfforts []string

func (e *catalogEfforts) UnmarshalJSON(b []byte) error {
	var object struct {
		SupportedEfforts []string `json:"supported_efforts"`
		Effort           []string `json:"effort"`
	}
	if err := json.Unmarshal(b, &object); err != nil {
		*e = nil
		return nil
	}
	if len(object.SupportedEfforts) > 0 {
		*e = object.SupportedEfforts
		return nil
	}
	*e = object.Effort
	return nil
}

// optional decodes a catalog field that may arrive in a shape this reader
// does not know. Such a value reads as not declared, so one odd field never
// costs the rest of the list.
type optional[T any] struct{ value T }

func (o *optional[T]) UnmarshalJSON(raw []byte) error {
	var v T
	if json.Unmarshal(raw, &v) == nil {
		o.value = v
	}
	return nil
}

// catalogAlias is alias_target's two spellings of one fact: {"slug":"x"}
// and a bare "x". Any other shape declares no alias.
type catalogAlias string

func (a *catalogAlias) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*a = catalogAlias(s)
		return nil
	}
	var o struct {
		Slug string `json:"slug"`
	}
	if json.Unmarshal(b, &o) == nil {
		*a = catalogAlias(o.Slug)
	}
	return nil
}

type catalogTopProvider struct {
	MaxCompletionTokens int `json:"max_completion_tokens"`
}

type catalogArchitecture struct {
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
}

type catalogModalities struct {
	Input  []string `json:"input"`
	Output []string `json:"output"`
}

type catalogLimit struct {
	Context int `json:"context"`
	Output  int `json:"output"`
}

type catalogCapabilities struct {
	Reasoning catalogEfforts `json:"reasoning"`
	// Mistral states what a model does as flags; each decodes on its
	// own so one odd value never costs the rest.
	CompletionChat     optional[*bool] `json:"completion_chat"`
	Embedding          optional[*bool] `json:"embedding"`
	AudioTranscription optional[*bool] `json:"audio_transcription"`
	AudioSpeech        optional[*bool] `json:"audio_speech"`
	Vision             optional[*bool] `json:"vision"`
	Audio              optional[*bool] `json:"audio"`
}

type catalogMetadata struct {
	Tags optional[[]string] `json:"tags"`
}

// catalogModelSpec is Venice's per-model block: it names the model, its
// output limit, and a nested rate card where the flat fields stay empty.
type catalogModelSpec struct {
	Name                string                               `json:"name"`
	MaxCompletionTokens int                                  `json:"maxCompletionTokens"`
	Pricing             optional[map[string]json.RawMessage] `json:"pricing"`
}

// catalogEntry is the OpenRouter-shaped model payload — also what
// OpenRouter-compatible relays and Anthropic's /v1/models answer with a
// subset of. Every field is optional on the wire; undeclared metadata
// stays zero so the merge reads it as "the provider did not say". A field
// whose shape this reader does not know decodes as undeclared through
// optional[...], never failing the entry or the list.
type catalogEntry struct {
	ID            optional[string]              `json:"id"`
	Name          optional[string]              `json:"name"`
	DisplayName   optional[string]              `json:"display_name"` // Anthropic-style name key
	CanonicalSlug optional[string]              `json:"canonical_slug"`
	AliasTarget   catalogAlias                  `json:"alias_target"`
	ContextLength optional[int]                 `json:"context_length"`
	TopProvider   optional[catalogTopProvider]  `json:"top_provider"`
	Architecture  optional[catalogArchitecture] `json:"architecture"`
	// An aggregator declares the same lists at the top level, where
	// OpenRouter and models.dev nest them under architecture/modalities.
	InputModalities  optional[[]string] `json:"input_modalities"`
	OutputModalities optional[[]string] `json:"output_modalities"`
	// endpoints is the wire surface list an aggregator declares — the
	// paths the model is actually served on ("/api/v1/chat/completions",
	// "/api/v1/videos", …). supported_endpoints is the same fact under a
	// second spelling; the two are read as one union. Absent on catalogs
	// that do not say.
	Endpoints          optional[[]string] `json:"endpoints"`
	SupportedEndpoints optional[[]string] `json:"supported_endpoints"`
	Reasoning          catalogEfforts     `json:"reasoning"`
	EffortTiers        optional[[]string] `json:"effort_tiers"` // the aggregator's spelling of the same fact
	// reasoning_efforts is NanoGPT's detailed spelling of the tier list.
	ReasoningEfforts optional[[]string] `json:"reasoning_efforts"`
	// pricing is the provider's raw rate map — rates arrive as strings in
	// arbitrary units and names beyond the four token fields (request,
	// image, …), so catalogPricing reads it whole rather than naming fields.
	Pricing optional[map[string]json.RawMessage] `json:"pricing"`
	// cost is models.dev's rate block (opencode zen/go): USD per 1M
	// tokens under per-modality legs, read by catalogCostPricing when no
	// flat pricing map declared a card.
	Cost optional[json.RawMessage] `json:"cost"`

	// models.dev-shaped entries (opencode zen/go): a model kind, MIME-typed
	// modality lists, token limits, and reasoning efforts under capabilities.
	Type           optional[string]              `json:"type"`
	CanonicalID    optional[string]              `json:"canonical_id"`
	RecommendedAPI optional[string]              `json:"recommended_api"`
	APIFormat      optional[string]              `json:"api_format"`
	Modalities     optional[catalogModalities]   `json:"modalities"`
	Limit          optional[catalogLimit]        `json:"limit"`
	Capabilities   optional[catalogCapabilities] `json:"capabilities"`

	// metadata.tags is an aggregator's own vocabulary for what a model
	// is; category is NanoGPT's audio split. supports_image_in and
	// supports_video_in are Kimi's declared inputs. tags is the same
	// vocabulary spelled at the top level; metadata.tags is read first.
	Metadata        optional[catalogMetadata]  `json:"metadata"`
	Tags            optional[[]string]         `json:"tags"`
	Category        optional[string]           `json:"category"`
	ModelSpec       optional[catalogModelSpec] `json:"model_spec"`
	SupportsImageIn optional[*bool]            `json:"supports_image_in"`
	SupportsVideoIn optional[*bool]            `json:"supports_video_in"`
	// max_context_length is Mistral's name for the context window.
	MaxContextLength optional[int] `json:"max_context_length"`
}

// catalogModelTypes maps a catalog's model kind onto the domain type.
// "chat" is the models.dev word for a text model.
var catalogModelTypes = map[string]enum.ModelType{
	"chat":          enum.ModelTypeText,
	"text":          enum.ModelTypeText,
	"embedding":     enum.ModelTypeEmbedding,
	"embeddings":    enum.ModelTypeEmbedding,
	"decisions":     enum.ModelTypeDecision,
	"image":         enum.ModelTypeImage,
	"video":         enum.ModelTypeVideo,
	"speech":        enum.ModelTypeSpeech,
	"tts":           enum.ModelTypeSpeech,
	"transcription": enum.ModelTypeTranscription,
	"stt":           enum.ModelTypeTranscription,
	"audio":         enum.ModelTypeAudio,
	"music":         enum.ModelTypeMusic,
	"rerank":        enum.ModelTypeRerank,
	"reranking":     enum.ModelTypeRerank,
	"reranker":      enum.ModelTypeRerank,
	"asr":           enum.ModelTypeTranscription,
	"decision":      enum.ModelTypeDecision,
	"evaluation":    enum.ModelTypeDecision,
	"realtime":      enum.ModelTypeRealtime,
	// AIMLAPI's type words name the API surface a model is served on. "language" is
	// deliberately absent: Vercel uses it for models that also make
	// images, and their outputs decide the kind.
	"openai/chat-completions":           enum.ModelTypeText,
	"openai/responses/submit":           enum.ModelTypeText,
	"anthropic/messages":                enum.ModelTypeText,
	"openai/image-generations":          enum.ModelTypeImage,
	"openai/image-editing":              enum.ModelTypeImage,
	"internal/video-generations/submit": enum.ModelTypeVideo,
	"internal/text-to-speech":           enum.ModelTypeSpeech,
	"internal/speech-to-text/submit":    enum.ModelTypeTranscription,
	"openai/embeddings":                 enum.ModelTypeEmbedding,
	"internal/decisions":                enum.ModelTypeDecision,
	"internal/audio-generations/submit": enum.ModelTypeAudio,
}

// catalogStyles maps a models.dev recommended_api onto the wire style that
// runs it. Only APIs served under the provider's own base URL map: opencode
// answers /chat/completions, /responses, and /messages there, while the
// Google surfaces (generate-content, interactions) live under a separate
// base and are left unpinned.
var catalogStyles = map[string]enum.Style{
	"chat-completions": enum.StyleCompletion,
	"responses":        enum.StyleResponses,
	"messages":         enum.StyleMessages,
}

// parseModalities normalizes a catalog modality list. MIME types collapse
// to their family ("image/png" → image, "application/pdf" → file); kinds
// the domain does not model ("embedding", "decision") drop. A list that
// was declared but kept nothing reports declared=true, so the caller can
// tell "no text here" from "the provider did not say".
func parseModalities(raw []string) (mods []enum.Modality, declared bool) {
	for _, v := range raw {
		v = strings.ToLower(strings.TrimSpace(v))
		family, _, _ := strings.Cut(v, "/")
		if family == "application" || family == "pdf" {
			family = string(enum.ModalityFile)
		}
		if mod, ok := enum.ParseModality(family); ok && !slices.Contains(mods, mod) {
			mods = append(mods, mod)
		}
	}
	return mods, len(raw) > 0
}

// toCatalogModel normalizes one wire entry. Provider vocabulary that the
// domain does not know (a new effort level, an unseen modality) drops
// silently — the next catalog pass re-derives it once the enum learns it.
func (e catalogEntry) toCatalogModel() dservice.CatalogModel {
	m := dservice.CatalogModel{
		ID:            e.ID.value,
		Name:          e.Name.value,
		Canonical:     e.CanonicalSlug.value,
		ContextWindow: e.ContextLength.value,
	}
	if m.Name == "" {
		m.Name = e.DisplayName.value
	}
	if m.Name == "" {
		m.Name = e.ModelSpec.value.Name
	}
	if e.AliasTarget != "" {
		m.AliasOf = string(e.AliasTarget)
	}
	m.OutputLimit = e.TopProvider.value.MaxCompletionTokens
	if m.Canonical == "" {
		m.Canonical = e.CanonicalID.value
	}
	if e.Limit.value.Context != 0 || e.Limit.value.Output != 0 {
		if m.ContextWindow == 0 {
			m.ContextWindow = e.Limit.value.Context
		}
		if m.OutputLimit == 0 {
			m.OutputLimit = e.Limit.value.Output
		}
	}
	if m.ContextWindow == 0 {
		m.ContextWindow = e.MaxContextLength.value
	}
	if m.OutputLimit == 0 {
		m.OutputLimit = e.ModelSpec.value.MaxCompletionTokens
	}
	if t, ok := catalogModelTypes[strings.ToLower(e.Type.value)]; ok {
		m.ModelType = t
	}
	// A per-model wire pin, under either name a catalog gives it: models.dev
	// calls it recommended_api, an aggregator api_format.
	if st, ok := catalogStyles[strings.ToLower(e.RecommendedAPI.value)]; ok {
		m.Style = st
	} else if st, ok := catalogStyles[strings.ToLower(e.APIFormat.value)]; ok {
		m.Style = st
	}
	// Three modality vocabularies, one per side: OpenRouter and models.dev
	// nest their lists under architecture/modalities, an aggregator declares
	// them at the top level. A side the richer shape left empty falls through.
	in, out := e.Architecture.value.InputModalities, e.Architecture.value.OutputModalities
	if in == nil {
		in = e.Modalities.value.Input
	}
	if out == nil {
		out = e.Modalities.value.Output
	}
	if in == nil {
		in = e.InputModalities.value
	}
	if out == nil {
		out = e.OutputModalities.value
	}
	var inDeclared bool
	m.InputModalities, inDeclared = parseModalities(in)
	var outDeclared bool
	m.OutputModalities, outDeclared = parseModalities(out)
	// An output list naming only kinds the domain does not model (e.g.
	// ["embedding"]) still says the model emits no text. Without a declared
	// type that would read as "unknown"; record it as a non-chat kind.
	if outDeclared && len(m.OutputModalities) == 0 && m.ModelType == "" {
		if t, ok := catalogModelTypes[strings.ToLower(out[0])]; ok {
			m.ModelType = t
		}
	}
	// With no declared inputs, the provider's own flags say what the
	// model reads: Mistral's vision and audio beside completion_chat —
	// vision's presence is what makes the set stated — or Kimi's
	// supports_*_in pair. Text is always implied.
	if !inDeclared {
		caps := e.Capabilities.value
		switch {
		case flagSet(caps.CompletionChat) && caps.Vision.value != nil:
			m.InputModalities = []enum.Modality{enum.ModalityText}
			if flagSet(caps.Vision) {
				m.InputModalities = append(m.InputModalities, enum.ModalityImage)
			}
			if flagSet(caps.Audio) {
				m.InputModalities = append(m.InputModalities, enum.ModalityAudio)
			}
		case e.SupportsImageIn.value != nil || e.SupportsVideoIn.value != nil:
			m.InputModalities = []enum.Modality{enum.ModalityText}
			if flagSet(e.SupportsImageIn) {
				m.InputModalities = append(m.InputModalities, enum.ModalityImage)
			}
			if flagSet(e.SupportsVideoIn) {
				m.InputModalities = append(m.InputModalities, enum.ModalityVideo)
			}
		}
	}
	// Three rate-card spellings, one verdict: the flat pricing map wins,
	// then models.dev's cost block, then Venice's model_spec.pricing —
	// the first that declares a card answers, the rest are never read.
	card := catalogPricing(e.Pricing.value)
	if card.pricing == nil && len(e.Cost.value) > 0 {
		card = catalogCostPricing(e.Cost.value)
	}
	if card.pricing == nil && len(e.ModelSpec.value.Pricing.value) > 0 {
		card = catalogSpecPricing(e.ModelSpec.value.Pricing.value)
	}
	m.Pricing = card.pricing
	// With no declared kind, what a model outputs says what it is: one that
	// makes images or video is not a chat model even when it also answers
	// in text (Gemini's image models do). Audio output is the domain's
	// call — music when the rate card bills per request, speech only as
	// the sole output; beside text it is a chat model that also speaks.
	if m.ModelType == "" && outDeclared {
		switch {
		case slices.Contains(m.OutputModalities, enum.ModalityImage):
			m.ModelType = enum.ModelTypeImage
		case slices.Contains(m.OutputModalities, enum.ModalityVideo):
			m.ModelType = enum.ModelTypeVideo
		case slices.Contains(m.OutputModalities, enum.ModalityAudio):
			m.ModelType = dservice.MusicModelType(m.OutputModalities, perRequestPriced(e.Pricing.value), m.Pricing)
		}
	}
	// A provider that lists a model with neither a kind nor modalities
	// (OpenAI and Ollama do) leaves the entry's stated wire surface and
	// tags, then only its name, to go on.
	if m.ModelType == "" && !outDeclared {
		if kind, stated := statedKind(e); stated {
			m.ModelType = kind
		} else {
			m.ModelType = typeFromID(e.ID.value)
		}
	}
	efforts := []string(e.Reasoning)
	if len(efforts) == 0 {
		efforts = []string(e.Capabilities.value.Reasoning)
	}
	if len(efforts) == 0 {
		efforts = e.EffortTiers.value
	}
	if len(efforts) == 0 {
		efforts = e.ReasoningEfforts.value
	}
	for _, v := range efforts {
		if eff, ok := enum.ParseEffort(v); ok && !eff.IsUnset() {
			m.SupportedEfforts = append(m.SupportedEfforts, eff)
		}
	}
	// A declared all-zero card reads "free" only when it prices the
	// surface the model is actually billed on; three shapes cannot:
	// endpoints that are all non-chat media wires carry placeholder
	// zeros next to a rate this payload does not carry (OpenRouter's
	// /videos, /images, …); a card that says type per_token on a
	// decision model prices a wire the model never takes; and a model
	// outputting image, video, or audio — or a per-item media kind —
	// whose card states no zero outside the token slots, where the
	// zeros only say "not billed by tokens" (PPQ's Lyria models bill
	// per request upstream). A stated $0 on a non-token leg — Vercel's
	// request:"0", a per-second transcription cost — is the provider
	// saying that wire is free too, and keeps the verdict.
	if m.Pricing != nil && m.Pricing.IsFree() && untrustedZeroCard(m, e, card) {
		m.Pricing = nil
	}
	return m
}

// untrustedZeroCard reports whether a declared all-zero rate card can be
// read as the model's price. The endpoint rule has no escape: placeholder
// zeros on media-only wires are never a price. The per_token decision
// rule has none either — the card itself says its zeros price tokens a
// decision model does not spend. Only the media-output rule weighs the
// card's own evidence: a $0 the provider states on a non-token leg
// (request, a per-second cost) vouches for the media wire too.
func untrustedZeroCard(m dservice.CatalogModel, e catalogEntry, card catalogCard) bool {
	if mediaOnly(e.Endpoints.value) {
		return true
	}
	if card.perTokenType && m.ModelType == enum.ModelTypeDecision {
		return true
	}
	if card.zeroNonToken {
		return false
	}
	return mediaOutputs(m) || m.ModelType.PerItemBilled()
}

// mediaOutputs reports whether the model's declared output modalities
// include a media kind — image, video, or audio.
func mediaOutputs(m dservice.CatalogModel) bool {
	return slices.Contains(m.OutputModalities, enum.ModalityImage) ||
		slices.Contains(m.OutputModalities, enum.ModalityVideo) ||
		slices.Contains(m.OutputModalities, enum.ModalityAudio)
}

// statedKind reads the kind an entry declares outside its type word and
// output modalities: the endpoints it is served on first, then its tags.
// The second result is false when nothing was stated; a stated chat
// surface or tag decides the empty kind — a chat model is never guessed
// from its name.
func statedKind(e catalogEntry) (enum.ModelType, bool) {
	eps := make([]string, 0, len(e.Endpoints.value)+len(e.SupportedEndpoints.value))
	eps = append(eps, e.Endpoints.value...)
	eps = append(eps, e.SupportedEndpoints.value...)
	for _, ep := range eps {
		if chatEndpoint(ep) {
			return "", true
		}
	}
	for _, ep := range eps {
		if kind, ok := endpointKind(ep); ok {
			return kind, true
		}
	}
	// Mistral's capability flags state the kind directly: a chat model
	// is never guessed from its name, and the media flags name theirs.
	caps := e.Capabilities.value
	if flagSet(caps.CompletionChat) {
		return "", true
	}
	if flagSet(caps.AudioSpeech) {
		return enum.ModelTypeSpeech, true
	}
	if flagSet(caps.AudioTranscription) {
		return enum.ModelTypeTranscription, true
	}
	if flagSet(caps.Embedding) {
		return enum.ModelTypeEmbedding, true
	}
	tags := e.Metadata.value.Tags.value
	if tags == nil {
		tags = e.Tags.value
	}
	for _, tag := range tags {
		if kind, ok := catalogTagKinds[strings.ToLower(strings.TrimSpace(tag))]; ok {
			return kind, true
		}
	}
	for _, tag := range tags {
		if strings.EqualFold(strings.TrimSpace(tag), "chat") {
			return "", true
		}
	}
	return "", false
}

// flagSet reads a tolerant optional bool: only a decoded true counts, and
// an absent or foreign-shaped flag reads as unset.
func flagSet(o optional[*bool]) bool {
	return o.value != nil && *o.value
}

// catalogTagKinds maps an aggregator's metadata.tags vocabulary onto the
// domain type.
var catalogTagKinds = map[string]enum.ModelType{
	"image-gen": enum.ModelTypeImage,
	"video-gen": enum.ModelTypeVideo,
	"tts":       enum.ModelTypeSpeech,
	"stt":       enum.ModelTypeTranscription,
	"embed":     enum.ModelTypeEmbedding,
	"rerank":    enum.ModelTypeRerank,
	"reranker":  enum.ModelTypeRerank,
}

// chatEndpoint reports whether an endpoint path is a leg a chat turn can
// take — the completion-style paths.
func chatEndpoint(ep string) bool {
	return strings.Contains(ep, "/chat/completions") || strings.Contains(ep, "/completions") ||
		strings.Contains(ep, "/messages") || strings.Contains(ep, "/responses")
}

// endpointKind reads the model kind off one declared endpoint path.
func endpointKind(ep string) (enum.ModelType, bool) {
	ep = strings.ToLower(ep)
	switch {
	case strings.Contains(ep, "/images"):
		return enum.ModelTypeImage, true
	case strings.Contains(ep, "audio/speech"):
		return enum.ModelTypeSpeech, true
	case strings.Contains(ep, "audio/transcriptions"):
		return enum.ModelTypeTranscription, true
	case strings.Contains(ep, "embeddings"):
		return enum.ModelTypeEmbedding, true
	case strings.Contains(ep, "rerank"):
		return enum.ModelTypeRerank, true
	case strings.Contains(ep, "/videos"):
		return enum.ModelTypeVideo, true
	case strings.Contains(ep, "decisions") || strings.Contains(ep, "systemone"):
		return enum.ModelTypeDecision, true
	}
	return "", false
}

// mediaOnly reports whether the declared endpoints serve the model on
// media wires alone: a non-empty list with no chat leg. The chat legs
// are the completion-style paths a text turn can take; anything else
// (/videos, /images, /audio/…) is billed outside the token rate card.
func mediaOnly(endpoints []string) bool {
	if len(endpoints) == 0 {
		return false
	}
	for _, ep := range endpoints {
		if chatEndpoint(ep) {
			return false
		}
	}
	return true
}

// modelList is one list a provider keeps its models in.
type modelList struct {
	path  string
	query string
	// kind is what every entry of the list is; empty reads it off the entry.
	kind enum.ModelType
	// keep drops entries no adapter can run; nil keeps all.
	keep func(catalogEntry, dservice.CatalogModel) bool
}

// modelLists is the table of model lists a host keeps, keyed by endpoint
// host — never probed on a provider the table does not name. An entry
// that states nothing new still reads its kind off the entry; a list
// whose every entry is one kind declares it instead.
func modelLists(endpoint string) []modelList {
	switch {
	case enum.OpenRouter.MatchesEndpoint(endpoint):
		// OpenRouter lists only the models that answer in text unless asked
		// for every output: the image, video, speech, transcription,
		// embedding, rerank, and decision models are left out of /models
		// otherwise, and name their kind as their output.
		return []modelList{{path: "models", query: "output_modalities=all"}}
	case enum.Venice.MatchesEndpoint(endpoint):
		// Venice hides its media models behind type=all; only the kinds an
		// adapter here can run are kept — its video, music, inpaint, and
		// upscale entries stay out until one exists.
		return []modelList{{path: "models", query: "type=all", keep: func(e catalogEntry, _ dservice.CatalogModel) bool {
			switch strings.ToLower(e.Type.value) {
			case "text", "image", "embedding", "tts", "asr", "decision":
				return true
			}
			return false
		}}}
	case enum.PPQ.MatchesEndpoint(endpoint):
		return []modelList{{path: "models", query: "type=all", keep: func(e catalogEntry, _ dservice.CatalogModel) bool {
			switch strings.ToLower(e.Type.value) {
			case "chat", "image", "embedding":
				return true
			}
			return false
		}}}
	case enum.NanoGPT.MatchesEndpoint(endpoint) || enum.NanoGPTAPI.MatchesEndpoint(endpoint):
		// NanoGPT keeps each media kind in its own list; /models?output_
		// modalities=transcription is the only filtered view of the text
		// list. detailed=true is what makes the text list declare prices,
		// limits, modalities, and efforts — the thin list carries none of
		// them. The audio list mixes tools with speech, so only plain
		// text-to-speech entries are kept.
		return []modelList{
			{path: "models", query: "detailed=true"},
			{path: "images/models", kind: enum.ModelTypeImage},
			{path: "embedding-models", kind: enum.ModelTypeEmbedding},
			{path: "rerank-models", kind: enum.ModelTypeRerank},
			{path: "audio-models", kind: enum.ModelTypeSpeech, keep: func(e catalogEntry, m dservice.CatalogModel) bool {
				// Only plain text-to-speech: the list also carries music,
				// transcription, and voice tools no adapter here runs, and
				// a TTS entry that also takes audio input is not one.
				return strings.EqualFold(e.Category.value, "audio_tts") &&
					len(m.InputModalities) == 1 && m.InputModalities[0] == enum.ModalityText
			}},
			{path: "models", query: "output_modalities=transcription&detailed=true", kind: enum.ModelTypeTranscription},
		}
	default:
		return []modelList{{path: "models"}}
	}
}

// idKinds are the names that mark a model that is not a chat model, for
// catalogs that say nothing else. A name matches as a word of the id
// (separated by - _ / . :), so "text-embedding-3-small" and
// "nomic-embed-text:latest" are embedding models and "embedder-chat" is not.
var idKinds = []struct {
	kind enum.ModelType
	name *regexp.Regexp
}{
	{enum.ModelTypeEmbedding, regexp.MustCompile(`(^|[-_/.:])embed(ding)?s?($|[-_/.:\d])`)},
	{enum.ModelTypeRerank, regexp.MustCompile(`(^|[-_/.:])rerank(er)?s?($|[-_/.:\d])`)},
	{enum.ModelTypeTranscription, regexp.MustCompile(`(^|[-_/.:])(whisper|transcribe|stt|asr)($|[-_/.:\d])`)},
	{enum.ModelTypeSpeech, regexp.MustCompile(`(^|[-_/.:])tts($|[-_/.:\d])|text-to-speech`)},
	// Video before image: "kling-image-to-video" names both, and the
	// video word is the one that decides.
	{enum.ModelTypeVideo, regexp.MustCompile(`(^|[-_/.:])(sora|veo|kling|seedance|hailuo|cogvideox|vidu)($|[-_/.:\d])|muse-video|to-video`)},
	{enum.ModelTypeImage, regexp.MustCompile(`(^|[-_/.:])(dall-e|gpt-image|imagen|flux|stable-diffusion|sdxl|seedream|cogview|nano-banana)|(^|[-_/.:])image($|[-_/.:\d])`)},
	{enum.ModelTypeDecision, regexp.MustCompile(`(^|[-_/.:])(decisions?|decide|decider|systemone)($|[-_/.:\d])`)},
}

// typeFromID reads a model's kind off its id; a name that matches none is a
// chat model, which is the empty kind.
func typeFromID(id string) enum.ModelType {
	id = strings.ToLower(id)
	for _, k := range idKinds {
		if k.name.MatchString(id) {
			return k.kind
		}
	}
	return ""
}

// perRequestPriced reports whether the raw rate map declares a positive
// per-request price — the billing shape music-generation endpoints use.
// catalogPricing folds every non-token rate into otherCharges, so the
// request leg's identity survives only here, read off the raw map.
func perRequestPriced(rates map[string]json.RawMessage) bool {
	raw, ok := rates["request"]
	if !ok || string(raw) == "null" {
		return false
	}
	s := string(raw)
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &s); err != nil {
			return false
		}
	}
	if s == "" {
		return false
	}
	rate, err := strconv.ParseFloat(s, 64)
	return err == nil && rate > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0)
}

// The four token-rate positions a card carries, in Pricing field order.
const (
	slotInput = iota
	slotOutput
	slotCacheRead
	slotCacheWrite
)

// catalogCard is one parsed rate card plus the facts the free verdict
// still needs from the raw map: whether a non-token leg was declared at
// $0, and whether the card bills per token.
type catalogCard struct {
	pricing      *valueobject.Pricing
	zeroNonToken bool
	perTokenType bool
}

// cardScan accumulates what a rate map says outside the token slots:
// otherCharges for declared non-token rates, requestRate for the
// per-request price, tierPositive for a positive rate inside a
// tier/override/multiplier structure (which counts only when the base
// token rates are all zero), and unknownOther for a field that cannot be
// read at all — that one blocks a free verdict. zeroNonToken records a
// readable scalar 0 in a non-token field — a non-token leg the provider
// bills at $0 — and perTokenType the card's declared billing type; both
// feed the all-zero-card verdict in toCatalogModel.
type cardScan struct {
	declared     bool
	otherCharges bool
	tierPositive bool
	unknownOther bool
	requestRate  float64
	zeroNonToken bool
	perTokenType bool
}

// other classifies one field outside the token slots. Card descriptors
// (unit, note) and thresholds or limits are not rates; "type" keeps only
// its per_token spelling; "request" keeps its value as the per-request
// rate; a readable scalar folds into otherCharges; a tier, override, or
// multiplier structure records a positive rate for the zero-base rule;
// a structured value's positive numbers fold into otherCharges outright;
// anything unreadable blocks a free verdict.
func (c *cardScan) other(name string, raw json.RawMessage) {
	switch name {
	case "type":
		if s, ok := catalogScalarText(raw); ok {
			c.perTokenType = strings.EqualFold(strings.TrimSpace(s), "per_token")
		}
		return
	case "unit", "note":
		return
	}
	if catalogLimitName(name) {
		return
	}
	if name == "request" {
		rate, valid := catalogScalarRate(raw)
		if !valid {
			c.unknownOther = true
			return
		}
		c.declared = true
		c.otherCharges = c.otherCharges || rate > 0
		if rate > 0 {
			c.requestRate = rate
		} else {
			c.zeroNonToken = true
		}
		return
	}
	if text, ok := catalogScalarText(raw); ok {
		rate, err := strconv.ParseFloat(text, 64)
		valid := err == nil && rate >= 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0)
		if !valid {
			c.unknownOther = true
			return
		}
		c.declared = true
		c.otherCharges = c.otherCharges || rate > 0
		if rate == 0 && !catalogTokenUnitName(name) {
			c.zeroNonToken = true
		}
		return
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		c.unknownOther = true
		return
	}
	if catalogTierName(name) {
		if catalogPositiveRate(v) {
			c.tierPositive = true
			c.declared = true
		}
		return
	}
	if catalogPositiveInside(v) {
		c.otherCharges = true
		c.declared = true
	}
}

// finishCard folds the scan into the declared card or reports unknown:
// a tier rate counts only when every base token rate is zero, and an
// unreadable other field blocks a free verdict — a card that would read
// free without it stays undeclared instead.
func finishCard(slots [4]float64, sawSlot bool, c *cardScan) *valueobject.Pricing {
	zero := slots[slotInput] == 0 && slots[slotOutput] == 0 &&
		slots[slotCacheRead] == 0 && slots[slotCacheWrite] == 0
	if c.tierPositive && zero {
		c.otherCharges = true
		c.declared = true
	}
	if !(sawSlot || c.declared) || (c.unknownOther && !c.otherCharges && zero) {
		return nil
	}
	p, err := valueobject.NewPricing(slots[slotInput], slots[slotOutput],
		slots[slotCacheRead], slots[slotCacheWrite], c.otherCharges)
	if err != nil {
		return nil
	}
	p = p.WithRequestRate(c.requestRate)
	return &p
}

// catalogPricing reads the flat rate map the OpenRouter-shaped catalogs
// send. Field names decide the unit, never the host: prompt|input,
// completion|output, input_cache_read and input_cache_write are per
// token unless the card's unit says per_million_tokens; the
// *_per_1M_tokens spellings are per 1M, the *Per1kTokens spellings per
// 1K, and per_million_tokens is an embedding input rate. A per-token
// rate too large to be one, a negative rate, or a non-USD currency
// marks the card unknown. Everything else folds into otherCharges or
// blocks a free verdict when unreadable.
func catalogPricing(rates map[string]json.RawMessage) catalogCard {
	if len(rates) == 0 {
		return catalogCard{}
	}
	// unit describes the per-token spellings; read it before the loop so
	// every rate field sees the same scale.
	perMillion := false
	if raw, ok := rates["unit"]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil && strings.EqualFold(strings.TrimSpace(s), "per_million_tokens") {
			perMillion = true
		}
	}
	var slots [4]float64
	sawSlot := false
	sc := &cardScan{}
	// Sorted names keep the read deterministic when a card spells one
	// rate twice — an aggregator may send prompt and input together.
	names := make([]string, 0, len(rates))
	for name := range rates {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		raw := rates[name]
		if name == "discount" || string(raw) == "null" {
			continue
		}
		if name == "currency" {
			var s string
			if json.Unmarshal(raw, &s) != nil || !strings.EqualFold(strings.TrimSpace(s), "usd") {
				return catalogCard{}
			}
			continue
		}
		// An empty string declares nothing — same as an absent field.
		if s, ok := catalogScalarText(raw); ok && s == "" {
			continue
		}
		if slot, mult, tokenScale, ok := catalogRateSlot(name, perMillion); ok {
			rate, valid := catalogScalarRate(raw)
			if !valid {
				return catalogCard{}
			}
			// A per-token rate this large cannot be per token — the
			// field's unit is unknown, so it blocks a free verdict
			// without erasing the rates that did read.
			if tokenScale && rate > 0.001 {
				sc.unknownOther = true
				continue
			}
			slots[slot] = rate * mult
			sawSlot = true
			continue
		}
		sc.other(name, raw)
	}
	return catalogCard{
		pricing:      finishCard(slots, sawSlot, sc),
		zeroNonToken: sc.zeroNonToken,
		perTokenType: sc.perTokenType,
	}
}

// catalogRateSlot names the token-rate position a field declares and the
// multiplier that turns its value into USD per 1M tokens. tokenScale
// marks the spellings whose value is per token — the only ones the
// per-token sanity bound applies to.
func catalogRateSlot(name string, perMillion bool) (slot int, mult float64, tokenScale bool, ok bool) {
	switch name {
	case "prompt", "input":
		slot = slotInput
	case "completion", "output":
		slot = slotOutput
	case "input_cache_read":
		slot = slotCacheRead
	case "input_cache_write":
		slot = slotCacheWrite
	default:
		return catalogDeclaredSlot(name)
	}
	if perMillion {
		return slot, 1, false, true
	}
	return slot, 1_000_000, true, true
}

// catalogDeclaredSlot reads the spellings that carry their scale in the
// name: the *_per_1M_tokens family, the camelCase *Per1kTokens rates,
// and per_million_tokens as an embedding input rate. Every other prefix
// is an other charge, not a token slot.
func catalogDeclaredSlot(name string) (slot int, mult float64, tokenScale bool, ok bool) {
	if strings.HasSuffix(name, "_per_1M_tokens") {
		switch strings.TrimSuffix(name, "_per_1M_tokens") {
		case "input":
			return slotInput, 1, false, true
		case "output":
			return slotOutput, 1, false, true
		case "cache_read":
			return slotCacheRead, 1, false, true
		case "cache_write":
			return slotCacheWrite, 1, false, true
		}
		return 0, 0, false, false
	}
	switch name {
	case "inputPer1kTokens":
		return slotInput, 1_000, false, true
	case "outputPer1kTokens":
		return slotOutput, 1_000, false, true
	case "cacheReadInputPer1kTokens":
		return slotCacheRead, 1_000, false, true
	case "cacheWriteInputPer1kTokens":
		return slotCacheWrite, 1_000, false, true
	case "per_million_tokens":
		return slotInput, 1, false, true
	}
	return 0, 0, false, false
}

// catalogLimitName reports whether a rate-field name is a threshold or
// limit — context sizes, billing ceilings, duration caps — which is not
// a rate and neither charges nor blocks a verdict.
func catalogLimitName(name string) bool {
	name = strings.ToLower(name)
	return strings.Contains(name, "threshold") ||
		strings.Contains(name, "max_") ||
		strings.Contains(name, "min_seconds") ||
		strings.Contains(name, "max_seconds")
}

// catalogTokenUnitName reports whether a rate-field name bills in token
// units — reasoning_per_1M_tokens, image_input_per_1M_tokens and the like.
// Its zero prices tokens, not a non-token leg, so it cannot vouch for a
// media model's free verdict the way request:"0" or a per-second cost can.
func catalogTokenUnitName(name string) bool {
	return strings.Contains(strings.ToLower(name), "token")
}

// catalogTierName reports whether a field holds conditional pricing —
// tiers, overrides, and multipliers — whose positive rates count only
// when the card's base token rates are all zero.
func catalogTierName(name string) bool {
	name = strings.ToLower(name)
	return strings.Contains(name, "tier") ||
		strings.Contains(name, "override") ||
		strings.Contains(name, "multiplier") ||
		strings.Contains(name, "variant")
}

// catalogScalarText reads a rate field's scalar text — the inside of a
// JSON string or the bare token — and reports false for structured
// values, which are never scalar rates.
func catalogScalarText(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] == '{' || raw[0] == '[' {
		return "", false
	}
	s := string(raw)
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false
		}
	}
	return s, true
}

// catalogScalarRate reads a JSON string or number as a non-negative
// finite rate.
func catalogScalarRate(raw json.RawMessage) (float64, bool) {
	s, ok := catalogScalarText(raw)
	if !ok || s == "" {
		return 0, false
	}
	r, err := strconv.ParseFloat(s, 64)
	return r, err == nil && r >= 0 && !math.IsNaN(r) && !math.IsInf(r, 0)
}

// catalogPositiveInside reports whether a structured value holds a
// positive number anywhere inside it, skipping threshold-and-limit keys
// at every level — those are bounds, not rates.
func catalogPositiveInside(v any) bool {
	return catalogScanValue(v, false)
}

// catalogPositiveRate is catalogPositiveInside restricted to rate-named
// keys — the reading tier, override, and multiplier structures get, so a
// token threshold inside one is never read as a rate.
func catalogPositiveRate(v any) bool {
	return catalogScanValue(v, true)
}

func catalogScanValue(v any, ratesOnly bool) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if catalogLimitName(k) {
				continue
			}
			if ratesOnly && !catalogRateKey(k) {
				if catalogScanValue(x, ratesOnly) {
					return true
				}
				continue
			}
			if catalogPositiveScalar(x) || catalogScanValue(x, ratesOnly) {
				return true
			}
		}
	case []any:
		for _, x := range t {
			if catalogScanValue(x, ratesOnly) {
				return true
			}
		}
	}
	return false
}

// catalogPositiveScalar reports whether a scalar JSON value is a
// positive finite number — quoted or bare.
func catalogPositiveScalar(v any) bool {
	switch t := v.(type) {
	case float64:
		return t > 0 && !math.IsNaN(t) && !math.IsInf(t, 0)
	case string:
		r, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return err == nil && r > 0 && !math.IsNaN(r) && !math.IsInf(r, 0)
	}
	return false
}

// catalogRateKey reports whether a nested key names a price — the slot
// spellings plus the price/cost/usd vocabulary catalogs use inside tier
// structures.
func catalogRateKey(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "prompt", "completion", "input", "output",
		"input_cache_read", "input_cache_write",
		"cached_prompt", "cached_completion",
		"cache_input", "cache_write", "cache_read",
		"request", "cached_request":
		return true
	}
	for _, marker := range []string{
		"price", "cost", "usd", "diem",
		"_rate", "rate_", "rates",
		"per_", "_per_", "per1", "per_m", "permillion", "perthousand",
		"persecond", "perminute", "perhour", "perchar",
		"perrequest", "perimage", "pertoken",
	} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}

// catalogNumber reads a JSON number or numeric string as a rate value.
func catalogNumber(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case string:
		r, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return r, err == nil && !math.IsNaN(r) && !math.IsInf(r, 0)
	}
	return 0, false
}

// catalogCostPricing reads models.dev's cost block: USD per 1M tokens
// under text.input and text.output — cache read/write ride inside
// text.input — while every other leg (audio, image, video) and the
// overrides and multipliers are charges outside the token rates. A leg
// or sub-price carrying a unit is not a token rate and folds into
// otherCharges; cache write as an object of lifetimes takes its lowest
// value.
func catalogCostPricing(raw json.RawMessage) catalogCard {
	var cost any
	if err := json.Unmarshal(raw, &cost); err != nil {
		return catalogCard{}
	}
	obj, ok := cost.(map[string]any)
	if !ok || len(obj) == 0 {
		return catalogCard{}
	}
	var slots [4]float64
	saw := false
	// consumed marks the base-rate paths the walk below must not count
	// as other charges: the token legs' own price and cache blocks.
	consumed := map[string]bool{}
	if text, ok := obj["text"].(map[string]any); ok {
		for _, leg := range []struct {
			key   string
			slot  int
			cache bool
		}{{"input", slotInput, true}, {"output", slotOutput, false}} {
			l, ok := text[leg.key].(map[string]any)
			if !ok {
				continue
			}
			// A leg that names its billing unit is not a token rate —
			// its price is an other charge the walk finds on its own.
			if u, _ := l["unit"].(string); strings.TrimSpace(u) != "" {
				continue
			}
			if v, present := l["price"]; present {
				rate, ok := catalogNumber(v)
				if !ok || rate < 0 {
					return catalogCard{}
				}
				slots[leg.slot] = rate
				saw = true
				consumed["cost.text."+leg.key+".price"] = true
			}
			if !leg.cache {
				continue
			}
			cache, ok := l["cache"].(map[string]any)
			if !ok {
				continue
			}
			consumed["cost.text.input.cache"] = true
			if v, present := cache["read"]; present {
				if rate, ok := catalogNumber(v); ok && rate >= 0 {
					slots[slotCacheRead] = rate
					saw = true
				}
			}
			if v, present := cache["write"]; present {
				if rate, ok := catalogCacheWrite(v); ok {
					slots[slotCacheWrite] = rate
					saw = true
				}
			}
		}
	}
	var ev costEvidence
	catalogCostCharges(obj, "cost", consumed, false, &ev)
	zero := slots[slotInput] == 0 && slots[slotOutput] == 0 &&
		slots[slotCacheRead] == 0 && slots[slotCacheWrite] == 0
	otherCharges := ev.other || (ev.tier && zero)
	if !saw && !otherCharges {
		return catalogCard{zeroNonToken: ev.zeroNonToken}
	}
	p, err := valueobject.NewPricing(slots[slotInput], slots[slotOutput],
		slots[slotCacheRead], slots[slotCacheWrite], otherCharges)
	if err != nil {
		return catalogCard{}
	}
	return catalogCard{pricing: &p, zeroNonToken: ev.zeroNonToken}
}

// costEvidence is what the cost walk found outside the consumed token
// slots: other for plain charges, tier for rates inside overrides and
// multipliers — the latter count only on an all-zero base card — and
// zeroNonToken for a declared $0 on a non-token leg.
type costEvidence struct {
	other        bool
	tier         bool
	zeroNonToken bool
}

// catalogCostCharges walks the cost tree for price evidence the base
// rates never absorbed: a positive "price" anywhere, or a positive
// cache read/write. Tier-named subtrees mark their finds as tier
// evidence.
func catalogCostCharges(v any, path string, consumed map[string]bool, inTier bool, ev *costEvidence) {
	if m, ok := v.(map[string]any); ok {
		for k, x := range m {
			child := k
			if path != "" {
				child = path + "." + k
			}
			if consumed[child] {
				continue
			}
			tier := inTier || catalogTierName(k)
			if k == "price" {
				if catalogPositiveScalar(x) {
					if tier {
						ev.tier = true
					} else {
						ev.other = true
					}
				} else if r, ok := catalogNumber(x); ok && r == 0 {
					ev.zeroNonToken = true
				}
			}
			if k == "cache" {
				if cm, ok := x.(map[string]any); ok &&
					(catalogPositiveInside(cm["read"]) || catalogPositiveInside(cm["write"])) {
					if tier {
						ev.tier = true
					} else {
						ev.other = true
					}
				}
			}
			catalogCostCharges(x, child, consumed, tier, ev)
		}
		return
	}
	if list, ok := v.([]any); ok {
		for i, x := range list {
			catalogCostCharges(x, path+"["+strconv.Itoa(i)+"]", consumed, inTier, ev)
		}
	}
}

// catalogCacheWrite reads a cache-write price: a scalar rate, or the
// lowest of the lifetime-keyed object models.dev sends.
func catalogCacheWrite(v any) (float64, bool) {
	if m, ok := v.(map[string]any); ok {
		best := math.Inf(1)
		found := false
		for _, x := range m {
			if r, ok := catalogNumber(x); ok && r >= 0 && r < best {
				best, found = r, true
			}
		}
		return best, found
	}
	r, ok := catalogNumber(v)
	return r, ok && r >= 0
}

// catalogUSDRate reads a Venice {usd, diem} price object — or a bare
// number — as its USD value.
func catalogUSDRate(raw json.RawMessage) (float64, bool) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, false
	}
	if m, ok := v.(map[string]any); ok {
		return catalogNumber(m["usd"])
	}
	return catalogNumber(v)
}

// catalogSpecPricing reads Venice's model_spec.pricing: USD per 1M
// tokens under {usd, diem} pairs — input, output, cache_input and
// cache_write are the token legs, generation is the per-request rate,
// and every other block (extended tiers, upscale, …) folds into
// otherCharges by the shared field rules.
func catalogSpecPricing(rates map[string]json.RawMessage) catalogCard {
	if len(rates) == 0 {
		return catalogCard{}
	}
	slotOf := map[string]int{
		"input":       slotInput,
		"output":      slotOutput,
		"cache_input": slotCacheRead,
		"cache_write": slotCacheWrite,
	}
	var slots [4]float64
	sawSlot := false
	sc := &cardScan{}
	for name, raw := range rates {
		if idx, ok := slotOf[name]; ok {
			rate, ok := catalogUSDRate(raw)
			if !ok || rate < 0 {
				return catalogCard{}
			}
			slots[idx] = rate
			sawSlot = true
			continue
		}
		if name == "generation" {
			rate, ok := catalogUSDRate(raw)
			if !ok {
				sc.unknownOther = true
				continue
			}
			if rate > 0 {
				sc.requestRate = rate
				sc.otherCharges = true
				sc.declared = true
			} else if rate == 0 {
				sc.zeroNonToken = true
				sc.declared = true
			} else {
				sc.unknownOther = true
			}
			continue
		}
		sc.other(name, raw)
	}
	return catalogCard{
		pricing:      finishCard(slots, sawSlot, sc),
		zeroNonToken: sc.zeroNonToken,
	}
}

// ListModels reads every page of the provider catalog. Existing provider
// model settings are deliberately outside this adapter's responsibility.
//
// The catalog wire follows Provider.APIFamily(), never the style a turn
// takes: the two are different facts, and asking an OpenAI-compatible
// aggregator for its Anthropic-compatible view answers ids its own
// endpoints reject.
func (c *Catalog) ListModels(ctx context.Context, provider *aggregate.Provider, key string, accountID string) ([]dservice.CatalogModel, error) {
	if codexPlanEndpoint(provider.Endpoint()) {
		infos, err := codexcli.ListModels(ctx, c.client, provider.Endpoint(), key, accountID)
		if err != nil {
			return nil, err
		}
		return mapCodexModels(infos, c.codexImageModels(ctx)), nil
	}
	family := provider.APIFamily()
	lists := modelLists(provider.Endpoint())
	if family == enum.APIGemini || family == enum.APIAnthropic {
		// The extra lists are OpenAI-shaped; the vendor paths keep their
		// own decode and their own single list, exactly as before.
		lists = lists[:1]
	}
	models := make([]dservice.CatalogModel, 0)
	seenIDs := make(map[string]bool)
	for _, ml := range lists {
		seenPages := make(map[string]bool)
		page := ""
		for {
			u, err := url.Parse(strings.TrimRight(provider.Endpoint(), "/") + "/" + ml.path)
			if err != nil {
				return nil, apperror.New(400, "invalid provider endpoint", err)
			}
			query := u.Query()
			if ml.query != "" {
				extra, err := url.ParseQuery(ml.query)
				if err != nil {
					return nil, apperror.New(400, "invalid provider endpoint", err)
				}
				for k, vs := range extra {
					query[k] = vs
				}
			}
			switch family {
			case enum.APIAnthropic:
				query.Set("limit", "1000")
				if page != "" {
					query.Set("after_id", page)
				}
			case enum.APIGemini:
				query.Set("pageSize", "1000")
				if page != "" {
					query.Set("pageToken", page)
				}
			}
			u.RawQuery = query.Encode()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
			if err != nil {
				return nil, apperror.New(400, "invalid provider endpoint", err)
			}
			req.Header.Set("User-Agent", wire.UserAgent())
			if key := key; key != "" {
				switch family {
				case enum.APIAnthropic:
					req.Header.Set("x-api-key", key)
				case enum.APIGemini:
					req.Header.Set("x-goog-api-key", key)
				default:
					req.Header.Set("Authorization", "Bearer "+key)
				}
			}
			if family == enum.APIAnthropic {
				req.Header.Set("anthropic-version", "2023-06-01")
			}
			resp, err := c.client.Do(req)
			if err != nil {
				return nil, apperror.New(502, "could not fetch provider models", err)
			}
			if resp.StatusCode != http.StatusOK {
				resp.Body.Close()
				return nil, apperror.New(502, fmt.Sprintf("provider model list failed (HTTP %d)", resp.StatusCode), fmt.Errorf("upstream status %d", resp.StatusCode))
			}
			var body struct {
				Data   []optional[catalogEntry] `json:"data"`
				Models []struct {
					Name                       string   `json:"name"`
					DisplayName                string   `json:"displayName"`
					InputTokenLimit            int      `json:"inputTokenLimit"`
					OutputTokenLimit           int      `json:"outputTokenLimit"`
					SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
				} `json:"models"`
				HasMore       bool   `json:"has_more"`
				LastID        string `json:"last_id"`
				NextPageToken string `json:"nextPageToken"`
			}
			err = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if err != nil {
				return nil, apperror.New(502, "invalid provider model list: "+err.Error(), err)
			}
			if family == enum.APIGemini && body.Models == nil ||
				family != enum.APIGemini && body.Data == nil {
				return nil, apperror.New(502, "invalid provider model list: model array missing", fmt.Errorf("model array missing"))
			}
			if family == enum.APIGemini {
				for _, entry := range body.Models {
					if len(entry.SupportedGenerationMethods) > 0 {
						chat := slices.Contains(entry.SupportedGenerationMethods, "generateContent")
						if !chat {
							continue
						}
					}
					id := strings.TrimPrefix(entry.Name, "models/")
					if id != "" && !seenIDs[id] {
						models = append(models, dservice.CatalogModel{
							ID:            id,
							Name:          entry.DisplayName,
							ContextWindow: entry.InputTokenLimit,
							OutputLimit:   entry.OutputTokenLimit,
						})
						seenIDs[id] = true
					}
				}
				page = body.NextPageToken
			} else {
				for _, entry := range body.Data {
					e := entry.value
					if e.ID.value == "" || seenIDs[e.ID.value] {
						continue
					}
					m := e.toCatalogModel()
					if ml.keep != nil && !ml.keep(e, m) {
						continue
					}
					if ml.kind != "" {
						m.ModelType = ml.kind
					}
					models = append(models, m)
					seenIDs[e.ID.value] = true
				}
				if family == enum.APIAnthropic && body.HasMore {
					if body.LastID == "" {
						return nil, apperror.New(502, "invalid provider model pagination", fmt.Errorf("cursor missing"))
					}
					page = body.LastID
				} else {
					page = ""
				}
			}
			if page == "" {
				break
			}
			if seenPages[page] {
				return nil, apperror.New(502, "invalid provider model pagination", fmt.Errorf("repeated cursor"))
			}
			seenPages[page] = true
		}
	}
	return models, nil
}

// ListUpstreams returns what the picker's upstream layer can pin: on
// OpenRouter the routable backends of the model's endpoints (the names a
// provider.order pin accepts), on OpenAI its service tiers. The tiers are a
// fixed list because no OpenAI endpoint reports which model takes which —
// the API refuses a tier a model does not serve. Other surfaces return empty.
func (c *Catalog) ListUpstreams(ctx context.Context, provider *aggregate.Provider, key string, modelID string) ([]dservice.Upstream, error) {
	if enum.OpenAI.MatchesEndpoint(provider.Endpoint()) {
		return []dservice.Upstream{
			{Name: "Standard", Slug: enum.ServiceTierStandard.String()},
			{Name: "Flex", Slug: enum.ServiceTierFlex.String()},
			{Name: "Fast", Slug: enum.ServiceTierFast.String()},
			{Name: "Ultrafast", Slug: enum.ServiceTierUltrafast.String()},
		}, nil
	}
	if !enum.OpenRouter.MatchesEndpoint(provider.Endpoint()) || !strings.Contains(modelID, "/") {
		return nil, nil
	}
	// The id is path data, not URL syntax — escape each segment so a
	// delimiter inside one can't push /endpoints into the query, while
	// the vendor/name slash keeps the separator it routes on.
	// PathEscape leaves "." and ".." untouched, so those segments are
	// rejected before the request: they would climb out of /models/.
	segs := strings.Split(modelID, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, apperror.New(400, "invalid model id", fmt.Errorf("model id %q", modelID))
		}
	}
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	u := strings.TrimRight(provider.Endpoint(), "/") + "/models/" + strings.Join(segs, "/") + "/endpoints"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, apperror.New(400, "invalid provider endpoint", err)
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	if key := key; key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, apperror.New(502, "could not fetch upstream providers", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil // model with no routable endpoints
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apperror.New(502, fmt.Sprintf("provider endpoints failed (HTTP %d)", resp.StatusCode), fmt.Errorf("upstream status %d", resp.StatusCode))
	}
	var body struct {
		Data struct {
			Endpoints []struct {
				ProviderName string `json:"provider_name"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, apperror.New(502, "invalid provider endpoints", err)
	}
	out := make([]dservice.Upstream, 0, len(body.Data.Endpoints))
	seen := make(map[string]bool)
	for _, ep := range body.Data.Endpoints {
		if ep.ProviderName != "" && !seen[ep.ProviderName] {
			out = append(out, dservice.Upstream{Name: ep.ProviderName, Slug: ep.ProviderName})
			seen[ep.ProviderName] = true
		}
	}
	return out, nil
}

// codexPlanEndpoint reports whether the provider endpoint is the
// ChatGPT-plan Codex backend — the surface whose model catalog lives at
// /models behind the account headers. The rule keys on the endpoint
// host, like the wire adapters' rule, so a lookalike host never
// inherits it. Pure predicate: testable without a live ChatGPT host.
func codexPlanEndpoint(endpoint string) bool {
	return enum.ChatGPT.MatchesEndpoint(endpoint)
}

// codexImageCatalogURL is OpenRouter's public model list — readable without
// a key — narrowed to models whose output is an image. The ChatGPT plan's
// own model list names chat models only, so the plan's gpt-image variants
// are discovered here instead of spelled out in code.
var codexImageCatalogURL = "https://openrouter.ai/api/v1/models?output_modalities=image"

// codexImageBase are the plan's image models that discovery does not supply:
// gpt-image-2 is the id upstream codex-rs sends for the plan (`IMAGE_MODEL`
// in ext/image-generation/src/tool.rs), and gpt-image-1.5 its documented
// transparent-background fallback, which OpenRouter does not list. Every
// image model edits from reference images, so each takes text and image
// input.
var codexImageBase = []dservice.CatalogModel{
	{ID: "gpt-image-2", Name: "GPT Image 2", ModelType: enum.ModelTypeImage, InputModalities: codexImageInputs},
	{ID: "gpt-image-1.5", Name: "GPT Image 1.5", ModelType: enum.ModelTypeImage, InputModalities: codexImageInputs},
}

// codexImageModels returns the seeds for the ChatGPT plan's image models:
// the base pair, then every OpenAI gpt-image model OpenRouter's public
// image-only list names — vendor prefix stripped, any `:suffix` folded (the
// list's `:batch` twins share their base model's id) — minus ids already
// seeded. The read is best-effort: any failure keeps the base and never
// fails the plan's catalog.
func (c *Catalog) codexImageModels(ctx context.Context) []dservice.CatalogModel {
	out := slices.Clone(codexImageBase)
	seen := make(map[string]bool, len(out))
	for _, m := range out {
		seen[m.ID] = true
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, codexImageCatalogURL, nil)
	if err != nil {
		return out
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	resp, err := c.client.Do(req)
	if err != nil {
		return out
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out
	}
	var body struct {
		Data []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Architecture *struct {
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return out
	}
	for _, e := range body.Data {
		// OpenAI's own image family only: the plan serves OpenAI models,
		// and another vendor's image model has no place on this provider.
		id, ok := strings.CutPrefix(e.ID, "openai/")
		if !ok {
			continue
		}
		if i := strings.IndexByte(id, ':'); i > 0 {
			id = id[:i]
		}
		if !strings.HasPrefix(id, "gpt-image-") || seen[id] {
			continue
		}
		if e.Architecture == nil || !slices.Contains(e.Architecture.OutputModalities, string(enum.ModalityImage)) {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(e.Name, "OpenAI: "), " (batch)")
		if name == "" {
			name = id
		}
		seen[id] = true
		out = append(out, dservice.CatalogModel{ID: id, Name: name, ModelType: enum.ModelTypeImage, InputModalities: codexImageInputs})
	}
	return out
}

// codexImageInputs is what every seeded image model takes: the prompt and,
// for the edits endpoint, reference images.
var codexImageInputs = []enum.Modality{enum.ModalityText, enum.ModalityImage}

// mapCodexModels converts the Codex backend's model entries into catalog
// models, keeping only entries the backend marks API-visible — that
// visibility policy belongs to the catalog, not the wire decode. The
// plan's image seeds come after them. It is a separately testable
// algorithm: the /models fetch stays in codexcli.
func mapCodexModels(infos []codexcli.ModelInfo, seeds []dservice.CatalogModel) []dservice.CatalogModel {
	out := make([]dservice.CatalogModel, 0, len(infos)+len(seeds))
	index := make(map[string]int, len(infos))
	for _, mi := range infos {
		if !mi.SupportedInAPI {
			continue
		}
		name := mi.DisplayName
		if name == "" {
			name = mi.Slug
		}
		window := mi.ContextWindow
		if window == 0 {
			window = mi.MaxContextWindow
		}
		index[mi.Slug] = len(out)
		out = append(out, dservice.CatalogModel{ID: mi.Slug, Name: name, ContextWindow: window})
	}
	for _, seed := range seeds {
		// A seed the list itself names keeps its own name and window; the
		// kind and input modalities the list never declares are filled.
		if i, ok := index[seed.ID]; ok {
			out[i].ModelType = seed.ModelType
			out[i].InputModalities = seed.InputModalities
			continue
		}
		out = append(out, seed)
	}
	return out
}
