package appcontrol

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// openingOccurrence names the one completion a failed opening reports:
// stable per attempt because the side room id is generated once, before
// the turn starts, and unique because no two attempts share it.
func openingOccurrence(sideID string) string { return "opening:" + sideID }

// pendingBrief is one folded brief a second handoff left on the attempt:
// it is delivered through the ordinary updateSide/queueHandoff path once
// the first brief is durably admitted, on the attempt's context — so a
// canceled or timed-out tool call never loses it. done answers exactly
// once, with the delivery the existing path actually accepted or the
// failure that stopped it.
type pendingBrief struct {
	seq   uint64
	brief string
	done  chan briefDelivery
}

// occurrence names this brief's delivery-failure completion: stable per
// attempt and unique per queued brief.
func (b *pendingBrief) occurrence(sideID string) string {
	return fmt.Sprintf("delivery:%s:%d", sideID, b.seq)
}

// briefDelivery is what the delivery path answered for one pending brief:
// the delivery it accepted, the room's message count ahead of the brief —
// read before the dispatch, the same "before" the synchronous path takes —
// and the failure that stopped it.
type briefDelivery struct {
	delivery string
	before   int
	err      error
}

// sideOpening is the single first-side opening attempt of one lead and
// role: the side room id is generated before the turn starts, the turn
// runs on the attempt's own context — application lifetime plus a cancel
// the owner's stop of the lead pulls — and the state moves pending →
// admitted or pending → failed exactly once. A timed-out or canceled tool
// call leaves the attempt running; only admission evidence, a real
// terminal failure, or the owner's stop ends it. briefs is the FIFO of
// folded handoffs waiting for that admission.
type sideOpening struct {
	lead     string
	role     enum.RoomRole
	fusionID string
	sideID   string
	ctx      context.Context
	cancel   context.CancelFunc
	done     <-chan error

	mu       sync.Mutex
	admitted bool
	failed   bool
	failure  error
	briefSeq uint64
	briefs   []*pendingBrief
}

// pending reports whether the attempt still waits on admission.
func (o *sideOpening) pending() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return !o.admitted && !o.failed
}

// fail records the terminal error once; later writers keep the first.
func (o *sideOpening) fail(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.failed {
		o.failed = true
		o.failure = err
	}
}

// fusionOpening answers the lead's recorded attempt for the role when it
// belongs to the fusion the call resolved — a pending opening of a fusion
// the lead no longer leads must not answer for the new one.
func (a *App) fusionOpening(lead string, role enum.RoomRole, fusionID string) *sideOpening {
	a.mu.Lock()
	defer a.mu.Unlock()
	att := a.openings[sideLockKey{lead: lead, role: role}]
	if att == nil || att.fusionID != fusionID {
		return nil
	}
	return att
}

