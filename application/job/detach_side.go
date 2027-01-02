package job

import (
	"context"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// DetachSide retires a fusion side room as the lead's live worker while
// leaving its room files readable for the retention window. It preempts:
// the worker interrupts any running turn before this job starts, and the
// ErrTerminate return drains every queued turn with 410. Only runtime
// state is cleaned — inputs, terminals, and the agent session — never the
// room directory or the artifacts a retained read may still need.
type DetachSide struct {
	Base
	Deps Deps
	// Info is the post-detach projection, including the authoritative
	// timestamp storage committed.
	Info drepo.ConversationInfo
}

// IsPreempt marks detach as a control job: it cuts the queue and stops the
// side room's in-flight turn before the retention timestamp is written.
func (j *DetachSide) IsPreempt() bool { return true }

// Execute detaches on a context the caller cannot cancel halfway: once the
// job starts, either the mark and cleanup commit or the answer is an error.
func (j *DetachSide) Execute(execCtx context.Context) (err error) {
	defer j.finish(&err)
	ctx := context.WithoutCancel(execCtx)
	info, err := j.Deps.Convs.Info(ctx, j.ConvID())
	if err != nil {
		return err
	}
	role := info.Role()
	if !role.WorksForLead() {
		return apperror.New(409, "thread does not work for a fusion lead", nil)
	}
	agentID, agentSession := info.AgentID, info.AgentSession
	generation := info.Generation
	if generation == "" && j.Deps.Inputs != nil {
		if g, gerr := j.Deps.Convs.RoomGeneration(ctx, j.ConvID()); gerr == nil {
			generation = g
		}
	}
	// Preemption has already interrupted the prior turn: the worker runs
	// this job only after that turn returned. The timestamp written now is
	// therefore never ahead of a surviving in-flight side turn.
	now := time.Now().UTC()
	if err := j.Deps.Convs.DetachSide(ctx, j.ConvID(), info.Marks.Parent(), role, now); err != nil {
		return err
	}
	if generation != "" && j.Deps.Inputs != nil {
		if perr := j.Deps.Inputs.PurgeRoom(ctx, j.ConvID(), generation); perr == nil && j.Deps.InputQueueChanged != nil {
			j.Deps.InputQueueChanged(j.ConvID())
		}
	}
	if j.Deps.Terminals != nil {
		j.Deps.Terminals.TerminateConversation(j.ConvID())
	}
	j.Deps.discardAgentSession(j.ConvID(), agentID, agentSession)
	j.Deps.discardParkedSessions(j.ConvID(), info.ParkedSessions)
	j.Info, err = j.Deps.Convs.Info(ctx, j.ConvID())
	if err != nil {
		return err
	}
	return worker.ErrTerminate
}
