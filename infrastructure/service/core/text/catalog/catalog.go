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

// catalogEntry is the OpenRouter-shaped model payload — also what
// OpenRouter-compatible relays and Anthropic's /v1/models answer with a
// subset of. Every field is optional on the wire; undeclared metadata
// stays zero so the merge reads it as "the provider did not say".
type catalogEntry struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DisplayName   string `json:"display_name"` // Anthropic-style name key
	CanonicalSlug string `json:"canonical_slug"`
	AliasTarget   *struct {
		Slug string `json:"slug"`
	} `json:"alias_target"`
	ContextLength int `json:"context_length"`
	TopProvider   *struct {
		MaxCompletionTokens int `json:"max_completion_tokens"`
	} `json:"top_provider"`
	Architecture *struct {
		InputModalities  []string `json:"input_modalities"`
		OutputModalities []string `json:"output_modalities"`
	} `json:"architecture"`
	// An aggregator declares the same lists at the top level, where
	// OpenRouter and models.dev nest them under architecture/modalities.
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
	// endpoints is the wire surface list an aggregator declares — the
	// paths the model is actually served on ("/api/v1/chat/completions",
	// "/api/v1/videos", …). Absent on catalogs that do not say.
	Endpoints   []string       `json:"endpoints"`
	Reasoning   catalogEfforts `json:"reasoning"`
	EffortTiers []string       `json:"effort_tiers"` // the aggregator's spelling of the same fact
	// pricing is the provider's raw rate map — rates arrive as strings in
	// arbitrary units and names beyond the four token fields (request,
	// image, …), so catalogPricing reads it whole rather than naming fields.
	Pricing map[string]json.RawMessage `json:"pricing"`

	// models.dev-shaped entries (opencode zen/go): a model kind, MIME-typed
	// modality lists, token limits, and reasoning efforts under capabilities.
	Type           string `json:"type"`
	CanonicalID    string `json:"canonical_id"`
	RecommendedAPI string `json:"recommended_api"`
	APIFormat      string `json:"api_format"`
	Modalities     *struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Limit *struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
	Capabilities *struct {
		Reasoning catalogEfforts `json:"reasoning"`
	} `json:"capabilities"`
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
	"decision":      enum.ModelTypeDecision,
	"realtime":      enum.ModelTypeRealtime,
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
		ID:            e.ID,
		Name:          e.Name,
		Canonical:     e.CanonicalSlug,
		ContextWindow: e.ContextLength,
	}
	if m.Name == "" {
		m.Name = e.DisplayName
	}
	if e.AliasTarget != nil {
		m.AliasOf = e.AliasTarget.Slug
	}
	if e.TopProvider != nil {
		m.OutputLimit = e.TopProvider.MaxCompletionTokens
	}
	if m.Canonical == "" {
		m.Canonical = e.CanonicalID
	}
	if e.Limit != nil {
		if m.ContextWindow == 0 {
			m.ContextWindow = e.Limit.Context
		}
		if m.OutputLimit == 0 {
			m.OutputLimit = e.Limit.Output
		}
	}
	if t, ok := catalogModelTypes[strings.ToLower(e.Type)]; ok {
		m.ModelType = t
	}
	// A per-model wire pin, under either name a catalog gives it: models.dev
	// calls it recommended_api, an aggregator api_format.
	if st, ok := catalogStyles[strings.ToLower(e.RecommendedAPI)]; ok {
		m.Style = st
	} else if st, ok := catalogStyles[strings.ToLower(e.APIFormat)]; ok {
		m.Style = st
	}
	// Three modality vocabularies, one per side: OpenRouter and models.dev
	// nest their lists under architecture/modalities, an aggregator declares
	// them at the top level. A side the richer shape left empty falls through.
	var in, out []string
	if e.Architecture != nil {
		in, out = e.Architecture.InputModalities, e.Architecture.OutputModalities
	}
	if e.Modalities != nil {
		if in == nil {
			in = e.Modalities.Input
		}
		if out == nil {
			out = e.Modalities.Output
		}
	}
	if in == nil {
		in = e.InputModalities
	}
	if out == nil {
		out = e.OutputModalities
	}
	m.InputModalities, _ = parseModalities(in)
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
	m.Pricing = catalogPricing(e.Pricing)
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
			m.ModelType = dservice.MusicModelType(m.OutputModalities, perRequestPriced(e.Pricing), m.Pricing)
		}
	}
	// A provider that lists a model with neither a kind nor modalities
	// (OpenAI and Ollama do) leaves only its name to go on.
	if m.ModelType == "" && !outDeclared {
		m.ModelType = typeFromID(e.ID)
	}
	efforts := []string(e.Reasoning)
	if len(efforts) == 0 && e.Capabilities != nil {
		efforts = []string(e.Capabilities.Reasoning)
	}
	if len(efforts) == 0 {
		efforts = e.EffortTiers
	}
	for _, v := range efforts {
		if eff, ok := enum.ParseEffort(v); ok && !eff.IsUnset() {
			m.SupportedEfforts = append(m.SupportedEfforts, eff)
		}
	}
	// Zero token legs prove "free" only when they price the wire the
	// model is served on. A model whose declared endpoints are all
	// non-chat media wires (OpenRouter's /videos, /images, …) carries
	// placeholder zeros next to a rate this payload does not carry —
	// an all-zero card there is unknown price, not free. A declared
	// nonzero card is untouched, and a catalog that declares no
	// endpoints keeps today's verdict.
	if m.Pricing != nil && m.Pricing.IsFree() && mediaOnly(e.Endpoints) {
		m.Pricing = nil
	}
	return m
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
		if strings.Contains(ep, "/chat/completions") || strings.Contains(ep, "/completions") ||
			strings.Contains(ep, "/messages") || strings.Contains(ep, "/responses") {
			return false
		}
	}
	return true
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
	{enum.ModelTypeTranscription, regexp.MustCompile(`(^|[-_/.:])(whisper|transcribe|stt)($|[-_/.:\d])`)},
	{enum.ModelTypeSpeech, regexp.MustCompile(`(^|[-_/.:])tts($|[-_/.:\d])|text-to-speech`)},
	{enum.ModelTypeImage, regexp.MustCompile(`(^|[-_/.:])(dall-e|gpt-image|imagen|flux|stable-diffusion|sdxl)`)},
	{enum.ModelTypeVideo, regexp.MustCompile(`(^|[-_/.:])(sora|veo|kling)($|[-_/.:\d])`)},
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

