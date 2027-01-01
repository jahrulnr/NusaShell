package appconversation

import (
	"context"
	"errors"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// LiveExecSessions lists the agent background sessions still running in
// the room — the exec_session processes that outlived their turn, local
// and SSH alike. The room must exist; its sessions are the store's.
// Info reads the room's meta — Load would replay the transcript on
// every roster notice.
func (app *ConversationApp) LiveExecSessions(ctx context.Context, convID string) ([]dservice.LiveExecSession, error) {
	deps := app.depsSnapshot()
	if _, err := deps.Convs.Info(ctx, convID); err != nil {
		return nil, err
	}
	if deps.Terminals == nil {
		return []dservice.LiveExecSession{}, nil
	}
	return deps.Terminals.Live(convID), nil
}

// StopExecSession ends one live session's process tree for the room's
// owner. A missing, exited, or other-room id is the same 404; a kill
// that fails is a 500 and the session stays live for a retry.
func (app *ConversationApp) StopExecSession(ctx context.Context, convID string, id int) error {
	deps := app.depsSnapshot()
	if _, err := deps.Convs.Info(ctx, convID); err != nil {
		return err
	}
	if deps.Terminals == nil {
		return apperror.New(404, "exec session is no longer running", nil)
	}
	err := deps.Terminals.Stop(convID, id, dservice.StoppedByUser)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, dservice.ErrTerminalSessionGone):
		return apperror.New(404, "exec session is no longer running", err)
	default:
		return apperror.New(500, "could not stop exec session", err)
	}
}

// StopCommand ends one running command of the room's live turn. The turn goes
// on: the model reads what the command had printed and that the owner stopped
// it. A call that is not running, or is no command, is the same 404. Nil means
// the stop was delivered — the turn's own frames carry the end.
func (app *ConversationApp) StopCommand(_ context.Context, convID, callID string) error {
	if !app.depsSnapshot().RunningCalls.Stop(convID, callID) {
		return apperror.New(404, "the command is no longer running", nil)
	}
	return nil
}
