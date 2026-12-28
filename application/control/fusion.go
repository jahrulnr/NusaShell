package appcontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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
// its first handoff opened, and the latest input a room accepted, so a wait
// can tell the owner's new message from one that was already there.
type FusionRooms interface {
	Sidekick(ctx context.Context, leadID string) (drepo.ConversationInfo, bool, error)
	LastArrival(convID string) valueobject.InputArrival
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
	// landingWait bounds how long a handoff with wait false returns while its
	// brief is still on the way into the sidekick's room.
	landingWait = 30 * time.Second
	// waitMargin is subtracted from a target of 5 minutes or more. Shorter
	// targets keep the full minute count: a 1-minute target minus 30s would
	// release at 30s, which is the whole wait a 1-minute harness timeout
	// can spare. The margin does not guarantee that the client's deadline
	// or the prompt cache outlasts the wait.
	waitMargin = 30 * time.Second
	// waitMarginFromMinutes is the first target that takes waitMargin.
	waitMarginFromMinutes = 5
)

// waitWindow is the wait window and unlimited flag one call runs with,
// snapshotted from the fusion's settings as the call resolves them: the
// target minutes, less waitMargin only when the target is at least
// waitMarginFromMinutes, and unlimited only when the caller's client keeps
// the call alive itself and the fusion allows it. Unlimited lifts this
// call's window only — progress does not guarantee an external deadline
// or cache retention on the client, so it says nothing about how long the
// client's own harness lets the call run.
func waitWindow(f *aggregate.Fusion, keepAlive bool) (time.Duration, bool) {
	minutes := f.WaitTargetMinutes()
	window := time.Duration(minutes) * time.Minute
	if minutes >= waitMarginFromMinutes {
		window -= waitMargin
	}
	return window, keepAlive && f.WaitUnlimitedWithProgress()
}

// UseFusions lets a fusion's lead hand work to its sidekick. Without it the
// fusion tools answer that fusions are unavailable.
func (a *App) UseFusions(fusions drepo.Fusion, sidekicks FusionRooms) {
	a.fusions, a.sidekicks = fusions, sidekicks
}

// RetainedSidekickLookup admits one exact detached room id for one lead,
// enforcing the room's own retention deadline. It answers the room
// projection or the same not-found an ordinary hidden room would give.
type RetainedSidekickLookup func(ctx context.Context, lead, id string) (drepo.ConversationInfo, error)

// UseRetainedSidekicks wires the narrow retained-read exception. It is not
// a room source: only Read and explicit single-thread Export consult it
// after ordinary resolution fails.
func (a *App) UseRetainedSidekicks(lookup RetainedSidekickLookup) {
	a.retainedSidekicks = lookup
}

// HandoffInput is one brief from the lead. Wait false returns as soon as the
// brief is delivered. The lead can finish its turn and receive a completion;
// nil means wait.
type HandoffInput struct {
	Message string `json:"message"`
	Wait    *bool  `json:"wait,omitempty"`
}

