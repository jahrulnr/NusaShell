package appconversation

import (
	"context"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// continueCap bounds automatic continuations running at once across all
// rooms — the anti-storm bound (ADR-0005 decision 7). A room that qualifies
// while the cap is spent stays pending and is retried when a slot frees.
const continueCap = 2

// continueInfoEligible is the cheap half of the predicate — everything a
// room projection carries without parsing history: the runtime kind, the
// interruption record and its cause, and the permission resolved against
// the global. A pass only means the room is worth a Load; the aggregate's
// ContinueEligibility still decides the tail and the budget. No clock
// reads here either: how long the machine stayed off says nothing about
// whether the turn is still owed.
func continueInfoEligible(info drepo.ConversationInfo, globalOn bool) bool {
	if !info.SideDetachedAt.IsZero() {
		return false
	}
	if info.Kind() != enum.RuntimeHarness {
		return false
	}
	i := info.Interruption
	if i == nil || i.Attempted {
		return false
	}
	if i.Cause != enum.InterruptCauseRestart && i.Cause != enum.InterruptCauseDied && i.Cause != enum.InterruptCauseTransient && i.Cause != enum.InterruptCauseNoAnswer {
		return false
	}
	switch info.AutoContinue {
	case enum.AutoContinueOff:
		return false
	case enum.AutoContinueInherit:
		return globalOn
	}
	return true
}

// globalAutoContinue is the server default the room picks inherit.
func (app *ConversationApp) globalAutoContinue() bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.cfg.AutoContinue
}

// Continuing reports whether the room has an automatic continuation
// outstanding — waiting on a gate or cap, or its Resume already running.
// The room projection carries it so the card can say the harness is on it.
func (app *ConversationApp) Continuing(convID string) bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.continuePending[convID]
}

// ContinuationOwed reports whether the room's stored state still owes an
// automatic continuation — the same cheap verdict continueIfEligible
// starts from, with the room's permission resolved. Unlike Continuing it
// reads only the durable record, so it stays true while a resume is
// genuinely due and goes false the moment the attempt is spent, however
// long claim and cleanup bookkeeping takes to settle.
func (app *ConversationApp) ContinuationOwed(info drepo.ConversationInfo) bool {
	return continueInfoEligible(info, app.globalAutoContinue())
}

// dropContinuePending cancels a room's pending mark — an owner input or an
// explicit resume means the owner took the turn back (decision 10). The
// predicate would refuse the stale tail anyway; this only stops the wait.
func (app *ConversationApp) dropContinuePending(convID string) {
	app.mu.Lock()
	delete(app.continuePending, convID)
	app.mu.Unlock()
}

// keepContinuePending marks a room whose attempt is still owed — eligible
// but waiting on a gate or the cap.
func (app *ConversationApp) keepContinuePending(convID string) {
	app.mu.Lock()
	app.continuePending[convID] = true
	app.mu.Unlock()
}

