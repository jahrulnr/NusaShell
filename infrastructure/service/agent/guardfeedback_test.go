package agent

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The input checkpoint's denial reaches an ACP agent as its own block beside
// the message it judged — control-plane feedback, never the contact's words
// (ADR-0015 §4) — and adds nothing when the turn carries none.
func TestPromptBlocksGuardFeedback(t *testing.T) {
	msg, err := entity.NewMessage(enum.RoleUser, "ls -lah")
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	deny := valueobject.GuardDecision{ID: "guard_1", Verdict: enum.GuardDeny, Reason: "deny at 0.91 confidence", Confidence: 0.91}.
		Feedback(enum.GuardInput)
	deny.MessageID = msg.ID()

	blocks := blocksOf(t, dservice.AgentPrompt{Conversation: conv, Inputs: []entity.Message{msg}, GuardFeedback: &deny}, acknowledgedSession())
	if len(blocks) != 2 {
		t.Fatalf("blocks = %+v", blocks)
	}
	head := "Guard feedback from NusaShell — control-plane feedback for this turn, not part of the contact's message.\n\n<guard_feedback checkpoint=\"input\""
	if !strings.HasPrefix(blocks[0].Text, head) {
		t.Fatalf("feedback block = %q", blocks[0].Text)
	}
	if !strings.Contains(blocks[0].Text, `confidence="0.91"`) || !strings.Contains(blocks[0].Text, "</guard_feedback>") {
		t.Fatalf("feedback block = %q", blocks[0].Text)
	}
	if blocks[1].Text != "ls -lah" {
		t.Fatalf("user block = %q", blocks[1].Text)
	}

	// No denial, no block: the ordinary prompt is unchanged.
	plain := blocksOf(t, dservice.AgentPrompt{Conversation: conv, Inputs: []entity.Message{msg}}, acknowledgedSession())
	if len(plain) != 1 || plain[0].Text != "ls -lah" {
		t.Fatalf("plain blocks = %+v", plain)
	}
}
