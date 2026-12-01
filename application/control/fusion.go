package appcontrol

import (
	"context"
	"errors"
	"strings"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// FusionRooms is what a lead's handoff reads of the rooms: the sidekick room
// its first handoff opened, and how many inputs a room has accepted, so a
// wait can tell the owner's new message from one that was already there.
type FusionRooms interface {
	Sidekick(ctx context.Context, leadID string) (drepo.ConversationInfo, bool, error)
	Arrivals(convID string) uint64
}

// Limits of a handoff.
const (
	// maxHandoffReport bounds the report text one answer carries; the
	// sidekick's whole reply stays in its own thread.
	maxHandoffReport = 16000
	// settleTicks is how many consecutive idle polls make a handoff done: a
	// queued brief and the turn it starts can leave the room idle for an
	// instant between them.
	settleTicks = 2
)

// UseFusions lets a fusion's lead hand work to its sidekick. Without it the
// fusion tools answer that fusions are unavailable.
func (a *App) UseFusions(fusions drepo.Fusion, sidekicks FusionRooms) {
	a.fusions, a.sidekicks = fusions, sidekicks
}

// HandoffInput is one brief from the lead.
type HandoffInput struct {
	Message string `json:"message"`
}

// lead checks that self leads a fusion and answers the fusion.
func (a *App) lead(ctx context.Context, self string) (drepo.ConversationInfo, *aggregate.Fusion, error) {
	if a.fusions == nil || a.sidekicks == nil {
		return drepo.ConversationInfo{}, nil, apperror.New(503, "fusions are unavailable in this build", nil)
	}
	info, err := a.rooms.Info(ctx, self)
	if err != nil {
		return info, nil, err
	}
	if info.FusionID == "" {
		return info, nil, apperror.New(400, "this thread does not lead a fusion — the owner picks one in the model picker", nil)
	}
	f, err := a.fusions.Get(ctx, info.FusionID)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return info, nil, apperror.New(400, "this thread's fusion was deleted; it runs alone from its next turn", err)
		}
		return info, nil, err
	}
	return info, f, nil
}

// Sidekick hands a brief to the lead's persistent sidekick. The first
// handoff opens the sidekick room on the fusion's sidekick runtime, in the
// lead's folders; later ones continue the same context; a brief sent while
// the sidekick still works joins that work as an update — there is never a
// second sidekick. It then waits for the report (see awaitReport).
func (a *App) Sidekick(ctx context.Context, self string, in HandoffInput) (result map[string]any, err error) {
	target := ""
	defer func(start time.Time) { a.note(self, "sidekick", target, start, err) }(time.Now())
	brief := strings.TrimSpace(in.Message)
	if brief == "" {
		return nil, apperror.New(400, "message is required: the brief for the sidekick", nil)
	}
	lead, f, err := a.lead(ctx, self)
	if err != nil {
		return nil, err
	}
	side, ok, err := a.sidekicks.Sidekick(ctx, self)
	if err != nil {
		return nil, err
	}
	// before is the sidekick's message count ahead of this brief: the report
	// is the work after it, so the wait does not end until the brief landed.
	delivery, before := "", side.MessageCount
	switch {
	case !ok:
		side, err = a.openSidekick(ctx, lead, f, brief)
		delivery = "opened"
	case a.turns.Busy(side.ID):
		delivery, err = a.updateSidekick(ctx, side, brief)
	default:
		if n := len(a.rooms.PendingApprovals(side.ID)); n > 0 {
			return nil, apperror.New(409, "the sidekick waits on a permission answer from the owner", nil)
		}
		_, err = a.queueHandoff(ctx, side, brief, enum.HandoffNext, nil)
		delivery = "continued"
	}
	target = side.ID
	if err != nil {
		return nil, err
	}
	a.handedOff(self)
	out, err := a.awaitReport(ctx, self, side.ID, before)
	if out != nil {
		out["delivery"] = delivery
	}
	return out, err
}

// openSidekick opens the sidekick room on its first handoff: the fusion's
// sidekick runtime, the lead's project and folders, and no relay header —
// the brief is the sidekick's task, not another thread's data. The line keeps
// the brief alone; its handoff record frames it for the model.
func (a *App) openSidekick(ctx context.Context, lead drepo.ConversationInfo, f *aggregate.Fusion, brief string) (drepo.ConversationInfo, error) {
	title := lead.Title
	if title == "" {
		title = f.Name()
	}
	opts := appjob.SendOptions{
		Title:       "Sidekick · " + title,
		Origin:      valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Handoff:     &valueobject.Handoff{Kind: enum.HandoffFirst},
		SidekickOf:  lead.ID,
		Project:     lead.ProjectID,
		Workspace:   lead.Workspace,
		Environment: lead.Environment,
	}
	provider, model := "", ""
	b := f.Sidekick()
	if b.Kind() == enum.RuntimeAgent {
		opts.Agent, model = b.AgentID(), b.AgentModel()
	} else {
		provider, model, opts.Effort = b.ProviderID(), b.ModelID(), f.SidekickEffort()
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		return drepo.ConversationInfo{}, err
	}
	done := a.start(conv.ID(), provider, model, brief, opts)
	return a.awaitAdmission(ctx, conv.ID(), done)
}

