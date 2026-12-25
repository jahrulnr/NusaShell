package appcontrol

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// workerSettledInputID is the durable input id a worker's settlement
// rides. One worker settles once, ever — the id is the dedupe, so a
// repeated hook, a retried sweep, or a restart replay can never deliver
// the report twice.
func workerSettledInputID(workerID string) string { return "worker:" + workerID + ":settled" }

// The settlement's closing text rides the same bound a fusion report
// uses; the full reply stays in the worker's own thread.
const maxSettlement = maxHandoffReport

// checkWorkerCaps refuses a spawn that would push the parent over its
// worker limits. The per-turn count keys on the parent's live transport
// turn — the turn a tool call is running inside — so each turn budgets
// its own fan-out; stale buckets drop as turns end.
func (a *App) checkWorkerCaps(ctx context.Context, parent string) error {
	if a.workers.MaxPerTurn > 0 {
		key := ""
		if a.turns != nil {
			if turnID, _, ok := a.turns.ActiveTurn(parent); ok {
				key = turnID
			}
		}
		a.mu.Lock()
		if a.spawnCounts == nil {
			a.spawnCounts = map[string]map[string]int{}
		}
		counts := a.spawnCounts[parent]
		for t := range counts {
			if t != key {
				delete(counts, t)
			}
		}
		spawning := counts[key]
		a.mu.Unlock()
		if spawning >= a.workers.MaxPerTurn {
			return apperror.New(429, fmt.Sprintf("workers.max_per_turn (%d) reached — this turn already spawned its share; wait for a worker to settle or ask in fewer, larger tasks", a.workers.MaxPerTurn), nil)
		}
	}
	if a.workers.MaxConcurrent > 0 {
		workers, err := a.rooms.Workers(ctx, parent)
		if err != nil {
			return err
		}
		live := 0
		for _, w := range workers {
			if a.turns != nil && (a.turns.Busy(w.ID) || (a.queue != nil && a.queue.QueueDepth(w.ID) > 0)) {
				live++
			}
		}
		if live >= a.workers.MaxConcurrent {
			return apperror.New(429, fmt.Sprintf("workers.max_concurrent (%d) reached — %d workers are still running; wait for a settlement or raise conversation.workers_max_concurrent", a.workers.MaxConcurrent, live), nil)
		}
	}
	return nil
}

