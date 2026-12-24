package job

import (
	"context"
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// statsSvc answers each call with scripted text; the first call also asks
// for the quiet tool so the turn runs a tool step before its final reply.
type statsSvc struct {
	calls   int
	respond func(call int, conv *aggregate.Conversation) error
}

func (s *statsSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) error {
	s.calls++
	if s.respond != nil {
		return s.respond(s.calls, conv)
	}
	m, err := entity.NewMessage(enum.RoleAssistant, "final answer")
	if err != nil {
		return err
	}
	conv.Append(m)
	return nil
}

func statsDeps(t *testing.T) (Deps, repository.Conversation) {
	t.Helper()
	convs := repoconversation.NewConversationRepository(t.TempDir())
	return Deps{Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       convs,
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}, convs
}

func statsRoom(t *testing.T, convs repository.Conversation, convID string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "hi")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(t.Context(), convID, user); err != nil {
		t.Fatal(err)
	}
	return conv
}

func storedAssistants(t *testing.T, convs repository.Conversation, convID string) []entity.Message {
	t.Helper()
	history, err := convs.LoadAt(t.Context(), convID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []entity.Message
	for _, m := range history {
		if m.Role() == enum.RoleAssistant {
			out = append(out, m)
		}
	}
	return out
}

// A tool step then a final answer: only the reply that closed the turn
// carries the measurement, and its answer tokens cover both steps' text.
func TestCompletedTurnStampsReplyStats(t *testing.T) {
	d, convs := statsDeps(t)
	conv := statsRoom(t, convs, "room-stats")
	svc := &statsSvc{respond: func(call int, conv *aggregate.Conversation) error {
		text := "final answer"
		if call == 1 {
			text = "working"
		}
		m, err := entity.NewMessage(enum.RoleAssistant, text)
		if err != nil {
			return err
		}
		if call == 1 {
			tc, err := entity.NewToolCall("c1", "quiet", `{}`, enum.TooltypeOrigin)
			if err != nil {
				return err
			}
			if err := m.AddToolCall(tc); err != nil {
				return err
			}
			m.SetFinishReason(enum.FinishReasonToolCalls)
		}
		conv.Append(m)
		return nil
	}}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"quiet": quietTool{}}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	assistants := storedAssistants(t, convs, conv.ID())
	if len(assistants) != 2 {
		t.Fatalf("assistant messages = %d, want the tool step and the final reply", len(assistants))
	}
	if !assistants[0].TurnStats().IsZero() {
		t.Fatalf("tool-step reply carries stats: %+v", assistants[0].TurnStats())
	}
	stats := assistants[1].TurnStats()
	if stats.IsZero() || stats.DurationMS < 1 {
		t.Fatalf("final reply stats = %+v, want a recorded duration", stats)
	}
	// "working" + "final answer" = 19 bytes → 19/4 = 4 estimated tokens.
	if stats.AnswerTokens != 4 {
		t.Fatalf("answerTokens = %d, want 4 (both steps' text / 4)", stats.AnswerTokens)
	}
}

// A turn that fails after a tool step leaves no measurement on any reply.
func TestFailedTurnRecordsNoStats(t *testing.T) {
	d, convs := statsDeps(t)
	conv := statsRoom(t, convs, "room-fail")
	svc := &statsSvc{respond: func(call int, conv *aggregate.Conversation) error {
		m, err := entity.NewMessage(enum.RoleAssistant, "working")
		if err != nil {
			return err
		}
		if call == 1 {
			tc, err := entity.NewToolCall("c1", "quiet", `{}`, enum.TooltypeOrigin)
			if err != nil {
				return err
			}
			if err := m.AddToolCall(tc); err != nil {
				return err
			}
			m.SetFinishReason(enum.FinishReasonToolCalls)
			conv.Append(m)
			return nil
		}
		conv.Append(m)
		return errors.New("provider exploded")
	}}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"quiet": quietTool{}}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("runTurn succeeded, want the provider failure")
	}
	for _, m := range storedAssistants(t, convs, conv.ID()) {
		if !m.TurnStats().IsZero() {
			t.Fatalf("failed turn reply %s carries stats %+v", m.ID(), m.TurnStats())
		}
	}
}

// A completed agent turn stamps its closing reply; a failed one does not.
func TestAgentTurnStampsReplyStats(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	stub := &agentJournalStub{}
	stub.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler) error {
		m, err := entity.NewMessage(enum.RoleAssistant, "agent says done")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)
	d.Convs = convs
	conv, input := agentRoom(t, d, "room-agent-stats", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	assistants := storedAssistants(t, convs, conv.ID())
	if len(assistants) != 1 {
		t.Fatalf("assistant messages = %d, want 1", len(assistants))
	}
	stats := assistants[0].TurnStats()
	if stats.IsZero() || stats.DurationMS < 1 {
		t.Fatalf("agent reply stats = %+v, want a recorded duration", stats)
	}
	// "agent says done" = 15 bytes → 15/4 = 3 estimated tokens.
	if stats.AnswerTokens != 3 {
		t.Fatalf("answerTokens = %d, want 3", stats.AnswerTokens)
	}
}

func TestAgentTurnFailureRecordsNoStats(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	stub := &agentJournalStub{}
	stub.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler) error {
		m, err := entity.NewMessage(enum.RoleAssistant, "partial words")
		if err != nil {
			return err
		}
		p.Conversation.Append(m)
		return errors.New("agent died")
	}
	d := honestDeps(t, stub)
	d.Convs = convs
	conv, input := agentRoom(t, d, "room-agent-fail", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err == nil {
		t.Fatal("runAgentTurn succeeded, want the agent failure")
	}
	for _, m := range storedAssistants(t, convs, conv.ID()) {
		if !m.TurnStats().IsZero() {
			t.Fatalf("failed agent reply %s carries stats %+v", m.ID(), m.TurnStats())
		}
	}
}
