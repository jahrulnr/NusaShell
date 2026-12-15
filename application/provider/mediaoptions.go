package appprovider

import (
	"context"
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// SetMediaOptions replaces one model's generation defaults and nothing
// else: the rest of the record, its credential reference, and its catalog
// stay as stored, and no catalog import runs. It is the write behind the
// options a media role edits in place, where a whole-document replace
// would race the hourly import for every field it did not mean to touch.
// Zero options clear them. The values are checked against what the
// provider reports when a generation uses them, not here — a provider's
// metadata may be unreachable while the owner edits.
func (app *ProviderApp) SetMediaOptions(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions) error {
	app.mu.Lock()
	defer app.mu.Unlock()
	snap, err := app.providers.Inspect(ctx, providerID)
	if err != nil {
		return err
	}
	if snap.Provider == nil {
		return apperror.New(409, fmt.Sprintf("provider %s cannot be read; fix it in Settings → Providers first", providerID), nil)
	}
	models := snap.Provider.Models()
	i := -1
	for j, m := range models {
		if m.ID() == modelID {
			i = j
			break
		}
	}
	if i < 0 {
		return apperror.New(404, fmt.Sprintf("provider %s has no model %s", providerID, modelID), nil)
	}
	models[i].SetMediaOptions(opts)
	snap.Provider.SetModels(models)
	// Inspect hydrates with an empty credential; the stored reference rides
	// back verbatim, never resolved material (see importModels).
	snap.Provider.SetCredential(valueobject.NewAPIKeyCredential(snap.ApiKeyRef))
	return app.providers.Save(ctx, snap.Provider)
}