// noteWorkerSpawn records one admitted worker against its parent's live
// turn. Called under spawnMu once the first turn is admitted, so the
// count reflects rooms that actually exist.
func (a *App) noteWorkerSpawn(parent string) {
	key := ""
	if a.turns != nil {
		if turnID, _, ok := a.turns.ActiveTurn(parent); ok {
			key = turnID
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.spawnCounts == nil {
		a.spawnCounts = map[string]map[string]int{}
	}
	if a.spawnCounts[parent] == nil {
		a.spawnCounts[parent] = map[string]int{}
	}
	a.spawnCounts[parent][key]++
}

// WorkerSettled hears a finished turn's end. When the room is an ephemeral
// worker, its settlement — outcome plus closing text — goes to the parent
// as one durable input; the input id makes a repeated or replayed call a
// no-op. The hook itself stays cheap: the reads and the enqueue run off
// the finished-turn listener's goroutine budget like every other hook.
// continued says the finished turn was itself the room's automatic
// continuation — its own end is the settlement moment, not a reason to
// wait on continuation bookkeeping that is already being cleaned up.
func (a *App) WorkerSettled(convID string, err error, continued bool) {
	if a.queue == nil {
		return
	}
	go a.settleWorker(convID, err, continued)
}

// settleWorker delivers the worker's one report to its parent. A room
// that is not a worker, or whose record is unreadable, settles nothing.
func (a *App) settleWorker(convID string, turnErr error, continued bool) {
	ctx := a.ctx
	info, err := a.rooms.Info(ctx, convID)
	if err != nil || info.WorkerOf == "" {
		return
	}
	// A cut turn is not a settled worker while the harness still owes it a
	// continuation: the resume's own end settles with the real outcome.
	// Settling "cancelled" now would spend the input id on the wrong report
	// — the dedupe then refuses the completed settlement that follows.
	// Owed-ness is the durable record's verdict, so a spent attempt never
	// holds the report; the live mark covers only the window the record
	// cannot see — an attempt claimed but not yet spent, or one still
	// running. When the turn that just ended IS that attempt, the mark is
	// already cleanup residue and must not hold the settlement back; a
	// fresh interruption the attempt itself stored still does.
	if a.rooms.ContinuationOwed(info) ||
		(!continued && a.rooms.Continuing(convID)) {
		return
	}
	outcome := "completed"
	if turnErr != nil {
		outcome = "failed"
		ae := apperror.As(turnErr)
		if (ae.StatusCode() == 408 && !ae.IsUpstream()) ||
			errors.Is(turnErr, service.ErrInterruptedByUser) || errors.Is(turnErr, context.Canceled) {
			outcome = "cancelled"
		}
	}
	closing := a.workerClosing(ctx, convID)
	name := info.Title
	if name == "" {
		name = convID
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Worker %q (id %s, lifecycle worker", name, convID)
	if info.WorkerGroup != "" {
		fmt.Fprintf(&b, ", group %s", info.WorkerGroup)
	}
	fmt.Fprintf(&b, ") settled: %s.\n\n%s", outcome, closing)
	if utf8.RuneCountInString(closing) >= maxSettlement {
		fmt.Fprintf(&b, "\n\n(The closing text was cut at %d characters; the full reply is in the worker's own thread — read it with conversation_read on %s.)", maxSettlement, convID)
	}
	text := b.String()
	// A worker whose project keeps model calls on this machine reports
	// only to a parent under the same rule; anywhere else the settlement
	// keeps its notice and drops the content (ADR-0021 point 5).
	if err := a.ruleFor(info.WorkerOf).mayRead(ctx, info.ProjectID); err != nil {
		text = fmt.Sprintf("Worker %s settled: %s. Its report stays in its own thread — this thread is outside the project's local-models rule.", convID, outcome)
	}

	event := valueobject.NewSystemEvent(workerSettledInputID(convID), "worker", enum.EventRoutine,
		fmt.Sprintf("Worker %s settled — %s", name, outcome))
	_, created, err := a.queue.QueueInput(ctx, info.WorkerOf, "", "", text, nil, appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "worker"},
		Event:  &event,
	}, workerSettledInputID(convID))
	if err != nil {
		a.log.Warn("worker settlement was not delivered", "worker", convID, "parent", info.WorkerOf, "error", err)
		return
	}
	if !created {
		return // already settled — the dedupe held
	}
	if info.WorkerNotify && a.chats != nil {
		if chat, ok := a.chats.Origin(info.WorkerOf); ok {
			if err := a.chats.Send(ctx, chat, fmt.Sprintf("Worker %s settled: %s.\n\n%s", name, outcome, closing)); err != nil {
				a.log.Warn("worker settlement chat notice failed", "worker", convID, "error", err)
			}
		}
	}
}

// workerClosing reads the tail of the worker's thread and answers the
// closing text of its last reply — the same rule a fusion report uses, so
// mid-turn narration never stands in for the result.
func (a *App) workerClosing(ctx context.Context, convID string) string {
	info, err := a.rooms.Info(ctx, convID)
	if err != nil {
		return ""
	}
	start := max(info.MessageCount-maxRead, 0)
	hist, err := a.rooms.History(ctx, convID, start, info.MessageCount)
	if err != nil {
		return ""
	}
	closing := ""
	for _, h := range slices.Backward(hist) {
		if h.Role() == enum.RoleAssistant {
			if text := h.Closing(); text != "" {
				closing = text
			}
			break
		}
	}
	closing = strings.TrimSpace(closing)
	if closing == "" {
		return "(the worker left no closing text)"
	}
	if utf8.RuneCountInString(closing) > maxSettlement {
		r := []rune(closing)
		closing = strings.TrimSpace(string(r[:maxSettlement-1])) + "…"
	}
	return closing
}