// beginOpening registers the one opening attempt of the lead's role and
// starts its first turn. It runs inside the side lock, which covers the
// lookup and the registration only — the wait for admission happens after
// the lock is released. created is false when a pending attempt of the
// same fusion already exists: the caller answers busy and nothing new
// starts. An attempt of another fusion, or a terminal one, is retired and
// replaced; a live admitted side never reaches here because SideRoom
// answers it first.
func (a *App) beginOpening(lead drepo.ConversationInfo, f *aggregate.Fusion, role enum.RoomRole, fside valueobject.FusionSide, brief string, checkpoint enum.Checkpoint) (att *sideOpening, created bool, err error) {
	key := sideLockKey{lead: lead.ID, role: role}
	a.mu.Lock()
	if a.openings == nil {
		a.openings = map[sideLockKey]*sideOpening{}
	}
	old := a.openings[key]
	a.mu.Unlock()
	if old != nil {
		old.mu.Lock()
		live := !old.admitted && !old.failed
		foreign := old.fusionID != f.ID()
		old.mu.Unlock()
		if live && !foreign {
			return old, false, nil
		}
		if live {
			// A pending opening of a fusion the lead no longer leads is
			// orphaned: cancel it silently and open under the new one.
			old.cancel()
		}
		a.mu.Lock()
		if a.openings[key] == old {
			delete(a.openings, key)
		}
		a.mu.Unlock()
	}

	title := lead.Title
	if title == "" {
		title = f.Name()
	}
	first := valueobject.NewHandoff(enum.HandoffFirst, lead.ID, lead.Label, lead.Title)
	if checkpoint != "" {
		first = first.ForReview(checkpoint)
	}
	opts := appjob.SendOptions{
		Title:               role.TitlePrefix() + title,
		LabelBase:           valueobject.RoleLabelSuffix(lead.Label, role.String()),
		Origin:              valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Handoff:             &first,
		Marks:               valueobject.SideMarks(role, lead.ID),
		Project:             lead.ProjectID,
		Workspace:           lead.Workspace,
		Environment:         lead.Environment,
		EnvironmentTargetID: lead.EnvironmentTargetID,
	}
	provider, model := "", ""
	// The first turn starts on this binding and every later turn takes the
	// side's current one.
	b := fside.Binding()
	if b.Kind() == enum.RuntimeAgent {
		opts.Agent, model = b.AgentID(), b.AgentModel()
	} else {
		provider, model = b.ProviderID(), b.ModelID()
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithCancel(a.ctx)
	done := make(chan error, 1)
	att = &sideOpening{
		lead: lead.ID, role: role, fusionID: f.ID(), sideID: conv.ID(),
		ctx: ctx, cancel: cancel, done: done,
	}
	go func() {
		_, _, err := a.turns.Run(ctx, conv.ID(), provider, model, brief, nil, opts, nil)
		if err != nil {
			a.log.Info("side opening turn ended with an error", "conversation", conv.ID(), "error", err)
		}
		done <- err
	}()
	a.mu.Lock()
	a.openings[key] = att
	a.mu.Unlock()
	go a.watchOpening(att)
	go a.deliverOpening(att)
	// The lead's running turn put work on this side before the room
	// exists: TurnEnded reads the mark to tell an owner's stop of that
	// turn apart, and a pending opening is canceled with it.
	a.handedOff(lead.ID, role)
	if a.roomChanged != nil {
		a.roomChanged(lead.ID)
	}
	return att, true, nil
}

// watchOpening follows the attempt's turn to its end. A turn that ends
// before the brief's admission evidence lands is a real startup failure:
// the attempt fails and the lead's completion sink hears it once, unless
// the attempt's own cancel — the owner's stop of the lead, or a fusion
// change — ended it, which reports nothing. An admitted attempt resolves
// quietly: the side's ordinary settlement owns every finish from there.
func (a *App) watchOpening(att *sideOpening) {
	err := <-att.done
	if a.openingAdmitted(att) {
		a.resolveOpening(att)
		if a.roomChanged != nil {
			a.roomChanged(att.lead)
		}
		return
	}
	canceled := att.ctx.Err() != nil
	att.mu.Lock()
	if !att.failed {
		att.failed = true
		if err == nil {
			err = apperror.New(500, "the first turn ended without admitting a room", nil)
		}
		att.failure = err
	}
	att.mu.Unlock()
	// Briefs queued behind the first one never reached the side: answer
	// their callers with the same failure instead of leaving them parked.
	a.failOpeningBriefs(att)
	if canceled {
		return
	}
	if a.sideSink == nil {
		return
	}
	att.mu.Lock()
	failure := att.failure
	att.mu.Unlock()
	a.sideSink(att.lead, dservice.Completion{
		Source:     att.role.String(),
		ID:         att.sideID,
		Occurrence: openingOccurrence(att.sideID),
		Status:     "failed",
		Detail:     apperror.As(failure).Error(),
	})
	if a.roomChanged != nil {
		a.roomChanged(att.lead)
	}
}

// openingAdmitted answers whether the attempt's exact first brief is
// durably in the side room: the room record exists and its history holds
// a user line carrying this lead's first-handoff record. Busy flags and
// room metadata alone are not admission — a room saved before its brief
// lands is still opening.
func (a *App) openingAdmitted(att *sideOpening) bool {
	att.mu.Lock()
	if att.admitted {
		att.mu.Unlock()
		return true
	}
	att.mu.Unlock()
	if _, err := a.rooms.Info(att.ctx, att.sideID); err != nil {
		return false
	}
	msgs, err := a.rooms.History(att.ctx, att.sideID, 0, int(^uint(0)>>1))
	if err != nil {
		return false
	}
	for _, m := range msgs {
		if m.Role() != enum.RoleUser {
			continue
		}
		h := m.Handoff()
		if h.Set() && h.Kind == enum.HandoffFirst && h.ID == att.lead {
			att.mu.Lock()
			att.admitted = true
			att.mu.Unlock()
			return true
		}
	}
	return false
}

// resolveOpening drops a terminal attempt from the map so the next
// handoff of the role starts fresh — but only once its folded-brief
// queue is empty: an admitted attempt still holding briefs stays
// registered so the next handoff's drain can deliver them in order.
// Pending attempts stay too: they are the answer a second handoff's
// busy and a wait's park read.
func (a *App) resolveOpening(att *sideOpening) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := sideLockKey{lead: att.lead, role: att.role}
	if a.openings[key] != att {
		return
	}
	att.mu.Lock()
	done := (att.admitted || att.failed) && len(att.briefs) == 0
	att.mu.Unlock()
	if done {
		delete(a.openings, key)
	}
}

