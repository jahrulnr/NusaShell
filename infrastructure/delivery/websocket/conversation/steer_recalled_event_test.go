package wsconversation

import (
	"encoding/json"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A steer the turn withdrew before folding it — a UserPromptSubmit hook
// blocked it (ADR-0023 §6) — journals turn.steer_recalled under its
// submission id, the frame the web returns the words to the draft on.
func TestTurnSteerRecalledEventDrawsTheRecallFrame(t *testing.T) {
	h := newHub(t, stubSender{})
	ws := dial(t, h)
	handler, seal, _ := h.Open("c_block", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if handler == nil {
		t.Fatal("surface refused the turn")
	}
	defer seal(true, nil)
	tid := ""
	for tid == "" {
		f := readAnyFrame(t, ws)
		if f.Type == "conversation.activity" {
			tid = f.TurnID
		}
	}
	sendCommand(t, ws, `{"type":"turn.watch","requestId":"w1","conversationId":"c_block","turnId":"`+tid+`","afterSeq":-1}`)
	go handler(event.NewSteerRecalledEvent("steer-1"))
	for {
		f := readFrame(t, ws)
		if f.Type != "turn.steer_recalled" {
			continue
		}
		var p steerInputPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.InputID != "steer-1" {
			t.Fatalf("inputId = %q, want steer-1", p.InputID)
		}
		return
	}
}
