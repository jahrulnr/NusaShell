package appprovider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Managed reports a provider this app runs itself. Its address, key, and
// model list follow what is installed, not an edit.
func Managed(id string) bool { return id == dservice.LlamaProviderID }

// errManaged refuses an edit that belongs on the local models' own page.
func errManaged(what string) error {
	return apperror.NewCoded(409, "provider_managed", "NusaShell runs this provider itself. "+what+" in Settings → Runtimes → llama.cpp.", nil)
}

// keepManaged holds an edit of a managed provider to what is the owner's:
// its name and the settings on its models.
func keepManaged(in *ProviderInput, stored *aggregate.Provider) error {
	if stored == nil {
		return errManaged("It appears by itself once llama.cpp is installed")
	}
	want := map[string]bool{}
	for _, m := range stored.Models() {
		want[m.ID()] = true
	}
	for _, m := range in.Models {
		if !want[m.ID] {
			return errManaged("Add or remove models")
		}
		delete(want, m.ID)
	}
	if len(want) > 0 {
		return errManaged("Add or remove models")
	}
	in.Endpoint, in.Style, in.Aggregator = stored.Endpoint(), stored.Style(), ""
	in.ApiKey, in.Credential = nil, nil
	return nil
}

// ManagedProvider is a provider this app runs itself, such as the llama.cpp
// server behind the local models. Its address and its model list follow what
// is installed; what the owner tuned on a model stays.
type ManagedProvider struct {
	ID       string
	Name     string
	Endpoint string
	Models   []ManagedModel
}

// ManagedModel is one model of a managed provider.
type ManagedModel struct {
	ID            string
	Name          string
	Type          enum.ModelType
	ContextWindow int
	Images        bool
	// Hints reach the adapter that calls the model; see entity.Model's
	// optional content.
	Hints map[string]string
}

// ManagedKey answers the key a managed provider's server is started with,
// creating it the first time.
func (app *ProviderApp) ManagedKey(ctx context.Context, id string) (string, error) {
	name := drepo.ProviderSecretKey(id)
	key, err := app.secrets.Get(ctx, name)
	if err == nil && key != "" {
		return key, nil
	}
	if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return "", err
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	key = hex.EncodeToString(raw)
	return key, app.secrets.Set(ctx, name, key)
}

// SyncManaged makes the stored record match want. It writes, and announces,
// only when something differs. Models that are gone from want leave the
// record; the owner's own settings on the ones that stay are kept.
func (app *ProviderApp) SyncManaged(ctx context.Context, want ManagedProvider) error {
	changed, err := app.syncManaged(ctx, want)
	if err == nil && changed {
		app.changed(want.ID)
	}
	return err
}

func (app *ProviderApp) syncManaged(ctx context.Context, want ManagedProvider) (bool, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	snap, err := app.providers.Inspect(ctx, want.ID)
	if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return false, err
	}
	stored := map[string]entity.Model{}
	dirty := true
	var prov aggregate.Provider
	if err == nil && snap.Provider != nil {
		for _, m := range snap.Provider.Models() {
			stored[m.ID()] = m
		}
		dirty = len(stored) != len(want.Models)
	}
	name := want.Name
	if snap.Provider != nil && snap.Provider.Name() != "" {
		name = snap.Provider.Name() // the owner may have renamed it
	}
	prov, err = aggregate.NewProvider(want.ID, name, want.Endpoint, enum.StyleCompletion)
	if err != nil {
		return false, err
	}
	if snap.Provider != nil {
		dirty = dirty || snap.Provider.Endpoint() != want.Endpoint || snap.Provider.Style() != enum.StyleCompletion
	}
	models := make([]entity.Model, 0, len(want.Models))
	for _, w := range want.Models {
		m, ok := stored[w.ID]
		if !ok {
			if m, err = entity.NewModel(w.ID); err != nil {
				return false, err
			}
			dirty = true
		}
		if applyManaged(&m, w) {
			dirty = true
		}
		models = append(models, m)
	}
	ref := valueobject.SecretRef(drepo.ProviderSecretKey(want.ID))
	if !dirty && snap.ApiKeyRef == ref {
		return false, nil
	}
	prov.SetModels(models)
	prov.SetCredential(valueobject.NewAPIKeyCredential(ref))
	return true, app.providers.Save(ctx, &prov)
}

// hintManaged marks a model this app keeps a provider record for by itself.
const hintManaged = "managed"

// applyManaged writes what the installed model is onto its stored entry and
// reports whether anything changed.
func applyManaged(m *entity.Model, w ManagedModel) bool {
	changed := false
	if m.Name() == "" {
		m.SetName(w.Name)
		changed = true
	}
	if m.ModelType() != w.Type || m.TypeSource() != enum.TypeSourceOwner {
		m.SetModelType(w.Type)
		m.SetTypeSource(enum.TypeSourceOwner)
		changed = true
	}
	// Owner origin keeps the hourly catalog import from pruning a model the
	// server does not list while it restarts.
	if m.AddedBy() != enum.ModelOriginOwner {
		m.SetAddedBy(enum.ModelOriginOwner)
		changed = true
	}
	// The room a reply may take. Without one the budget sets aside 64,000
	// tokens, more than a small window holds, and a long thread would never
	// be shortened.
	if reply := min(w.ContextWindow/4, 16384); w.Type == enum.ModelTypeText && (m.OutputLimit() == 0 || m.OutputLimit() > w.ContextWindow/2) {
		m.SetOutputLimit(reply)
		changed = true
	}
	if m.ContextWindow() != w.ContextWindow {
		m.SetContextWindow(w.ContextWindow)
		if usable, ok := m.UsableContextWindow(); ok && usable > w.ContextWindow {
			m.SetUsableContextWindow(nil)
		}
		if out := m.MaxOutputTokens(); out != nil && *out > w.ContextWindow {
			m.SetMaxOutputTokens(nil)
		}
		changed = true
	}
	in, out := managedModalities(w)
	if !slices.Equal(m.InputModalities(), in) || !slices.Equal(m.OutputModalities(), out) {
		m.SetInputModalities(in)
		m.SetOutputModalities(out)
		changed = true
	}
	if m.OptionalContent()[hintManaged] == "" {
		m.SetOptionalContent(hintManaged, "true")
		changed = true
	}
	for k, v := range w.Hints {
		if m.OptionalContent()[k] != v {
			m.SetOptionalContent(k, v)
			changed = true
		}
	}
	return changed
}

func managedModalities(w ManagedModel) (in, out []enum.Modality) {
	switch w.Type {
	case enum.ModelTypeTranscription:
		return []enum.Modality{enum.ModalityAudio}, []enum.Modality{enum.ModalityText}
	case enum.ModelTypeSpeech:
		return []enum.Modality{enum.ModalityText}, []enum.Modality{enum.ModalityAudio}
	}
	in = []enum.Modality{enum.ModalityText}
	if w.Images {
		in = append(in, enum.ModalityImage)
	}
	return in, []enum.Modality{enum.ModalityText}
}

// RemoveManaged drops the record once nothing is installed. An absent record
// is already right.
func (app *ProviderApp) RemoveManaged(ctx context.Context, id string) error {
	if err := app.delete(ctx, id); err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return err
	}
	return nil
}