// continueIfEligible evaluates one room for an automatic continuation.
// idle is the worker whose queue just drained, when the caller is OnIdle —
// the same settled-worker rule wake() uses. Every exit that leaves the
// room eligible-but-blocked keeps its pending mark; every exit that ends
// the possibility drops it.
func (app *ConversationApp) continueIfEligible(convID string, idle *worker.Worker) {
	app.refreshConfig()
	ctx := context.Background()
	deps := app.depsSnapshot()
	globalOn := app.globalAutoContinue()
	info, err := deps.Convs.Info(ctx, convID)
	if err != nil || !continueInfoEligible(info, globalOn) {
		app.dropContinuePending(convID)
		return
	}
	conv, err := deps.Convs.Load(ctx, convID)
	if err != nil {
		app.dropContinuePending(convID)
		return
	}
	verdict := conv.ContinueEligibility(globalOn)
	if !verdict.OK {
		app.dropContinuePending(convID)
		return
	}
	// The gate the aggregate cannot see: the room's worker must be idle
	// with an empty queue — Resume is preemptive and would cut an accepted
	// message. settled excuses only the worker that went idle itself.
	app.mu.Lock()
	w := app.workers[convID]
	settled := idle != nil && w == idle
	app.mu.Unlock()
	if w != nil && (w.Depth() > 0 || (!settled && w.Running() != nil)) {
		app.keepContinuePending(convID)
		return
	}
	// The bound provider must still exist — no failover (decision 11).
	if conv.ProviderID() == "" {
		app.dropContinuePending(convID)
		return
	}
	// A combo's turn picks its own model when it starts.
	if _, err := deps.Providers.Load(ctx, conv.ProviderID()); err != nil && conv.ComboID() == "" {
		app.logContinue(convID, "provider_gone")
		app.dropContinuePending(convID)
		return
	}
	// The claim is the at-most-once gate (decision 7): a racing caller —
	// OnIdle against the cap-release sweep, the boot scan against an idle —
	// that read the room before the winner's save must not also win. The
	// active mark lives until the attempt's result returns.
	app.mu.Lock()
	if app.continueActive[convID] {
		app.mu.Unlock()
		return
	}
	if app.continueRunning >= continueCap {
		app.continuePending[convID] = true
		app.mu.Unlock()
		app.logContinue(convID, "cap_wait")
		return
	}
	app.continueRunning++
	app.continueActive[convID] = true
	app.continuePending[convID] = true
	app.mu.Unlock()

	// Re-check on a fresh load: the predicate above ran before the claim,
	// and a loser that read stale state could otherwise still win after
	// the winner released. A failed re-check spends the claim, nothing more.
	conv, err = deps.Convs.Load(ctx, convID)
	if err != nil || !conv.ContinueEligibility(globalOn).OK {
		app.releaseContinue(convID)
		return
	}

	// Spend the attempt before anything posts: a crash after the save
	// leaves Attempted=true, so the continuation can never run twice.
	conv.MarkContinueAttempted()
	if err := deps.Convs.Save(ctx, conv); err != nil {
		app.releaseContinue(convID)
		return
	}
	if verdict.Nudge {
		phrase := "a network drop"
		if i, ok := conv.Interruption(); ok {
			switch i.Cause {
			case enum.InterruptCauseRestart:
				phrase = "a restart"
			case enum.InterruptCauseDied:
				// The same word the tool stamps carry, so the model reads one
				// vocabulary — and the honest one: power loss, a kill, and a
				// crash share the signature, and "crash" would pretend to know.
				phrase = "the server died"
			case enum.InterruptCauseNoAnswer:
				// The reply settled with nothing to show — an output budget
				// spent on reasoning, a blocked answer — and nothing about
				// the stream broke. The model must not be told the network
				// dropped and must finish the answer it never wrote.
				phrase = "the model gave no answer"
			}
		}
		nudge, err := entity.NewMessage(enum.RoleUser, "[Continued by NusaShell after "+phrase+" — the turn was cut mid-answer. Continue from where you stopped; do not start over.]")
		if err != nil {
			app.releaseContinue(convID)
			return
		}
		nudge.SetUserType(enum.LLMUserTypeHarness)
		conv.Append(nudge)
		if _, err := deps.Convs.AppendMessage(ctx, convID, nudge); err != nil {
			app.releaseContinue(convID)
			return
		}
	}
	res := make(chan error, 1)
	j := &appjob.Resume{
		Ctx:  ctx,
		Opts: appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginContinue}},
	}
	j.Result = res
	// postIdle, not post: Resume preempts, so the room must still be idle at
	// the enqueue itself — a send that landed during the claim's loads would
	// otherwise be cut by a continuation the owner already moved past.
	if _, err := app.postIdle(convID, j); err != nil {
		app.releaseContinue(convID)
		return
	}
	go func() {
		<-res
		app.releaseContinue(convID)
	}()
}

