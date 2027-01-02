package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// AgentFollow runs one turn so a room records a run its agent started on
// its own — a background task it launched finished and it woke itself.
// Like a send it is a turn — it queues behind the room's work and claims
// the room — but it carries no owner input: the runtime's Follow attaches
// to the run the session is holding and appends the assistant message
// itself. A room with nothing held leaves no trace: no line, no outcome,
// and no finished-turn fact for a listener to announce.
type AgentFollow struct {
	Base
	Deps Deps
	Ctx  context.Context
}

// IsTurn marks this job as a turn: a runtime pick must not be applied under
// it, because a turn fixes its runtime when it starts.
func (*AgentFollow) IsTurn() bool { return true }

func (j *AgentFollow) Execute(execCtx context.Context) (err error) {
	defer j.finish(&err)
	d := j.Deps
	convID := j.ConvID()
	ctx := j.Cancellable(execCtx, j.Ctx)
	if d.Turns != nil {
		d.Turns.BeginTurn(convID)
		defer d.Turns.EndTurn(convID)
	}
	if err := d.recoverStreams(ctx, convID); err != nil {
		return err
	}
	conv, err := d.Convs.Load(ctx, convID)
	if err != nil {
		// A deleted room has nothing to follow; the runtime's answer for
		// an unknown conversation is the same nothing.
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return nil
		}
		return err
	}
	// Only an agent room with a live session handle can hold a run;
	// anything else ends here — the runtime's Follow would answer the
	// same nil.
	if conv.Runtime() != enum.RuntimeAgent || conv.AgentSession() == "" {
		return nil
	}
	driver, err := d.environment(ctx, conv)
	if err != nil {
		return err
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginAgent}
	onEvent, sealLive, liveID := liveTurn(d, convID, "follow", origin, nil)
	ctx = withAnswerSurface(ctx, liveID != "")
	// A follow has no user line, so the journal's persisted flag has no
	// receipt to read: the turn path's own persistence is the assistant
	// message it appended — and a follow that found nothing appended
	// nothing, which is no engine bug.
	defer func() { sealLive(true, err) }()
	fact := newTurnFact(d.TurnSurface, liveID, convID, "follow", origin, d.Log)
	// The fact announces only a turn that ran: a follow that found no held
	// run appended nothing and owes no listener a word.
	worked := false
	defer func() {
		if worked {
			fact.publish()
		}
	}()
	fact.loaded(ctx, conv, d.Projects)
	// A follow is an agent turn — no provider endpoint to classify.
	fact.dispatched("", "", false, enum.ServiceUnknown)
	before := len(conv.Messages())
	err = d.runAgentTurnMode(ctx, convID, conv, driver, entity.Message{}, onEvent, nil, origin, "", true)
	worked = err != nil || len(conv.Messages()) > before
	return err
}

func (j *AgentFollow) Interrupt() { j.Base.Interrupt() }
