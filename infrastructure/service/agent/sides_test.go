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

const sidesBlockPrefix = "From NusaShell — what your fusion's sides can take in"

func sidesBlocks(t *testing.T, rt *Runtime, s *session, text, sides string) []acp.ContentBlock {
	t.Helper()
	msg, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	blocks, _ := rt.promptBlocks(context.Background(), dservice.AgentPrompt{Conversation: conv, Inputs: []entity.Message{msg}, FusionSides: sides}, s)
	return blocks
}

// countSides counts the blocks that carry the fusion-sides note — both
// the standing text and its revocation say "fusion's sides".
func countSides(blocks []acp.ContentBlock) int {
	n := 0
	for _, b := range blocks {
		if strings.Contains(b.Text, "fusion's sides") {
			n++
		}
	}
	return n
}

// The fusion-sides block goes to a session once, is not re-sent while
// unchanged, is re-sent when it changes, and is revoked in words when the
// thread stops leading a fusion — the same seen-marking Prompt applies
// once the agent answers.
func TestPromptBlocksFusionSidesLifecycle(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Workspace: workspacerepo.NewLocal()})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	s := quietSession()

	const v1 = "## What your sides can take in\n\n- Sidekick, `m1`: reads text and images."
	blocks := sidesBlocks(t, rt, s, "hello", v1)
	if countSides(blocks) != 1 {
		t.Fatalf("first prompt sides blocks = %+v", blocks)
	}
	for _, b := range blocks {
		if strings.HasPrefix(b.Text, sidesBlockPrefix) && !strings.Contains(b.Text, "reads text and images") {
			t.Fatalf("sides block lacks the standing text: %q", b.Text)
		}
	}
	// The agent answered: Prompt marks the note seen.
	s.sidesSeen = v1
	if n := countSides(sidesBlocks(t, rt, s, "again", v1)); n != 0 {
		t.Fatalf("unchanged sides re-sent %d times", n)
	}
	// A change is sent again.
	const v2 = "## What your sides can take in\n\n- Sidekick, `m1`: reads text only. It cannot see images."
	if n := countSides(sidesBlocks(t, rt, s, "third", v2)); n != 1 {
		t.Fatalf("changed sides blocks = %d, want 1", n)
	}
	s.sidesSeen = v2
	// The fusion is gone: the note is revoked in words exactly once.
	removed := sidesBlocks(t, rt, s, "fourth", "")
	if countSides(removed) != 1 {
		t.Fatalf("removal blocks = %+v", removed)
	}
	found := false
	for _, b := range removed {
		if strings.Contains(b.Text, "what you were told about your fusion's sides no longer applies") {
			found = true
		}
	}
	if !found {
		t.Fatalf("revocation block missing: %+v", removed)
	}
	s.sidesSeen = ""
	if n := countSides(sidesBlocks(t, rt, s, "fifth", "")); n != 0 {
		t.Fatalf("cleared sides re-revoked %d times", n)
	}
	// A session that never saw a note gets nothing when there is none.
	fresh := quietSession()
	if n := countSides(sidesBlocks(t, rt, fresh, "hi", "")); n != 0 {
		t.Fatalf("sides-less session got %d sides blocks", n)
	}
}

// A completed compaction clears what the session read, so the next prompt
// carries the sides note again with its current text.
func TestCompactionResendsFusionSides(t *testing.T) {
	rt, s, h := compactionRig(t)
	const v1 = "## What your sides can take in\n\n- Sidekick, `m1`: reads text and images."
	s.sidesSeen = v1

	blocks := sidesBlocks(t, rt, s, "before", v1)
	if n := countSides(blocks); n != 0 {
		t.Fatalf("seen sides re-sent before compaction: %d", n)
	}

	deliverCompaction(h, s.acpID, "c1", "completed")

	again := sidesBlocks(t, rt, s, "after", v1)
	if n := countSides(again); n != 1 {
		t.Fatalf("after compaction sides blocks = %d, want 1", n)
	}
	for _, b := range again {
		if strings.HasPrefix(b.Text, sidesBlockPrefix) && !strings.Contains(b.Text, "reads text and images") {
			t.Fatalf("resent block lacks the note: %q", b.Text)
		}
	}
}