// releaseContinue frees a slot and re-evaluates every room still waiting:
// the attempt that just ended may have been the one holding the cap. The
// released room itself gets a drain offer too — its pending mark may have
// dropped during the attempt, so the sweep never revisits it, and the
// active mark clearing is the last gate the input drain waits on.
func (app *ConversationApp) releaseContinue(convID string) {
	app.mu.Lock()
	if app.continueRunning > 0 {
		app.continueRunning--
	}
	delete(app.continueActive, convID)
	app.mu.Unlock()
	app.continueSweep()
	app.drainIfPending(convID)
}

// continueSweep re-evaluates every pending room — the cap just freed, so
// the next waiter may fire. No worker just settled here, so the settled
// rule does not apply. A room the sweep finds ineligible drops its pending
// mark with no OnIdle behind it; its waiting input head is offered here,
// under the same idle discipline the OnIdle chain keeps.
func (app *ConversationApp) continueSweep() {
	app.mu.Lock()
	rooms := make([]string, 0, len(app.continuePending))
	for id := range app.continuePending {
		rooms = append(rooms, id)
	}
	app.mu.Unlock()
	for _, id := range rooms {
		app.continueIfEligible(id, nil)
		app.drainIfPending(id)
	}
}

// ContinueSweep is the boot trigger: once the app is started and restored,
// every room whose stored interruption could still be continued is
// evaluated — the same predicate the idle path runs, so a restart finds
// exactly what a live idle event would have found. A list failure is
// returned to the caller. A room whose history cannot be recovered is logged
// and left alone: what a crash left of its reply is in that same history, the
// room's next turn tries again, and one damaged thread must not keep the
// others from starting.
func (app *ConversationApp) ContinueSweep(ctx context.Context) error {
	app.refreshConfig()
	globalOn := app.globalAutoContinue()
	deps := app.depsSnapshot()
	infos, err := deps.Convs.List(ctx)
	if err != nil {
		return err
	}
	// Stream recovery precedes death-settle and eligibility (ADR-0030): a room
	// the previous process died under may hold a reply without its end, and
	// materializing it is what lets the interruption tail below read the
	// truth. A stream is only ever written by a turn, which stores running
	// first, so no other room's history is read. Live rooms are skipped —
	// their turns own their streams.
	unread := map[string]bool{}
	for _, info := range infos {
		if info.Terminal != TerminalRunning || app.running(info.ID) {
			continue
		}
		err := deps.Convs.RecountMessages(ctx, info.ID)
		if err == nil {
			_, err = appjob.RecoverReplyStream(ctx, deps.Convs, info.ID, enum.InterruptCauseDied)
		}
		if err != nil {
			if ctx.Err() != nil {
				return err
			}
			unread[info.ID] = true
			if deps.Log != nil {
				deps.Log.Error("streamed reply not recovered", "conversation", info.ID, "error", err)
			}
		}
	}
	// Death reconciliation comes before eligibility: a room the previous
	// process died under may still carry tool calls with no output, and
	// stamping them is what makes the tail continuable at all — the same
	// truth the graceful teardown writes, written here because nothing
	// else survived to write it (ADR-0005 decision 6 as amended). The
	// liveness guard is structural insurance: the sweep runs before any
	// input is accepted, so nothing is live — but if a future caller
	// invokes it later, a live turn's unstored calls must never be
	// stamped dead underneath it.
	for _, info := range infos {
		if info.Terminal == TerminalRunning && !app.running(info.ID) && !unread[info.ID] {
			app.settleDeadTurn(ctx, deps, info.ID)
		}
	}
	for _, info := range infos {
		if app.running(info.ID) || unread[info.ID] {
			continue
		}
		if continueInfoEligible(info, globalOn) {
			app.continueIfEligible(info.ID, nil)
		}
	}
	return nil
}

func (app *ConversationApp) logContinue(convID, gate string) {
	if log := app.depsSnapshot().Log; log != nil {
		log.Info("auto-continue held", "conversation", convID, "gate", gate)
	}
}
