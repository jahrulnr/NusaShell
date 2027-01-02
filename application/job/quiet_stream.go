package job

import (
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// holdQuietReply holds a stretch of streaming text while it can still become
// a reserved reply word alone. A stretch is the run of delta text from the
// start of the turn, or after an event that ends a stretch (a tool call, a
// finished event, reasoning, and every other kind except Status, Clock,
// Context, Title, and Notice). Once the collected text can no longer be a
// reserved word, the stretch is released and every later delta of it is
// forwarded at once and unchanged. A retry wait drops what was held and
// starts a new stretch.
func holdQuietReply(onEvent event.TurnEventHandler) event.TurnEventHandler {
	if onEvent == nil {
		return nil
	}
	var collected string
	released := false
	return func(ev event.TurnEvent) {
		switch ev.Kind() {
		case enum.TurnEventDelta:
			if released {
				onEvent(ev)
				return
			}
			collected += ev.Delta()
			if valueobject.MayBecomeQuietReply(collected) {
				return
			}
			onEvent(event.NewDeltaEvent(collected))
			collected = ""
			released = true
			return
		case enum.TurnEventStatus:
			if ev.Status() == enum.TurnStatusRetryWait {
				collected = ""
				released = false
				onEvent(ev)
				return
			}
			onEvent(ev)
			return
		case enum.TurnEventSwitched:
			// Another model starts its own answer: what the one before it
			// was still holding back is not part of it.
			collected, released = "", false
			onEvent(ev)
			return
		case enum.TurnEventClock, enum.TurnEventContext, enum.TurnEventTitle, enum.TurnEventNotice:
			onEvent(ev)
			return
		default:
			if collected != "" {
				if valueobject.IsQuietReply(collected) {
					collected = ""
				} else {
					onEvent(event.NewDeltaEvent(collected))
					collected = ""
				}
			}
			released = false
			onEvent(ev)
		}
	}
}
