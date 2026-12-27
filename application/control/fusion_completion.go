package appcontrol

import (
	"context"
	"errors"
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UseSidekickCompletions wires the sink a sidekick's finishes report through
// — the conversation broker's OnCompletion, which parks the record durably
// and spends at most the usual machine-turn wake on it. Without it the
// finished-turn and event hooks below do nothing.
func (a *App) UseSidekickCompletions(sink dservice.CompletionSink) {
	a.sidekickSink = sink
}

// SidekickSettled hears a finished turn's fact. The job marks only an actual
// sidekick's handoff turn — and the continuation that carries it — so an
// empty SidekickTurnID already answers ordinary rooms, owner-typed turns,
// and wakes the sidekick spent on its own finishes. The hook itself stays
// cheap: the room read and the report run off the listener's goroutine like
// every other settlement.
func (a *App) SidekickSettled(convID string, origin valueobject.TurnOrigin, err error, fact valueobject.TurnFact) {
	if a.sidekickSink == nil || fact.SidekickTurnID == "" {
		return
	}
	continued := false
	if o, ok := origin.Normalized(); ok {
		continued = o.Kind == enum.TurnOriginContinue
	}
	go a.settleSidekickTurn(convID, continued, err, fact)
}

// settleSidekickTurn reports one ended handoff turn to the lead as a
// completion. The same continuation rule the worker settlement keeps applies:
// a cut turn whose resume is still owed is not the work ending — the resume's
// own end settles it, so no intermediate stop is recorded under an occurrence
// the final settlement would then dedupe away.
func (a *App) settleSidekickTurn(convID string, continued bool, turnErr error, fact valueobject.TurnFact) {
	info, err := a.rooms.Info(a.ctx, convID)
	if err != nil || !a.activeSidekick(info) {
		return
	}
	if a.rooms.ContinuationOwed(info) || (!continued && a.rooms.Continuing(convID)) {
		return
	}
	status := "completed"
	if turnErr != nil {
		status = "failed"
		ae := apperror.As(turnErr)
		if (ae.StatusCode() == 408 && !ae.IsUpstream()) ||
			errors.Is(turnErr, dservice.ErrInterruptedByUser) || errors.Is(turnErr, context.Canceled) {
			status = "stopped"
		}
	}
	detail := "conversationId " + convID + ", no written report"
	if fact.SidekickReportSeq != nil {
		detail = fmt.Sprintf("conversationId %s, reportSeq %d", convID, *fact.SidekickReportSeq)
	} else if fact.SidekickReportID != "" {
		detail = fmt.Sprintf("conversationId %s, report message %s", convID, fact.SidekickReportID)
	}
	a.sidekickSink(info.SidekickOf, dservice.Completion{
		Source:     "sidekick",
		ID:         convID,
		Occurrence: "turn:" + fact.SidekickTurnID,
		Status:     status,
		Detail:     detail,
	})
}

// SidekickEvent hears one turn event of every room. Only the two moments a
// sidekick's work parks on the owner — a permission request and a request
// for input — become completions; tool progress and every other kind return
// before the room is even read. The gate's room read runs off the turn's
// goroutine: the hook must return quickly.
func (a *App) SidekickEvent(convID string, ev event.TurnEvent) {
	if a.sidekickSink == nil {
		return
	}
	switch ev.Kind() {
	case enum.TurnEventApproval:
		if req := ev.Approval(); req.ID() != "" {
			id := req.ID()
			a.gateSidekick(convID, "permission:"+id, "waiting_on_owner", "permission.id "+id, func() bool {
				for _, p := range a.rooms.PendingApprovals(convID) {
					if p.ID() == id {
						return true
					}
				}
				return false
			})
		}
	case enum.TurnEventElicitation:
		// Blocking or not, a question parks the work the same way — the
		// sidekick's wait already answers both, so the lead hears both.
		if e := ev.Elicitation(); e.ID() != "" {
			id := e.ID()
			a.gateSidekick(convID, "question:"+id, "waiting_on_question", "question.id "+id, func() bool {
				for _, p := range a.rooms.PendingElicitations(convID) {
					if p.ID() == id {
						return true
					}
				}
				return false
			})
		}
	}
}

// gateSidekick reports a parked request once the room proves to be a live
// sidekick and the exact request is still open: an ordinary room's
// approvals and questions stay its own, and a request resolved while the
// report was queued is not a wait anyone still owes.
func (a *App) gateSidekick(convID, occurrence, status, detail string, stillPending func() bool) {
	go func() {
		info, err := a.rooms.Info(a.ctx, convID)
		if err != nil || !a.activeSidekick(info) || !stillPending() {
			return
		}
		a.sidekickSink(info.SidekickOf, dservice.Completion{
			Source:     "sidekick",
			ID:         convID,
			Occurrence: occurrence,
			Status:     status,
			Detail:     detail,
		})
	}()
}

// activeSidekick reports whether the room is still its lead's live sidekick:
// attached, with the lead link the completion goes back to.
func (a *App) activeSidekick(info drepo.ConversationInfo) bool {
	return info.SidekickOf != "" && info.SidekickDetachedAt.IsZero()
}
