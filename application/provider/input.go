package appprovider

import (
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ProviderInput is the full provider document — Upsert replaces, it does
// not merge. Every readable field is authoritative on each call; the one
// write-only field, ApiKey, is the exception because callers can never
// read back what they would resend:
//
//   - nil: keep the stored credential verbatim — env:/secret:
//     indirections survive edits to other fields. On a new provider nil
//     configures no key.
//   - pointer to "": clear the credential — the ref and the vault entry.
//   - pointer to a value: set it — a literal is written to the
//     SecretStore under "provider/<id>/api_key" and the record stores its
//     "secret:" name; an "env:NAME"/"secret:<key>" ref persists as-is.
//
// Credential is the one non-api-key sign-in material a document can
// carry: a cloud identity (ADC or a vaulted service account). It
// conflicts with a present ApiKey — one document sets one credential —
// and nil keeps the stored credential like ApiKey nil does. Account
// sign-ins (oauth) stay sign-in-flow-owned and cannot be written here.
//
// Stream nil takes the domain default (enabled); a pointer toggles it.
// Models replaces the whole catalog — omit it to clear.
type ProviderInput struct {
	ID       string
	Name     string
	Style    enum.Style
	Endpoint string
	ApiKey   *string
	// Credential replaces the stored credential with a cloud identity.
	// The service-account JSON inside is write-only: it vaults under the
	// provider's cloud-identity key and never reads back.
	Credential *CloudIdentityInput
	Stream     *bool
	// Aggregator is the self-hosted aggregator software the provider runs;
	// "" declares none, like every other readable field of the document.
	Aggregator enum.Aggregator
	// BalanceThresholds is the owner's warn/bad balance levels, validated
	// by valueobject.NewBalanceThresholds — a bad pair fails the upsert.
	// nil keeps the stored pair (both empty clears it), the same
	// keep-on-omit rule ApiKey follows for the credential.
	BalanceThresholds *valueobject.BalanceThresholds
	Models            []ModelInput
}

// CloudIdentityInput is the write-side cloud sign-in: which identity
// source answers, plus the service-account JSON when the source is
// service_account. The JSON is validated by the vendor's credential
// chain at token time, not here — storing it is enough.
type CloudIdentityInput struct {
	Source valueobject.CloudIdentitySource
	// ServiceAccount is the service-account JSON document — required iff
	// Source is service_account, rejected for adc.
	ServiceAccount string
}

// ModelInput carries one catalog entry. Pointers mirror the entity's
// "unset ≠ zero" rule — nil means the param is omitted from the wire,
// not sent as 0. Enum fields accept the "" zero value as unset; a cast
// value outside the enum's set is a 400, never silently dropped.
type ModelInput struct {
	ID               string
	Temperature      *float64
	TopP             *float64
	TopK             *int
	MaxOutputTokens  *int
	PresencePenalty  *float64
	FrequencyPenalty *float64
	Seed             *int64
	StopSequences    []string
	Effort           enum.Effort
	ReasoningSummary enum.ReasoningSummary
	Verbosity        enum.Verbosity
	ModelType        enum.ModelType
	Style            enum.Style // wire-surface override — "" inherits the provider
	ContextWindow    int
	Pricing          *valueobject.Pricing
	InputModalities  []enum.Modality
	OutputModalities []enum.Modality
	OptionalContent  map[string]string
	// UsableContextWindow is the owner's usable window — the total budgeting
	// may use, below the physical maximum. nil means unset; the stored
	// contextWindow stays the maximum either way.
	UsableContextWindow *int
	// MediaOptions are the media model's generation defaults; zero clears
	// them, like every other readable field of the full-replace document.
	MediaOptions valueobject.MediaOptions

	// Catalog-declared metadata — same fields an import backfills. Set
	// them only for providers whose catalog stays silent; a provider
	// declaration fills these on empty fields during merge.
	Name             string
	Canonical        string
	AliasOf          string
	OutputLimit      int
	MaxImages        int
	SupportedEfforts []enum.Effort
	// PromptCacheTtl is the prompt-cache token this model declares —
	// capabilities.prompt_cache.ttl, one token: "" (not declared), 5m, or 1h.
	// nil and "" both clear it: a PUT replaces the document, so absent means
	// not declared. The vocabulary is this field alone; it is not
	// conversation.prompt_cache_ttl.
	PromptCacheTtl *string
}

// ProviderInfo is the sanitized read projection for transports: the whole
// document minus key material. KeyRef carries the stored indirection so a
// UI can distinguish "env-managed" from "vaulted" from "unset"; KeySet
// reports a credential is configured even when it sits inline (a stored
// literal never crosses — KeyRef stays "" there). Broken marks a record
// the send path can't use — undecodable file or unresolvable ref — so the
// management view can surface it instead of hiding it.
type ProviderInfo struct {
	ID   string
	Name string
	// ServiceLabel is the server's classification of the endpoint's known
	// service — "ChatGPT plan", "OpenAI API", or "" — so a surface can tell
	// same-named providers apart. Read-only, derived from the endpoint.
	ServiceLabel string
	// Service is the same classification as the closed enum — the billing
	// service a call dispatched through this provider captures — so a
	// stored preference can tell a ChatGPT-plan route from an OpenAI-API
	// one after the endpoint is edited. unknown for a broken record.
	Service enum.ProviderService
	Style        enum.Style
	Endpoint     string
	KeyRef       string // "env:NAME" | "secret:<key>" | ""
	KeySet       bool   // a credential is stored in any form — ref or literal
	Broken       bool   // record can't decode, or its key ref won't resolve
	// Unreadable marks only the undecodable-record half of Broken — the
	// management edits refuse on it, while a record whose key ref merely
	// fails to resolve in the caller's own environment stays editable.
	Unreadable bool
	// Credential is the stored sign-in material decoded to its kind —
	// api key or account sign-in — and stays none when the ref cannot
	// resolve or the vault value cannot be read. KeyResolved reports
	// whether the stored apiKey value dereferences to usable material.
	Credential  valueobject.Credential
	KeyResolved bool
	// SignInSupported reports whether a device-code authorizer is wired
	// for this provider — transports render it, they never guess.
	SignInSupported bool
	// KeySignInSupported reports whether a browser key-sign-in authorizer
	// (PKCE) is wired for this provider — same rule, other seam.
	KeySignInSupported bool
	// Connection is the server's classification: oauth when NusaShell has
	// a sign-in for this provider, api_key otherwise.
	Connection enum.Connection
	Stream     bool
	// Aggregator is the self-hosted aggregator software; "" = none.
	Aggregator enum.Aggregator
	// BalanceThresholds are the owner's warn/bad balance levels; unset
	// for providers without them configured.
	BalanceThresholds valueobject.BalanceThresholds
	Models            []entity.Model
}

// UpsertOutcome reports what a write or refresh did beyond storing the
// record: Added lists the provider-catalog ids the post-write import
// merged in, Removed lists the api-provenance ids the catalog stopped
// listing and the merge pruned (empty when nothing new came, nothing was
// dropped, or no catalog is wired), and CatalogError carries the
// fetch/merge failure when one happened. The record is already committed
// when the import runs, so a catalog failure is data, not an error — a
// caller must never retry the write itself on a non-empty CatalogError.
type UpsertOutcome struct {
	Added        []string
	Removed      []string
	CatalogError string
}

// InputFromInfo rebuilds the write document from a sanitized read
// projection — the read-modify-write codec for edits like "rename" or
// "rotate the key" where the caller sees ProviderInfo, not the record.
// ApiKey comes back nil (keep) so a projection-based rewrite can never
// echo key material into the store.
func InputFromInfo(info ProviderInfo) ProviderInput {
	in := ProviderInput{
		ID:         info.ID,
		Name:       info.Name,
		Style:      info.Style,
		Endpoint:   info.Endpoint,
		Stream:     &info.Stream,
		Aggregator: info.Aggregator,
	}
	// Thresholds ride the projection back into the write document so a
	// read-modify-write never drops them; an unset pair re-validates as
	// unset and writes no record key.
	thresholds := info.BalanceThresholds
	in.BalanceThresholds = &thresholds
	for _, m := range info.Models {
		var pricing *valueobject.Pricing
		if p := m.Pricing(); p.Declared() {
			pricing = &p
		}
		var usable *int
		if v, ok := m.UsableContextWindow(); ok {
			usable = &v
		}
		// The wire carries one prompt-cache token: the read side picks
		// the first admitted token the model declares, so an unadmitted
		// stored value projects as unset rather than riding a
		// read-modify-write back into a 400.
		var cacheTTL *string
		for _, ttl := range m.PromptCacheDeclared() {
			if ttl == "5m" || ttl == "1h" {
				v := ttl
				cacheTTL = &v
				break
			}
		}
		in.Models = append(in.Models, ModelInput{
			ID:                  m.ID(),
			Temperature:         m.Temperature(),
			TopP:                m.TopP(),
			TopK:                m.TopK(),
			MaxOutputTokens:     m.MaxOutputTokens(),
			PresencePenalty:     m.PresencePenalty(),
			FrequencyPenalty:    m.FrequencyPenalty(),
			Seed:                m.Seed(),
			StopSequences:       m.StopSequences(),
			Effort:              m.Effort(),
			ReasoningSummary:    m.ReasoningSummary(),
			Verbosity:           m.Verbosity(),
			ModelType:           m.ModelType(),
			Style:               m.Style(),
			ContextWindow:       m.ContextWindow(),
			UsableContextWindow: usable,
			Pricing:             pricing,
			InputModalities:     m.InputModalities(),
			OutputModalities:    m.OutputModalities(),
			OptionalContent:     m.OptionalContent(),
			MediaOptions:        m.MediaOptions(),
			Name:                m.Name(),
			Canonical:           m.Canonical(),
			AliasOf:             m.AliasOf(),
			OutputLimit:         m.OutputLimit(),
			MaxImages:           m.MaxImages(),
			SupportedEfforts:    m.SupportedEfforts(),
			PromptCacheTtl:      cacheTTL,
		})
	}
	return in
}

// buildModel hydrates one catalog entry — the input→entity codec,
// mirroring repoprovider's decode side.
func (app *ProviderApp) buildModel(in ModelInput) (entity.Model, error) {
	m, err := entity.NewModel(in.ID)
	if err != nil {
		return entity.Model{}, apperror.New(400, "invalid model", err)
	}
	for _, n := range []int{in.ContextWindow, in.OutputLimit, in.MaxImages, app.derefInt(in.TopK), app.derefInt(in.MaxOutputTokens)} {
		if n < 0 {
			return entity.Model{}, apperror.New(400, "invalid model",
				fmt.Errorf("model %q: negative value %d", in.ID, n))
		}
	}
	// Generation params are provider contracts, not free-form knobs:
	// temperature rides within [0,2], TopP is a probability, and the
	// penalties sit in [-2,2]. A declared output limit above the context
	// window reserves more tokens than the model holds. Storing an
	// impossible value only defers the failure to every send.
	if in.Temperature != nil && (*in.Temperature < 0 || *in.Temperature > 2) {
		return entity.Model{}, apperror.New(400, "invalid model",
			fmt.Errorf("model %q: temperature %v must be within [0,2]", in.ID, *in.Temperature))
	}
	if in.TopP != nil && (*in.TopP < 0 || *in.TopP > 1) {
		return entity.Model{}, apperror.New(400, "invalid model",
			fmt.Errorf("model %q: topP %v must be within [0,1]", in.ID, *in.TopP))
	}
	for _, p := range []struct {
		name string
		v    *float64
	}{{"presencePenalty", in.PresencePenalty}, {"frequencyPenalty", in.FrequencyPenalty}} {
		if p.v != nil && (*p.v < -2 || *p.v > 2) {
			return entity.Model{}, apperror.New(400, "invalid model",
				fmt.Errorf("model %q: %s %v must be within [-2,2]", in.ID, p.name, *p.v))
		}
	}
	if in.ContextWindow > 0 && in.OutputLimit > in.ContextWindow {
		return entity.Model{}, apperror.New(400, "invalid model",
			fmt.Errorf("model %q: outputLimit %d exceeds contextWindow %d", in.ID, in.OutputLimit, in.ContextWindow))
	}
	// TopK is a positive cutoff — nil means unset, so a pointer to zero
	// crosses the wire as top_k:0: a request to sample from zero tokens,
	// which no provider accepts. Same treatment as maxOutputTokens below.
	if v := in.TopK; v != nil && *v <= 0 {
		return entity.Model{}, apperror.New(400, "invalid model",
			fmt.Errorf("model %q: topK %d must be positive", in.ID, *v))
	}
	// MaxOutputTokens is the per-request ask: nil means unset, so a pointer
	// to zero is a request to cap the reply at zero tokens — every provider
	// rejects it. A stored zero only defers that failure to every send.
	if v := in.MaxOutputTokens; v != nil {
		if *v <= 0 {
			return entity.Model{}, apperror.New(400, "invalid model",
				fmt.Errorf("model %q: maxOutputTokens %d must be positive", in.ID, *v))
		}
		if in.ContextWindow > 0 && *v > in.ContextWindow {
			return entity.Model{}, apperror.New(400, "invalid model",
				fmt.Errorf("model %q: maxOutputTokens %d exceeds contextWindow %d", in.ID, *v, in.ContextWindow))
		}
		if in.OutputLimit > 0 && *v > in.OutputLimit {
			return entity.Model{}, apperror.New(400, "invalid model",
				fmt.Errorf("model %q: maxOutputTokens %d exceeds outputLimit %d", in.ID, *v, in.OutputLimit))
		}
	}
	// UsableContextWindow is a quality judgement the owner records below the
	// physical maximum, so it can sit under the window but never above it.
	// Nil is the unset spelling; zero is rejected rather than read as unset —
	// a stored zero would budget every turn against nothing.
	if v := in.UsableContextWindow; v != nil {
		if *v <= 0 {
			return entity.Model{}, apperror.New(400, "invalid model",
				fmt.Errorf("model %q: usableContextWindow %d must be positive", in.ID, *v))
		}
		if in.ContextWindow > 0 && *v > in.ContextWindow {
			return entity.Model{}, apperror.New(400, "invalid model",
				fmt.Errorf("model %q: usableContextWindow %d exceeds contextWindow %d", in.ID, *v, in.ContextWindow))
		}
	}
	m.SetTemperature(in.Temperature)
	m.SetTopP(in.TopP)
	m.SetTopK(in.TopK)
	m.SetMaxOutputTokens(in.MaxOutputTokens)
	m.SetPresencePenalty(in.PresencePenalty)
	m.SetFrequencyPenalty(in.FrequencyPenalty)
	m.SetSeed(in.Seed)
	m.SetStopSequences(in.StopSequences)
	if in.Effort != "" {
		e, ok := enum.ParseEffort(in.Effort.String())
		if !ok {
			return entity.Model{}, app.badModel(in.ID, "effort", in.Effort.String())
		}
		m.SetEffort(e)
	}
	if in.ReasoningSummary != "" {
		v, ok := enum.ParseReasoningSummary(in.ReasoningSummary.String())
		if !ok {
			return entity.Model{}, app.badModel(in.ID, "reasoningSummary", in.ReasoningSummary.String())
		}
		m.SetReasoningSummary(v)
	}
	if in.Verbosity != "" {
		v, ok := enum.ParseVerbosity(in.Verbosity.String())
		if !ok {
			return entity.Model{}, app.badModel(in.ID, "verbosity", in.Verbosity.String())
		}
		m.SetVerbosity(v)
	}
	if in.ModelType != "" {
		t, ok := enum.ParseModelType(in.ModelType.String())
		if !ok {
			return entity.Model{}, app.badModel(in.ID, "modelType", in.ModelType.String())
		}
		m.SetModelType(t)
		m.SetTypeSource(enum.TypeSourceOwner)
	}
	if in.Style != "" {
		s, ok := enum.ParseStyle(in.Style.String())
		if !ok {
			return entity.Model{}, app.badModel(in.ID, "style", in.Style.String())
		}
		m.SetStyle(s)
	}
	m.SetContextWindow(in.ContextWindow)
	m.SetUsableContextWindow(in.UsableContextWindow)
	m.SetName(in.Name)
	m.SetCanonical(in.Canonical)
	m.SetAliasOf(in.AliasOf)
	m.SetOutputLimit(in.OutputLimit)
	m.SetMaxImages(in.MaxImages)
	var supported []enum.Effort
	for _, v := range in.SupportedEfforts {
		e, ok := enum.ParseEffort(v.String())
		if !ok {
			return entity.Model{}, app.badModel(in.ID, "supportedEfforts", v.String())
		}
		if e.IsUnset() {
			continue // "default"/"" are sentinels, not levels the provider offers
		}
		supported = append(supported, e)
	}
	m.SetSupportedEfforts(supported)
	declared, err := promptCacheDeclaration(in)
	if err != nil {
		return entity.Model{}, err
	}
	if declared != "" {
		m.SetPromptCacheDeclared([]string{declared})
	}
	if in.Pricing != nil {
		m.SetPricing(*in.Pricing)
	}
	mods, err := app.parseModalities(in.InputModalities, in.ID)
	if err != nil {
		return entity.Model{}, err
	}
	m.SetInputModalities(mods)
	mods, err = app.parseModalities(in.OutputModalities, in.ID)
	if err != nil {
		return entity.Model{}, err
	}
	m.SetOutputModalities(mods)
	for k, v := range in.OptionalContent {
		m.SetOptionalContent(k, v)
	}
	m.SetMediaOptions(in.MediaOptions)
	return m, nil
}

func (app *ProviderApp) parseModalities(mods []enum.Modality, modelID string) ([]enum.Modality, error) {
	var out []enum.Modality
	for _, mod := range mods {
		v, ok := enum.ParseModality(mod.String())
		if !ok {
			return nil, app.badModel(modelID, "modality", mod.String())
		}
		out = append(out, v)
	}
	return out, nil
}

// promptCacheDeclaration reads the one prompt-cache token a provider model may
// declare. Absent and "" both mean not declared, because a PUT replaces the
// whole document. The admitted vocabulary is the model's own field — never the
// conversation setting — and a value outside it is the caller's typo, reported
// with the field and the model named so the owner can find the row.
func promptCacheDeclaration(in ModelInput) (string, error) {
	if in.PromptCacheTtl == nil {
		return "", nil
	}
	token := *in.PromptCacheTtl
	if token == "" {
		return "", nil
	}
	if t, ok := enum.ParsePromptCacheTTL(token); ok {
		return t.String(), nil
	}
	return "", apperror.New(400,
		fmt.Sprintf("model %q: promptCacheTtl %q is not a value — the admitted tokens are \"\", \"5m\", \"30m\", \"1h\", \"12h\", \"24h\"", in.ID, token), nil)
}

func (app *ProviderApp) badModel(modelID, field, v string) error {
	return apperror.New(400, "invalid model",
		fmt.Errorf("model %q: unknown %s %q", modelID, field, v))
}

func (app *ProviderApp) derefInt(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

// toInfo projects a snapshot for transport reads. The stored apiKey value
// crosses only when it has ref shape — a literal sitting in the record is
// key material, so it collapses to KeySet=true with no ref. Broken marks
// an undecodable record or a stored key that won't resolve — ref
// resolution is the repository adapter's rule, consumed here as
// ProviderSnapshot.KeyResolved.
// connectionOf is the one rule that classifies a provider's connection:
// oauth when either sign-in seam answers for it, api_key otherwise.
func connectionOf(signIn, keySignIn bool) enum.Connection {
	if signIn || keySignIn {
		return enum.ConnectionOAuth
	}
	return enum.ConnectionAPIKey
}

func (app *ProviderApp) toInfo(snap drepo.ProviderSnapshot) ProviderInfo {
	info := ProviderInfo{
		ID:          snap.ID,
		KeySet:      snap.ApiKeyRef != "",
		Credential:  snap.Credential,
		KeyResolved: snap.KeyResolved,
		Unreadable:  snap.Provider == nil,
		Service:     enum.ServiceUnknown,
	}
	if snap.Provider != nil {
		if _, ok := app.deviceAuthorizer(snap.Provider); ok {
			info.SignInSupported = true
		}
		if _, ok := app.keyAuthorizer(snap.Provider); ok {
			info.KeySignInSupported = true
		}
	}
	info.Connection = connectionOf(info.SignInSupported, info.KeySignInSupported)
	if valueobject.IsKeyRef(snap.ApiKeyRef) {
		info.KeyRef = snap.ApiKeyRef
	}
	if snap.Provider == nil {
		info.Broken = true
		return info
	}
	prov := snap.Provider
	info.Name = prov.Name()
	info.ServiceLabel = prov.ServiceLabel()
	info.Service = prov.ServiceKind()
	info.Style = prov.Style()
	info.Endpoint = prov.Endpoint()
	info.Stream = prov.StreamMode()
	info.Aggregator = prov.Aggregator()
	info.BalanceThresholds = prov.BalanceThresholds()
	info.Models = prov.Models()
	info.Broken = !snap.KeyResolved
	return info
}

// ListedModels returns the catalog entries a user may select — Models
// filtered by the picker floor.
func (g ProviderInfo) ListedModels() []entity.Model {
	return ListedModels(g.Models)
}

// CatalogContains reports whether the provider advertises model id.
func (g ProviderInfo) CatalogContains(id string) bool {
	return ModelCatalogContains(g.Models, id)
}

// ModelListed reports whether id resolves to a listed catalog entry —
// advertised by the provider and over the picker floor.
func (g ProviderInfo) ModelListed(id string) bool {
	for _, m := range g.ListedModels() {
		if m.ID() == id {
			return true
		}
	}
	return false
}
