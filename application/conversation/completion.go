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
const maxMachineTurns = 3

// completionBatch is the coalescing window finishes share per room: finishes
// that land inside it park side by side and spend one wake between them,
// instead of one turn per arrival.
const completionBatch = 100 * time.Millisecond

// OnCompletion parks one asynchronous finish for a room and, when the room is idle
// and under the cap, spends a turn on it.
//
// The record is durable first: it goes to the room's sidecar before anything else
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
// same wake, which reads every record the sidecar kept. An already-armed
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

// wakeFor queues one wake turn when the room is idle and under the cap. A busy or
// queued room keeps the record pending without a job of its own: the running turn
// renders it on its next hydration step.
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
	machine := app.machineTurns[convID]
	queued := app.wakeQueued[convID]
	app.mu.Unlock()
	// The cap is read before the record: at the cap the wake stops, the record
	// stays where it is.
	if queued || machine >= maxMachineTurns {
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
	// closes and reads every record the sidecar kept, so an idle release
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
	app.mu.Lock()
	// The claim is the decision: the cap and the in-flight mark are read once more
	// under the lock that takes them, so a completion arriving from another
	// goroutine and the room going idle cannot both spend a turn on one record. A
	// second claim used to charge the budget for a wake that read nothing, which
	// starved the record behind it.
	if app.wakeQueued[convID] || app.machineTurns[convID] >= maxMachineTurns {
		app.mu.Unlock()
		return
	}
	// A failed wake kept its batch unread. The idle hook can wake on a
	// finish that arrived during it, but the failed batch alone must wait.
	// So must a quiet record.
	fresh := false
	for _, c := range pending {
		if !c.Quiet && !app.wakeFailed[convID][c.Key()] {
			fresh = true
			break
		}
	}
	if !fresh {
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

// forgetCompletions drops a deleted room's records with it — the sidecar goes,
// and so do the in-memory marks that only that room used.
func (app *ConversationApp) forgetCompletions(convID string) {
	_ = app.depsSnapshot().Convs.DropCompletions(context.Background(), convID)
	app.forgetCompletionState(convID)
}

// forgetCompletionState drops only the in-memory completion marks a room
// used — machine-turn budget, queued wake, pending continuation. The
// durable sidecar is the caller's separate concern: an import replacement
// clears these after its commit without touching the new record's sidecar.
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