// sidekickRuntime names the fusion's configured sidekick binding for results:
// the agent and its model, or the provider model and its effort.
func sidekickRuntime(f *aggregate.Fusion) string { return sideRuntime(f.Sidekick()) }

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
// second sidekick. It then waits for the report (see awaitReport); keepAlive
// says the caller's client keeps the call alive itself, which lifts the
// window when the fusion allows it.
func (a *App) Sidekick(ctx context.Context, self string, in HandoffInput, keepAlive bool) (result map[string]any, err error) {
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
	// The check-and-open below is one critical section per lead. An agent
	// lead can issue parallel handoffs; without the lock both can observe
	// no sidekick and open one each, and the index would name only the first.
	side, delivery, before, err := func() (drepo.ConversationInfo, string, int, error) {
		unlock := a.lockSidekick(self)
		defer unlock()
		side, ok, err := a.sidekicks.Sidekick(ctx, self)
		if err != nil {
			return side, "", 0, err
		}
		// before is the sidekick's message count ahead of this brief: the
		// report is the work after it, so the wait does not end until the
		// brief landed.
		before := side.MessageCount
		switch {
		case !ok:
			side, err = a.openSidekick(ctx, lead, f, brief)
			return side, "opened", before, err
		case side.SidekickPrepared:
			_, err := a.queueHandoff(ctx, lead, side, brief, enum.HandoffFirst, nil)
			if err == nil {
				if current, rerr := a.rooms.Info(ctx, side.ID); rerr == nil {
					side = current
				}
				if a.roomChanged != nil {
					a.roomChanged(lead.ID)
				}
			}
			return side, "opened", before, err
		case a.turns.Busy(side.ID):
			delivery, err := a.updateSidekick(ctx, lead, side, brief)
			return side, delivery, before, err
		default:
			if n := len(a.rooms.PendingApprovals(side.ID)); n > 0 {
				return side, "", before, apperror.New(409, "the sidekick waits on a permission answer from the owner", nil)
			}
			_, err = a.queueHandoff(ctx, lead, side, brief, enum.HandoffNext, nil)
			return side, "continued", before, err
		}
	}()
	target = side.ID
	if err != nil {
		return nil, err
	}
	a.handedOff(self)
	// A brief cannot land while the sidekick is parked on a question, so a
	// handoff re-tells any open one: the wait below releases on it at once
	// instead of sitting until the question expires.
	a.mu.Lock()
	delete(a.toldQuestions, side.ID)
	a.mu.Unlock()
	runtime := sidekickRuntime(f)
	if in.Wait != nil && !*in.Wait {
		a.awaitLanding(ctx, side.ID, before)
		if info, err := a.rooms.Info(ctx, side.ID); err == nil {
			side = info
		}
		return map[string]any{
			"status": "running", "delivery": delivery, "runtime": runtime, "sidekick": a.thread(ctx, self, side),
			"next": "The sidekick keeps working. You can end this turn; this room receives a completion when it finishes or needs your attention. Call sidekick_wait only if you choose to wait.",
		}, nil
	}
	window, unlimited := waitWindow(f, keepAlive)
	out, err := a.awaitReport(ctx, self, side.ID, before, window, unlimited)
	if out != nil {
		out["delivery"] = delivery
		out["runtime"] = runtime
	}
	return out, err
}

// lockSidekick takes the lead's first-handoff lock. The map entry stays for
// the process lifetime; there is at most one per room, same order as the
// worker map itself.
func (a *App) lockSidekick(leadID string) func() {
	a.mu.Lock()
	if a.sidekickLocks == nil {
		a.sidekickLocks = map[string]*sync.Mutex{}
	}
	lock := a.sidekickLocks[leadID]
	if lock == nil {
		lock = &sync.Mutex{}
		a.sidekickLocks[leadID] = lock
	}
	a.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// awaitLanding returns once the brief is in the sidekick's hands: its turn
// runs, its queue holds it, or its room grew past before. The bound is for a
// room that never answers; the lead returns then, and sidekick_wait still
// waits for the report.
func (a *App) awaitLanding(ctx context.Context, sideID string, before int) {
	bound := time.NewTimer(landingWait)
	defer bound.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if a.turns.Busy(sideID) || (a.queue != nil && a.queue.QueueDepth(sideID) > 0) {
			return
		}
		if info, err := a.rooms.Info(ctx, sideID); err == nil && info.MessageCount > before {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-bound.C:
			return
		case <-tick.C:
		}
	}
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
	first := valueobject.NewHandoff(enum.HandoffFirst, lead.ID, lead.Label, lead.Title)
	opts := appjob.SendOptions{
		Title:               "Sidekick · " + title,
		LabelBase:           valueobject.RoleLabelSuffix(lead.Label, "sidekick"),
		Origin:              valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Handoff:             &first,
		SidekickOf:          lead.ID,
		Project:             lead.ProjectID,
		Workspace:           lead.Workspace,
		Environment:         lead.Environment,
		EnvironmentTargetID: lead.EnvironmentTargetID,
	}
	provider, model := "", ""
	// The first turn starts on this binding and every later turn takes the
	// side's current one.
	b := f.Sidekick().Binding()
	if b.Kind() == enum.RuntimeAgent {
		opts.Agent, model = b.AgentID(), b.AgentModel()
	} else {
		provider, model = b.ProviderID(), b.ModelID()
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		return drepo.ConversationInfo{}, err
	}
	done := a.start(conv.ID(), provider, model, brief, opts)
	info, err := a.awaitAdmission(ctx, conv.ID(), done)
	// The lead's record names its sidekick only once it exists, and the lead's
	// open tab read it before this handoff — tell it to read again, even when
	// the admission failed after the room was made.
	if a.roomChanged != nil {
		a.roomChanged(lead.ID)
	}
	return info, err
}

