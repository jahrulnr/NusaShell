package job

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestHoldQuietReply(t *testing.T) {
	t.Run("NO_REPLY+finished", func(t *testing.T) {
		var kinds []enum.TurnEventKind
		h := holdQuietReply(func(ev event.TurnEvent) { kinds = append(kinds, ev.Kind()) })
		h(event.NewDeltaEvent("NO"))
		h(event.NewDeltaEvent("_REPLY"))
		h(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
		if len(kinds) != 1 || kinds[0] != enum.TurnEventFinished {
			t.Fatalf("kinds = %v, want only finished", kinds)
		}
	})
	t.Run("NOpe", func(t *testing.T) {
		var deltas []string
		h := holdQuietReply(func(ev event.TurnEvent) {
			if ev.Kind() == enum.TurnEventDelta {
				deltas = append(deltas, ev.Delta())
			}
		})
		h(event.NewDeltaEvent("NO"))
		h(event.NewDeltaEvent("pe"))
		if len(deltas) != 1 || deltas[0] != "NOpe" {
			t.Fatalf("deltas = %v", deltas)
		}
	})
	t.Run("No+finished", func(t *testing.T) {
		var kinds []enum.TurnEventKind
		var deltas []string
		h := holdQuietReply(func(ev event.TurnEvent) {
			kinds = append(kinds, ev.Kind())
			if ev.Kind() == enum.TurnEventDelta {
				deltas = append(deltas, ev.Delta())
			}
		})
		h(event.NewDeltaEvent("No"))
		h(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
		if len(deltas) != 1 || deltas[0] != "No" || len(kinds) != 2 {
			t.Fatalf("deltas %v kinds %v", deltas, kinds)
		}
	})
	t.Run("NO_REPLY+tool+Hi", func(t *testing.T) {
		var kinds []enum.TurnEventKind
		h := holdQuietReply(func(ev event.TurnEvent) { kinds = append(kinds, ev.Kind()) })
		h(event.NewDeltaEvent("NO_REPLY"))
		call, _ := entity.NewToolCall("c1", "read", "{}", enum.TooltypeOrigin)
		h(event.NewToolCallEvent(call))
		h(event.NewDeltaEvent("Hi"))
		if len(kinds) != 2 || kinds[0] != enum.TurnEventToolCall || kinds[1] != enum.TurnEventDelta {
			t.Fatalf("kinds = %v", kinds)
		}
	})
	t.Run("retry wait clears", func(t *testing.T) {
		var deltas []string
		h := holdQuietReply(func(ev event.TurnEvent) {
			if ev.Kind() == enum.TurnEventDelta {
				deltas = append(deltas, ev.Delta())
			}
		})
		h(event.NewDeltaEvent("NO"))
		h(event.NewStatusEvent(enum.TurnStatusRetryWait, 0))
		h(event.NewDeltaEvent("Hello"))
		if len(deltas) != 1 || deltas[0] != "Hello" {
			t.Fatalf("deltas = %v", deltas)
		}
	})
}

func TestHoldQuietReplyReleasedStretchKeepsLaterDeltas(t *testing.T) {
	t.Run("sentence then token", func(t *testing.T) {
		var kinds []enum.TurnEventKind
		var deltas []string
		h := holdQuietReply(func(ev event.TurnEvent) {
			kinds = append(kinds, ev.Kind())
			if ev.Kind() == enum.TurnEventDelta {
				deltas = append(deltas, ev.Delta())
			}
		})
		h(event.NewDeltaEvent("I answer "))
		h(event.NewDeltaEvent("NO_REPLY"))
		h(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
		if strings.Join(deltas, "") != "I answer NO_REPLY" {
			t.Fatalf("joined = %q", strings.Join(deltas, ""))
		}
		if len(kinds) != 3 || kinds[0] != enum.TurnEventDelta || kinds[1] != enum.TurnEventDelta || kinds[2] != enum.TurnEventFinished {
			t.Fatalf("kinds = %v", kinds)
		}
	})
	t.Run("hello then token chunks", func(t *testing.T) {
		var kinds []enum.TurnEventKind
		var deltas []string
		h := holdQuietReply(func(ev event.TurnEvent) {
			kinds = append(kinds, ev.Kind())
			if ev.Kind() == enum.TurnEventDelta {
				deltas = append(deltas, ev.Delta())
			}
		})
		h(event.NewDeltaEvent("Hello"))
		h(event.NewDeltaEvent(" "))
		h(event.NewDeltaEvent("NO"))
		h(event.NewDeltaEvent("_REPLY"))
		h(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
		if strings.Join(deltas, "") != "Hello NO_REPLY" {
			t.Fatalf("joined = %q", strings.Join(deltas, ""))
		}
		if kinds[len(kinds)-1] != enum.TurnEventFinished {
			t.Fatalf("kinds = %v", kinds)
		}
	})
}

func TestHoldQuietReplyForwardsHeldTextBeforeReasoning(t *testing.T) {
	var kinds []enum.TurnEventKind
	var deltas []string
	h := holdQuietReply(func(ev event.TurnEvent) {
		kinds = append(kinds, ev.Kind())
		if ev.Kind() == enum.TurnEventDelta {
			deltas = append(deltas, ev.Delta())
		}
	})
	h(event.NewDeltaEvent("No"))
	h(event.NewReasoningEvent("thinking"))
	if len(deltas) != 1 || deltas[0] != "No" {
		t.Fatalf("deltas = %v", deltas)
	}
	if len(kinds) != 2 || kinds[0] != enum.TurnEventDelta || kinds[1] != enum.TurnEventReasoning {
		t.Fatalf("kinds = %v", kinds)
	}
}
