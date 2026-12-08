package job

import (
	"fmt"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// applyTurnReturn owns the order a Prompt return lands on the room: the
// recorded reports replay first — so the context report of a session the
// agent just lost still applies while the handle stands — and only then
// does a lost session clear the handle and its context. What it returns is
// the state between the two steps: the context the replay left, and whether
// it invalidated. A caller that swapped the steps would return a zero
// context here, which is exactly what this test refuses.
func TestApplyTurnReturnReplaysBeforeItInvalidates(t *testing.T) {
	newRoom := func(t *testing.T) *aggregate.Conversation {
		t.Helper()
		conv, err := aggregate.NewConversation("room-apply")
		if err != nil {
			t.Fatal(err)
		}
		if err := conv.BindAgent("claude"); err != nil {
			t.Fatal(err)
		}
		user, err := entity.NewMessage(enum.RoleUser, "hello")
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(user)
		conv.SetAgentSession("sess-1")
		return conv
	}
	u := mustUsage(t, 10, 0, 0, 5)
	c1 := mustAgentContext(t, 100, 200000)
	c2 := mustAgentContext(t, 300, 200000)
	reports := []event.TurnEvent{
		event.NewFinishedEvent(enum.FinishReasonStop, u),
		event.NewContextEvent(c1),
		event.NewTitleEvent("agent title"),
		event.NewContextEvent(c2),
	}
	lost := apperror.New(502, "the agent lost this session",
		fmt.Errorf("prompt: %w", dservice.ErrAgentSessionLost))

	conv := newRoom(t)
	applied, invalidated := applyTurnReturn(conv, reports, lost)
	if !invalidated {
		t.Fatal("a lost session was not reported as invalidated")
	}
	if applied.Used() != c2.Used() || applied.Size() != c2.Size() {
		t.Fatalf("applied context = used %d size %d, want the replayed %d/%d — the clear ran before the replay",
			applied.Used(), applied.Size(), c2.Used(), c2.Size())
	}
	if !conv.AgentContext().IsZero() {
		t.Fatalf("context survived the invalidation: %+v", conv.AgentContext())
	}
	if conv.AgentSession() != "" {
		t.Fatalf("agent session = %q, want cleared", conv.AgentSession())
	}
	// Usage and the title are facts about the room, not the session: the
	// end state keeps them exactly as the pre-change code did.
	if got := conv.Usage().Total(); got != u.Total() {
		t.Errorf("usage = %d, want %d", got, u.Total())
	}
	if conv.Title() != "agent title" {
		t.Errorf("title = %q, want the agent's report kept", conv.Title())
	}

	// A return that lost nothing replays the same way and clears nothing.
	conv = newRoom(t)
	applied, invalidated = applyTurnReturn(conv, reports, nil)
	if invalidated {
		t.Fatal("a clean return reported an invalidation")
	}
	if applied.Used() != c2.Used() {
		t.Fatalf("applied context = %d, want %d", applied.Used(), c2.Used())
	}
	if conv.AgentSession() != "sess-1" || conv.AgentContext().Used() != c2.Used() {
		t.Fatalf("a clean return cleared the session: session=%q context=%+v",
			conv.AgentSession(), conv.AgentContext())
	}
}
