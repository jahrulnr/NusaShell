package job

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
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

// What an initial prompt rendered becomes a durable harness reminder before
// the records acknowledge: a reopened transcript still shows the reportSeq
// the prompt carried, and the pending set drains exactly once.
func TestAgentPromptCompletionPersistsReminder(t *testing.T) {
	pending := []dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9",
	}}
	comp := &safeCompletions{}
	comp.setPending(pending)
	stub := &promptStub{}
	var answer string
	stub.fn = func(p dservice.AgentPrompt, _ int, _ event.TurnEventHandler) error {
		if p.Completions != nil {
			answer = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	d := honestDeps(t, stub)
	d.Completions = comp
	conv, input := agentRoom(t, d, "room-prompt-reminder", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginCompletion}, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answer, "reportSeq 9") {
		t.Fatalf("prompt completions = %q, want the rendered detail", answer)
	}
	want := entity.ReminderText(entity.RecordReminder(CompletionRecord, RenderCompletions(pending)))
	lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9")
	if len(lines) != 1 {
		t.Fatalf("harness reminder lines = %d, want exactly 1", len(lines))
	}
	if lines[0].UserType() != enum.LLMUserTypeHarness || lines[0].Content() != want {
		t.Fatalf("stored reminder = type %q content %q", lines[0].UserType(), lines[0].Content())
	}
	if comp.clearCount() != 1 || !slices.Equal(comp.cleared[0], []string{"sidekick\x00c_side\x00turn:t_1"}) {
		t.Fatalf("cleared = %v, want one acknowledgement of the rendered keys", comp.cleared)
	}
	if comp.pendingCount() != 0 {
		t.Fatalf("pending = %d, want the rendered records acknowledged", comp.pendingCount())
	}
}

// A prompt that fails before the agent could read its completions persists
// no reminder and acknowledges nothing — the record stays pending for the
// next turn.
func TestAgentFailedPromptKeepsCompletionPending(t *testing.T) {
	comp := &safeCompletions{}
	comp.setPending(steerCompPending)
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, _ event.TurnEventHandler) error {
		if p.Completions != nil {
			_ = p.Completions()
		}
		return errors.New("agent exploded")
	}
	d := honestDeps(t, stub)
	d.Completions = comp
	conv, input := agentRoom(t, d, "room-prompt-fail", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err == nil {
		t.Fatal("the turn succeeded, want the agent's failure")
	}
	if comp.clearCount() != 0 {
		t.Fatalf("a failed prompt acknowledged %v", comp.cleared)
	}
	if comp.pendingCount() != 1 {
		t.Fatalf("pending = %d, want the record kept", comp.pendingCount())
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 0 {
		t.Fatalf("a failed prompt persisted %d reminder lines", len(lines))
	}
}

// When the reminder's durable write fails, the records stay pending and the
// error surfaces — nothing acknowledges a receipt that never committed.
func TestAgentPromptReminderPersistFailureKeepsPending(t *testing.T) {
	comp := &safeCompletions{}
	comp.setPending(steerCompPending)
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, _ event.TurnEventHandler) error {
		if p.Completions != nil {
			_ = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	d := honestDeps(t, stub)
	d.Completions = comp
	conv, input := agentRoom(t, d, "room-prompt-persist-fail", "hello")
	d.Convs = &scriptedAppendConvs{
		Conversation: d.Convs,
		results: []struct {
			committed bool
			err       error
		}{{committed: false, err: errors.New("disk full")}},
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err == nil {
		t.Fatal("the turn succeeded, want the persistence failure")
	}
	if comp.clearCount() != 0 {
		t.Fatalf("an uncommitted reminder acknowledged %v", comp.cleared)
	}
	if comp.pendingCount() != 1 {
		t.Fatalf("pending = %d, want the record kept", comp.pendingCount())
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 0 {
		t.Fatalf("the failed write left %d reminder lines", len(lines))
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
