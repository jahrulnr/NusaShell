package job

import (
	"context"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// reportChannelProgress wraps a channel turn's event handler so ChannelProgress
// hears each stretch of answer text once something other than text or reasoning
// ends it.
func (d Deps) reportChannelProgress(ctx context.Context, convID string, fact *valueobject.ChannelTurnFact, onEvent event.TurnEventHandler) event.TurnEventHandler {
	if d.ChannelProgress == nil || fact == nil {
		return onEvent
	}
	if scope := guardScopeFrom(ctx); scope != nil && scope.on(enum.GuardReply) {
		// The reply checkpoint judges one whole reply, so an update sent
		// before it would go around it.
		return onEvent
	}
	var stretch strings.Builder
	// reasoningSince marks that a reasoning or reasoning-summary event
	// arrived after the stretch's last delta, so the next delta is a new
	// paragraph of the same stretch.
	reasoningSince := false
	end := func() {
		text := strings.TrimSpace(stretch.String())
		stretch.Reset()
		reasoningSince = false
		if text != "" {
			d.ChannelProgress(convID, *fact, text)
		}
	}
	return func(ev event.TurnEvent) {
		if onEvent != nil {
			onEvent(ev)
		}
		switch ev.Kind() {
		case enum.TurnEventDelta:
			if reasoningSince && stretch.Len() > 0 {
				stretch.WriteString("\n\n")
			}
			reasoningSince = false
			stretch.WriteString(ev.Delta())
		case enum.TurnEventReasoning, enum.TurnEventReasoningSummary:
			reasoningSince = true
		case enum.TurnEventSwitched:
			// The stretch belongs to a model that failed: the next one
			// answers in full, so sending it would say things twice.
			stretch.Reset()
			reasoningSince = false
		case enum.TurnEventToolCall, enum.TurnEventPlan, enum.TurnEventApproval,
			enum.TurnEventElicitation, enum.TurnEventSteer, enum.TurnEventMedia:
			end()
		}
	}
}
