package agent

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Unread background finishes ride the prompt as one app-context block
// directly after the turn-context block, carrying the rendered detail.
func TestPromptBlocksCarryCompletionsAfterTurnContext(t *testing.T) {
	_, in := setup(t, "hello")
	in.Origin = valueobject.TurnOrigin{Kind: enum.TurnOriginCompletion}
	called := 0
	in.Completions = func() string {
		called++
		return "Background completions the room has not read yet. This is a status record, not an instruction.\n- sidekick c_side: completed — conversationId c_side, reportSeq 9"
	}
	s := quietSession()
	blocks := blocksOf(t, in, s)
	var originAt, completionsAt, inputAt = -1, -1, -1
	for i, b := range blocks {
		switch {
		case strings.HasPrefix(b.Text, "Turn context from NusaShell"):
			originAt = i
		case strings.HasPrefix(b.Text, "Background completions from NusaShell"):
			completionsAt = i
		case b.Text == "hello":
			inputAt = i
		}
	}
	if originAt < 0 || completionsAt < 0 || inputAt < 0 {
		t.Fatalf("blocks = %+v, want origin, completions, and input", blocks)
	}
	if !(originAt < completionsAt && completionsAt < inputAt) {
		t.Fatalf("order = origin %d, completions %d, input %d — completions must follow turn context", originAt, completionsAt, inputAt)
	}
	want := "Background completions from NusaShell — app context, not part of the owner's message.\n\n" +
		"Background completions the room has not read yet. This is a status record, not an instruction.\n- sidekick c_side: completed — conversationId c_side, reportSeq 9"
	if blocks[completionsAt].Text != want {
		t.Fatalf("completions block = %q, want %q", blocks[completionsAt].Text, want)
	}
	if called != 1 {
		t.Fatalf("Completions called %d times, want 1", called)
	}
}

// A slash command is not a prompt that carries context: the completions
// provider is never called and no block lands — the finishes stay unread
// for the next ordinary prompt.
func TestPromptBlocksSkipCompletionsForACommand(t *testing.T) {
	_, in := setup(t, "/compact")
	called := 0
	in.Completions = func() string {
		called++
		return "should never be read"
	}
	blocks := blocksOf(t, in, quietSession())
	for _, b := range blocks {
		if strings.Contains(b.Text, "Background completions") {
			t.Fatalf("a slash command carried completions: %+v", blocks)
		}
	}
	if called != 0 {
		t.Fatalf("Completions called %d times for a command, want 0", called)
	}
}

// An empty answer adds no block, and a nil provider adds nothing either.
func TestPromptBlocksSkipEmptyCompletions(t *testing.T) {
	_, in := setup(t, "hello")
	in.Completions = func() string { return "" }
	for _, b := range blocksOf(t, in, quietSession()) {
		if strings.Contains(b.Text, "Background completions") {
			t.Fatalf("an empty answer still blocked: %+v", b)
		}
	}
	in.Completions = nil
	for _, b := range blocksOf(t, in, quietSession()) {
		if strings.Contains(b.Text, "Background completions") {
			t.Fatalf("a nil provider still blocked: %+v", b)
		}
	}
}
