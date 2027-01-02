package job

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// catchUpTimeout bounds one look into an agent's history: its start, and the
// session's whole replay. The room's next message waits behind it.
const catchUpTimeout = 90 * time.Second

// CatchUp reads what a room's agent did after this side lost sight of a turn,
// and adds what the room lacks. It never prompts the agent and never changes
// what the room already holds. It queues like a send, so it cannot race a
// turn's own writes.
type CatchUp struct {
	Base
	Deps Deps
	Ctx  context.Context
	// Again reads the history although an earlier look already did, for an
	// agent that was still working then.
	Again bool
	// Found is the answer; read it after the result arrived.
	Found CaughtUp
}

// CaughtUp is what one look into an agent's history came to.
type CaughtUp struct {
	State enum.CatchUp
	// Messages and Results count what was added now: whole messages, and
	// results of calls the thread had as cut.
	Messages int
	Results  int
}

// Execute runs the look on the room's worker.
func (j *CatchUp) Execute(execCtx context.Context) (err error) {
	defer j.finish(&err)
	ctx := j.Cancellable(execCtx, j.Ctx)
	d, convID := j.Deps, j.ConvID()
	if err := ctx.Err(); err != nil {
		return apperror.New(408, "catching up canceled", err)
	}
	if err := d.recoverStreams(ctx, convID); err != nil {
		return err
	}
	conv, err := d.Convs.Load(ctx, convID)
	if err != nil {
		return err
	}
	if !conv.CatchUpDue() {
		return nil
	}
	if i, _ := conv.Interruption(); i.CaughtUp != enum.CatchUpNone && !j.Again {
		j.Found = CaughtUp{State: i.CaughtUp}
		return nil
	}
	j.Found, err = d.catchUp(ctx, conv)
	return err
}

// catchUpFirst brings a room up to date before its next turn adds to it. A
// look that fails costs the turn nothing: the agent still knows its own work,
// and the owner can look again.
func (d Deps) catchUpFirst(ctx context.Context, conv *aggregate.Conversation, onEvent event.TurnEventHandler) (*aggregate.Conversation, error) {
	if !conv.CatchUpDue() || d.Agents == nil || d.AgentRuntime == nil {
		return conv, nil
	}
	if i, _ := conv.Interruption(); i.CaughtUp != enum.CatchUpNone {
		return conv, nil
	}
	found, err := d.catchUp(ctx, conv)
	if err != nil && d.Log != nil {
		d.Log.Warn("the agent's history could not be read after a cut turn", "conversation", conv.ID(), "error", err)
	}
	if found.Messages > 0 && onEvent != nil {
		onEvent(event.NewNoticeEvent(enum.NoticeInfo, "Caught up",
			"The agent had gone on after the connection to it was lost. What it did is in the thread now, above your message."))
	}
	// Written or not, the look set the room's folder on this copy.
	return d.Convs.Load(ctx, conv.ID())
}

// catchUp reads the room's session from the agent and appends what is
// missing. The mark comes last: a look that ends before it is repeated, and
// then finds what the first one wrote.
func (d Deps) catchUp(ctx context.Context, conv *aggregate.Conversation) (CaughtUp, error) {
	if d.Agents == nil || d.AgentRuntime == nil {
		return CaughtUp{}, apperror.New(503, "agent runtime unavailable", nil)
	}
	agent, err := d.Agents.Load(ctx, conv.AgentID())
	if err != nil {
		return CaughtUp{}, err
	}
	driver, err := d.environment(ctx, conv)
	if err != nil {
		return CaughtUp{}, err
	}
	if _, err := d.applyProject(ctx, conv); err != nil {
		return CaughtUp{}, err
	}
	readCtx, cancel := context.WithTimeout(dservice.WithConversationID(ctx, conv.ID()), catchUpTimeout)
	defer cancel()
	_, history, err := d.AgentRuntime.SessionHistory(readCtx, agent, conv.AgentSession(), TurnWorkspace(conv, driver))
	found := CaughtUp{State: enum.CatchUpUnsupported}
	if err == nil {
		found, err = d.addMissed(context.WithoutCancel(ctx), conv, agent, history)
	}
	if err != nil && !errors.Is(err, dservice.ErrAgentHistoryUnsupported) {
		return found, err
	}
	conv.MarkCaughtUp(found.State)
	return found, d.Convs.SaveOutcome(context.WithoutCancel(ctx), conv)
}

func (d Deps) addMissed(ctx context.Context, conv *aggregate.Conversation, agent *aggregate.Agent, history []entity.Message) (CaughtUp, error) {
	i, _ := conv.Interruption()
	missed, ok := findMissed(conv.Messages(), history, interruptedMarker(i.Cause))
	switch {
	case !ok:
		return CaughtUp{State: enum.CatchUpUnmatched}, nil
	case missed.empty():
		return CaughtUp{State: enum.CatchUpCurrent}, nil
	}
	found := CaughtUp{State: enum.CatchUpAdded}
	for _, call := range missed.results {
		if err := d.Convs.UpdateToolCallOutput(ctx, conv.ID(), call); err != nil {
			return found, err
		}
		found.Results++
	}
	if len(missed.messages) == 0 {
		return found, nil
	}
	note, err := catchUpNote(agent, i.Cause)
	if err != nil {
		return found, err
	}
	now := time.Now()
	for n, m := range append([]entity.Message{note}, missed.messages...) {
		m.SetCreatedAt(now.Add(time.Duration(n) * time.Millisecond))
		if m.Role() == enum.RoleAssistant {
			m.SetAuthor(valueobject.Author{AgentID: agent.ID()})
		}
		if _, err := d.Convs.AppendMessage(ctx, conv.ID(), m); err != nil {
			return found, err
		}
		if n > 0 {
			found.Messages++
		}
	}
	return found, nil
}

// catchUpNote is the line above what the agent did unseen.
func catchUpNote(agent *aggregate.Agent, cause enum.InterruptCause) (entity.Message, error) {
	lost := "NusaShell lost its connection to it"
	if cause == enum.InterruptCauseDied {
		lost = "NusaShell stopped"
	}
	note, err := entity.NewMessage(enum.RoleUser, fmt.Sprintf(
		"%s went on after %s. The messages below come from its own history of this session, which gives no time for them: they show when NusaShell read them.",
		agent.Name(), lost))
	if err != nil {
		return entity.Message{}, err
	}
	note.SetUserType(enum.LLMUserTypeEvent)
	note.SetEvent(valueobject.NewSystemEvent("", catchUpSource, enum.EventRoutine, "Done while NusaShell was away"))
	return note, nil
}

// keepSession stores the session a turn just opened, which the turn's own save
// would only do at its end: a server that dies in a thread's first turn must
// still know where the agent keeps that work. A turn that is trying another
// agent than the stored one leaves the record alone.
func (d Deps) keepSession(ctx context.Context, conv *aggregate.Conversation) {
	stored, err := d.Convs.Load(ctx, conv.ID())
	if err == nil && stored.AgentID() == conv.AgentID() {
		stored.SetAgentSession(conv.AgentSession())
		// A stored running reads back as an interruption; the turn still runs.
		stored.SetTerminal(conv.Terminal())
		err = d.Convs.Save(ctx, stored)
	}
	if err != nil && d.Log != nil {
		d.Log.Warn("the agent session could not be stored before its turn ends", "conversation", conv.ID(), "error", err)
	}
}
