package appconversation

import (
	"context"
	"time"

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

// DetachSidekick ends the lead's live sidekick without deleting its files.
// The sidekick's own worker performs the detach under preemption, so an
// in-flight turn is interrupted before the timestamp lands and queued work
// drains as gone. A missing or already-clear sidekick is success: the lead
// is already free to open its next one.
func (app *ConversationApp) DetachSidekick(ctx context.Context, leadID string) (drepo.ConversationInfo, error) {
	side, ok, err := app.Sidekick(ctx, leadID)
	if err != nil || !ok {
		return drepo.ConversationInfo{}, err
	}
	// The operation reads room state and posts a control job, so it holds
	// the same admission permit Delete does: an import reservation refuses
	// to overlap the room while its retirement is being committed.
	admission, aerr := app.beginRoomAdmission(side.ID)
	if aerr != nil {
		return drepo.ConversationInfo{}, aerr
	}
	defer admission()
	res := make(chan error, 1)
	j := &appjob.DetachSidekick{}
	j.Result = res
	if _, perr := app.post(side.ID, j); perr != nil {
		return drepo.ConversationInfo{}, perr
	}
	select {
	case err := <-res:
		if err != nil {
			if apperror.As(err).StatusCode() == apperror.StatusNotFound {
				return drepo.ConversationInfo{}, nil
			}
			return drepo.ConversationInfo{}, err
		}
		// finish answers before ErrTerminate retires the worker. Waiting for
		// Done observes the drained queue and the removed map entry, so no
		// queued sidekick turn can execute after this success.
		if w := j.Worker(); w != nil {
			select {
			case <-w.Done():
			case <-ctx.Done():
				return drepo.ConversationInfo{}, apperror.New(408, "detach request canceled", ctx.Err())
			}
		}
		app.notifyChanged(side.ID)
		return j.Info, nil
	case <-ctx.Done():
		return drepo.ConversationInfo{}, apperror.New(408, "detach request canceled", ctx.Err())
	}
}

// RetainedSidekick authorizes the one retained-read exception: the exact
// detached room id, read by the lead it detached from, before its own
// deadline. It deliberately bypasses the broker's hidden Info projection
// while still reading only metadata; history access remains the caller's
// existing raw LoadAt path after this admission succeeds.
func (app *ConversationApp) RetainedSidekick(ctx context.Context, leadID, id string) (drepo.ConversationInfo, error) {
	info, err := app.depsSnapshot().Convs.Info(ctx, id)
	if err != nil {
		return drepo.ConversationInfo{}, err
	}
	if !info.RetainedSidekickFor(leadID, time.Now().UTC()) {
		return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
	}
	return info, nil
}
