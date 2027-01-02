package appconversation

import (
	"context"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// maxMachineTurns bounds consecutive machine-origin turns: reaching it stops the
// wake, never the record — the completion still lands on the next natural turn.
// A fusion side's finish is the one exception: it is the lead's own delegated
// work reporting back, so it still spends a wake past the cap.
const maxMachineTurns = 3

// completionBatch is the coalescing window finishes share per room: finishes
// that land inside it park side by side and spend one wake between them,
// instead of one turn per arrival.
const completionBatch = 100 * time.Millisecond

// OnCompletion parks one asynchronous finish for a room and, when the room is idle
// and under the cap, spends a turn on it.
//
// The record is durable first: it goes to the room's history before anything else
// happens, so neither a busy room, a spent cap, nor a restart between the exit and
// the turn that reads it can lose it. The wake is the bounded convenience; only the
// turn is ever refused. The wake itself waits out the batch window, so finishes
// that arrive together are read together.
func (app *ConversationApp) OnCompletion(convID string, c dservice.Completion) {
	if convID == "" || c.Source == "" || c.ID == "" {
		return
	}
	recorded, err := app.depsSnapshot().Convs.SaveCompletions(context.Background(), convID, []dservice.Completion{c})
	if err != nil || !recorded {
		// A deleted room has nowhere to park it, and a repeat is not news: neither
		// is a reason to spend a turn.
		return
	}
	if !c.Quiet {
		app.armCompletionWake(convID)
	}
}

// armCompletionWake holds the room's wake for the batch window. The first
// finish of a window arms the one timer; later finishes inside it ride the
// same wake, which reads every record the room kept. An already-armed
// timer is never re-armed — the window is fixed from the first arrival.
func (app *ConversationApp) armCompletionWake(convID string) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.shuttingDown || app.completionTimers[convID] != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(completionBatch, func() {
		app.mu.Lock()
		if app.completionTimers[convID] != timer {
			app.mu.Unlock()
			return
		}
		delete(app.completionTimers, convID)
		app.mu.Unlock()
		app.wakeFor(convID)
	})
	if app.completionTimers == nil {
		app.completionTimers = map[string]*time.Timer{}
	}
	app.completionTimers[convID] = timer
}

// OnAgentRun queues one follow turn for a run the room's agent started on
// its own — a background task it launched finished and it woke itself.
// The runtime fires this once per held run, outside the room's worker, so
// the ordinary queue is the right one: the job waits behind whatever the
// room is running and claims the oldest held run when it executes — runs
// held before it ran all get their turns, in order. A deleted room or an
// unknown conversation is the job's own no-op; a refused admission leaves
// the run held for the next one's claim.
func (app *ConversationApp) OnAgentRun(convID string) {
	if convID == "" {
		return
	}
	if _, err := app.post(convID, &appjob.AgentFollow{Ctx: context.Background()}); err != nil {
		if log := app.depsSnapshot().Log; log != nil {
			log.Warn("agent follow not queued", "conversation", convID, "error", err)
		}
	}
}

// CompletionSweep is the boot recovery for parked finishes: a completion
// a room kept when the process stopped never got its batch timer —
// in-memory state does not survive — so without this pass the room would
// wait for a natural turn that may never come. Every room holding an
// unread non-quiet side finish (a sidekick's or critic's report to its
// lead) is offered the ordinary wake path: the same armed-timer dedup, busy
// and queued room checks, failure hold, quiet record and machine-turn cap
// a live arrival meets decide what actually spends a turn. Quiet-only and
// non-side records are left exactly where a live arrival left them — for
// the room's next turn. Only a room that runs a fusion, or that side rooms
// report to, can hold one, so no other room's history is read. A list failure is returned to the caller; a room that
// cannot be read is logged and keeps its finishes, because one damaged thread
// must not keep the others from starting.
func (app *ConversationApp) CompletionSweep(ctx context.Context) error {
	deps := app.depsSnapshot()
	infos, err := deps.Convs.List(ctx)
	if err != nil {
		return err
	}
	leads := map[string]bool{}
	for _, info := range infos {
		leads[info.Marks.SidekickOf] = true
		leads[info.Marks.CriticOf] = true
	}
	for _, info := range infos {
		if info.FusionID == "" && !leads[info.ID] {
			continue
		}
		pending, err := deps.Convs.PendingCompletions(ctx, info.ID)
		if err != nil {
			if ctx.Err() != nil {
				return err
			}
			if deps.Log != nil {
				deps.Log.Error("background finishes unreadable", "conversation", info.ID, "error", err)
			}
			continue
		}
		qualifies := false
		for _, c := range pending {
			if c.Side() && !c.Quiet {
				qualifies = true
				break
			}
		}
		if qualifies {
			app.armCompletionWake(info.ID)
		}
	}
	return nil
}

