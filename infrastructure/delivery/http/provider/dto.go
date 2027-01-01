package provider

import (
	"strings"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/mediacodec"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type pricingDTO struct {
	InputPerMillionUsd      float64 `json:"inputPerMillionUsd"`
	OutputPerMillionUsd     float64 `json:"outputPerMillionUsd"`
	CacheReadPerMillionUsd  float64 `json:"cacheReadPerMillionUsd"`
	CacheWritePerMillionUsd float64 `json:"cacheWritePerMillionUsd"`
	// OtherCharges marks a declared rate outside the four token fields —
	// present only when the card charges for something else, so a model
	// that is not free for token reasons alone still says so.
	OtherCharges bool `json:"otherCharges,omitempty"`
	// RequestUsd is the per-request price in USD — present only when the
	// card declares one (media models bill per item, not per token).
	RequestUsd *float64 `json:"requestUsd,omitempty"`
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
	ReasoningSummary string   `json:"reasoningSummary,omitempty"`
	Verbosity        string   `json:"verbosity,omitempty"`
	ModelType        string   `json:"modelType,omitempty"`
	// Listed marks the entries the chat picker offers — the shared
	// ModelListedInPicker floor, so every client surface applies the
	// same rule. Management views still show the full catalog.
	Listed        bool   `json:"listed"`
	Style         string `json:"style,omitempty"`
	ContextWindow int    `json:"contextWindow"`
	// UsableContextWindow is the owner's usable window below the maximum —
	// the total compaction budgeting derives from. Absent means unset, so
	// budgeting follows ContextWindow; the maximum itself is never rewritten.
	UsableContextWindow *int `json:"usableContextWindow,omitempty"`
	// Pricing is the declared rate card — absent when the provider never
	// published one, so "no price" reads as unknown rather than free.
	Pricing *pricingDTO `json:"pricing,omitempty"`
	// Free is true when the declared rate card charges nothing, or, with
	// no declared card, when the id ends in ":free" or "-free" or the
	// model runs on this machine; read-only, derived, never writable.
	Free             bool     `json:"free"`
	InputModalities  []string `json:"inputModalities,omitempty"`
	OutputModalities []string `json:"outputModalities,omitempty"`

	// Catalog-declared metadata, as imported or written.
	Name             string   `json:"name,omitempty"`
	Canonical        string   `json:"canonical,omitempty"`
	AliasOf          string   `json:"aliasOf,omitempty"`
	OutputLimit      int      `json:"outputLimit,omitempty"`
	MaxImages        int      `json:"maxImages,omitempty"`
	SupportedEfforts []string `json:"supportedEfforts,omitempty"`
	// Variant is the aggregator parse of the entry id — route, effort,
	// fast — present only on an aggregator provider whose id parses.
	// Derived on read by the application rule; never stored.
	Variant *modelVariantDTO `json:"variant,omitempty"`
	// PromptCacheTtl is the model's prompt-cache declaration: "" (not
	// declared), or one token of the prompt-cache vocabulary — 5m, 30m,
	// 1h, 12h, 24h. It is always written — a client must be able to see
	// "not declared" without guessing from an absent field.
	PromptCacheTtl string `json:"promptCacheTtl"`
	// MediaOptions are an image or video model's generation defaults;
	// absent means none — most catalog entries carry none, so the field is
	// not written for them.
	MediaOptions *mediaOptionsDTO `json:"mediaOptions,omitempty"`
	// AddedBy is the provenance flag — "api" for catalog imports, "owner"
	// for hand-entered models. Read-only: the write path derives it
	// server-side and ignores whatever a client sends.
	AddedBy string `json:"addedBy"`
	// Away marks a model a local-models-only project cannot use, in the
	// domain verdict's own words ("cloud_provider", "forwards",
	// "cloud_model"); "" admits. Pickers show it disabled there.
	Away string `json:"away,omitempty"`
}

// modelVariantDTO is the aggregator parse of a catalog id — which route
// prefix, effort marker, and fast flag the concrete id carries.
type modelVariantDTO struct {
	Route  string `json:"route,omitempty"`
	Effort string `json:"effort,omitempty"`
	Fast   bool   `json:"fast,omitempty"`
}

// mediaOptionsDTO is the shared Settings → Models media-options wire shape.
type mediaOptionsDTO = mediacodec.Options

func toMediaOptions(o valueobject.MediaOptions) *mediaOptionsDTO {
	return mediacodec.EncodeOptions(o)
}

