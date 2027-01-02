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

// FusionRooms is what a lead's handoff reads of the rooms: the side room of
// each role its first handoff opened, the latest input a room accepted, so a
// wait can tell the owner's new message from one that was already there, the
// clear a room mode asks for before a brief lands, and the lead's running
// turn mailbox a wait attributes accepted steers to.
type FusionRooms interface {
	SideRoom(ctx context.Context, leadID string, role enum.RoomRole) (drepo.ConversationInfo, bool, error)
	LastArrival(convID string) valueobject.InputArrival
	// LastQueuedArrival is the room's newest queued input alone — a later
	// steer into a turn cannot overwrite it the way LastArrival can.
	LastQueuedArrival(convID string) valueobject.InputArrival
	Clear(ctx context.Context, convID string) error
	RoomBusy(convID string) bool
	// FusionSteering is the room's running turn input mailbox, or nil when
	// no steerable turn runs — the wait then keeps the room-level record.
	FusionSteering(convID string) *appjob.SteeringInput
}

// Limits of a handoff.
const (
	// maxHandoffReport bounds the report text one answer carries; the
	// side's whole reply stays in its own thread.
	maxHandoffReport = 16000
	// settleTicks is how many consecutive idle polls make a handoff done: a
	// queued brief and the turn it starts can leave the room idle for an
	// instant between them.
	settleTicks = 2
	// landingWait bounds how long a handoff with wait false returns while its
	// brief is still on the way into the side's room.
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

// sideWait is the wait window and progress rule one side wait runs with —
// waitWindow, snapshotted when the call starts like the sidekick's. A
// variable so a test can prove a window release without a minute.
var sideWait = waitWindow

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

// UseFusions lets a fusion's lead hand work to its sides. Without it the
// fusion tools answer that fusions are unavailable.
func (a *App) UseFusions(fusions drepo.Fusion, sides FusionRooms) {
	a.fusions, a.sides = fusions, sides
}

// RetainedSideLookup admits one exact detached room id for one lead,
// enforcing the room's own retention deadline. It answers the room
// projection or the same not-found an ordinary hidden room would give.
type RetainedSideLookup func(ctx context.Context, lead, id string) (drepo.ConversationInfo, error)

// UseRetainedSides wires the narrow retained-read exception. It is not
// a room source: only Read and explicit single-thread Export consult it
// after ordinary resolution fails.
func (a *App) UseRetainedSides(lookup RetainedSideLookup) {
	a.retainedSides = lookup
}

// HandoffInput is one brief from the lead. Wait false returns as soon as the
// brief is delivered. The lead can finish its turn and receive a completion;
// nil means wait. Checkpoint names what a critic reviews — plan or result —
// and only a role that takes one reads it.
type HandoffInput struct {
	Checkpoint string `json:"checkpoint,omitempty"`
	Message    string `json:"message"`
	Wait       *bool  `json:"wait,omitempty"`
}

// sideRuntime names one fusion side the way results carry it: the agent and
// its reported model, or the provider model and its effort.
func sideRuntime(side valueobject.FusionSide) string {
	b := side.Binding()
	if b.Kind() == enum.RuntimeAgent {
		s := "agent " + b.AgentID()
		if m := b.AgentModel(); m != "" {
			s += " · model " + m
		}
		return s
	}
	if b.Combo() != "" {
		return "model combo " + b.Combo()
	}
	s := "model " + b.ProviderID() + "/" + b.ModelID()
	if e := side.Effort(); !e.IsUnset() {
		s += " · effort " + e.String()
	}
	return s
}

// FusionHasCritic reports whether a room leads a fusion that has a
// critic: the fusion tool catalog hides the critic tools from every room
// without one. A room outside a fusion, a side room, and a fusion deleted
// or unreadable answer false.
func (a *App) FusionHasCritic(ctx context.Context, self string) (bool, error) {
	if a.fusions == nil || strings.TrimSpace(self) == "" {
		return false, nil
	}
	info, err := a.rooms.Info(ctx, self)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	if info.LedFusion() == "" {
		return false, nil
	}
	f, err := a.fusions.Get(ctx, info.LedFusion())
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	_, ok := f.Critic()
	return ok, nil
}

// lead checks that self leads a fusion and answers the fusion.
func (a *App) lead(ctx context.Context, self string) (drepo.ConversationInfo, *aggregate.Fusion, error) {
	if a.fusions == nil || a.sides == nil {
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

// ledSide answers the lead, its fusion, and the fusion's side of role. A room
// can outlive the side that opened it, so every call asks the fusion first.
func (a *App) ledSide(ctx context.Context, self string, role enum.RoomRole) (drepo.ConversationInfo, *aggregate.Fusion, valueobject.FusionSide, error) {
	info, f, err := a.lead(ctx, self)
	if err != nil {
		return info, nil, valueobject.FusionSide{}, err
	}
	side, ok := f.Side(role)
	if !ok {
		return info, nil, side, apperror.New(400, fmt.Sprintf("this fusion has no %s — the owner adds one in Settings → Fusions", role), nil)
	}
	return info, f, side, nil
}

// errNoSideTool refuses a call for a tool the role does not have. The MCP
// server routes real tool names only.
func errNoSideTool() error { return apperror.New(400, "unknown tool", nil) }

// HandOff hands a brief to the lead's persistent side of role. The first
// handoff opens the side room on the fusion's side for that role, in the
// lead's folders; later ones continue the same context; a brief sent while
// a folding side still works joins that work as an update — there is never
// a second room of a role. A side that takes one review at a time refuses
// a second brief while it works. It then waits for the report (see
// awaitReport); keepAlive says the caller's client keeps the call alive
// itself, which lifts the window when the fusion allows it.
func (a *App) HandOff(ctx context.Context, self string, role enum.RoomRole, in HandoffInput, keepAlive bool) (result map[string]any, err error) {
	tools := dservice.SideToolsOf(role)
	if tools.Handoff == "" {
		return nil, errNoSideTool()
	}
	target := ""
	defer func(start time.Time) { a.note(self, tools.Handoff, target, start, err) }(time.Now())
	brief := strings.TrimSpace(in.Message)
	if brief == "" {
		return nil, apperror.New(400, "message is required: the brief for the "+role.String(), nil)
	}
	// The wait cursor is captured before any blocking work below: a steer
	// the lead's turn already accepted — or accepts while the handoff
	// opens, queues, or waits — is newer than it and releases the wait.
	box, cursor := a.fusionWaitCursor(self)
	lead, f, fside, err := a.ledSide(ctx, self, role)
	if err != nil {
		return nil, err
	}
	var checkpoint enum.Checkpoint
	if role.TakesCheckpoint() {
		c, ok := enum.ParseCheckpoint(strings.TrimSpace(in.Checkpoint))
		if !ok {
			return nil, apperror.New(400, "checkpoint is required: plan or result", nil)
		}
		checkpoint = c
	}
	if fside.Binding().Kind() == enum.RuntimeAgent && !lead.Environment.RunsAgents() {
		return nil, apperror.New(409, fmt.Sprintf("the %s is an agent, and agents run on this computer only", role), nil)
	}
	// The check-and-open below is one critical section per lead and role. An
	// agent lead can issue parallel handoffs; without the lock both can
	// observe no room and open one each, and the index would name only the
	// first.
	var opening *sideOpening
	var pending *pendingBrief
	room, delivery, before, err := func() (drepo.ConversationInfo, string, int, error) {
		unlock := a.lockSide(self, role)
		defer unlock()
		// A folded brief queued on an admitted opening delivers before
		// this handoff's own: accepted order is delivery order, and both
		// paths drain the same queue under this lock — whichever caller
		// reaches it first delivers the older brief.
		if att := a.fusionOpening(self, role, f.ID()); att != nil {
			a.drainOpeningBriefs(att)
		}
		for {
			room, ok, err := a.sides.SideRoom(ctx, self, role)
			if err != nil {
				return room, "", 0, err
			}
			// before is the room's message count ahead of this brief: the
			// report is the work after it, so the wait does not end until the
			// brief landed.
			before := room.MessageCount
			if !ok {
				att, created, berr := a.beginOpening(lead, f, role, fside, brief, checkpoint)
				if berr != nil {
					return room, "", 0, berr
				}
				if created {
					opening = att
					return room, "", 0, nil
				}
				if !role.FoldsBriefs() {
					return room, "", 0, apperror.NewCoded(409, "busy",
						fmt.Sprintf("the %s is still opening — call %s for its answer, then ask again", role, tools.Wait), nil)
				}
				// A folding role's parallel handoff joins the opening
				// attempt's queue instead of refusing: the brief is
				// delivered through the ordinary update path once the
				// first brief is durably admitted, on the attempt's own
				// context — this call's end never loses it. When the
				// attempt resolved between the room read and the enqueue,
				// loop once more: the room now exists and the ordinary
				// cases below take the brief.
				if b := att.enqueueBrief(brief); b != nil {
					opening, pending = att, b
					return room, "", 0, nil
				}
				continue
			}
			switch {
			case room.SidePrepared:
				_, err := a.queueHandoff(ctx, lead, room, brief, enum.HandoffFirst, checkpoint, nil)
				if err == nil {
					if current, rerr := a.rooms.Info(ctx, room.ID); rerr == nil {
						room = current
					}
					if a.roomChanged != nil {
						a.roomChanged(lead.ID)
					}
				}
				return room, "opened", before, err
			case role.FoldsBriefs() && a.turns.Busy(room.ID):
				delivery, err := a.updateSide(ctx, lead, room, brief)
				return room, delivery, before, err
			case !role.FoldsBriefs() && a.sides.RoomBusy(room.ID):
				// The room's worker answers, not the live turn: a brief queued a
				// moment ago has no turn yet, and a clear now would wait behind
				// it and then remove its review.
				return room, "", before, apperror.NewCoded(409, "busy",
					fmt.Sprintf("the %s is still working — call %s for its answer, then ask again", role, tools.Wait), nil)
			default:
				if n := len(a.rooms.PendingApprovals(room.ID)); n > 0 {
					return room, "", before, apperror.New(409, fmt.Sprintf("the %s waits on a permission answer from the owner", role), nil)
				}
				if f.ClearsRoom(role) && room.MessageCount > 0 {
					last := a.turns.LastFinishedTurn(room.ID)
					if err := a.sides.Clear(ctx, room.ID); err != nil {
						return room, "", before, err
					}
					// The last handoff's completion points at messages that are
					// gone now, so the lead must not be woken for it.
					if last.HandoffTurnID != "" {
						a.readSideCompletion(ctx, self, role, room.ID, "turn:"+last.HandoffTurnID)
					}
					before, room.MessageCount = 0, 0
					if a.roomChanged != nil {
						a.roomChanged(room.ID)
					}
				}
				kind := enum.HandoffNext
				if room.MessageCount == 0 {
					kind = enum.HandoffFirst
				}
				_, err = a.queueHandoff(ctx, lead, room, brief, kind, checkpoint, nil)
				return room, "continued", before, err
			}
		}
	}()
	if err != nil {
		return nil, err
	}
	if pending != nil {
		// A folded handoff queued on the opening attempt resolves here:
		// its brief delivers through the ordinary update path once the
		// first brief is admitted — on the attempt's context, so this
		// call ending never loses it — and the call then reports the
		// delivery the path actually accepted. A steer still releases
		// with the opening contract; the queued brief is unaffected.
		target = opening.sideID
		info, pdelivery, pbefore, steered, perr := a.awaitOpeningBrief(ctx, opening, pending, box, cursor)
		if perr != nil {
			return nil, perr
		}
		if steered.Seq > 0 {
			return a.openingRelease(ctx, box, cursor, steered, opening, role)
		}
		room, delivery, before = info, pdelivery, pbefore
	} else if opening != nil {
		// The first handoff's attempt resolves here: admission continues
		// as an ordinary opened handoff, a real failure answers its
		// error, and a steer the lead's turn took releases the call with
		// the opening contract while the start keeps running.
		target = opening.sideID
		info, steered, oerr := a.awaitOpening(ctx, opening, box, cursor)
		if oerr != nil {
			return nil, oerr
		}
		if steered.Seq > 0 {
			return a.openingRelease(ctx, box, cursor, steered, opening, role)
		}
		room, delivery, before = info, "opened", 0
	}
	target = room.ID
	a.handedOff(self, role)
	// A brief cannot land while the side is parked on a question, so a
	// handoff re-tells any open one: the wait below releases on it at once
	// instead of sitting until the question expires.
	a.mu.Lock()
	delete(a.toldQuestions, room.ID)
	a.mu.Unlock()
	runtime := sideRuntime(fside)
	if in.Wait != nil && !*in.Wait {
		steered := a.awaitLanding(ctx, room.ID, before, box, cursor)
		if info, err := a.rooms.Info(ctx, room.ID); err == nil {
			room = info
		}
		if steered.Seq > 0 {
			// The lead's turn took input while the brief was landing:
			// release on it exactly as a parked wait would, keeping the
			// dispatch facts the nonblocking call already earned.
			out, err := a.report(ctx, self, role, room.ID, false)
			if out != nil {
				if cerr := ctx.Err(); cerr != nil {
					return nil, cerr
				}
				box.AcknowledgeFusionArrival(steered.Seq)
				newInputRelease(out, steered, cursor, tools)
				out["delivery"] = delivery
				out["runtime"] = runtime
				if checkpoint != "" {
					out["checkpoint"] = checkpoint.String()
				}
			}
			return out, err
		}
		out := map[string]any{
			"status": "running", "delivery": delivery, "runtime": runtime, role.String(): a.thread(ctx, self, room),
			"next": fmt.Sprintf("The %s keeps working. You can end this turn; this room receives a completion when it finishes or needs your attention. Call %s only if you choose to wait.", role, tools.Wait),
		}
		if checkpoint != "" {
			out["checkpoint"] = checkpoint.String()
		}
		return out, nil
	}
	window, unlimited := sideWait(f, keepAlive)
	out, err := a.awaitReportInput(ctx, self, role, room.ID, before, window, unlimited, box, cursor)
	if out != nil {
		out["delivery"] = delivery
		out["runtime"] = runtime
		if checkpoint != "" {
			out["checkpoint"] = checkpoint.String()
		}
	}
	return out, err
}

// sideLockKey is one lead's first-handoff lock for one side role.
type sideLockKey struct {
	lead string
	role enum.RoomRole
}

// lockSide takes the lead's first-handoff lock for the role. The map entry
// stays for the process lifetime; there is at most one per lead and role,
// same order as the worker map itself.
func (a *App) lockSide(leadID string, role enum.RoomRole) func() {
	key := sideLockKey{lead: leadID, role: role}
	a.mu.Lock()
	if a.sideLocks == nil {
		a.sideLocks = map[sideLockKey]*sync.Mutex{}
	}
	lock := a.sideLocks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		a.sideLocks[key] = lock
	}
	a.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// awaitLanding returns once the brief is in the side's hands: its turn
// runs, its queue holds it, or its room grew past before. The bound is for a
// room that never answers; the lead returns then, and the wait tool still
// waits for the report. A steer the lead's turn accepted — before the call
// or while it waited — ends the landing wait at once with that arrival, so
// a brief that never lands cannot hold the lead's newer input hostage.
func (a *App) awaitLanding(ctx context.Context, sideID string, before int, box *appjob.SteeringInput, cursor uint64) valueobject.InputArrival {
	bound := time.NewTimer(landingWait)
	defer bound.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if box != nil {
			if steered := box.FusionArrival(cursor); steered.Seq > 0 {
				return steered
			}
		}
		if a.turns.Busy(sideID) || (a.queue != nil && a.queue.QueueDepth(sideID) > 0) {
			return valueobject.InputArrival{}
		}
		if info, err := a.rooms.Info(ctx, sideID); err == nil && info.MessageCount > before {
			return valueobject.InputArrival{}
		}
		select {
		case <-ctx.Done():
			return valueobject.InputArrival{}
		case <-bound.C:
			return valueobject.InputArrival{}
		case <-tick.C:
		}
	}
}

// updateSide folds a brief into the side's running work. A turn that
// ended in between takes it as its next handoff instead.
func (a *App) updateSide(ctx context.Context, lead, room drepo.ConversationInfo, brief string) (string, error) {
	handoff := valueobject.NewHandoff(enum.HandoffUpdate, lead.ID, lead.Label, lead.Title)
	if a.steers != nil {
		taken, record, err := a.steers.SteerInput(ctx, room.ID, valueobject.UserInput{Text: brief, Handoff: &handoff, Origin: enum.TurnOriginConversation})
		if err != nil {
			return "", err
		}
		if taken {
			return "update", nil
		}
		return a.queueHandoff(ctx, lead, room, brief, enum.HandoffUpdate, "", record)
	}
	return a.queueHandoff(ctx, lead, room, brief, enum.HandoffUpdate, "", nil)
}

// queueHandoff starts the side's next turn on the brief through its
// queue, so it keeps arrival order behind anything already waiting there.
func (a *App) queueHandoff(ctx context.Context, lead, room drepo.ConversationInfo, brief string, kind enum.HandoffKind, checkpoint enum.Checkpoint, accepted *entity.Message) (string, error) {
	if a.queue == nil {
		return "", apperror.New(503, "thread delivery is unavailable in this build", nil)
	}
	handoff := valueobject.NewHandoff(kind, lead.ID, lead.Label, lead.Title)
	if checkpoint != "" {
		handoff = handoff.ForReview(checkpoint)
	}
	position, err := a.queue.Enqueue(ctx, room.ID, "", "", brief, nil, appjob.SendOptions{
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

// AwaitHandoff waits again for the report of the handoff the side is
// working on — after new input released an earlier wait — or returns the
// last one when it is idle. keepAlive as for HandOff.
func (a *App) AwaitHandoff(ctx context.Context, self string, role enum.RoomRole, keepAlive bool) (result map[string]any, err error) {
	tools := dservice.SideToolsOf(role)
	if tools.Wait == "" {
		return nil, errNoSideTool()
	}
	target := ""
	defer func(start time.Time) { a.note(self, tools.Wait, target, start, err) }(time.Now())
	// As in HandOff: the cursor is captured before the wait parks, so a
	// steer accepted into the lead's turn before this call still counts.
	box, cursor := a.fusionWaitCursor(self)
	_, f, fside, err := a.ledSide(ctx, self, role)
	if err != nil {
		return nil, err
	}
	room, ok, err := a.sides.SideRoom(ctx, self, role)
	if err != nil {
		return nil, err
	}
	if !ok {
		// A first handoff whose opening is still pending is not "no side
		// yet": the wait parks on the attempt — admission, another steer,
		// or its real failure — instead of erroring on a room that is on
		// its way.
		if att := a.fusionOpening(self, role, f.ID()); att != nil {
			target = att.sideID
			return a.awaitOpeningWait(ctx, self, role, att, f, fside, box, cursor, keepAlive)
		}
		return nil, apperror.New(400, fmt.Sprintf("there is no %s yet — the first %s call opens it", role, role), nil)
	}
	if room.SidePrepared {
		return nil, apperror.New(400, fmt.Sprintf("there is no %s yet — the first %s call opens it", role, role), nil)
	}
	target = room.ID
	a.handedOff(self, role)
	window, unlimited := sideWait(f, keepAlive)
	out, err := a.awaitReportInput(ctx, self, role, room.ID, 0, window, unlimited, box, cursor)
	if out != nil {
		out["runtime"] = sideRuntime(fside)
	}
	return out, err
}

// handedOff marks the lead's running turn as one that put work on its side
// of role, so TurnEnded can tell an owner's stop of that turn apart.
func (a *App) handedOff(lead string, role enum.RoomRole) {
	a.mu.Lock()
	if a.handoffTurns == nil {
		a.handoffTurns = map[string]map[enum.RoomRole]bool{}
	}
	if a.handoffTurns[lead] == nil {
		a.handoffTurns[lead] = map[enum.RoomRole]bool{}
	}
	a.handoffTurns[lead][role] = true
	a.mu.Unlock()
}

// TurnEnded hears a room's turn end. When the owner stopped a lead's turn
// that handed work to its sides, those sides stop too: the work was that
// turn's, and nobody is left to review it. Any other end — a report read, a
// wait released by new input — leaves the sides working. The stop is read
// here, from the turn's end, and never from a wait call being canceled: an
// agent's MCP client may drop a long call on its own clock, and that must
// not kill the work.
func (a *App) TurnEnded(convID string, err error) {
	a.mu.Lock()
	roles := a.handoffTurns[convID]
	delete(a.handoffTurns, convID)
	a.mu.Unlock()
	if len(roles) == 0 || a.sides == nil {
		return
	}
	// Only the owner's own stop takes the work down with the turn it belonged
	// to. A completed turn, a failure, a restart, and a caller that went away
	// all leave the side working.
	ae := apperror.As(err)
	stopped := (ae.StatusCode() == 408 && !ae.IsUpstream()) ||
		errors.Is(err, dservice.ErrInterruptedByUser) || errors.Is(err, context.Canceled)
	if !stopped || errors.Is(err, dservice.ErrServerRestarted) {
		return
	}
	for role := range roles {
		// A side still opening has no room to cancel: its attempt's own
		// context dies here, and the pending start ends with the turn
		// that asked for it.
		a.cancelOpening(convID, role)
		side, ok, serr := a.sides.SideRoom(a.ctx, convID, role)
		if serr != nil || !ok {
			continue
		}
		// The mark goes first: the side can settle before Cancel returns.
		a.mu.Lock()
		if a.stoppedWithLead == nil {
			a.stoppedWithLead = map[string]bool{}
		}
		a.stoppedWithLead[side.ID] = true
		a.mu.Unlock()
		if !a.turns.Cancel(side.ID) {
			a.mu.Lock()
			delete(a.stoppedWithLead, side.ID)
			a.mu.Unlock()
		}
	}
}

// StopHandoff stops the side's running work. Its context stays: the
// next handoff continues it.
func (a *App) StopHandoff(ctx context.Context, self string, role enum.RoomRole) (result map[string]any, err error) {
	tools := dservice.SideToolsOf(role)
	if tools.Stop == "" {
		return nil, errNoSideTool()
	}
	target := ""
	defer func(start time.Time) { a.note(self, tools.Stop, target, start, err) }(time.Now())
	_, _, fside, err := a.ledSide(ctx, self, role)
	if err != nil {
		return nil, err
	}
	room, ok, err := a.sides.SideRoom(ctx, self, role)
	if err != nil {
		return nil, err
	}
	if !ok || room.SidePrepared {
		return map[string]any{"stopped": false, "reason": fmt.Sprintf("there is no %s yet", role), "runtime": sideRuntime(fside)}, nil
	}
	target = room.ID
	return map[string]any{"stopped": a.turns.Cancel(room.ID), role.String(): a.thread(ctx, self, room), "runtime": sideRuntime(fside)}, nil
}

// StopSide is the owner's stop of a lead's side room — the same cancel
// the side's stop path runs, addressed by the exact room the caller saw
// so a stale row cannot stop a replacement the index now names. A room
// that is not the lead's current side of its role answers not-found; an
// attached one with no live turn answers conflict. Queued handoffs stay:
// only the running turn ends.
func (a *App) StopSide(ctx context.Context, leadID, sideID string) error {
	if a.sides == nil {
		return apperror.New(503, "fusions are unavailable in this build", nil)
	}
	for _, role := range enum.SideRoles() {
		side, ok, err := a.sides.SideRoom(ctx, leadID, role)
		if err != nil {
			return err
		}
		if !ok || side.ID != sideID {
			continue
		}
		if !a.turns.Cancel(side.ID) {
			return apperror.New(409, "the "+role.String()+" is no longer working", nil)
		}
		return nil
	}
	return apperror.New(404, "the side room is no longer attached to this room", nil)
}

// fusionWaitCursor resolves the lead room's running turn mailbox and the
// arrival cursor this call captured before any blocking work: every wait
// already parked when an input lands sees it as newer than its own
// capture, and a wait started later begins past what earlier waits
// released. A nil box keeps the room-level arrival record as the only
// source — the legacy path for a room with no steerable turn.
func (a *App) fusionWaitCursor(self string) (*appjob.SteeringInput, uint64) {
	if a.sides == nil {
		return nil, 0
	}
	box := a.sides.FusionSteering(self)
	if box == nil {
		return nil, 0
	}
	return box, box.FusionCursor()
}

// awaitReport parks the lead until its side settles and answers the
// report: the final reply after the latest handoff. A brief handed to the
// queue lands a moment later than the call returns, and the room is idle in
// between, so settling counts only once the room holds more than before
// messages. window bounds one call unless unlimited lifts it: a windowed
// call releases "wait_window" when the window ends; the client may still
// end a call sooner, and the side keeps working while
// the lead calls again. Both arrive as snapshots of the fusion's settings
// taken when the call started, so a settings edit while the wait runs moves
// only the next call. The wait also ends early, with
// status "running", for the things the lead must act on itself — new input
// reached the lead (the owner, a chat, another thread), the side asks
// the owner for a permission it did not ask before, or the side asks a
// question no wait has released on yet (waiting_on_question: the lead
// answers it with the role's answer tool when it has one, or takes it to
// the owner). The input
// release names the newest arrival and how it reached the room, so the lead
// can tell a steer it already saw from a queued prompt it has not. A wait the
// caller abandons returns without touching the side: TurnEnded decides
// whether the owner stopped it.
func (a *App) awaitReport(ctx context.Context, self string, role enum.RoomRole, sideID string, before int, window time.Duration, unlimited bool) (map[string]any, error) {
	return a.awaitReportInput(ctx, self, role, sideID, before, window, unlimited, nil, 0)
}

// awaitReportInput is awaitReport with the lead turn's mailbox and the
// cursor its caller captured at entry: a steer that turn accepted —
// before or during the wait — releases it once, attributed to that turn
// alone, and a failed report leaves it for the next wait.
func (a *App) awaitReportInput(ctx context.Context, self string, role enum.RoomRole, sideID string, before int, window time.Duration, unlimited bool, box *appjob.SteeringInput, cursor uint64) (map[string]any, error) {
	tools := dservice.SideToolsOf(role)
	start := a.sides.LastArrival(self).Seq
	queuedStart := a.sides.LastQueuedArrival(self).Seq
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
				return a.questionRelease(ctx, self, role, sideID, q)
			}
			return a.report(ctx, self, role, sideID, true)
		}
		// The room's latest accepted input still speaks for queued prompts
		// — and for everything when no turn mailbox exists. With the
		// mailbox in hand a room-level steer is only its echo: the turn's
		// own cursor, captured before this call parked, decides which
		// accepted steers are still unreported, so a steer aimed at a
		// queued sibling turn never releases this wait. The queue keeps
		// its own snapshot so that same steer cannot hide a queued prompt
		// either.
		arrival := a.sides.LastArrival(self)
		since, ack := start, uint64(0)
		if box != nil {
			arrival = a.sides.LastQueuedArrival(self)
			since = queuedStart
			if arrival.Seq <= queuedStart {
				if steered := box.FusionArrival(cursor); steered.Seq > 0 {
					arrival, since, ack = steered, cursor, steered.Seq
				}
			}
		}
		if arrival.Seq > since {
			out, err := a.report(ctx, self, role, sideID, false)
			if out != nil {
				if ack > 0 {
					// A wait the caller already abandoned must not
					// consume the input: leave it unacknowledged so a
					// later wait still finds it.
					if cerr := ctx.Err(); cerr != nil {
						return nil, cerr
					}
					box.AcknowledgeFusionArrival(ack)
				}
				newInputRelease(out, arrival, since, tools)
			}
			return out, err
		}
		for _, r := range a.rooms.PendingApprovals(sideID) {
			if asked[r.ID()] {
				continue
			}
			out, err := a.report(ctx, self, role, sideID, false)
			if out != nil {
				out["released"] = "waiting_on_owner"
				out["next"] = fmt.Sprintf("The %s waits on the owner's permission (%s) in its own thread. Tell the owner plainly. You can end this turn; the %s stays paused until the owner answers.", role, r.Title(), role)
				a.readSideCompletion(ctx, self, role, sideID, "permission:"+r.ID())
			}
			return out, err
		}
		if q, ok := a.untoldQuestion(sideID); ok {
			return a.questionRelease(ctx, self, role, sideID, q)
		}
		// The window is checked last so a release that lands on the same
		// tick still wins: the lead acts on it, not on the clock.
		if elapsed := time.Since(windowStart); !unlimited && elapsed >= window {
			out, err := a.report(ctx, self, role, sideID, false)
			if out != nil {
				waited := int(elapsed.Seconds())
				out["released"] = "wait_window"
				out["status"] = "running"
				out["waitedSeconds"] = waited
				out["windowSeconds"] = int(window.Seconds())
				if out["activity"] == "no_tool_calls_yet" {
					out["next"] = fmt.Sprintf("The %s is still working (waited %ds of this call). No tool calls have been observed yet; empty recentToolCalls means no observed tool activity, not a stall. You can end this turn and receive a completion, or call %s to keep waiting. Do not restart the handoff or redo its work.", role, waited, tools.Wait)
				} else {
					out["next"] = fmt.Sprintf("The %s is still working (waited %ds of this call). You can end this turn and receive a completion, or call %s to keep waiting. Do not restart the handoff or redo its work.", role, waited, tools.Wait)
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

// newInputRelease fills a wait's report with the new_input release for the
// newest arrival it saw: the input object — source, via, count since the
// wait's baseline, id and preview — and the next text that says how the
// input reached the room. Shared by the parked wait and the nonblocking
// handoff's landing wait so both name a steer the same way.
func newInputRelease(out map[string]any, arrival valueobject.InputArrival, since uint64, tools dservice.SideTools) {
	input, count := arrivalInput(arrival, since)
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
		tail := "."
		if tools.Stop != "" {
			tail = "; or " + tools.Handoff + " to redirect, " + tools.Stop + " to stop."
		}
		out["next"] = "New input from " + arrival.Source + " was steered into your running turn before or while you waited" + clause + " — it usually already shows in your turn. Answer it if you have not yet, then call " + tools.Wait + tail
	} else {
		tail := "Call " + tools.Wait + " to keep waiting."
		if tools.Stop != "" {
			tail = "If it changes the work, redirect with " + tools.Handoff + " or stop with " + tools.Stop + "; otherwise call " + tools.Wait + "."
		}
		out["next"] = "New input from " + arrival.Source + " is queued behind your turn" + clause + " — it starts once this turn ends. " + tail
	}
}

// arrivalInput is the input object a release carries for the newest arrival
// a wait saw: its source, how it reached the room, how many inputs arrived
// since the wait began, and its id and preview when it has them.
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

// questionRelease answers a wait with the side's open question: the
// report so far plus the question's release fields. A form or URL request
// keeps its ACP projection exactly; a native question also carries the
// answer contract — answerType, the offered options, allowCustom, and
// blocking — so the lead can build the content the answer tool validates,
// and its next text says so. A role with no answer tool gets the
// tell-the-owner text instead.
func (a *App) questionRelease(ctx context.Context, self string, role enum.RoomRole, sideID string, q valueobject.Elicitation) (map[string]any, error) {
	tools := dservice.SideToolsOf(role)
	out, err := a.report(ctx, self, role, sideID, false)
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
		switch {
		case tools.Answer == "":
			next = fmt.Sprintf("The %s asked a question: \"%s\". You cannot answer it from here: tell the owner, who can answer it in the %s's thread. Without an answer it expires, and the %s goes on. You can end your turn while the question is open.", role, cut(q.Message(), 300), role, role)
		case q.Mode() == "question":
			next = "The " + role.String() + " asked a question: \"" + cut(q.Message(), 300) + "\". " +
				"Answer with " + tools.Answer + " using question.id. For accept, content is {\"selected\":[\"option-id\"],\"custom\":\"text\"}: " +
				"use the selected option IDs and custom text as allowed by question.answerType and question.allowCustom. " +
				"If the answer needs the owner's decision, ask the owner first, or let them answer in the " + role.String() + "'s thread. "
		case q.Mode() == "url":
			next = "The " + role.String() + " asked a question and waits for the answer: \"" + cut(q.Message(), 300) + "\". " +
				"It asks a person to open a page, which you cannot do: tell the owner to open it from the " + role.String() + "'s thread, or decline it with " + tools.Answer + " if the work does not need it. "
		default:
			next = "The " + role.String() + " asked a question and waits for the answer: \"" + cut(q.Message(), 300) + "\". " +
				"When the answer is yours to give — implementation, design inside the brief, a direction you set — answer it yourself with " + tools.Answer + " (content must match question.schema). When it needs the owner's decision — scope, a product preference, anything outside your brief — ask the owner, then answer with " + tools.Answer + " in their words, or let them answer it in the " + role.String() + "'s thread. "
		}
		if q.Mode() == "question" && tools.Answer != "" {
			out["next"] = next + "A completion will report how the " + role.String() + " finishes. Call " + tools.Wait + " only if you choose to wait."
		} else {
			out["next"] = next + "You can end your turn while the question is open."
		}
		// The release already told the lead this question: its parked
		// record must not wake the room for it again.
		a.readSideCompletion(ctx, self, role, sideID, "question:"+q.ID())
	}
	return out, err
}

// readSideCompletion acknowledges the exact occurrence delivered by a
// wait, even when the async publisher has yet to record it.
func (a *App) readSideCompletion(ctx context.Context, self string, role enum.RoomRole, sideID, occurrence string) {
	if ctx.Err() == nil && a.completionRead != nil {
		a.completionRead(self, []dservice.Completion{{Source: role.String(), ID: sideID, Occurrence: occurrence}})
	}
}

// untoldQuestion answers the first open request for input in the side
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

// AnswerInput is a lead's answer to its side's open question: the
// question id from a waiting_on_question release, accept with content
// matching its form, or decline or cancel.
type AnswerInput struct {
	ID      string          `json:"id"`
	Action  string          `json:"action"`
	Content json.RawMessage `json:"content,omitempty"`
}

// AnswerSide answers the side's open question in the lead's name.
// Only requests for input are answerable here — a permission stays the
// owner's — and the answer is recorded as the lead's, so the side's
// thread never shows a lead's decision as the owner's. When the owner
// answered first the call is 409. A role with no answer tool answers
// unknown tool.
func (a *App) AnswerSide(ctx context.Context, self string, role enum.RoomRole, in AnswerInput) (result map[string]any, err error) {
	tools := dservice.SideToolsOf(role)
	if tools.Answer == "" {
		return nil, errNoSideTool()
	}
	target := ""
	defer func(start time.Time) { a.note(self, tools.Answer, target, start, err) }(time.Now())
	_, _, fside, err := a.ledSide(ctx, self, role)
	if err != nil {
		return nil, err
	}
	room, ok, err := a.sides.SideRoom(ctx, self, role)
	if err != nil {
		return nil, err
	}
	if !ok || room.SidePrepared {
		return nil, apperror.New(400, fmt.Sprintf("there is no %s yet — the first %s call opens it", role, role), nil)
	}
	target = room.ID
	// A failed answer must not strand a question the lead already saw:
	// forget what waits have told so the next wait releases any still-open
	// one again — a missing id, content the question refuses, or the owner
	// answering first all land here. A question that really closed is not
	// pending, so re-telling is a no-op.
	retell := func() {
		a.mu.Lock()
		delete(a.toldQuestions, room.ID)
		a.mu.Unlock()
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		retell()
		return nil, apperror.New(400, "id is required: the question id from the waiting_on_question release", nil)
	}
	answer := valueobject.ElicitationAnswer{Action: in.Action, Content: in.Content, ResolvedBy: "lead"}
	if err := a.rooms.AnswerElicitation(room.ID, id, answer); err != nil {
		retell()
		return nil, err
	}
	// The lead gave this answer itself, so the question's parked record is
	// read: a turn that fails after this call must not tell the lead about it.
	a.readSideCompletion(ctx, self, role, room.ID, "question:"+id)
	return map[string]any{
		"answered": true, "id": id, "action": in.Action,
		role.String(): a.thread(ctx, self, room), "runtime": sideRuntime(fside),
		"next": fmt.Sprintf("The %s continues with your answer. You can end this turn and receive a completion, or call %s to keep waiting.", role, tools.Wait),
	}, nil
}

// toolEntry is one side tool call as the lead reads it: the machine tool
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

// report reads the side's thread since its latest handoff: the report when
// done, else the activity so far. A report is the closing text of the
// side's last reply that has any (entity.Message.Closing): the text after
// its last tool call, so the progress narration a turn writes before it never
// stands in for the report. reportSeq names that reply in the thread, for a
// read of the whole text when it is cut.
func (a *App) report(ctx context.Context, self string, role enum.RoomRole, sideID string, done bool) (map[string]any, error) {
	tools := dservice.SideToolsOf(role)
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
	// it is the side's work on it — the domain's one rule, shared with
	// the turn fact that names where the report landed.
	from := entity.HandoffStart(hist)
	final, reportID, reportSeq, observed := "", "", 0, []toolObservation{}
	for i := from; i < len(hist); i++ {
		m := hist[i]
		if m.Role() != enum.RoleAssistant {
			continue
		}
		for _, c := range m.ToolCalls() {
			observed = append(observed, toolObservation{id: c.ID(), entry: toolEntry{
				Name: c.Name(), Description: c.Activity(), Status: toolStatus(c),
			}})
		}
	}
	if idx, ok := entity.HandoffReport(hist); ok {
		final, reportID, reportSeq = hist[idx].Closing(), hist[idx].ID(), start+idx
	}
	out := map[string]any{role.String(): a.thread(ctx, self, info)}
	// The checkpoint the latest input's handoff record carries — a critic's
	// review names what it judged; a sidekick's brief never has one.
	if from > 0 {
		if h := hist[from-1].Handoff(); h.Checkpoint != "" {
			out["checkpoint"] = h.Checkpoint.String()
		}
	}
	if done {
		status := "completed"
		switch info.Terminal {
		case "failed":
			status = "failed"
		case "interrupted", "running":
			// running with the turn over: the process died under it.
			status = "stopped"
		}
		out["status"] = status
		// The tool trail answers for work still unresolved: a completed
		// handoff reports its closing text alone, key and all.
		if status != "completed" {
			calls := make([]toolEntry, 0, len(observed))
			for _, t := range observed {
				calls = append(calls, t.entry)
			}
			if len(calls) > 12 {
				calls = calls[len(calls)-12:]
			}
			out["toolCalls"] = calls
		}
		if settled.HandoffTurnID != "" && settled.HandoffReportID == reportID {
			// An empty report ID on both sides covers a silent turn.
			defer a.readSideCompletion(ctx, self, role, sideID, "turn:"+settled.HandoffTurnID)
		}
		if status == "failed" && info.Failure != nil {
			out["error"] = info.Failure.Message
		}
		if status != "completed" && tools.Missed != "" {
			out["next"] = tools.Missed
		}
		if final == "" {
			out[tools.Result] = fmt.Sprintf("The %s's turn ended without a written %s (%s). Read its thread for what it did, or send a new brief.", role, tools.Result, status)
			return out, nil
		}
		out[tools.Result] = cut(final, maxHandoffReport)
		out["reportSeq"] = reportSeq
		if utf8.RuneCountInString(final) > maxHandoffReport {
			out["reportCut"] = true
			next := fmt.Sprintf("The %s was longer than %d characters; read it whole with the conversation read tool: conversationId %s, seq %d.", tools.Result, maxHandoffReport, sideID, reportSeq)
			// A cut report still owes the lead a complete copy: spill the
			// whole text beside the side's other tool output and name
			// it, the way a clipped tool result names its spill file. A
			// spill failure keeps the seq-only answer.
			if a.outputs != nil {
				spill, err := a.outputs.Reserve(ctx, sideID, fmt.Sprintf("%s-report-%d", role, reportSeq))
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
						out[tools.Result] = cut(final, maxHandoffReport) + fmt.Sprintf("\n\n[%s cut at %d characters — full report: %s (read it with read_file or grep it with exec)]", tools.Result, maxHandoffReport, path)
						next = fmt.Sprintf("The %s was longer than %d characters; its full text is at %s — read it with read_file or grep it with exec. The whole reply is also in the %s's thread: conversationId %s, seq %d.", tools.Result, maxHandoffReport, path, role, sideID, reportSeq)
					}
				}
			}
			// What the lead does about lost work outranks how to read the rest.
			if out["next"] == nil {
				out["next"] = next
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
	recent := mergeToolActivity(observed, live)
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
