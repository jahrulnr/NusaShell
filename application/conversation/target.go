package appconversation

import (
	"context"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Environment answers where a room's workspace and commands run. A cross-thread
// sender reads it to decide the form an attachment takes: a local target can
// resolve a path, a remote one needs the bytes. ConversationInfo does not carry
// the environment, so this loads the aggregate.
func (app *ConversationApp) Environment(ctx context.Context, convID string) (enum.Environment, error) {
	conv, err := app.depsSnapshot().Convs.Load(ctx, convID)
	if err != nil {
		return "", err
	}
	return conv.Environment(), nil
}

// Workspace answers the working directory the room's turns resolve to — the
// same resolution the job applies at a turn's start, so a cross-thread
// attachment sender resolves a relative path exactly where the sender's own
// file tools would. An unregistered environment is an error; a room with no
// binding and no driver fallback answers "".
func (app *ConversationApp) Workspace(ctx context.Context, convID string) (string, error) {
	deps := app.depsSnapshot()
	conv, err := deps.Convs.Load(ctx, convID)
	if err != nil {
		return "", err
	}
	driver, ok := deps.Environments[conv.Environment()]
	if !ok || driver == nil {
		return "", apperror.New(400, "conversation environment unavailable", nil)
	}
	return appjob.ResolveTurnWorkspace(ctx, conv, driver, deps.Projects)
}