// wakeFor queues one wake turn when the room is idle and a pending finish
// may spend one — the cap holds every source but a fusion side's. A busy or
// queued room keeps the record pending without a job of its own: the running
// turn renders it on its next hydration step.
func (app *ConversationApp) wakeFor(convID string) { app.wake(convID, nil) }

// wakeIfPending retries the wake at the moment a turn released the room: the record
// that arrived under that turn has had nothing to read it until now. idle is the
// worker whose queue just drained — "the room settled" belongs to that worker, not
// to whatever worker the map happens to hold when the wake reads it.
func (app *ConversationApp) wakeIfPending(convID string, idle *worker.Worker) {
	app.wake(convID, idle)
}

func (app *ConversationApp) wake(convID string, idle *worker.Worker) {
	app.mu.Lock()
	queued := app.wakeQueued[convID]
	app.mu.Unlock()
	// A wake already in flight owns the room's next read. The cap is decided
	// with the record below, not here: a fusion side's pending finish may
	// still spend a wake past it, and only the pending list can say.
	if queued {
		return
	}
	// The worker is the truth: a running job (a turn, a fold, a delete) or a queue
	// with something in it means the room works — the record waits inside that
	// work, and no turn is spent on it. settled only excuses the worker that went
	// idle itself: between its OnIdle and this read the map may already hold a
	// different worker running a new job, and that job is not settled.
	app.mu.Lock()
	w := app.workers[convID]
	settled := idle != nil && w == idle
	armed := app.completionTimers[convID] != nil
	app.mu.Unlock()
	// An armed batch timer owns this room's wake: it fires once the window
	// closes and reads every record the room kept, so an idle release
	// inside the window must not split the batch into two turns.
	if armed {
		return
	}
	if w != nil && (w.Depth() > 0 || (!settled && w.Running() != nil)) {
		return
	}
	pending := app.PendingCompletions(convID)
	if len(pending) == 0 {
		return
	}
	// A room holding its completions for the owner owes them no automatic
	// turn: the records wait for the owner's own turn — a message, an edit,
	// a resume, or a steer the turn folds — which delivers them as the usual
	// system reminder and releases the hold on success. The hold is stored on
	// the room, so it reads the same after a restart, and a room whose record
	// cannot be read grants no permission either.
	deps := app.depsSnapshot()
	info, err := deps.Convs.Info(context.Background(), convID)
	if err != nil {
		if deps.Log != nil {
			deps.Log.Warn("completion wake skipped: room outcome unreadable", "conversation", convID, "error", err)
		}
		return
	}
	if info.CompletionWakeHeld() {
		return
	}
	app.mu.Lock()
	// The claim is the decision: the in-flight mark and the budget are read
	// once more under the lock that takes them, so a completion arriving
	// from another goroutine and the room going idle cannot both spend a
	// turn on one record. A second claim used to charge the budget for a
	// wake that read nothing, which starved the record behind it.
	if app.wakeQueued[convID] {
		app.mu.Unlock()
		return
	}
	// A failed wake kept its batch unread. The idle hook can wake on a
	// finish that arrived during it, but the failed batch alone must wait.
	// So must a quiet record. The cap holds every source but a fusion
	// side's: at the cap only a fresh side finish spends the wake, and it
	// reads the whole batch it parked beside.
	fresh, side := false, false
	for _, c := range pending {
		if c.Quiet || app.wakeFailed[convID][c.Key()] {
			continue
		}
		fresh = true
		side = side || c.Side()
	}
	if !fresh || (app.machineTurns[convID] >= maxMachineTurns && !side) {
		app.mu.Unlock()
		return
	}
	app.machineTurns[convID]++
	app.wakeQueued[convID] = true
	app.mu.Unlock()
	if _, err := app.postIdle(convID, &appjob.Wake{Ctx: context.Background(), Deps: app.depsSnapshot()}); err != nil {
		// Nothing was queued, so nothing was spent: the slot and the turn both go
		// back, and the record waits for the next natural turn.
		app.mu.Lock()
		delete(app.wakeQueued, convID)
		if app.machineTurns[convID] > 0 {
			app.machineTurns[convID]--
		}
		app.mu.Unlock()
	}
}

