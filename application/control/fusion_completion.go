package appcontrol

import (
	"context"
	"errors"
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UseSideCompletions wires the sink a side's finishes report through
// — the conversation broker's OnCompletion, which parks the record durably
// and spends at most the usual machine-turn wake on it. read acknowledges
// an occurrence delivered through the lead's own wait, regardless of when
// the sink receives it. Without the sink the finished-turn and event hooks
// do nothing.
func (a *App) UseSideCompletions(sink dservice.CompletionSink, read func(convID string, completions []dservice.Completion)) {
	a.sideSink = sink
	a.completionRead = read
}

// SideSettled hears a finished turn's fact. The job marks only an actual
// side's handoff turn — and the continuation that carries it — so an
// empty HandoffTurnID already answers ordinary rooms, owner-typed turns,
// and wakes the side spent on its own finishes. The hook itself stays
// cheap: the room read and the report run off the listener's goroutine like
// every other settlement. A side that stopped because the owner stopped its
// lead reports quietly: a wake would start the lead again right after the
// owner's stop.
func (a *App) SideSettled(convID string, origin valueobject.TurnOrigin, err error, fact valueobject.TurnFact) {
	a.mu.Lock()
	withLead := a.stoppedWithLead[convID]
	delete(a.stoppedWithLead, convID)
	a.mu.Unlock()
	if a.sideSink == nil || fact.HandoffTurnID == "" {
		return
	}
	continued := false
	if o, ok := origin.Normalized(); ok {
		continued = o.Kind == enum.TurnOriginContinue
	}
	go a.settleSideTurn(convID, continued, withLead, err, fact)
}

// settleSideTurn reports one ended handoff turn to the lead as a
// completion. The same continuation rule the worker settlement keeps applies:
// a cut turn whose resume is still owed is not the work ending — the resume's
// own end settles it, so no intermediate stop is recorded under an occurrence
// the final settlement would then dedupe away.
func (a *App) settleSideTurn(convID string, continued, withLead bool, turnErr error, fact valueobject.TurnFact) {
	info, err := a.rooms.Info(a.ctx, convID)
	if err != nil || !info.ActiveSide() {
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
	if fact.HandoffReportSeq != nil {
		detail = fmt.Sprintf("conversationId %s, reportSeq %d", convID, *fact.HandoffReportSeq)
	}
	if status != "completed" {
		// The lead reads the record cold: name the public reason the turn
		// failed or stopped, never the internal cause.
		detail += ", " + apperror.As(turnErr).Error()
	}
	a.sideSink(info.Marks.Parent(), dservice.Completion{
		Source:     info.Role().String(),
		ID:         convID,
		Occurrence: "turn:" + fact.HandoffTurnID,
		Status:     status,
		Detail:     detail,
		Quiet:      withLead && status == "stopped",
	})
}

// SideEvent hears one turn event of every room. Only the two moments a
// side's work parks on the owner — a permission request and a request
// for input — become completions, and the matching resolution reads that
// completion again; tool progress and every other kind return before the room
// is even read. The gate's room read runs off the turn's goroutine: the hook
// must return quickly.
func (a *App) SideEvent(convID string, ev event.TurnEvent) {
	if a.sideSink == nil {
		return
	}
	switch ev.Kind() {
	case enum.TurnEventApproval:
		if req := ev.Approval(); req.ID() != "" {
			id := req.ID()
			a.gateSideRequest(convID, "permission:"+id, "waiting_on_owner", "permission.id "+id, func() bool {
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
		// side's wait already answers both, so the lead hears both.
		if e := ev.Elicitation(); e.ID() != "" {
			id := e.ID()
			a.gateSideRequest(convID, "question:"+id, "waiting_on_question", "question.id "+id, func() bool {
				for _, p := range a.rooms.PendingElicitations(convID) {
					if p.ID() == id {
						return true
					}
				}
				return false
			})
		}
	case enum.TurnEventApprovalResolved:
		if id := ev.Approval().ID(); id != "" {
			a.resolvedSideRequest(convID, "permission:"+id)
		}
	case enum.TurnEventElicitationResolved:
		if e := ev.Elicitation(); e.ID() != "" {
			a.resolvedSideRequest(convID, "question:"+e.ID())
		}
	}
}

// resolvedSideRequest reads a parked request that has since been answered,
// whether the owner answered it in the side's thread or the lead did. The
// lead no longer owes a wait for it, so its record must not wake the room for
// it. Only a live side's request has a lead to read for.
func (a *App) resolvedSideRequest(convID, occurrence string) {
	if a.completionRead == nil {
		return
	}
	go func() {
		info, err := a.rooms.Info(a.ctx, convID)
		if err != nil || !info.ActiveSide() {
			return
		}
		a.completionRead(info.Marks.Parent(), []dservice.Completion{{Source: info.Role().String(), ID: convID, Occurrence: occurrence}})
	}()
}

// gateSideRequest reports a parked request once the room proves to be a live
// side and the exact request is still open: an ordinary room's
// approvals and questions stay its own, and a request resolved while the
// report was queued is not a wait anyone still owes.
func (a *App) gateSideRequest(convID, occurrence, status, detail string, stillPending func() bool) {
	go func() {
		info, err := a.rooms.Info(a.ctx, convID)
		if err != nil || !info.ActiveSide() || !stillPending() {
			return
		}
		a.sideSink(info.Marks.Parent(), dservice.Completion{
			Source:     info.Role().String(),
			ID:         convID,
			Occurrence: occurrence,
			Status:     status,
			Detail:     detail,
		})
	}()
}