// updateSidekick folds a brief into the sidekick's running work. A turn that
// ended in between takes it as its next handoff instead.
func (a *App) updateSidekick(ctx context.Context, side drepo.ConversationInfo, brief string) (string, error) {
	if a.steers != nil {
		taken, record, err := a.steers.SteerInput(ctx, side.ID, valueobject.UserInput{Text: brief, Handoff: &valueobject.Handoff{Kind: enum.HandoffUpdate}})
		if err != nil {
			return "", err
		}
		if taken {
			return "update", nil
		}
		return a.queueHandoff(ctx, side, brief, enum.HandoffUpdate, record)
	}
	return a.queueHandoff(ctx, side, brief, enum.HandoffUpdate, nil)
}

// queueHandoff starts the sidekick's next turn on the brief through its
// queue, so it keeps arrival order behind anything already waiting there.
func (a *App) queueHandoff(ctx context.Context, side drepo.ConversationInfo, brief string, kind enum.HandoffKind, accepted *entity.Message) (string, error) {
	if a.queue == nil {
		return "", apperror.New(503, "thread delivery is unavailable in this build", nil)
	}
	position, err := a.queue.Enqueue(ctx, side.ID, "", "", brief, nil, appjob.SendOptions{
		Origin:         valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Handoff:        &valueobject.Handoff{Kind: kind},
		AcceptedRecord: accepted,
	})
	if err != nil {
		return "", err
	}
	if position > 0 {
		return "queued", nil
	}
	return "turn", nil
}

// SidekickWait waits again for the report of the handoff the sidekick is
// working on — after a wait new input released — or returns the last one
// when it is idle.
func (a *App) SidekickWait(ctx context.Context, self string) (result map[string]any, err error) {
	target := ""
	defer func(start time.Time) { a.note(self, "sidekick_wait", target, start, err) }(time.Now())
	if _, _, err := a.lead(ctx, self); err != nil {
		return nil, err
	}
	side, ok, err := a.sidekicks.Sidekick(ctx, self)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperror.New(400, "there is no sidekick yet — the first sidekick call opens it", nil)
	}
	target = side.ID
	a.handedOff(self)
	return a.awaitReport(ctx, self, side.ID, 0)
}

// handedOff marks the lead's running turn as one that put work on its
// sidekick, so TurnEnded can tell an owner's stop of that turn apart.
func (a *App) handedOff(lead string) {
	a.mu.Lock()
	if a.handoffTurns == nil {
		a.handoffTurns = map[string]bool{}
	}
	a.handoffTurns[lead] = true
	a.mu.Unlock()
}

// TurnEnded hears a room's turn end. When the owner stopped a lead's turn
// that handed work to its sidekick, the sidekick stops too: the work was that
// turn's, and nobody is left to review it. Any other end — a report read, a
// wait new input released — leaves the sidekick working. The stop is read
// here, from the turn's end, and never from a wait call being canceled: an
// agent's MCP client may drop a long call on its own clock, and that must
// not kill the work.
func (a *App) TurnEnded(convID string, err error) {
	a.mu.Lock()
	handed := a.handoffTurns[convID]
	delete(a.handoffTurns, convID)
	a.mu.Unlock()
	if !handed || a.sidekicks == nil {
		return
	}
	// Only the owner's own stop takes the work down with the turn it belonged
	// to. A completed turn, a failure, a restart, and a caller that went away
	// all leave the sidekick working.
	stopped := apperror.As(err).StatusCode() == 408 ||
		errors.Is(err, dservice.ErrInterruptedByUser) || errors.Is(err, context.Canceled)
	if !stopped || errors.Is(err, dservice.ErrServerRestarted) {
		return
	}
	if side, ok, serr := a.sidekicks.Sidekick(a.ctx, convID); serr == nil && ok {
		a.turns.Cancel(side.ID)
	}
}

