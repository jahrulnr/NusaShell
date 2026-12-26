package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	workspacerepo "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

func briefBlocks(t *testing.T, rt *Runtime, s *session, text, brief string) []acp.ContentBlock {
	t.Helper()
	msg, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	blocks, _ := rt.promptBlocks(context.Background(), dservice.AgentPrompt{Conversation: conv, Inputs: []entity.Message{msg}, ContactBrief: brief}, s)
	return blocks
}

func countBrief(blocks []acp.ContentBlock) int {
	n := 0
	for _, b := range blocks {
		if strings.HasPrefix(b.Text, "Contact brief from NusaShell") {
			n++
		}
	}
	return n
}

// The contact brief block goes to a session once, is not re-sent while
// unchanged, is re-sent when it changes, and is revoked in words when
// removed — the same seen-marking Prompt applies once the agent answers.
func TestPromptBlocksContactBriefLifecycle(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Workspace: workspacerepo.NewLocal()})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	s := quietSession()

	const v1 = "Chat contact: this chat is with Ana.\n\nformal Indonesian"
	blocks := briefBlocks(t, rt, s, "hello", v1)
	if countBrief(blocks) != 1 {
		t.Fatalf("first prompt brief blocks = %+v", blocks)
	}
	for _, b := range blocks {
		if strings.HasPrefix(b.Text, "Contact brief from NusaShell") && !strings.Contains(b.Text, "formal Indonesian") {
			t.Fatalf("brief block lacks the standing text: %q", b.Text)
		}
	}
	// The agent answered: Prompt marks the brief seen.
	s.briefSeen = v1
	if n := countBrief(briefBlocks(t, rt, s, "again", v1)); n != 0 {
		t.Fatalf("unchanged brief re-sent %d times", n)
	}
	// A change is sent again.
	const v2 = "Chat contact: this chat is with Ana.\n\ncasual Indonesian now"
	if n := countBrief(briefBlocks(t, rt, s, "third", v2)); n != 1 {
		t.Fatalf("changed brief blocks = %d, want 1", n)
	}
	s.briefSeen = v2
	// Removal is revoked in words exactly once.
	removed := briefBlocks(t, rt, s, "fourth", "")
	if countBrief(removed) != 1 {
		t.Fatalf("removal blocks = %+v", removed)
	}
	for _, b := range removed {
		if strings.HasPrefix(b.Text, "Contact brief from NusaShell") && !strings.Contains(b.Text, "removed the contact brief") {
			t.Fatalf("removal block: %q", b.Text)
		}
	}
	s.briefSeen = ""
	if n := countBrief(briefBlocks(t, rt, s, "fifth", "")); n != 0 {
		t.Fatalf("cleared brief re-revoked %d times", n)
	}
	// No brief was ever seen: nothing is sent.
	fresh := quietSession()
	if n := countBrief(briefBlocks(t, rt, fresh, "hi", "")); n != 0 {
		t.Fatalf("brief-less session got %d brief blocks", n)
	}
}
