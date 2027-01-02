package appprovider

import (
	"context"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Upsert registers a new provider or replaces an existing one — the input
// is the whole document, not a patch. Key CRUD rides on the ApiKey
// tri-state: a literal is written to the SecretStore under the canonical
// "provider/<id>/api_key" name and the record stores only its "secret:"
// reference; an "env:"/"secret:" value persists as-is for callers
// managing their own indirection; "" clears the credential; nil keeps
// whatever is stored, indirection included.
//
// After the record commits, the provider catalog merges into it — the
// same merge the hourly auto-import runs — so a save never waits a tick
// for its models. The import's result is the UpsertOutcome: merged ids
// in Added, api-provenance ids the catalog dropped in Removed, a
// fetch/merge failure in CatalogError. catalog == nil skips the import
// entirely. The failure can never be an Upsert error: the
// record is already written, and an error would have transports retry
// a write that succeeded. The change notice goes out either way — even
// when the merge failed, the committed record's key, endpoint, or catalog
// is what a picker renders.
func (app *ProviderApp) Upsert(ctx context.Context, in ProviderInput) (UpsertOutcome, error) {
	if err := app.write(ctx, in); err != nil {
		return UpsertOutcome{}, err
	}
	if app.catalog == nil {
		app.changed(in.ID)
		return UpsertOutcome{}, nil
	}
	added, removed, _, err := app.importModels(ctx, in.ID)
	// The record is committed either way — its key, endpoint, or catalog is
	// what a picker renders, so one notice goes out even when the merge failed.
	app.changed(in.ID)
	if err != nil {
		return UpsertOutcome{CatalogError: err.Error()}, nil
	}
	return UpsertOutcome{Added: added, Removed: removed}, nil
}

// UpsertRecord is Upsert without the post-write catalog import — for a
// caller that already knows the stored credential cannot resolve in its
// own process (an env: ref unset in this shell, a vault entry this boot
// cannot read), where the import's Load can only fail. The record commits
// the same way and the change notice still goes out.
func (app *ProviderApp) UpsertRecord(ctx context.Context, in ProviderInput) (UpsertOutcome, error) {
	if err := app.write(ctx, in); err != nil {
		return UpsertOutcome{}, err
	}
	app.changed(in.ID)
	return UpsertOutcome{}, nil
}

// write is the record half of Upsert — the whole-document replace plus
// its vault CRUD. It is a separate method because the inspect→save
// window holds app.mu while importModels locks the same mutex, and Go
// mutexes are not reentrant; keeping the provider call out of the lock
// also means catalog latency never serializes management ops.
//
// Write order matters: every input validates before the first store
// call, the vault write precedes the record save (an orphaned value is
// harmless garbage, a dangling ref is a broken provider), and the
// canonical vault entry is deleted only after the new record stops
// naming it — covering both an explicit clear and a transition to an
// env:/foreign-secret: ref, where the old material would otherwise sit
// in the vault forever.
func (app *ProviderApp) write(ctx context.Context, in ProviderInput) error {
	if in.Credential != nil && in.ApiKey != nil {
		return apperror.New(400, "invalid provider",
			fmt.Errorf("credential and apiKey are mutually exclusive — send one"))
	}
	if _, ok := enum.ParseStyle(in.Style.String()); !ok {
		return apperror.New(400, "invalid provider",
			fmt.Errorf("unknown style %q", in.Style))
	}
	// The threshold pair validates before anything is stored — the same
	// input boundary every other field crosses. The message carries the
	// domain's exact refusal so the transport's problem detail shows it.
	var thresholds valueobject.BalanceThresholds
	if in.BalanceThresholds != nil {
		t, err := valueobject.NewBalanceThresholds(in.BalanceThresholds.Warn, in.BalanceThresholds.Bad)
		if err != nil {
			return apperror.New(400, "invalid provider: "+err.Error(), nil)
		}
		thresholds = t
	}
	if strings.EqualFold(strings.TrimSpace(in.ID), valueobject.ComboProviderID) {
		return apperror.New(400, "the provider id “combo” is taken by model combos; choose another", nil)
	}
	if Managed(in.ID) {
		stored, err := app.providers.Inspect(ctx, in.ID)
		if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return err
		}
		if err := keepManaged(&in, stored.Provider); err != nil {
			return err
		}
	}
	prov, err := aggregate.NewProvider(in.ID, in.Name, in.Endpoint, in.Style)
	if err != nil {
		return apperror.New(400, "invalid provider", err)
	}
	if in.Stream != nil && !*in.Stream {
		prov.DisableStream()
	}
	if err := prov.SetAggregator(in.Aggregator); err != nil {
		return apperror.New(400, "invalid provider", err)
	}
	seen := map[string]bool{}
	var models []entity.Model
	for _, mi := range in.Models {
		m, err := app.buildModel(mi)
		if err != nil {
			return err
		}
		// Model(id) resolves first-match — a duplicate id would
		// silently shadow the earlier entry.
		if seen[m.ID()] {
			return apperror.New(400, "invalid provider",
				fmt.Errorf("duplicate model id %q", m.ID()))
		}
		seen[m.ID()] = true
		models = append(models, m)
	}
	// The stored snapshot drives four things: the key ref on keep, the
	// canonical vault cleanup below, the server-owned hidden
	// optionalContent each surviving model carries, and each surviving
	// model's provenance flag. Transports never see optionalContent, so
	// a full replace would otherwise drop it — a model whose id survives
	// keeps its stored map when the input omits the field (nil), an
	// explicit map overrides, a dropped id loses it with the record.
	//
	// Provenance is server-derived the same way: client input carries
	// no provenance authority. An id already in the record keeps its
	// stored flag — resaving the document must not promote catalog imports
	// to owner (the prune would never run) nor demote owner entries —
	// while a genuinely new id is owner-entered.
	//
	// 404 is a first registration — nothing stored; Inspect tolerates a
	// corrupt record too (empty ref, nil provider), so Upsert repairs a
	// broken file instead of bouncing off it.
	app.mu.Lock()
	defer app.mu.Unlock()
	var oldRef string
	storedOC := map[string]map[string]string{}
	storedAddedBy := map[string]enum.ModelOrigin{}
	storedModels := map[string]entity.Model{}
	snap, err := app.providers.Inspect(ctx, in.ID)
	switch {
	case err == nil:
		oldRef = snap.ApiKeyRef
		if snap.Provider != nil {
			for _, sm := range snap.Provider.Models() {
				if oc := sm.OptionalContent(); oc != nil {
					storedOC[sm.ID()] = oc
				}
				storedAddedBy[sm.ID()] = sm.AddedBy()
				storedModels[sm.ID()] = sm
			}
		}
	case apperror.As(err).StatusCode() == apperror.StatusNotFound:
	default:
		return err
	}
	for i := range models {
		if in.Models[i].OptionalContent == nil {
			for k, v := range storedOC[models[i].ID()] {
				models[i].SetOptionalContent(k, v)
			}
		}
		if origin, ok := storedAddedBy[models[i].ID()]; ok {
			models[i].SetAddedBy(origin)
		} else {
			models[i].SetAddedBy(enum.ModelOriginOwner)
		}
		// Type provenance follows the same keep-on-echo rule: a save that
		// resends the stored type unchanged keeps its source — a catalog
		// fill must survive a routine save — while a changed type is the
		// owner's (buildModel already stamped it), and an emptied type
		// stays cleared on the fresh model.
		if sm, ok := storedModels[models[i].ID()]; ok &&
			models[i].ModelType() != "" && models[i].ModelType() == sm.ModelType() {
			models[i].SetTypeSource(sm.TypeSource())
		}
		// Pricing provenance is the same keep-on-echo rule on the card's
		// own terms: a resent card equal to the stored one (four rates and
		// otherCharges — the request rate is not writable) keeps the
		// stored card verbatim, its request rate, and its source, so a
		// read→write round trip never turns a catalog price into the
		// owner's. A different card is the owner's; a model absent from
		// the record was hand-entered, so its card is too. No card at all
		// clears both — the fresh model carries neither.
		if models[i].Pricing().Declared() {
			if sm, ok := storedModels[models[i].ID()]; ok && sm.Pricing().Declared() &&
				models[i].Pricing().InputPerM() == sm.Pricing().InputPerM() &&
				models[i].Pricing().OutputPerM() == sm.Pricing().OutputPerM() &&
				models[i].Pricing().CacheReadPerM() == sm.Pricing().CacheReadPerM() &&
				models[i].Pricing().CacheWritePerM() == sm.Pricing().CacheWritePerM() &&
				models[i].Pricing().HasOtherCharges() == sm.Pricing().HasOtherCharges() {
				models[i].SetPricing(sm.Pricing())
				models[i].SetPricingOwned(sm.PricingOwned())
			} else {
				models[i].SetPricingOwned(true)
			}
		}
	}
	prov.SetModels(models)

	// Thresholds follow the keep-on-omit rule: a document that does not
	// mention them keeps the stored pair; a present pair — including the
	// both-empty unset — replaces it. snap.Provider is nil on a first
	// registration or a corrupt record, where unset is the only honest
	// answer.
	if in.BalanceThresholds == nil && snap.Provider != nil {
		thresholds = snap.Provider.BalanceThresholds()
	}
	prov = prov.WithBalanceThresholds(thresholds)

	var ref string
	if in.Credential == nil {
		switch {
		case in.ApiKey == nil:
			ref = oldRef
		case *in.ApiKey == "":
			// clear — ref stays empty, the vault entry dies after Save
		case valueobject.IsKeyRef(*in.ApiKey):
			if name, _ := valueobject.KeyRefName(*in.ApiKey); name == "" {
				return apperror.New(400, "invalid provider",
					fmt.Errorf("apiKey ref %q has an empty name", *in.ApiKey))
			}
			ref = *in.ApiKey
		default:
			if app.secrets == nil {
				return apperror.NewInternalError("provider key storage unconfigured",
					fmt.Errorf("literal apiKey for %q requires a secret store", in.ID))
			}
			if strings.IndexFunc(*in.ApiKey, func(r rune) bool {
				return r < 0x20 || r == 0x7f
			}) >= 0 {
				return apperror.New(400, "invalid provider",
					fmt.Errorf("apiKey contains control bytes — it cannot form a valid Authorization header"))
			}
			key := drepo.ProviderSecretKey(in.ID)
			if err := app.secrets.Set(ctx, key, *in.ApiKey); err != nil {
				return err
			}
			ref = valueobject.SecretRef(key)
		}
		prov.SetCredential(valueobject.NewAPIKeyCredential(ref))
	} else {
		// A cloud identity: the service-account JSON vaults under its own
		// key and the credential record names it by reference; adc holds
		// no document at all. The domain constructor owns the source
		// vocabulary and its exact refusals.
		ci := in.Credential
		var vaultRef string
		switch ci.Source {
		case valueobject.CloudSourceADC:
			if ci.ServiceAccount != "" {
				return apperror.New(400, "invalid provider",
					fmt.Errorf("cloud identity: adc takes no service account"))
			}
		case valueobject.CloudSourceServiceAccount:
			if ci.ServiceAccount == "" {
				return apperror.New(400, "invalid provider",
					fmt.Errorf("cloud identity: service_account needs the service account JSON"))
			}
			if app.secrets == nil {
				return apperror.NewInternalError("provider key storage unconfigured",
					fmt.Errorf("cloud identity for %q requires a secret store", in.ID))
			}
			vaultRef = drepo.ProviderCloudIdentityKey(in.ID)
			if err := app.secrets.Set(ctx, vaultRef, ci.ServiceAccount); err != nil {
				return err
			}
		}
		cred, err := valueobject.NewCloudIdentityCredential(ci.Source, vaultRef)
		if err != nil {
			return apperror.New(400, "invalid provider", err)
		}
		prov.SetCredential(cred)
		// The credential's vault record lands at the canonical slot — the
		// record names it exactly like an api key would, so the post-Save
		// cleanup below must see the reference still standing.
		ref = valueobject.SecretRef(drepo.ProviderSecretKey(in.ID))
	}

	if err := app.providers.Save(ctx, &prov); err != nil {
		return err
	}
	if app.secrets != nil {
		// A service account's JSON dies only when the write actually moves
		// the credential away from it — a cloud write to adc, or any
		// apiKey tri-state (set or clear). A document carrying neither
		// field keeps the stored credential and must keep its document.
		old, wasSA := snap.Credential.CloudIdentity()
		leaving := wasSA && old.Source == valueobject.CloudSourceServiceAccount &&
			(in.Credential != nil && in.Credential.Source != valueobject.CloudSourceServiceAccount ||
				in.Credential == nil && in.ApiKey != nil)
		if leaving {
			if err := app.secrets.Delete(ctx, drepo.ProviderCloudIdentityKey(in.ID)); err != nil &&
				apperror.As(err).StatusCode() != apperror.StatusNotFound {
				// Same inert-leftover rule as the canonical cleanup —
				// the record already committed.
				return nil
			}
		}
	}
	if app.secrets != nil &&
		oldRef == valueobject.SecretRef(drepo.ProviderSecretKey(in.ID)) && ref != oldRef {
		// The record stopped naming the canonical entry — its material
		// is dead weight. A missing entry is already clean.
		if err := app.secrets.Delete(ctx, drepo.ProviderSecretKey(in.ID)); err != nil &&
			apperror.As(err).StatusCode() != apperror.StatusNotFound {
			// Save already replaced the record. Returning this cleanup
			// error would make the caller retry a write that committed,
			// and a cleared key cannot be rebuilt from the empty record.
			// The leftover vault entry is unnamed and inert.
			return nil
		}
	}
	return nil
}
