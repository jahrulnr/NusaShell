package appprovider

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ClearCredential signs the provider out: the credential becomes none,
// the vault entry dies, and the record's apiKey reference clears. It
// rides the same clearing path a PUT with apiKey "" takes — the stored
// document goes back through write() with only the key tri-state
// changed, so validation, provenance, and the canonical-vault cleanup
// stay in one place. Idempotent: a provider already without a
// credential clears to the same state. A record too corrupt to rebuild
// still loses the vaulted material it names.
func (app *ProviderApp) ClearCredential(ctx context.Context, id string) error {
	snap, err := app.providers.Inspect(ctx, id)
	if err != nil {
		return err
	}
	if snap.Provider == nil {
		return app.providers.SaveCredential(ctx, id, valueobject.Credential{})
	}
	in := InputFromInfo(app.toInfo(snap))
	empty := ""
	in.ApiKey = &empty
	if err := app.write(ctx, in); err != nil {
		return err
	}
	app.changed(id)
	return nil
}
