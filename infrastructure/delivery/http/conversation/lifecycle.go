package conversation

import (
	"context"

	dtransport "github.com/jahrulnr/nusashell/infrastructure/delivery/transport"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// applyLifecycle writes the one lifecycle word. A live turn waiting on the
// owner is approval; any other live turn is running. With no live turn the
// stored terminal decides, and a terminal that cannot be read is unknown.
func (s *server) applyLifecycle(ctx context.Context, info drepo.ConversationInfo, dto *conversationDTO) {
	liveTurn := false
	if s.live != nil {
		_, _, liveTurn = s.live.ActiveTurn(info.ID)
	}
	live := liveTurn || (s.turns != nil && s.turns.TurnActive(info.ID))
	waiting := false
	if liveTurn && s.approvals != nil && len(s.approvals.PendingApprovals(info.ID)) > 0 {
		waiting = true
	}
	if liveTurn && s.elicitations != nil && len(s.elicitations.PendingElicitations(info.ID)) > 0 {
		waiting = true
	}
	terminal, readable := s.readTerminal(ctx, info)
	dto.Lifecycle = appconversation.Lifecycle(live, waiting, readable, terminal)
	dto.Failure = nil
	dto.Interruption = nil
	dto.Continuing = s.continuing != nil && s.continuing.Continuing(info.ID)
	if dto.Lifecycle == appconversation.LifecycleInterrupted && info.Interruption != nil {
		dto.Interruption = &interruptionDTO{Cause: info.Interruption.Cause.String(), At: info.Interruption.At, Attempted: info.Interruption.Attempted, CaughtUp: info.Interruption.CaughtUp.String()}
	}
	if dto.Lifecycle == appconversation.LifecycleFailed && info.Failure != nil {
		// Turn failures are provider-facing outcomes, so a 429 keeps the same
		// upstream classification the terminal frame would have had.
		_, code, _ := dtransport.ClassifyError(&apperror.AppError{
			Status:   info.Failure.Status,
			CodeName: info.Failure.Code,
			Message:  info.Failure.Message,
			Upstream: true,
		})
		dto.Failure = &failureDTO{Status: info.Failure.Status, Code: code, Message: info.Failure.Message, At: info.Failure.At, AfterText: info.Failure.AfterText}
	}
	if hold, ok := appjob.CurrentAgentHold(info.ID); ok {
		dto.AgentClass = hold.Class
		dto.Retry = hold.Retry
		dto.AgentMessage = hold.Message
		if hold.RetryAt > 0 {
			at := hold.RetryAt
			dto.RetryAt = &at
		}
	}
}

func (s *server) readTerminal(ctx context.Context, info drepo.ConversationInfo) (string, bool) {
	if info.MessageCount == 0 {
		return appconversation.ResolveTerminal(info.Terminal, nil, nil)
	}
	if s.reads == nil {
		return "", false
	}
	start := max(info.MessageCount-8, 0)
	msgs, err := s.reads.History(ctx, info.ID, start, info.MessageCount)
	// A stored word is not a readable terminal when the tail it names is
	// gone. An empty window against a positive count is that loss; Load
	// reports it, and a list must not call the room idle.
	if err != nil || len(msgs) == 0 {
		return "", false
	}
	return appconversation.ResolveTerminal(info.Terminal, msgs, nil)
}