// cancelOpening ends a pending attempt for the owner-stop path: the
// attempt's context dies so its turn ends, and the state fails so a
// parked call answers instead of waiting on a dead start. An admitted or
// already-failed attempt is left alone — the side's own settlement owns
// it from there.
func (a *App) cancelOpening(lead string, role enum.RoomRole) {
	a.mu.Lock()
	att := a.openings[sideLockKey{lead: lead, role: role}]
	a.mu.Unlock()
	if att == nil || !att.pending() {
		return
	}
	// Record the failure before the cancel lands: the delivery driver can
	// observe either signal first and must always find an honest error.
	att.fail(apperror.New(408, "the side opening was canceled", context.Canceled))
	att.cancel()
}

// enqueueBrief leaves a folded handoff's brief on the attempt while it is
// still pending, in arrival order. It answers nil when the attempt has
// already resolved — the caller then re-reads the room and takes the
// ordinary path, so a brief is never both queued here and dispatched
// there.
func (o *sideOpening) enqueueBrief(brief string) *pendingBrief {
	o.mu.Lock()
	defer o.mu.Unlock()
	// pending() would re-take this mutex; the fields answer directly.
	if o.admitted || o.failed {
		return nil
	}
	o.briefSeq++
	b := &pendingBrief{seq: o.briefSeq, brief: brief, done: make(chan briefDelivery, 1)}
	o.briefs = append(o.briefs, b)
	return b
}

// failOpeningBriefs answers every brief still queued with the attempt's
// terminal failure, so a parked handoff call never waits on a dead
// delivery. Briefs already delivered keep their own answer.
func (a *App) failOpeningBriefs(att *sideOpening) {
	att.mu.Lock()
	briefs := att.briefs
	att.briefs = nil
	failure := att.failure
	if failure == nil {
		// The attempt's context can die a moment before its failure is
		// recorded; the cancel reason is still the honest answer.
		failure = att.ctx.Err()
		if failure == nil {
			failure = errors.New("the side opening ended")
		}
	}
	att.mu.Unlock()
	for _, b := range briefs {
		b.done <- briefDelivery{err: failure}
	}
}

// deliverOpening is the attempt's delivery driver: it waits for the
// first brief's admission evidence on the attempt's own context, then
// drains the queued folded briefs under the same side lock every
// ordinary handoff of the lead and role holds — so a later brief can
// never overtake one accepted before it, whichever goroutine reaches
// the lock first. The attempt's context — never a tool call's — carries
// the work, so a canceled call loses nothing and an owner's stop ends
// every pending delivery. A delivery the path refuses is reported to
// the lead's completion sink once; a live caller marks it read like any
// wait.
func (a *App) deliverOpening(att *sideOpening) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for !a.openingAdmitted(att) {
		att.mu.Lock()
		failed := att.failed
		att.mu.Unlock()
		if failed {
			a.failOpeningBriefs(att)
			return
		}
		select {
		case <-att.ctx.Done():
			a.failOpeningBriefs(att)
			return
		case <-tick.C:
		}
	}
	unlock := a.lockSide(att.lead, att.role)
	defer unlock()
	a.drainOpeningBriefs(att)
}

