package appconversation

import (
	"context"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Sidekick answers the persistent sidekick room of the lead room leadID,
// if its first handoff opened one. Storage's reverse index answers it
// directly, so decorating one lead never scans every room or fails on an
// unrelated room's corrupt record.
func (app *ConversationApp) Sidekick(ctx context.Context, leadID string) (drepo.ConversationInfo, bool, error) {
	return app.depsSnapshot().Convs.Sidekick(ctx, leadID)
}

// ResetSidekick ends the lead's persistent sidekick. A missing one is already
// reset; a deletion racing this call is the same end state.
func (app *ConversationApp) ResetSidekick(ctx context.Context, leadID string) error {
	side, ok, err := app.Sidekick(ctx, leadID)
	if err != nil || !ok {
		return err
	}
	if err := app.Delete(ctx, side.ID); err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return err
	}
	return nil
}