// updateSidekick folds a brief into the sidekick's running work. A turn that
// ended in between takes it as its next handoff instead.
func (a *App) updateSidekick(ctx context.Context, lead, side drepo.ConversationInfo, brief string) (string, error) {
	handoff := valueobject.NewHandoff(enum.HandoffUpdate, lead.ID, lead.Label, lead.Title)
	if a.steers != nil {
		taken, record, err := a.steers.SteerInput(ctx, side.ID, valueobject.UserInput{Text: brief, Handoff: &handoff, Origin: enum.TurnOriginConversation})
		if err != nil {
			return "", err
		}
		if taken {
			return "update", nil
		}
		return a.queueHandoff(ctx, lead, side, brief, enum.HandoffUpdate, record)
	}
	return a.queueHandoff(ctx, lead, side, brief, enum.HandoffUpdate, nil)
}

// queueHandoff starts the sidekick's next turn on the brief through its
// queue, so it keeps arrival order behind anything already waiting there.
func (a *App) queueHandoff(ctx context.Context, lead, side drepo.ConversationInfo, brief string, kind enum.HandoffKind, accepted *entity.Message) (string, error) {
	if a.queue == nil {
		return "", apperror.New(503, "thread delivery is unavailable in this build", nil)
	}
	handoff := valueobject.NewHandoff(kind, lead.ID, lead.Label, lead.Title)
	position, err := a.queue.Enqueue(ctx, side.ID, "", "", brief, nil, appjob.SendOptions{
		Origin:         valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Handoff:        &handoff,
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
// working on — after new input released an earlier wait — or returns the
// last one when it is idle. keepAlive as for Sidekick.
func (a *App) SidekickWait(ctx context.Context, self string, keepAlive bool) (result map[string]any, err error) {
	target := ""
	defer func(start time.Time) { a.note(self, "sidekick_wait", target, start, err) }(time.Now())
	_, f, err := a.lead(ctx, self)
	if err != nil {
		return nil, err
	}
	side, ok, err := a.sidekicks.Sidekick(ctx, self)
	if err != nil {
		return nil, err
	}
	if !ok || side.SidekickPrepared {
		return nil, apperror.New(400, "there is no sidekick yet — the first sidekick call opens it", nil)
	}
	target = side.ID
	a.handedOff(self)
	window, unlimited := waitWindow(f, keepAlive)
	out, err := a.awaitReport(ctx, self, side.ID, 0, window, unlimited)
	if out != nil {
		out["runtime"] = sidekickRuntime(f)
	}
	return out, err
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
// wait released by new input — leaves the sidekick working. The stop is read
// here, from the turn's end, and never from a wait call being canceled: an
// agent's MCP client may drop a long call on its own clock, and that must
// not kill the work.
func (a *App) TurnEnded(convID string, err error) {
	// A lead's critic review belongs to the turn that asked for it, whatever
	// ended that turn: it stops here and its unread answer is dropped.
	a.endCritic(convID)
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
	ae := apperror.As(err)
	stopped := (ae.StatusCode() == 408 && !ae.IsUpstream()) ||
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
	_, f, err := a.lead(ctx, self)
	if err != nil {
		return nil, err
	}
	side, ok, err := a.sidekicks.Sidekick(ctx, self)
	if err != nil {
		return nil, err
	}
	if !ok || side.SidekickPrepared {
		return map[string]any{"stopped": false, "reason": "there is no sidekick yet", "runtime": sidekickRuntime(f)}, nil
	}
	target = side.ID
	return map[string]any{"stopped": a.turns.Cancel(side.ID), "sidekick": a.thread(ctx, self, side), "runtime": sidekickRuntime(f)}, nil
}

// StopSidekick is the owner's stop of a lead's sidekick — the same cancel
// sidekick_stop runs, addressed by the exact room the caller saw so a stale
// row cannot stop a replacement the index now names. A sidekick that is not
// the lead's current one answers not-found; an attached one with no live
// turn answers conflict. Queued handoffs stay: only the running turn ends.
func (a *App) StopSidekick(ctx context.Context, leadID, sidekickID string) error {
	if a.sidekicks == nil {
		return apperror.New(503, "fusions are unavailable in this build", nil)
	}
	side, ok, err := a.sidekicks.Sidekick(ctx, leadID)
	if err != nil {
		return err
	}
	if !ok || side.ID != sidekickID {
		return apperror.New(404, "the sidekick is no longer attached to this room", nil)
	}
	if !a.turns.Cancel(side.ID) {
		return apperror.New(409, "the sidekick is no longer working", nil)
	}
	return nil
}

// awaitReport parks the lead until its sidekick settles and answers the
// report: the final reply after the latest handoff. A brief handed to the
// queue lands a moment later than the call returns, and the room is idle in
// between, so settling counts only once the room holds more than before
// messages. window bounds one call unless unlimited lifts it: a windowed
// call releases "wait_window" when the window ends; the client may still
// end a call sooner, and the sidekick keeps working while
// the lead calls again. Both arrive as snapshots of the fusion's settings
// taken when the call started, so a settings edit while the wait runs moves
// only the next call. The wait also ends early, with
// status "running", for the things the lead must act on itself — new input
// reached the lead (the owner, a chat, another thread), the sidekick asks
// the owner for a permission it did not ask before, or the sidekick asks a
// question no wait has released on yet (waiting_on_question: the lead
// answers it with sidekick_answer or takes it to the owner). The input
// release names the newest arrival and how it reached the room, so the lead
// can tell a steer it already saw from a queued prompt it has not. A wait the
// caller abandons returns without touching the sidekick: TurnEnded decides
// whether the owner stopped it.
func (a *App) awaitReport(ctx context.Context, self, sideID string, before int, window time.Duration, unlimited bool) (map[string]any, error) {
	start := a.sidekicks.LastArrival(self).Seq
	windowStart := time.Now()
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
			// A question still untold outranks the settled report: a
			// non-blocking ask can land as the room goes idle, and the
			// lead must see it while it is still open.
			if q, ok := a.untoldQuestion(sideID); ok {
				return a.questionRelease(ctx, self, sideID, q)
			}
			return a.report(ctx, self, sideID, true)
		}
		if arrival := a.sidekicks.LastArrival(self); arrival.Seq > start {
			out, err := a.report(ctx, self, sideID, false)
			if out != nil {
				input, count := arrivalInput(arrival, start)
				clause := ""
				if arrival.Preview != "" {
					clause = ` ("` + arrival.Preview + `")`
				}
				if count > 1 {
					clause += fmt.Sprintf(" (%d inputs arrived; this is the latest.)", count)
				}
				out["released"] = "new_input"
				out["input"] = input
				if arrival.Via == "steer" {
					out["next"] = "New input from " + arrival.Source + " was steered into your running turn while you waited" + clause + " — it usually already shows in your turn. Answer it if you have not yet, then call sidekick_wait; or sidekick to redirect, sidekick_stop to stop."
				} else {
					out["next"] = "New input from " + arrival.Source + " is queued behind your turn" + clause + " — it starts once this turn ends. If it changes the work, redirect with sidekick or stop with sidekick_stop; otherwise call sidekick_wait."
				}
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
				out["next"] = "The sidekick waits on the owner's permission (" + r.Title() + ") in its own thread. Tell the owner plainly. You can end this turn; the sidekick stays paused until the owner answers."
				a.readSidekickCompletion(ctx, self, sideID, "permission:"+r.ID())
			}
			return out, err
		}
		if q, ok := a.untoldQuestion(sideID); ok {
			return a.questionRelease(ctx, self, sideID, q)
		}
		// The window is checked last so a release that lands on the same
		// tick still wins: the lead acts on it, not on the clock.
		if elapsed := time.Since(windowStart); !unlimited && elapsed >= window {
			out, err := a.report(ctx, self, sideID, false)
			if out != nil {
				waited := int(elapsed.Seconds())
				out["released"] = "wait_window"
				out["status"] = "running"
				out["waitedSeconds"] = waited
				out["windowSeconds"] = int(window.Seconds())
				if out["activity"] == "no_tool_calls_yet" {
					out["next"] = fmt.Sprintf("The sidekick is still working (waited %ds of this call). No tool calls have been observed yet; empty recentToolCalls means no observed tool activity, not a stall. You can end this turn and receive a completion, or call sidekick_wait to keep waiting. Do not restart the handoff or redo its work.", waited)
				} else {
					out["next"] = fmt.Sprintf("The sidekick is still working (waited %ds of this call). You can end this turn and receive a completion, or call sidekick_wait to keep waiting. Do not restart the handoff or redo its work.", waited)
				}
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

// arrivalInput is the input object a release carries for the newest arrival
// a wait saw: its source, how it reached the room, how many inputs arrived
// since the wait began, and its id and preview when it has them. The
// sidekick and critic releases answer the same shape.
func arrivalInput(arrival valueobject.InputArrival, since uint64) (input map[string]any, count uint64) {
	count = arrival.Seq - since
	input = map[string]any{"source": arrival.Source, "via": arrival.Via, "count": count}
	if arrival.InputID != "" {
		input["inputId"] = arrival.InputID
	}
	if arrival.Preview != "" {
		input["preview"] = arrival.Preview
	}
	return input, count
}

// questionRelease answers a wait with the sidekick's open question: the
// report so far plus the question's release fields. A form or URL request
// keeps its ACP projection exactly; a native question also carries the
// answer contract — answerType, the offered options, allowCustom, and
// blocking — so the lead can build the {selected, custom} content
// sidekick_answer validates, and its next text says so.
func (a *App) questionRelease(ctx context.Context, self, sideID string, q valueobject.Elicitation) (map[string]any, error) {
	out, err := a.report(ctx, self, sideID, false)
	if out != nil {
		view := map[string]any{"id": q.ID(), "mode": q.Mode(), "message": q.Message()}
		if len(q.Schema()) > 0 {
			view["schema"] = q.Schema()
		}
		if q.URL() != "" {
			view["url"] = q.URL()
		}
		if q.Mode() == "question" {
			view["answerType"] = q.AnswerType().String()
			options := make([]any, 0, len(q.Options()))
			for _, o := range q.Options() {
				opt := map[string]any{"id": o.ID(), "label": o.Label()}
				if o.Description() != "" {
					opt["description"] = o.Description()
				}
				options = append(options, opt)
			}
			view["options"] = options
			view["allowCustom"] = q.AllowCustom()
			view["blocking"] = q.Blocking()
		}
		if d := q.Deadline(); !d.IsZero() {
			view["expiresAt"] = d
		}
		out["released"] = "waiting_on_question"
		out["question"] = view
		var next string
		switch q.Mode() {
		case "question":
			next = "The sidekick asked a question: \"" + cut(q.Message(), 300) + "\". " +
				"Answer with sidekick_answer using question.id. For accept, content is {\"selected\":[\"option-id\"],\"custom\":\"text\"}: " +
				"use the selected option IDs and custom text as allowed by question.answerType and question.allowCustom. " +
				"If the answer needs the owner's decision, ask the owner first. "
		case "url":
			next = "The sidekick asked a question and waits for the answer: \"" + cut(q.Message(), 300) + "\". " +
				"It asks a person to open a page, which you cannot do: tell the owner to open it from the sidekick's thread, or decline it with sidekick_answer if the work does not need it. "
		default:
			next = "The sidekick asked a question and waits for the answer: \"" + cut(q.Message(), 300) + "\". " +
				"When the answer is yours to give — implementation, design inside the brief, a direction you set — answer it yourself with sidekick_answer (content must match question.schema). When it needs the owner's decision — scope, a product preference, anything outside your brief — ask the owner, then answer with sidekick_answer in their words, or let them answer it in the sidekick's thread. "
		}
		if q.Mode() == "question" {
			out["next"] = next + "A completion will report how the sidekick finishes. Call sidekick_wait only if you choose to wait."
		} else {
			out["next"] = next + "You can end your turn while the question is open."
		}
		// The release already told the lead this question: its parked
		// record must not wake the room for it again.
		a.readSidekickCompletion(ctx, self, sideID, "question:"+q.ID())
	}
	return out, err
}

// readSidekickCompletion acknowledges the exact occurrence delivered by a
// wait, even when the async publisher has yet to record it.
func (a *App) readSidekickCompletion(ctx context.Context, self, sideID, occurrence string) {
	if ctx.Err() == nil && a.completionRead != nil {
		a.completionRead(self, []dservice.Completion{{Source: "sidekick", ID: sideID, Occurrence: occurrence}})
	}
}

// untoldQuestion answers the first open request for input in the sidekick
// room that no wait has released on yet, and marks it told. It is its own
// step because it reads and prunes state shared by every wait of the lead
// under a.mu: a question told once does not end a later wait again, and a
// closed one leaves the set.
func (a *App) untoldQuestion(sideID string) (valueobject.Elicitation, bool) {
	open := a.rooms.PendingElicitations(sideID)
	a.mu.Lock()
	defer a.mu.Unlock()
	told := a.toldQuestions[sideID]
	keep := map[string]bool{}
	var found *valueobject.Elicitation
	for i, q := range open {
		if told[q.ID()] {
			keep[q.ID()] = true
			continue
		}
		if found == nil {
			found = &open[i]
			keep[q.ID()] = true
		}
	}
	if a.toldQuestions == nil {
		a.toldQuestions = map[string]map[string]bool{}
	}
	if len(keep) == 0 {
		delete(a.toldQuestions, sideID)
	} else {
		a.toldQuestions[sideID] = keep
	}
	if found == nil {
		return valueobject.Elicitation{}, false
	}
	return *found, true
}

// AnswerInput is a lead's answer to its sidekick's open question: the
// question id from a waiting_on_question release, accept with content
// matching its form, or decline or cancel.
type AnswerInput struct {
	ID      string          `json:"id"`
	Action  string          `json:"action"`
	Content json.RawMessage `json:"content,omitempty"`
}

// SidekickAnswer answers the sidekick's open question in the lead's name.
// Only requests for input are answerable here — a permission stays the
// owner's — and the answer is recorded as the lead's, so the sidekick's
// thread never shows a lead's decision as the owner's. When the owner
// answered first the call is 409.
func (a *App) SidekickAnswer(ctx context.Context, self string, in AnswerInput) (result map[string]any, err error) {
	target := ""
	defer func(start time.Time) { a.note(self, "sidekick_answer", target, start, err) }(time.Now())
	_, f, err := a.lead(ctx, self)
	if err != nil {
		return nil, err
	}
	side, ok, err := a.sidekicks.Sidekick(ctx, self)
	if err != nil {
		return nil, err
	}
	if !ok || side.SidekickPrepared {
		return nil, apperror.New(400, "there is no sidekick yet — the first sidekick call opens it", nil)
	}
	target = side.ID
	// A failed answer must not strand a question the lead already saw:
	// forget what waits have told so the next wait releases any still-open
	// one again — a missing id, content the question refuses, or the owner
	// answering first all land here. A question that really closed is not
	// pending, so re-telling is a no-op.
	retell := func() {
		a.mu.Lock()
		delete(a.toldQuestions, side.ID)
		a.mu.Unlock()
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		retell()
		return nil, apperror.New(400, "id is required: the question id from the waiting_on_question release", nil)
	}
	answer := valueobject.ElicitationAnswer{Action: in.Action, Content: in.Content, ResolvedBy: "lead"}
	if err := a.rooms.AnswerElicitation(side.ID, id, answer); err != nil {
		retell()
		return nil, err
	}
	// The lead gave this answer itself, so the question's parked record is
	// read: a turn that fails after this call must not tell the lead about it.
	a.readSidekickCompletion(ctx, self, side.ID, "question:"+id)
	return map[string]any{
		"answered": true, "id": id, "action": in.Action,
		"sidekick": a.thread(ctx, self, side), "runtime": sidekickRuntime(f),
		"next": "The sidekick continues with your answer. You can end this turn and receive a completion, or call sidekick_wait to keep waiting.",
	}, nil
}

// toolEntry is one sidekick tool call as the lead reads it: the machine tool
// name, what the call did, and how it ended — never its raw input or output.
type toolEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status"` // "pending" | "completed" | "failed"
}

// toolObservation pairs a call's id — needed to merge the stored history with
// the job layer's live record — with the entry the payload carries. The id
// itself never reaches the answer.
type toolObservation struct {
	id    string
	entry toolEntry
}

// mergeToolActivity folds stored history and the live record into one list:
// history is primary, a live entry with the same call id overwrites it in
// place with the newer status and metadata, and live-only calls append in
// observation order. The answer keeps at most the last 12.
func mergeToolActivity(history, live []toolObservation) []toolEntry {
	out := make([]toolEntry, 0, len(history)+len(live))
	at := make(map[string]int, len(history)+len(live))
	for _, h := range history {
		at[h.id] = len(out)
		out = append(out, h.entry)
	}
	for _, l := range live {
		if i, ok := at[l.id]; ok {
			out[i] = l.entry
			continue
		}
		at[l.id] = len(out)
		out = append(out, l.entry)
	}
	if len(out) > 12 {
		out = out[len(out)-12:]
	}
	return out
}

// toolStatus is the call's lifecycle word — the same vocabulary the HTTP
// history DTO uses, so a lead and the owner read one status set.
func toolStatus(c entity.ToolCall) string {
	switch {
	case !c.HasOutput():
		return "pending"
	case c.Failed():
		return "failed"
	}
	return "completed"
}

// report reads the sidekick's thread since its latest handoff: the report when
// done, else the activity so far. A report is the closing text of the
// sidekick's last reply that has any (entity.Message.Closing): the text after
// its last tool call, so the progress narration a turn writes before it never
// stands in for the report. reportSeq names that reply in the thread, for a
// read of the whole text when it is cut.
func (a *App) report(ctx context.Context, self, sideID string, done bool) (map[string]any, error) {
	var settled valueobject.TurnFact
	if done && a.completionRead != nil {
		settled = a.turns.LastFinishedTurn(sideID)
	}
	info, err := a.rooms.Info(ctx, sideID)
	if err != nil {
		return nil, err
	}
	start := max(info.MessageCount-entity.HandoffWindow, 0)
	hist, err := a.rooms.History(ctx, sideID, start, info.MessageCount)
	if err != nil {
		return nil, err
	}
	// The latest handoff is the last input someone wrote; everything after
	// it is the sidekick's work on it — the domain's one rule, shared with
	// the turn fact that names where the report landed.
	from := entity.HandoffStart(hist)
	final, reportID, reportSeq, tools := "", "", 0, []toolObservation{}
	for i := from; i < len(hist); i++ {
		m := hist[i]
		if m.Role() != enum.RoleAssistant {
			continue
		}
		for _, c := range m.ToolCalls() {
			tools = append(tools, toolObservation{id: c.ID(), entry: toolEntry{
				Name: c.Name(), Description: c.Activity(), Status: toolStatus(c),
			}})
		}
	}
	if idx, ok := entity.HandoffReport(hist); ok {
		final, reportID, reportSeq = hist[idx].Closing(), hist[idx].ID(), start+idx
	}
	out := map[string]any{"sidekick": a.thread(ctx, self, info)}
	if done {
		calls := make([]toolEntry, 0, len(tools))
		for _, t := range tools {
			calls = append(calls, t.entry)
		}
		if len(calls) > 12 {
			calls = calls[len(calls)-12:]
		}
		status := "completed"
		switch info.Terminal {
		case "failed":
			status = "failed"
		case "interrupted", "running":
			// running with the turn over: the process died under it.
			status = "stopped"
		}
		out["status"] = status
		out["toolCalls"] = calls
		if settled.SidekickTurnID != "" && settled.SidekickReportID == reportID {
			// An empty report ID on both sides covers a silent turn.
			defer a.readSidekickCompletion(ctx, self, sideID, "turn:"+settled.SidekickTurnID)
		}
		if final == "" {
			out["report"] = "The sidekick's turn ended without a written report (" + status + "). Read its thread for what it did, or send a new brief."
			return out, nil
		}
		out["report"] = cut(final, maxHandoffReport)
		out["reportSeq"] = reportSeq
		if utf8.RuneCountInString(final) > maxHandoffReport {
			out["reportCut"] = true
			out["next"] = fmt.Sprintf("The report was longer than %d characters; read it whole with the conversation read tool: conversationId %s, seq %d.", maxHandoffReport, sideID, reportSeq)
			// A cut report still owes the lead a complete copy: spill the
			// whole text beside the sidekick's other tool output and name
			// it, the way a clipped tool result names its spill file. A
			// spill failure keeps the seq-only answer.
			if a.outputs != nil {
				spill, err := a.outputs.Reserve(ctx, sideID, fmt.Sprintf("sidekick-report-%d", reportSeq))
				if err == nil {
					var werr error
					if w, err := spill.Open(); err != nil {
						werr = err
					} else {
						if _, err := w.Write([]byte(final)); err != nil {
							werr = err
						}
						if err := w.Close(); werr == nil {
							werr = err
						}
					}
					if werr == nil {
						path := spill.Reference()
						out["reportSpill"] = path
						out["report"] = cut(final, maxHandoffReport) + fmt.Sprintf("\n\n[report cut at %d characters — full report: %s (read it with read_file or grep it with exec)]", maxHandoffReport, path)
						out["next"] = fmt.Sprintf("The report was longer than %d characters; its full text is at %s — read it with read_file or grep it with exec. The whole reply is also in the sidekick's thread: conversationId %s, seq %d.", maxHandoffReport, path, sideID, reportSeq)
					}
				}
			}
		}
		return out, nil
	}
	out["status"] = "running"
	// The live record carries what the turn has called so far — an agent
	// runtime only persists its tool calls when the turn ends, so history
	// alone would show nothing while it works. History stays primary: a live
	// entry refreshes a stored call's status in place, and calls the runtime
	// has not persisted yet append after it.
	live := make([]toolObservation, 0, 12)
	for _, l := range a.rooms.LiveActivity(sideID) {
		live = append(live, toolObservation{id: l.ID, entry: toolEntry{
			Name: l.Name, Description: l.Description, Status: l.Status,
		}})
	}
	recent := mergeToolActivity(tools, live)
	out["recentToolCalls"] = recent
	out["activity"] = "tool_calls_observed"
	if len(recent) == 0 {
		out["activity"] = "no_tool_calls_yet"
	}
	if final != "" {
		out["latest"] = cut(final, 2000)
	}
	return out, nil
}
