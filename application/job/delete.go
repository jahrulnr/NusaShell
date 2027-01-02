package job

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"

	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// Delete removes the room — meta, live tail, sealed segments, tool output — and
// retires the worker: returning worker.ErrTerminate after a successful
// delete makes the worker drain its queue (410 for everything queued)
// and exit. It preempts: a running job is interrupted first.
type Delete struct {
	Base
	Deps Deps
}

// IsPreempt marks delete as a control job — it cuts the queue and
// interrupts whatever is running.
func (j *Delete) IsPreempt() bool { return true }

// Execute deletes on a background ctx — an abandoned caller must not
// half-delete a room. finish translates ErrTerminate into a nil reply:
// the caller gets the op result, not the sentinel. The reply precedes
// the worker's exit, so a caller needing the retirement barrier waits
// on the bound worker's Done.
func (j *Delete) Execute(context.Context) (err error) {
	defer j.finish(&err)
	// What the agent holds for the room is read before the room is gone.
	var agentID, agentSession, generation string
	var parked map[string]valueobject.AgentSession
	if info, ierr := j.Deps.Convs.Info(context.Background(), j.ConvID()); ierr == nil {
		switch info.Role() {
		case enum.RoomWatch:
			// The heartbeat watch room is the resident's own: it goes when
			// the installation does, never before.
			return apperror.NewCoded(409, "watch_permanent", "the heartbeat watch room is permanent — it is NusaBoss's own", nil)
		case enum.RoomResident:
			// The resident assistant is permanent: clear and compact are its
			// only resets.
			return apperror.NewCoded(409, "resident_permanent", "NusaBoss is permanent — clear or compact it instead of deleting", nil)
		}
		agentID, agentSession, parked = info.AgentID, info.AgentSession, info.ParkedSessions
	}
	// ADR-0006: the room's incarnation is captured before it is removed —
	// the durable input queue dies with it, and only this generation's
	// records may be purged. A record accepted under an older generation
	// of a reused id is not this room's to purge.
	if j.Deps.Inputs != nil {
		if g, gerr := j.Deps.Convs.RoomGeneration(context.Background(), j.ConvID()); gerr == nil {
			generation = g
		}
	}
	// The sidekick works for this lead alone: it ends before the room's
	// own storage delete, so a failed delete leaves the lead able to open
	// a fresh one. Running here — inside the admitted job — is what makes
	// an idle-guarded delete atomic: a busy room's post is refused before
	// this ever runs, so its sidekick is never touched.
	if j.Deps.Sides != nil {
		if err = j.Deps.Sides.ResetSides(context.Background(), j.ConvID()); err != nil {
			return err
		}
	}
	if err = j.Deps.Convs.Delete(context.Background(), j.ConvID()); err != nil {
		return err
	}
	// The room is really gone now: everything keyed to the old incarnation
	// is cleaned by the shared post-removal path — queue records, terminal
	// sessions, the agent session, and the OnDeleted callback. A failed
	// delete above leaves the room live on disk and reaches none of it.
	j.Deps.CleanupRemovedRoom(context.Background(), j.ConvID(), generation, agentID, agentSession, false)
	j.Deps.discardParkedSessions(j.ConvID(), parked)
	return worker.ErrTerminate
}

// CleanupRemovedRoom runs the cleanup a successful logical removal of an
// old incarnation owes: the durable input queue's records for that
// generation, the room's terminal sessions, the agent-side session and
// commands, and the OnDeleted callback other use cases hang state on.
// Delete calls it after the repository delete lands; an import
// publication calls it after the directory swap commits, with waitAgent
// so a reused room id cannot open a new agent session before the old
// one is gone.
//
// generation must be the removed incarnation's own — only a nonempty
// value purges, so records accepted under another generation of a reused
// id are never touched. ctx cancellation does not stop the cleanup: the
// removal already succeeded, and a caller that walked away must not
// strand the room's sessions and records.
func (d Deps) CleanupRemovedRoom(ctx context.Context, id, generation, agentID, agentSession string, waitAgent bool) {
	ctx = context.WithoutCancel(ctx)
	if generation != "" && d.Inputs != nil {
		if perr := d.Inputs.PurgeRoom(ctx, id, generation); perr == nil && d.InputQueueChanged != nil {
			d.InputQueueChanged(id)
		}
	}
	if d.Terminals != nil {
		d.Terminals.TerminateConversation(id)
	}
	if waitAgent {
		d.discardAgentSessionWait(ctx, id, agentID, agentSession)
	} else {
		d.discardAgentSession(id, agentID, agentSession)
	}
	if d.OnDeleted != nil {
		d.OnDeleted(id)
	}
}

// discardAgentSession removes the session an agent kept for a room that is
// being cleared or deleted. Removing it can mean starting the agent, so it
// runs detached: neither a clear nor a delete waits for that.
func (d Deps) discardAgentSession(convID, agentID, sessionID string) {
	if d.AgentRuntime == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d.cleanupAgentSession(ctx, convID, agentID, sessionID)
	}()
}

// discardParkedSessions removes the sessions that the other agents of the
// room's combo kept for it.
func (d Deps) discardParkedSessions(convID string, parked map[string]valueobject.AgentSession) {
	if d.AgentRuntime == nil || d.Agents == nil {
		return
	}
	for agentID, s := range parked {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if agent, err := d.Agents.Load(ctx, agentID); err == nil {
				d.AgentRuntime.Discard(ctx, agent, convID, s.ID)
			}
		}()
	}
}

// discardAgentSessionWait is discardAgentSession's synchronous twin: the
// same cleanup under the same 30s bound, for a caller that must not let a
// reused room id open a new agent session before the old one is gone.
func (d Deps) discardAgentSessionWait(ctx context.Context, convID, agentID, sessionID string) {
	if d.AgentRuntime == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	d.cleanupAgentSession(ctx, convID, agentID, sessionID)
}

// cleanupAgentSession is the shared agent-side teardown. An agent that was
// removed meanwhile has nothing to discard, so its live session, if any,
// is only released.
func (d Deps) cleanupAgentSession(ctx context.Context, convID, agentID, sessionID string) {
	discarded := false
	if agentID != "" && d.Agents != nil {
		if agent, err := d.Agents.Load(ctx, agentID); err == nil {
			d.AgentRuntime.Discard(ctx, agent, convID, sessionID)
			discarded = true
		}
	}
	if !discarded {
		d.AgentRuntime.Release(ctx, convID)
	}
	d.AgentRuntime.DeleteCommands(ctx, convID)
}
