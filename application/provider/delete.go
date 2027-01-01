package appprovider

import (
	"context"
)

// Delete removes the provider and its vaulted credential — 404 when
// absent. Conversations bound to the provider are not touched: their
// stored reference dangles, and the next send surfaces the 404 the app
// layer already routes on, letting the caller rebind.
func (app *ProviderApp) Delete(ctx context.Context, id string) error {
	if Managed(id) {
		return errManaged("Remove llama.cpp")
	}
	return app.delete(ctx, id)
}

func (app *ProviderApp) delete(ctx context.Context, id string) error {
	app.mu.Lock()
	err := app.providers.Delete(ctx, id)
	app.mu.Unlock()
	if err != nil {
		return err
	}
	app.changed(id)
	return nil
}