// noteOwnerTurn resets the machine-turn streak: an owner, relay, channel, or
// automation turn intervenes, so the next completion may wake again. The
// same input cancels a pending automatic continuation — the owner took the
// room back (ADR-0005 decision 10).
func (app *ConversationApp) noteOwnerTurn(convID string) {
	app.dropContinuePending(convID)
	app.mu.Lock()
	if app.machineTurns[convID] != 0 {
		delete(app.machineTurns, convID)
	}
	app.mu.Unlock()
}

// PendingCompletions answers the records a turn has not read yet.
func (app *ConversationApp) PendingCompletions(convID string) []dservice.Completion {
	pending, err := app.depsSnapshot().Convs.PendingCompletions(context.Background(), convID)
	if err != nil {
		return nil
	}
	return pending
}

// AcknowledgeCompletions keeps the read receipt even when the completion's
// producer has not published it yet.
func (app *ConversationApp) AcknowledgeCompletions(convID string, list []dservice.Completion) {
	if len(list) == 0 {
		return
	}
	deps := app.depsSnapshot()
	if err := deps.Convs.AcknowledgeCompletions(context.Background(), convID, list); err != nil {
		if deps.Log != nil {
			deps.Log.Warn("completion acknowledgement failed", "conversation", convID, "error", err)
		}
		return
	}
	app.mu.Lock()
	failed := app.wakeFailed[convID]
	for _, c := range list {
		delete(failed, c.Key())
	}
	if len(failed) == 0 {
		delete(app.wakeFailed, convID)
	}
	app.mu.Unlock()
}

// WakeDone releases the in-flight mark and suppresses automatic retries of
// the failed batch. New completions and ordinary turns can still read it.
func (app *ConversationApp) WakeDone(convID string, failed []dservice.Completion) {
	app.mu.Lock()
	delete(app.wakeQueued, convID)
	defer app.mu.Unlock()
	if len(failed) == 0 {
		delete(app.wakeFailed, convID)
		return
	}
	if app.wakeFailed == nil {
		app.wakeFailed = map[string]map[string]bool{}
	}
	// Every wake takes the whole pending batch. Replacing the previous
	// snapshot drops keys that were no longer pending when this wake started.
	keys := make(map[string]bool, len(failed))
	for _, c := range failed {
		keys[c.Key()] = true
	}
	app.wakeFailed[convID] = keys
}

// forgetCompletionState drops the in-memory completion marks a room used —
// machine-turn budget, queued wake, pending continuation. The records
// themselves live in the room's history and go with it.
func (app *ConversationApp) forgetCompletionState(convID string) {
	app.mu.Lock()
	delete(app.machineTurns, convID)
	delete(app.wakeQueued, convID)
	delete(app.wakeFailed, convID)
	delete(app.continuePending, convID)
	if t := app.completionTimers[convID]; t != nil {
		t.Stop()
		delete(app.completionTimers, convID)
	}
	app.mu.Unlock()
}
