package job

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A pending completion reaches an agent room's prompt as rendered detail —
// the reportSeq the wake's status line leaves out — and the turn clears
// exactly the keys it carried once the conversation saved.
func TestAgentTurnCarriesAndClearsCompletions(t *testing.T) {
	completions := &stubCompletions{pending: []dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9",
	}}}
	stub := &promptStub{}
	var answers []string
	stub.fn = func(p dservice.AgentPrompt, _ int, _ event.TurnEventHandler) error {
		if p.Completions == nil {
			t.Error("AgentPrompt.Completions is nil on an agent turn")
			return nil
		}
		answers = append(answers, p.Completions())
		return nil
	}
	d := honestDeps(t, stub)
	d.Completions = completions
	conv, input := agentRoom(t, d, "room-comp", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginCompletion}, ""); err != nil {
		t.Fatal(err)
	}
	if len(answers) != 1 {
		t.Fatalf("prompt calls = %d, want 1", len(answers))
	}
	for _, want := range []string{"sidekick c_side: completed", "reportSeq 9"} {
		if !strings.Contains(answers[0], want) {
			t.Fatalf("completions answer lacks %q: %q", want, answers[0])
		}
	}
	wantKeys := [][]string{{"sidekick\x00c_side\x00turn:t_1"}}
	if len(completions.cleared) != 1 || !slices.Equal(completions.cleared[0], wantKeys[0]) {
		t.Fatalf("cleared = %v, want %v", completions.cleared, wantKeys)
	}
}

// A failed turn clears nothing: the record stays pending for the next one.
func TestAgentTurnFailureKeepsCompletionsPending(t *testing.T) {
	completions := &stubCompletions{pending: []dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9",
	}}}
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, _ event.TurnEventHandler) error {
		if p.Completions != nil {
			_ = p.Completions()
		}
		return errors.New("agent exploded")
	}
	d := honestDeps(t, stub)
	d.Completions = completions
	conv, input := agentRoom(t, d, "room-comp-fail", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err == nil {
		t.Fatal("the turn succeeded, want the agent's failure")
	}
	if len(completions.cleared) != 0 {
		t.Fatalf("a failed turn cleared %v", completions.cleared)
	}
	if len(completions.pending) != 1 {
		t.Fatalf("pending = %v, want the record kept", completions.pending)
	}
}

// A rate-limited attempt that retries carries the same unread finishes on
// every attempt — nothing is cleared until one saves — and the steering
// follow-up sees only what is new.
func TestAgentTurnRetryAndFollowUpReadCompletions(t *testing.T) {
	shortenBackoff(t, 0)
	completions := &stubCompletions{pending: []dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9",
	}}}
	stub := &promptStub{}
	var answers []string
	stub.fn = func(p dservice.AgentPrompt, n int, _ event.TurnEventHandler) error {
		if p.Completions != nil {
			answers = append(answers, p.Completions())
		}
		if n == 0 {
			return rateLimited("slow down", 0)
		}
		return nil
	}
	d := honestDeps(t, stub)
	d.Completions = completions
	conv, input := agentRoom(t, d, "room-comp-retry", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	// The rate-limited first attempt and the retry each read the pending
	// set; the stub's pending never shrinks, so both answers carry it.
	if len(answers) != 2 {
		t.Fatalf("prompt calls = %d, want the attempt plus its retry", len(answers))
	}
	for i, a := range answers {
		if !strings.Contains(a, "reportSeq 9") {
			t.Fatalf("attempt %d's completions answer lacks the detail: %q", i, a)
		}
	}
	if len(completions.cleared) != 1 {
		t.Fatalf("cleared = %v, want exactly one clear after the saved turn", completions.cleared)
	}
}

// A normal owner turn on an agent room reads and clears pending finishes
// the same way — they ride the prompt, not a wake.
func TestAgentOwnerTurnReadsCompletions(t *testing.T) {
	completions := &stubCompletions{pending: []dservice.Completion{{
		Source: "session", ID: "s_1", Status: "exited", Detail: "exit 0",
	}}}
	stub := &promptStub{}
	var answer string
	called := false
	stub.fn = func(p dservice.AgentPrompt, _ int, _ event.TurnEventHandler) error {
		called = true
		if p.Completions != nil {
			answer = p.Completions()
		}
		return nil
	}
	d := honestDeps(t, stub)
	d.Completions = completions
	conv, input := agentRoom(t, d, "room-comp-owner", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if !called || !strings.Contains(answer, "session s_1: exited") {
		t.Fatalf("owner turn's completions = %q (called %v)", answer, called)
	}
	wantKeys := [][]string{{"session\x00s_1"}}
	if len(completions.cleared) != 1 || !slices.Equal(completions.cleared[0], wantKeys[0]) {
		t.Fatalf("cleared = %v, want %v", completions.cleared, wantKeys)
	}
}

// A room with nothing pending adds nothing: the provider is never asked and
// no keys are cleared.
func TestAgentTurnWithoutPendingCompletions(t *testing.T) {
	completions := &stubCompletions{}
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, _ event.TurnEventHandler) error {
		if p.Completions == nil {
			return nil
		}
		if got := p.Completions(); got != "" {
			t.Errorf("empty pending answered %q", got)
		}
		return nil
	}
	d := honestDeps(t, stub)
	d.Completions = completions
	conv, input := agentRoom(t, d, "room-comp-empty", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if len(completions.cleared) != 0 {
		t.Fatalf("cleared = %v, want none", completions.cleared)
	}
}