// drainOpeningBriefs hands each brief still queued on an admitted
// attempt to the ordinary updateSide path in FIFO order. It runs under
// the side lock, which every delivery path of the lead and role shares:
// a folded brief accepted earlier and a later ordinary handoff deliver
// in accepted order no matter which caller drains first. A pending
// attempt's queue is not drained — its briefs wait for the first
// brief's admission evidence. Each popped brief answers its caller
// exactly once, on the attempt's context; a delivery the path refuses
// is reported to the lead's completion sink once, exactly as the
// driver's own loop did.
func (a *App) drainOpeningBriefs(att *sideOpening) {
	if !a.openingAdmitted(att) {
		return
	}
	for {
		att.mu.Lock()
		if len(att.briefs) == 0 {
			att.mu.Unlock()
			break
		}
		b := att.briefs[0]
		att.briefs = att.briefs[1:]
		att.mu.Unlock()
		if att.ctx.Err() != nil {
			b.done <- briefDelivery{err: apperror.New(408, "the side opening was canceled", att.ctx.Err())}
			continue
		}
		lead, lerr := a.rooms.Info(att.ctx, att.lead)
		room, rerr := a.rooms.Info(att.ctx, att.sideID)
		var d briefDelivery
		switch {
		case lerr != nil:
			d.err = lerr
		case rerr != nil:
			d.err = rerr
		default:
			// The count ahead of this brief is the room's before the
			// dispatch — the same snapshot the synchronous path takes
			// inside the side lock.
			d.before = room.MessageCount
			d.delivery, d.err = a.updateSide(att.ctx, lead, room, b.brief)
		}
		// A refusal the attempt's own cancel caused — the owner's stop or
		// a fusion change — reports nothing, exactly as watchOpening
		// stays silent for the same ending.
		if d.err != nil && a.sideSink != nil && att.ctx.Err() == nil {
			a.sideSink(att.lead, dservice.Completion{
				Source:     att.role.String(),
				ID:         att.sideID,
				Occurrence: b.occurrence(att.sideID),
				Status:     "failed",
				Detail:     apperror.As(d.err).Error(),
			})
		}
		b.done <- d
	}
	a.resolveOpening(att)
}

// awaitOpeningBrief parks the folded handoff's call until its brief's
// delivery answers, the attempt fails, or the lead's turn takes a steer —
// which releases the call with the opening contract while the queued
// brief still delivers on the attempt's context.
func (a *App) awaitOpeningBrief(ctx context.Context, att *sideOpening, b *pendingBrief, box *appjob.SteeringInput, cursor uint64) (drepo.ConversationInfo, string, int, valueobject.InputArrival, error) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case d := <-b.done:
			if d.err != nil {
				a.readSideCompletion(ctx, att.lead, att.role, att.sideID, b.occurrence(att.sideID))
				return drepo.ConversationInfo{}, "", 0, valueobject.InputArrival{}, d.err
			}
			info, err := a.rooms.Info(ctx, att.sideID)
			if err != nil {
				return drepo.ConversationInfo{}, "", 0, valueobject.InputArrival{}, err
			}
			return info, d.delivery, d.before, valueobject.InputArrival{}, nil
		default:
		}
		att.mu.Lock()
		failed, failure := att.failed, att.failure
		att.mu.Unlock()
		if failed {
			a.readSideCompletion(ctx, att.lead, att.role, att.sideID, openingOccurrence(att.sideID))
			return drepo.ConversationInfo{}, "", 0, valueobject.InputArrival{}, failure
		}
		if box != nil {
			if steered := box.FusionArrival(cursor); steered.Seq > 0 {
				return drepo.ConversationInfo{}, "", 0, steered, nil
			}
		}
		select {
		case <-ctx.Done():
			return drepo.ConversationInfo{}, "", 0, valueobject.InputArrival{}, apperror.New(408, "handoff canceled", ctx.Err())
		case <-tick.C:
		}
	}
}