// SidekickStop stops the sidekick's running work. Its context stays: the
// next handoff continues it.
func (a *App) SidekickStop(ctx context.Context, self string) (result map[string]any, err error) {
	target := ""
	defer func(start time.Time) { a.note(self, "sidekick_stop", target, start, err) }(time.Now())
	if _, _, err := a.lead(ctx, self); err != nil {
		return nil, err
	}
	side, ok, err := a.sidekicks.Sidekick(ctx, self)
	if err != nil {
		return nil, err
	}
	if !ok {
		return map[string]any{"stopped": false, "reason": "there is no sidekick yet"}, nil
	}
	target = side.ID
	return map[string]any{"stopped": a.turns.Cancel(side.ID), "sidekick": a.thread(ctx, self, side)}, nil
}

// awaitReport parks the lead until its sidekick settles and answers the
// report: the final reply after the latest handoff. A brief handed to the
// queue lands a moment later than the call returns, and the room is idle in
// between, so settling counts only once the room holds more than before
// messages. There is no clock (see dservice.Unbounded): the lead spends
// nothing while it waits, and it cannot poll. The wait ends early, with
// status "running", for the two things the lead must answer itself — new
// input reached the lead (the owner, a chat, another thread), or the
// sidekick asks the owner for a permission it did not ask before. A wait the
// caller abandons returns without touching the sidekick: TurnEnded decides
// whether the owner stopped it.
func (a *App) awaitReport(ctx context.Context, self, sideID string, before int) (map[string]any, error) {
	arrived := a.sidekicks.Arrivals(self)
	asked := map[string]bool{}
	for _, r := range a.rooms.PendingApprovals(sideID) {
		asked[r.ID()] = true
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	idle := 0
	for {
		busy := a.turns.Busy(sideID) || (a.queue != nil && a.queue.QueueDepth(sideID) > 0)
		if !busy {
			info, err := a.rooms.Info(ctx, sideID)
			if err != nil {
				return nil, err
			}
			busy = info.MessageCount <= before
		}
		if busy {
			idle = 0
		} else {
			idle++
		}
		if idle >= settleTicks {
			return a.report(ctx, self, sideID, true)
		}
		if a.sidekicks.Arrivals(self) > arrived {
			out, err := a.report(ctx, self, sideID, false)
			if out != nil {
				out["released"] = "new_input"
				out["next"] = "New input reached you while the sidekick works — from the owner, a chat, or another thread. Answer it; the sidekick keeps working. Then call sidekick_wait to wait for the report, or sidekick to redirect it, or sidekick_stop to stop it."
			}
			return out, err
		}
		for _, r := range a.rooms.PendingApprovals(sideID) {
			if asked[r.ID()] {
				continue
			}
			out, err := a.report(ctx, self, sideID, false)
			if out != nil {
				out["released"] = "waiting_on_owner"
				out["next"] = "The sidekick waits on the owner's permission (" + r.Title() + ") in its own thread. Tell the owner plainly, then call sidekick_wait: it keeps waiting while the permission is open."
			}
			return out, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

// report reads the sidekick's thread since its latest handoff: the final
// reply when done, else the activity so far.
func (a *App) report(ctx context.Context, self, sideID string, done bool) (map[string]any, error) {
	info, err := a.rooms.Info(ctx, sideID)
	if err != nil {
		return nil, err
	}
	start := max(info.MessageCount-maxRead, 0)
	msgs, err := a.window(ctx, sideID, start, info.MessageCount, false, true)
	if err != nil {
		return nil, err
	}
	// The latest handoff is the last message the lead wrote; everything
	// after it is the sidekick's work on it.
	from := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == string(enum.RoleUser) {
			from = i + 1
			break
		}
	}
	work := msgs[from:]
	final, tools := "", []string{}
	for _, m := range work {
		if m.Text != "" {
			final = m.Text
		}
		for _, c := range m.Calls {
			tools = append(tools, c.Name)
		}
	}
	out := map[string]any{"sidekick": a.thread(ctx, self, info)}
	if len(tools) > 12 {
		tools = tools[len(tools)-12:]
	}
	if done {
		status := "completed"
		switch info.Terminal {
		case "failed":
			status = "failed"
		case "interrupted":
			status = "stopped"
		}
		out["status"] = status
		out["report"] = cut(final, maxHandoffReport)
		if final == "" {
			out["report"] = "The sidekick's turn ended without a written report (" + status + "). Read its thread for what it did, or send a new brief."
		}
		out["toolCalls"] = tools
		return out, nil
	}
	out["status"] = "running"
	out["recentToolCalls"] = tools
	if final != "" {
		out["latest"] = cut(final, 2000)
	}
	return out, nil
}
