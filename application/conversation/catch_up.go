package appconversation

import (
	"context"
	"errors"

	appjob "github.com/jahrulnr/nusashell/application/job"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// CatchUpView is what a look into the agent's own history came to. State is
// "" for a thread that lost sight of nothing.
type CatchUpView struct {
	State string `json:"state"`
	// Messages and Results count what this look added.
	Messages int `json:"messages"`
	Results  int `json:"results"`
	// AgentID and SessionID name the session that was read, for an import of
	// one that does not line up with the thread.
	AgentID   string `json:"agentId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

// CatchUp adds to a thread what its agent did after the server died or lost
// the connection in the middle of a turn. The agent's history is read once per
// cut turn; again reads it once more. A busy thread is refused: its next turn
// does the same look first.
func (app *ConversationApp) CatchUp(ctx context.Context, convID string, again bool) (CatchUpView, error) {
	info, err := app.depsSnapshot().Convs.Info(ctx, convID)
	if err != nil {
		return CatchUpView{}, err
	}
	res := make(chan error, 1)
	j := &appjob.CatchUp{Ctx: ctx, Again: again}
	j.Result = res
	if _, err := app.postIdle(convID, j); errors.Is(err, errRoomBusy) {
		return CatchUpView{}, apperror.NewCoded(409, "conversation_busy", "the thread is working; it catches up before its next turn", nil)
	} else if err != nil {
		return CatchUpView{}, err
	}
	select {
	case err = <-res:
	case <-ctx.Done():
		return CatchUpView{}, apperror.New(408, "catching up canceled", ctx.Err())
	}
	if j.Found.Messages > 0 || j.Found.Results > 0 {
		app.notifyChanged(convID)
	}
	if err != nil {
		return CatchUpView{}, err
	}
	view := CatchUpView{State: j.Found.State.String(), Messages: j.Found.Messages, Results: j.Found.Results}
	if view.State != "" {
		view.AgentID, view.SessionID = info.AgentID, info.AgentSession
	}
	return view, nil
}