func toModel(endpoint string, aggregator enum.Aggregator, m entity.Model) modelDTO {
	p := m.Pricing()
	verdict := dservice.LocalModelVerdictParts(aggregate.EndpointOnThisMachine(endpoint), aggregator, m.ID(), false)
	var usable *int
	if v, ok := m.UsableContextWindow(); ok {
		usable = &v
	}
	out := modelDTO{
		ID:                  m.ID(),
		Temperature:         m.Temperature(),
		TopP:                m.TopP(),
		TopK:                m.TopK(),
		MaxOutputTokens:     m.MaxOutputTokens(),
		PresencePenalty:     m.PresencePenalty(),
		FrequencyPenalty:    m.FrequencyPenalty(),
		Seed:                m.Seed(),
		ReasoningSummary:    m.ReasoningSummary().String(),
		Verbosity:           m.Verbosity().String(),
		ModelType:           m.ModelType().String(),
		Listed:              appprovider.ModelListedInPicker(m),
		ContextWindow:       m.ContextWindow(),
		UsableContextWindow: usable,
		Name:                m.Name(),
		Canonical:           m.Canonical(),
		AliasOf:             m.AliasOf(),
		OutputLimit:         m.OutputLimit(),
		MaxImages:           m.MaxImages(),
		MediaOptions:        toMediaOptions(m.MediaOptions()),
		AddedBy:             m.AddedBy().String(),
		Away:                verdict.Away(),
		Free:                dservice.ModelFree(m, verdict),
	}
	if p.Declared() {
		out.Pricing = &pricingDTO{
			InputPerMillionUsd:      p.InputPerM(),
			OutputPerMillionUsd:     p.OutputPerM(),
			CacheReadPerMillionUsd:  p.CacheReadPerM(),
			CacheWritePerMillionUsd: p.CacheWritePerM(),
			OtherCharges:            p.HasOtherCharges(),
			RequestUsd:              p.RequestRate(),
		}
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
	if v, ok := appprovider.ModelVariantOf(aggregator, m); ok {
		out.Variant = &modelVariantDTO{Route: v.Route, Effort: v.Effort.String(), Fast: v.Fast}
	}
	out.PromptCacheTtl = promptCacheDeclarationOf(m)
	return out
}

// promptCacheDeclarationOf reports the one prompt-cache token this model
// declares, "" when it declares none. The wire carries a single token by
// contract; a catalog that declared more than one (no importer fills this
// yet) answers the first token in the vocabulary, and one outside it answers
// nothing.
func promptCacheDeclarationOf(m entity.Model) string {
	for _, token := range m.PromptCacheDeclared() {
		if t, ok := enum.ParsePromptCacheTTL(token); ok {
			return t.String()
		}
	}
	return ""
}

// credentialDTO is the provider's credential as the owner may see it. It never
// carries key material, a raw reference, or a token.
type credentialDTO struct {
	Kind    string      `json:"kind"`              // none | api_key | oauth | cloud_identity
	State   string      `json:"state"`             // unset | api_key_set | signed_in | needs_sign_in | broken
	Source  string      `json:"source,omitempty"`  // api_key: env | vaulted — cloud_identity: adc | service_account
	Account *accountDTO `json:"account,omitempty"` // oauth only
}

type accountDTO struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

type providerDTO struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Style    string `json:"style"`
	Endpoint string `json:"endpoint"`
	// ServiceLabel is the server's classification of the endpoint's known
	// service — "ChatGPT plan", "OpenAI API", or "" — always present so a
	// surface can tell same-named providers apart. Read-only.
	ServiceLabel string `json:"serviceLabel"`
	// Service is the same classification as the closed enum — the billing
	// service a dispatched call captures — `openai_api`, `chatgpt_plan`,
	// `other`, or `unknown` for a broken record. Read-only; a stored
	// preference keys on it so an endpoint edit cannot silently move a
	// pin or recent onto the other service.
	Service    string        `json:"service"`
	Credential credentialDTO `json:"credential"`
	Broken     bool          `json:"broken"`
	Stream     bool          `json:"stream"`
	// Aggregator is the self-hosted aggregator software: "" (none),
	// omniroute, or 9router.
	Aggregator string `json:"aggregator"`
	// SignInSupported is true when the server can sign this provider in
	// with an account — a device-code authorizer is wired for it.
	SignInSupported bool `json:"signInSupported"`
	// KeySignInSupported is true when the server can sign this provider in
	// with a browser key consent (OpenRouter).
	KeySignInSupported bool `json:"keySignInSupported"`
	// Connection is the server's classification: oauth when NusaShell has
	// a sign-in for this provider, api_key otherwise. The web tabs filter
	// on it; never derive it on the client.
	Connection string `json:"connection"`
	// Managed marks the provider NusaShell runs itself, the local models.
	// Its address, key, and model list cannot be edited here. Read-only.
	Managed bool       `json:"managed"`
	Models  []modelDTO `json:"models"`
	// BalanceThresholds is the owner's warn/bad balance levels — omitted
	// when unset, like every other absent-when-empty projection.
	BalanceThresholds *balanceThresholdsDTO `json:"balanceThresholds,omitempty"`
}