// catalogPricing keeps usable token rates even when an additional rate
// cannot be read. An unknown additional rate blocks a free verdict.
func catalogPricing(rates map[string]json.RawMessage) *valueobject.Pricing {
	var input, output, cacheRead, cacheWrite, requestRate float64
	var declared, otherCharges, unknownOtherRates bool
	for name, raw := range rates {
		if name == "discount" || string(raw) == "null" {
			continue
		}
		s := string(raw)
		if len(raw) > 0 && raw[0] == '"' {
			if err := json.Unmarshal(raw, &s); err != nil {
				return nil
			}
		}
		if s == "" {
			continue
		}
		rate, err := strconv.ParseFloat(s, 64)
		valid := err == nil && rate >= 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0)
		switch name {
		case "prompt", "completion", "input_cache_read", "input_cache_write":
			if !valid {
				return nil
			}
			declared = true
			switch name {
			case "prompt":
				input = rate
			case "completion":
				output = rate
			case "input_cache_read":
				cacheRead = rate
			case "input_cache_write":
				cacheWrite = rate
			}
		default:
			if !valid {
				unknownOtherRates = true
				continue
			}
			declared = true
			otherCharges = otherCharges || rate > 0
			// "request" is the per-item price media generation bills —
			// kept as a value, unlike the other folded rates.
			if name == "request" && rate > 0 {
				requestRate = rate
			}
		}
	}
	if !declared || (unknownOtherRates && !otherCharges && input == 0 && output == 0 && cacheRead == 0 && cacheWrite == 0) {
		return nil
	}
	p, err := valueobject.NewPricing(input*1_000_000, output*1_000_000, cacheRead*1_000_000, cacheWrite*1_000_000, otherCharges)
	if err != nil {
		return nil
	}
	p = p.WithRequestRate(requestRate)
	return &p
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
	base := strings.TrimRight(provider.Endpoint(), "/") + "/models"
	models := make([]dservice.CatalogModel, 0)
	seenIDs := make(map[string]bool)
	seenPages := make(map[string]bool)
	page := ""
	for {
		u, err := url.Parse(base)
		if err != nil {
			return nil, apperror.New(400, "invalid provider endpoint", err)
		}
		query := u.Query()
		// OpenRouter lists only the models that answer in text unless asked
		// for every output: the image, video, speech, transcription,
		// embedding, rerank, and decision models are left out of /models
		// otherwise, and name their kind as their output.
		if enum.OpenRouter.MatchesEndpoint(provider.Endpoint()) {
			query.Set("output_modalities", "all")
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
			Data   []catalogEntry `json:"data"`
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
				if entry.ID != "" && !seenIDs[entry.ID] {
					models = append(models, entry.toCatalogModel())
					seenIDs[entry.ID] = true
				}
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
