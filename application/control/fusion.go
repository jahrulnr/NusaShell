package appcontrol

import (
	"context"
	"strings"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Sidekicks finds the sidekick room a lead's first handoff opened.
type Sidekicks interface {
	Sidekick(ctx context.Context, leadID string) (drepo.ConversationInfo, bool, error)
}

// Limits of a handoff.
const (
	// handoffWait is the longest one blocking call waits for a report. It
	// stays under the agents' relay timeout (two minutes), so the answer
	// reaches an ACP lead instead of a dropped call; past it the lead gets
	// "running" and keeps waiting with sidekick_wait.
	handoffWait = 100 * time.Second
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
func (a *App) UseFusions(fusions drepo.Fusion, sidekicks Sidekicks) {
	a.fusions, a.sidekicks = fusions, sidekicks
}

// HandoffInput is one brief from the lead.
type HandoffInput struct {
	Message string `json:"message"`
	// Block waits for the report (the default); false returns at once and
	// the lead collects the report with SidekickWait.
	Block *bool `json:"block"`
}

// SidekickWaitInput waits for the report of the running handoff.
type SidekickWaitInput struct {
	Timeout int `json:"timeoutSeconds"`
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
// second sidekick. With block (the default) it waits for the report.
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
		_, err = a.queueHandoff(ctx, side, "This is your next handoff from the lead. You continue from your previous context.\n\n<lead_handoff>\n"+brief+"\n</lead_handoff>", nil)
		delivery = "continued"
	}
	target = side.ID
	if err != nil {
		return nil, err
	}
	if in.Block != nil && !*in.Block {
		return map[string]any{"status": "running", "delivery": delivery, "sidekick": a.thread(ctx, self, side),
			"next": "Do your independent work, then call sidekick_wait for the report. Do not assume the work is done before it arrives."}, nil
	}
	out, err := a.awaitReport(ctx, self, side.ID, before, handoffWait)
	if out != nil {
		out["delivery"] = delivery
	}
	return out, err
}

// openSidekick opens the sidekick room on its first handoff: the fusion's
// sidekick runtime, the lead's project and folders, and no relay header —
// the brief is the sidekick's task, not another thread's data.
func (a *App) openSidekick(ctx context.Context, lead drepo.ConversationInfo, f *aggregate.Fusion, brief string) (drepo.ConversationInfo, error) {
	title := lead.Title
	if title == "" {
		title = f.Name()
	}
	opts := appjob.SendOptions{
		Title:       "Sidekick · " + title,
		Origin:      valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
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
	text := "This is your first handoff from the lead. Work it to completion, then end your final message with a concise report of what you did, the evidence (diffs, test output, paths), and anything you need from the lead.\n\n<lead_handoff>\n" + brief + "\n</lead_handoff>"
	done := a.start(conv.ID(), provider, model, text, opts)
	return a.awaitAdmission(ctx, conv.ID(), done)
}

// updateSidekick folds a brief into the sidekick's running work. A turn that
// ended in between takes it as its next handoff instead.
func (a *App) updateSidekick(ctx context.Context, side drepo.ConversationInfo, brief string) (string, error) {
	text := "The lead sent an update for the handoff you are working on. Fold it in and continue (or wind down, if that is what it asks):\n\n<lead_update>\n" + brief + "\n</lead_update>"
	if a.steers != nil {
		taken, record, err := a.steers.SteerInput(ctx, side.ID, valueobject.UserInput{Text: text})
		if err != nil {
			return "", err
		}
		if taken {
			return "update", nil
		}
		return a.queueHandoff(ctx, side, text, record)
	}
	return a.queueHandoff(ctx, side, text, nil)
}

// queueHandoff starts the sidekick's next turn on text through its queue,
// so it keeps arrival order behind anything already waiting there.
func (a *App) queueHandoff(ctx context.Context, side drepo.ConversationInfo, text string, accepted *entity.Message) (string, error) {
	if a.queue == nil {
		return "", apperror.New(503, "thread delivery is unavailable in this build", nil)
	}
	position, err := a.queue.Enqueue(ctx, side.ID, "", "", text, nil, appjob.SendOptions{
		Origin:         valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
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

// SidekickWait waits for the report of the handoff the sidekick is working
// on, or returns the last one when it is idle.
func (a *App) SidekickWait(ctx context.Context, self string, in SidekickWaitInput) (result map[string]any, err error) {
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
	wait := handoffWait
	if in.Timeout > 0 {
		wait = time.Duration(clamp(in.Timeout, 1, int(handoffWait/time.Second))) * time.Second
	}
	return a.awaitReport(ctx, self, side.ID, 0, wait)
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

// awaitReport waits until the sidekick settles and answers its report: the
// final reply after the latest handoff. A brief handed to the queue lands a
// moment later than the call returns, and the room is idle in between, so
// settling counts only once the room holds more than before messages. Past wait it answers "running" with
// what the sidekick did last. A caller that goes away — the owner stopped
// the lead — stops the sidekick too: its work was the lead's, and nobody is
// left to review it. A deadline the caller's own tool budget set is not a
// stop; the handoff keeps running.
func (a *App) awaitReport(ctx context.Context, self, sideID string, before int, wait time.Duration) (map[string]any, error) {
	if dl, ok := ctx.Deadline(); ok {
		if left := time.Until(dl) - 5*time.Second; left < wait {
			wait = max(left, time.Second)
		}
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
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
		select {
		case <-ctx.Done():
			if ctx.Err() == context.Canceled {
				a.turns.Cancel(sideID)
			}
			return nil, ctx.Err()
		case <-deadline.C:
			return a.report(ctx, self, sideID, false)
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
	if pending := a.rooms.PendingApprovals(sideID); len(pending) > 0 {
		out["waitingOnOwner"] = "The sidekick waits on the owner's permission (" + pending[0].Title() + "). Tell the owner it is in the sidekick's thread."
	}
	out["next"] = "Still working. Call sidekick_wait to keep waiting, sidekick with a message to redirect it, or sidekick_stop to stop it."
	return out, nil
}
