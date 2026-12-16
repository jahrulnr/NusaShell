package appconversation

import (
	"context"
	"fmt"
	"strings"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Edit rewrites a user message and resends the turn from it — the
// conversation is truncated at that message and the model regenerates the
// answer, so everything the old turn produced is gone.
//
// Semantics: only user messages are editable (400 otherwise). A target
// already compacted into a sealed segment is still reachable — the
// repository repromotes that era — but an id that exists nowhere is 404.
// A live turn on the conversation is interrupted first: the edit preempts
// it, then runs ahead of any queued sends, which land on the rewritten
// history. The caller's ctx aborts the wait and the regenerate alike.
// providerID/modelID/opts are the same per-turn overrides Send takes — "" keeps
// the stored binding, and a successful regenerated turn re-binds them to
// the room, so a retry can switch off the model that just failed.
//
// in is the whole replacement body — text, references, and new uploads —
// and keep selects which of the message's file attachments survive
// (nil keeps them all). Annotations and the recording stay with the
// message; the edit never carries them.
func (app *ConversationApp) Edit(
	ctx context.Context,
	convID string,
	providerID string,
	modelID string,
	msgID string,
	in valueobject.UserInput,
	keep *[]int,
	opts appjob.SendOptions,
	onEvent event.TurnEventHandler,
) error {
	if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 && (keep == nil || len(*keep) == 0) {
		return apperror.New(400, "empty edit", fmt.Errorf("edit has no replacement text, kept files, or uploads"))
	}
	deps := app.depsSnapshot()
	in.References = deps.ResolveBrowserTabReferences(convID, in.References)
	in.References = deps.ResolveTicketSkills(ctx, convID, nil, "", in.References)
	if err := valueobject.CheckReferences(in.Text, in.References); err != nil {
		return apperror.New(400, "invalid references", err)
	}
	res := make(chan error, 1)
	// The app owns the turn's mailbox, exactly as it does for a send: it exists
	// before the job is posted, so a steer naming this turn lands on it while
	// the job is still queued, and the job reads the same mailbox once it runs.
	// A regenerated turn is a turn: the owner can steer it like any other.
	if opts.Steering == nil {
		opts.Steering = appjob.NewSteeringInput()
	}
	defer app.bindSteering(convID, opts.LiveTurn, opts.Steering)()
	j := &appjob.Edit{
		Ctx:             ctx,
		MsgID:           msgID,
		Input:           in,
		KeepAttachments: keep,
		ProviderID:      providerID,
		ModelID:         modelID,
		Opts:            opts,
		OnEvent:         onEvent,
	}
	j.Result = res
	app.post(convID, j)
	select {
	case err := <-res:
		return err
	case <-ctx.Done():
		return apperror.New(408, "edit canceled", ctx.Err())
	}
}

// UseEditEvidence sets where an owner rewrite keeps the text it replaces for
// skill observation. Unset, the edit job records nothing.
func (app *ConversationApp) UseEditEvidence(ev appjob.EditEvidence) {
	app.mu.Lock()
	app.deps.EditEvidence = ev
	app.mu.Unlock()
}
