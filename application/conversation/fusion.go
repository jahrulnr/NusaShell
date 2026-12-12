package appconversation

import (
	"context"

	appjob "github.com/jahrulnr/nusashell/application/job"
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

// Workers answers the ephemeral worker rooms parentID spawned, in spawn
// order — the indexed lookup, never a scan of every room.
func (app *ConversationApp) Workers(ctx context.Context, parentID string) ([]drepo.ConversationInfo, error) {
	return app.depsSnapshot().Convs.Workers(ctx, parentID)
}

// LiveActivity answers the bounded live tool-call progress of the room's active turn.
func (app *ConversationApp) LiveActivity(convID string) []appjob.LiveToolCall {
	activity := app.depsSnapshot().LiveActivity
	if activity == nil {
		return nil
	}
	return activity.Calls(convID)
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