// awaitOpening parks the handoff call that started the attempt until the
// brief's admission evidence lands, the attempt fails for real, or the
// lead's turn takes a steer — which releases the call as new_input with
// delivery "opening" while the start keeps running. The call's own
// deadline bounds the wait; it never touches the attempt.
func (a *App) awaitOpening(ctx context.Context, att *sideOpening, box *appjob.SteeringInput, cursor uint64) (drepo.ConversationInfo, valueobject.InputArrival, error) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		if a.openingAdmitted(att) {
			a.resolveOpening(att)
			info, err := a.rooms.Info(ctx, att.sideID)
			if err != nil {
				return drepo.ConversationInfo{}, valueobject.InputArrival{}, err
			}
			return info, valueobject.InputArrival{}, nil
		}
		att.mu.Lock()
		failed, failure := att.failed, att.failure
		att.mu.Unlock()
		if failed {
			a.readSideCompletion(ctx, att.lead, att.role, att.sideID, openingOccurrence(att.sideID))
			return drepo.ConversationInfo{}, valueobject.InputArrival{}, failure
		}
		if box != nil {
			if steered := box.FusionArrival(cursor); steered.Seq > 0 {
				return drepo.ConversationInfo{}, steered, nil
			}
		}
		select {
		case <-ctx.Done():
			return drepo.ConversationInfo{}, valueobject.InputArrival{}, apperror.New(408, "handoff canceled", ctx.Err())
		case <-tick.C:
		}
	}
}

// awaitOpeningWait is the wait tool's pending path: it waits for the
// attempt's admission — then continues as the ordinary report wait on the
// admitted room — for another steer, which releases with the opening
// contract, or for the attempt's real failure, which it returns after
// marking the completion the sink may still be writing.
func (a *App) awaitOpeningWait(ctx context.Context, self string, role enum.RoomRole, att *sideOpening, f *aggregate.Fusion, fside valueobject.FusionSide, box *appjob.SteeringInput, cursor uint64, keepAlive bool) (map[string]any, error) {
	window, unlimited := sideWait(f, keepAlive)
	started := time.Now()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		if a.openingAdmitted(att) {
			a.resolveOpening(att)
			out, err := a.awaitReportInput(ctx, self, role, att.sideID, 0, window-time.Since(started), unlimited, box, cursor)
			if out != nil {
				out["runtime"] = sideRuntime(fside)
			}
			return out, err
		}
		att.mu.Lock()
		failed, failure := att.failed, att.failure
		att.mu.Unlock()
		if failed {
			a.readSideCompletion(ctx, self, role, att.sideID, openingOccurrence(att.sideID))
			return nil, failure
		}
		if box != nil {
			if steered := box.FusionArrival(cursor); steered.Seq > 0 {
				return a.openingRelease(ctx, box, cursor, steered, att, role)
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

// openingRelease answers a pending opening's steer: the input in the
// usual release shape, delivery "opening", the generated side id and
// nothing it has not earned — no ready, busy, or runtime claim — and the
// next text that keeps the lead from repeating the handoff. The steer is
// acknowledged only after the result is built and the call's context
// still lives, so a dropped call leaves it for the next wait.
func (a *App) openingRelease(ctx context.Context, box *appjob.SteeringInput, cursor uint64, steered valueobject.InputArrival, att *sideOpening, role enum.RoomRole) (map[string]any, error) {
	input, _ := arrivalInput(steered, cursor)
	out := map[string]any{
		"status":   "running",
		"released": "new_input",
		"delivery": "opening",
		"input":    input,
		"next":     "The side room is still starting. Answer the new input, then call the wait tool; do not repeat the handoff.",
		role.String(): map[string]any{
			"id": att.sideID,
		},
	}
	if cerr := ctx.Err(); cerr != nil {
		return nil, apperror.New(408, "handoff canceled", cerr)
	}
	box.AcknowledgeFusionArrival(steered.Seq)
	return out, nil
}
