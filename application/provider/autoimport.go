package appprovider

import (
	"context"
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// catalogListTimeout bounds one provider catalog fetch inside a
// management call. The catalog client's own http.Client deadline stays
// the outer ceiling, but a hung provider must not hold a provider save
// or an import pass hostage for that long.
const catalogListTimeout = 15 * time.Second

// AutoImportResult reports one provider's refresh outcome to the caller's
// diagnostics sink. Added lists newly imported model ids; Removed lists
// the api-provenance ids the catalog stopped listing and the merge
// pruned; Error carries a per-provider failure — one bad credential
// never aborts the pass.
type AutoImportResult struct {
	Provider string   `json:"provider"`
	Added    []string `json:"added,omitempty"`
	Removed  []string `json:"removed,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// StartAutoImport refreshes every provider's model catalog immediately and
// then on interval until ctx ends. Newly discovered ids merge into the
// stored record so the picker's catalog stays current without a manual
// import; existing entries keep their tuned parameters, and the record's
// apiKey ref rides along untouched — Inspect hydrates it as a reference,
// never as resolved material, so a refresh can never write a key into a
// provider file.
func (app *ProviderApp) StartAutoImport(ctx context.Context, interval time.Duration, report func(AutoImportResult)) {
	if app.catalog == nil || interval <= 0 {
		return
	}
	// A nil report means the caller wants the refresh without
	// diagnostics. The first pass runs before the select, so a
	// cancelled ctx does not skip it — the guard has to be on the call.
	emit := func(r AutoImportResult) {
		if report != nil {
			report(r)
		}
	}
	for _, r := range app.RefreshModels(ctx) {
		emit(r)
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for _, r := range app.RefreshModels(ctx) {
				emit(r)
			}
		}
	}
}

// RefreshModels runs a single import pass over every stored provider and
// returns a result per provider attempted. A provider whose record cannot
// decode (Inspect tolerates it as a nil-Provider stub), whose key cannot
// resolve, or whose provider rejects the catalog call reports an Error and
// leaves its record untouched.
func (app *ProviderApp) RefreshModels(ctx context.Context) []AutoImportResult {
	if app.catalog == nil {
		return nil
	}
	snaps, err := app.providers.InspectList(ctx)
	if err != nil {
		return []AutoImportResult{{Error: err.Error()}}
	}
	var results []AutoImportResult
	for _, snap := range snaps {
		if snap.Provider == nil {
			continue // corrupt record — nothing safe to merge into
		}
		r := AutoImportResult{Provider: snap.Provider.ID()}
		if added, removed, changed, err := app.importModels(ctx, snap.Provider.ID()); err != nil {
			r.Error = err.Error()
		} else {
			r.Added = added
			r.Removed = removed
			if changed {
				app.changed(snap.Provider.ID())
			}
		}
		results = append(results, r)
	}
	return results
}

// ImportModels reruns the catalog merge for one stored provider without
// the Upsert write first — the refresh path behind the import-models
// endpoint. A missing record propagates its 404 (the provider itself is
// absent, not the catalog); every other import-side failure reports
// through CatalogError because the record is intact. catalog == nil is
// a wiring error.
func (app *ProviderApp) ImportModels(ctx context.Context, id string) (UpsertOutcome, error) {
	if app.catalog == nil {
		return UpsertOutcome{}, apperror.NewInternalError("model import unavailable", nil)
	}
	added, removed, changed, err := app.importModels(ctx, id)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return UpsertOutcome{}, err
		}
		return UpsertOutcome{CatalogError: err.Error()}, nil
	}
	if changed {
		app.changed(id)
	}
	return UpsertOutcome{Added: added, Removed: removed}, nil
}

// importModels fetches the provider catalog for one provider and merges it
// into the record: unknown ids append, known ids backfill the metadata
// fields they leave unknown, and api-provenance entries the catalog
// stopped listing are pruned — the catalog is the source of truth for
// what the provider can serve. Owner-entered entries are never pruned,
// and an owner entry that does appear in the catalog keeps its flag.
// The provider call happens outside mu (network latency must not
// serialize management ops); the inspect→merge→save window holds it so a
// concurrent Upsert can't clobber the merged set. The merged record goes
// through Save, which writes apiKey verbatim — safe only because
// Inspect's snapshot carries the raw ref, never resolved material.
// changed is true only when that merge committed a save; every error or
// skipped merge answers false.
func (app *ProviderApp) importModels(ctx context.Context, id string) (added, removed []string, changed bool, err error) {
	// The ref is the stored credential identity. Load resolves it, so a
	// later compare of Provider.ApiKey alone cannot see that the record
	// still names the same "secret:" slot.
	before, err := app.providers.Inspect(ctx, id)
	if err != nil {
		return nil, nil, false, err
	}
	loaded, err := app.providers.Load(ctx, id)
	if err != nil {
		return nil, nil, false, err
	}
	listCtx, cancel := context.WithTimeout(ctx, catalogListTimeout)
	bearer, err := app.CredentialFor(ctx, loaded, "")
	if err != nil {
		cancel()
		return nil, nil, false, err
	}
	catalog, err := app.catalog.ListModels(listCtx, loaded, bearer.Token, bearer.AccountID)
	cancel()
	if err != nil {
		return nil, nil, false, err
	}
	// nil means the provider exposes no catalog surface at all — there
	// is nothing to merge and, critically, nothing to prune against.
	if catalog == nil {
		return nil, nil, false, nil
	}
	// An empty catalog is "the provider answered with nothing", not
	// "every model is gone" — pruning on it would wipe the record.
	if len(catalog) == 0 {
		return nil, nil, false, errors.New("provider catalog returned no models; refresh skipped")
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	snap, err := app.providers.Inspect(ctx, id)
	if err != nil {
		return nil, nil, false, err
	}
	if snap.Provider == nil {
		return nil, nil, false, nil // became unreadable between list and merge — skip
	}
	// Resolved material catches a rotation that keeps the same secret
	// ref: the vault value changed, the stored "secret:" string did not.
	now, err := app.providers.Load(ctx, id)
	if err != nil {
		return nil, nil, false, err
	}
	// The catalog was fetched against the record as it was — an Upsert
	// that replaced the endpoint, the style, or the credential since is
	// a different provider surface, and its models would land on a
	// provider they cannot serve.
	if snap.Provider.Endpoint() != loaded.Endpoint() || snap.Provider.Style() != loaded.Style() ||
		snap.ApiKeyRef != before.ApiKeyRef || now.Credential() != loaded.Credential() {
		return nil, nil, false, nil
	}
	models := snap.Provider.Models()
	index := make(map[string]int, len(models))
	for i, m := range models {
		index[m.ID()] = i
	}
	listed := make(map[string]bool, len(catalog))
	for _, cm := range catalog {
		listed[cm.ID] = true
	}
	merged := false
	for _, cm := range catalog {
		if i, ok := index[cm.ID]; ok {
			if applyCatalogModel(&models[i], cm, snap.Provider.Style()) {
				merged = true
			}
			continue
		}
		m, err := entity.NewModel(cm.ID)
		if err != nil {
			continue // a malformed provider id is not fatal to the pass
		}
		applyCatalogModel(&m, cm, snap.Provider.Style())
		models = append(models, m)
		added = append(added, cm.ID)
		index[cm.ID] = len(models) - 1
		merged = true
	}
	// An aggregator catalog repeats one model per route prefix and per
	// effort/fast marker; while the record leaves canonical unknown the
	// id's own parse fills it, and a marked effort fills an empty
	// supported-efforts list. AliasOf stays untouched — a route variant
	// is not a proven alias of another entry.
	if snap.Provider.Aggregator() != enum.AggregatorNone {
		for i := range models {
			m := &models[i]
			if m.Canonical() != "" {
				continue
			}
			v, ok := valueobject.ParseAggregatorVariant(m.ID())
			if !ok {
				continue
			}
			m.SetCanonical(v.Canonical)
			merged = true
			if len(m.SupportedEfforts()) == 0 && !v.Effort.IsUnset() {
				m.SetSupportedEfforts([]enum.Effort{v.Effort})
				merged = true
			}
		}
	}
	// The catalog is the source of truth: an api entry the provider
	// stopped listing can never be sent, so the record drops it. Owner
	// entries are exempt — the owner added them deliberately — and an
	// entry present in the catalog keeps whatever flag it already has.
	kept := make([]entity.Model, 0, len(models))
	for _, m := range models {
		if !listed[m.ID()] && m.AddedBy() == enum.ModelOriginAPI {
			removed = append(removed, m.ID())
			continue
		}
		kept = append(kept, m)
	}
	models = kept
	if len(removed) > 0 {
		merged = true
	}
	if !merged {
		return nil, nil, false, nil
	}
	snap.Provider.SetModels(models)
	// Inspect hydrates with an empty credential — the record's credential
	// reference only survives in ApiKeyRef. Reattach the raw ref verbatim
	// before Save or the refresh would wipe the "secret:"/"env:" indirection
	// — and never Load's resolved material, which Save would persist as
	// plaintext.
	snap.Provider.SetCredential(valueobject.NewAPIKeyCredential(snap.ApiKeyRef))
	if err := app.providers.Save(ctx, snap.Provider); err != nil {
		return nil, nil, false, err
	}
	return added, removed, true, nil
}

// applyCatalogModel backfills provider-declared metadata onto a stored
// entry: a field fills only while the record leaves it unknown, so an
// explicit value — user-set or previously declared — stays authoritative.
// Clearing a field to zero on Upsert re-derives it at the next import.
// The style pin follows the same rule: the catalog's recommended API fills
// an unset pin, but only when it differs from the provider's style — a pin
// equal to the provider's own style would just freeze today's default.
// Returns whether anything changed.
func applyCatalogModel(m *entity.Model, cm dservice.CatalogModel, provStyle enum.Style) bool {
	changed := false
	if m.Style() == "" && cm.Style != "" && cm.Style != provStyle {
		m.SetStyle(cm.Style)
		changed = true
	}
	if m.Name() == "" && cm.Name != "" {
		m.SetName(cm.Name)
		changed = true
	}
	if m.Canonical() == "" && cm.Canonical != "" {
		m.SetCanonical(cm.Canonical)
		changed = true
	}
	if m.AliasOf() == "" && cm.AliasOf != "" {
		m.SetAliasOf(cm.AliasOf)
		changed = true
	}
	// The request cap (maxOutputTokens) is a third side of the same
	// triangle the write path validates: a window or ceiling below it
	// pairs into a request the provider can never honor — skip the
	// claim that would create it. The usable window is owner-declared
	// knowledge no catalog advertises: a refresh never clears or
	// rewrites it, so it joins the guard rather than letting a declared
	// window pair into the usable>window record the write path rejects.
	maxOut := 0
	if v := m.MaxOutputTokens(); v != nil {
		maxOut = *v
	}
	usable, hasUsable := m.UsableContextWindow()
	if m.ContextWindow() == 0 && cm.ContextWindow > 0 {
		// A window smaller than the declared output ceiling would pair
		// into an impossible request — skip a claim that conflicts with
		// what the record already says.
		if (m.OutputLimit() == 0 || cm.ContextWindow >= m.OutputLimit()) &&
			(maxOut == 0 || cm.ContextWindow >= maxOut) &&
			(!hasUsable || cm.ContextWindow >= usable) {
			m.SetContextWindow(cm.ContextWindow)
			changed = true
		}
	}
	if m.OutputLimit() == 0 && cm.OutputLimit > 0 {
		if (m.ContextWindow() == 0 || cm.OutputLimit <= m.ContextWindow()) &&
			(maxOut == 0 || cm.OutputLimit >= maxOut) {
			m.SetOutputLimit(cm.OutputLimit)
			changed = true
		}
	}
	if m.ApplyCatalogModelType(cm.ModelType) {
		changed = true
	}
	if len(m.InputModalities()) == 0 && len(cm.InputModalities) > 0 {
		m.SetInputModalities(cm.InputModalities)
		changed = true
	}
	if len(m.OutputModalities()) == 0 && len(cm.OutputModalities) > 0 {
		m.SetOutputModalities(cm.OutputModalities)
		changed = true
	}
	if len(m.SupportedEfforts()) == 0 && len(cm.SupportedEfforts) > 0 {
		m.SetSupportedEfforts(cm.SupportedEfforts)
		changed = true
	}
	// The prompt-cache declaration fills the same way: only while the record
	// declares nothing, so a provider's own answer wins and a catalog pass never
	// rewrites what an earlier one said.
	if len(m.PromptCacheDeclared()) == 0 && len(cm.PromptCacheTTL) > 0 {
		m.SetPromptCacheDeclared(cm.PromptCacheTTL)
		changed = true
	}
	if !m.Pricing().Declared() && cm.Pricing != nil {
		m.SetPricing(*cm.Pricing)
		changed = true
	} else if cm.Pricing != nil {
		// A declared card is never replaced by the catalog's — but a card
		// written before the per-request price existed carries none, and
		// that is the one field a refresh may still teach it: media calls
		// bill per item, not per token.
		if filled, ok := m.Pricing().WithCatalogRequestRate(*cm.Pricing); ok {
			m.SetPricing(filled)
			changed = true
		}
	} else if cm.Pricing == nil && m.Pricing().IsFree() && mediaCatalogKind(cm.ModelType) {
		// A media-kind entry whose catalog now declares no card had its
		// stored zero card written by the placeholder-pricing bug — media
		// endpoints report zero rates that mean "unknown", not "free".
		// IsFree already excludes nonzero and undeclared cards; the kind
		// check keeps chat models' genuine :free cards untouched.
		m.SetPricing(valueobject.Pricing{})
		changed = true
	}
	return changed
}

// mediaCatalogKind reports whether a catalog entry's declared kind is one
// of the media surfaces whose zero rate cards mean "unknown" rather than
// "free". Text/chat, embedding, and undeclared kinds are excluded.
func mediaCatalogKind(t enum.ModelType) bool {
	switch t {
	case enum.ModelTypeVideo, enum.ModelTypeImage, enum.ModelTypeSpeech,
		enum.ModelTypeTranscription, enum.ModelTypeAudio, enum.ModelTypeMusic:
		return true
	}
	return false
}