// balanceThresholdsDTO is the wire pair of decimal strings the domain
// validated; both directions share the {warn, bad} shape.
type balanceThresholdsDTO struct {
	Warn string `json:"warn"`
	Bad  string `json:"bad"`
}

// toCredential flattens the credential projection: the stored value's
// kind, its live state, and — for api keys — where the reference
// resolves from. The raw KeyRef string ("env:NAME"/"secret:<key>") and
// any token never cross the wire. A stored reference that will not
// resolve reports broken; the record's own decode failure stays on the
// separate Broken flag.
func toCredential(i appprovider.ProviderInfo) credentialDTO {
	cred := i.Credential
	switch cred.Kind() {
	case enum.CredentialOAuth:
		d := credentialDTO{
			Kind:  cred.Kind().String(),
			State: cred.State(time.Now()).String(),
		}
		if t, ok := cred.OAuth(); ok {
			d.Account = &accountDTO{Email: t.Account.Email, Name: t.Account.Name}
		}
		return d
	case enum.CredentialAPIKey:
		return credentialDTO{
			Kind:   cred.Kind().String(),
			State:  cred.State(time.Now()).String(),
			Source: keySource(i.KeyRef),
		}
	case enum.CredentialCloudIdentity:
		d := credentialDTO{
			Kind:  cred.Kind().String(),
			State: cred.State(time.Now()).String(),
		}
		if ci, ok := cred.CloudIdentity(); ok {
			d.Source = string(ci.Source)
		}
		return d
	}
	if i.KeySet && !i.KeyResolved {
		return credentialDTO{
			Kind:   enum.CredentialAPIKey.String(),
			State:  "broken",
			Source: keySource(i.KeyRef),
		}
	}
	return credentialDTO{
		Kind:  enum.CredentialNone.String(),
		State: enum.CredentialUnset.String(),
	}
}

// keySource names where an api-key reference resolves from — env or
// the vault — without exposing the reference itself.
func keySource(keyRef string) string {
	if strings.HasPrefix(keyRef, valueobject.KeyRefEnv) {
		return "env"
	}
	return "vaulted"
}

func toProvider(i appprovider.ProviderInfo) providerDTO {
	out := providerDTO{
		ID:                 i.ID,
		Name:               i.Name,
		Style:              i.Style.String(),
		Endpoint:           i.Endpoint,
		ServiceLabel:       i.ServiceLabel,
		Service:            i.Service.String(),
		Credential:         toCredential(i),
		Broken:             i.Broken,
		Stream:             i.Stream,
		Aggregator:         i.Aggregator.String(),
		SignInSupported:    i.SignInSupported,
		KeySignInSupported: i.KeySignInSupported,
		Connection:         string(i.Connection),
		Managed:            appprovider.Managed(i.ID),
		Models:             make([]modelDTO, 0, len(i.Models)),
	}
	if !i.BalanceThresholds.Unset() {
		out.BalanceThresholds = &balanceThresholdsDTO{
			Warn: i.BalanceThresholds.Warn,
			Bad:  i.BalanceThresholds.Bad,
		}
	}
	for _, m := range i.Models {
		out.Models = append(out.Models, toModel(i.Endpoint, i.Aggregator, m))
	}
	return out
}

// providerWriteDTO is the mutation response — the sanitized projection
// plus the import outcome of the write that just ran. `added` and
// `removed` always serialize (empty arrays when nothing merged or was
// pruned); `catalogError` appears only when the post-write catalog merge
// failed — the record itself saved, so the status stays 200.
type providerWriteDTO struct {
	providerDTO
	Added        []string `json:"added"`
	Removed      []string `json:"removed"`
	CatalogError string   `json:"catalogError,omitempty"`
}

func toProviderWrite(i appprovider.ProviderInfo, out appprovider.UpsertOutcome) providerWriteDTO {
	d := providerWriteDTO{
		providerDTO:  toProvider(i),
		Added:        out.Added,
		Removed:      out.Removed,
		CatalogError: out.CatalogError,
	}
	if d.Added == nil {
		d.Added = []string{}
	}
	if d.Removed == nil {
		d.Removed = []string{}
	}
	return d
}
