package service

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// #547: the critic answers a question on the same path the sidekick does —
// its answer tool is critic_answer, SideOfTool routes it to the critic, and
// like every answer call it stays inside the tool-call deadline: only the
// handoff and the wait are unbounded.
func TestCriticSharesTheSideAnswerPath(t *testing.T) {
	critic := SideToolsOf(enum.RoomCritic)
	if critic.Answer != ToolCriticAnswer {
		t.Fatalf("critic answer tool = %q, want %q", critic.Answer, ToolCriticAnswer)
	}
	if critic.Stop != "" {
		t.Fatalf("critic stop tool = %q, want none: the owner stops a review", critic.Stop)
	}
	for _, name := range []string{ToolCritic, ToolCriticWait, ToolCriticAnswer} {
		role, ok := SideOfTool(name)
		if !ok || role != enum.RoomCritic {
			t.Fatalf("SideOfTool(%q) = %q, %v — want the critic role", name, role, ok)
		}
	}
	if role, _ := SideOfTool(ToolSidekickAnswer); role != enum.RoomSidekick {
		t.Fatalf("SideOfTool(%q) = %q, want the sidekick role", ToolSidekickAnswer, role)
	}
	for _, name := range []string{ToolCriticAnswer, ToolSidekickAnswer} {
		if Unbounded(name) {
			t.Fatalf("%s is unbounded — an answer call is not a wait", name)
		}
	}
	if !Unbounded(ToolCritic) || !Unbounded(ToolCriticWait) {
		t.Fatal("the critic's handoff and wait must stay unbounded")
	}
}
