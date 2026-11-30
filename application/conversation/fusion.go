package appconversation

import (
	"context"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Sidekick answers the persistent sidekick room of the lead room leadID,
// if its first handoff opened one. A lead has at most one: the handoff that
// opens it is the only writer, and it runs on the lead's own turn.
func (app *ConversationApp) Sidekick(ctx context.Context, leadID string) (drepo.ConversationInfo, bool, error) {
	rows, err := app.depsSnapshot().Convs.List(ctx)
	if err != nil {
		return drepo.ConversationInfo{}, false, err
	}
	for _, r := range rows {
		if r.SidekickOf == leadID {
			return r, true, nil
		}
	}
	return drepo.ConversationInfo{}, false, nil
}

// deleteSidekick removes the sidekick of a deleted lead: it works for that
// lead alone, so it goes with it. A sidekick already gone is not an error.
func (app *ConversationApp) deleteSidekick(ctx context.Context, leadID string) error {
	side, ok, err := app.Sidekick(ctx, leadID)
	if err != nil || !ok {
		return err
	}
	if err := app.Delete(ctx, side.ID); err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return err
	}
	return nil
}
