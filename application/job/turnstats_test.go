package job

import (
	"context"
	"errors"
	"testing"
	"time"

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
// respond sees the turn's event handler so a script can stream deltas the
// way a real adapter does.
type statsSvc struct {
	calls   int
	respond func(call int, conv *aggregate.Conversation, on event.TurnEventHandler) (entity.TextReply, error)
}

func (s *statsSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, on event.TurnEventHandler) (entity.TextReply, error) {
	s.calls++
	if s.respond != nil {
		return s.respond(s.calls, conv, on)
	}
	m, err := entity.NewMessage(enum.RoleAssistant, "final answer")
	if err != nil {
		return entity.TextReply{}, err
	}
	return entity.TextReply{Message: &m}, nil
}

func statsDeps(t *testing.T) (Deps, repository.Conversation) {
	t.Helper()
	convs := repoconversation.NewConversationRepository(t.TempDir())
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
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

// buildTool holds the turn, as a build or a search does.
type buildTool struct{ quietTool }

func (b buildTool) Execute(ctx context.Context, call entity.ToolCall, emit dservice.ToolEmitter) (dservice.ToolResult, error) {
	time.Sleep(300 * time.Millisecond)
	return b.quietTool.Execute(ctx, call, emit)
}

// A tool step then a final answer: only the reply that closed the turn
// carries the measurement. Its tokens are what the provider reported for both
// requests and its model time is those requests, not the tool between them.
func TestCompletedTurnStampsReplyStats(t *testing.T) {
	d, convs := statsDeps(t)
	conv := statsRoom(t, convs, "room-stats")
	svc := &statsSvc{respond: func(call int, _ *aggregate.Conversation, on event.TurnEventHandler) (entity.TextReply, error) {
		time.Sleep(20 * time.Millisecond)
		on(event.NewDeltaEvent("final answer"))
		m, err := entity.NewMessage(enum.RoleAssistant, "final answer")
		if err != nil {
			return entity.TextReply{}, err
		}
		if call == 1 {
			tc, err := entity.NewToolCall("c1", "quiet", `{}`, enum.TooltypeOrigin)
			if err != nil {
				return entity.TextReply{}, err
			}
			if err := m.AddToolCall(tc); err != nil {
				return entity.TextReply{}, err
			}
			m.SetFinishReason(enum.FinishReasonToolCalls)
		}
		usage, err := valueobject.NewUsage(10, 0, 0, 100*call)
		if err != nil {
			return entity.TextReply{}, err
		}
		return entity.TextReply{Message: &m, Usage: usage}, nil
	}}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"quiet": buildTool{}}}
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
	if stats.OutputTokens != 300 {
		t.Fatalf("outputTokens = %d, want both requests' reported 300", stats.OutputTokens)
	}
	if stats.ModelMS < 40 || stats.DurationMS-stats.ModelMS < 290 {
		t.Fatalf("stats = %+v, want both requests timed and the 300ms tool left out", stats)
	}
}

// A provider that reports no usage leaves an estimate over what streamed,
// reasoning included, and one update is enough to be measured.
func TestCompletedTurnEstimatesUnreportedOutput(t *testing.T) {
	d, convs := statsDeps(t)
	conv := statsRoom(t, convs, "room-stats-single")
	svc := &statsSvc{respond: func(_ int, _ *aggregate.Conversation, on event.TurnEventHandler) (entity.TextReply, error) {
		time.Sleep(5 * time.Millisecond)
		on(event.NewReasoningEvent("thinking"))
		on(event.NewDeltaEvent("final answer"))
		m, err := entity.NewMessage(enum.RoleAssistant, "final answer")
		if err != nil {
			return entity.TextReply{}, err
		}
		return entity.TextReply{Message: &m}, nil
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	stats := storedAssistants(t, convs, conv.ID())[0].TurnStats()
	// 8 bytes of reasoning + 12 of answer = 20/4.
	if stats.OutputTokens != 5 || stats.ModelMS <= 0 {
		t.Fatalf("stats = %+v, want 5 estimated tokens over a measured time", stats)
	}
}

// A turn that fails after a tool step leaves no measurement on any reply.
func TestFailedTurnRecordsNoStats(t *testing.T) {
	d, convs := statsDeps(t)
	conv := statsRoom(t, convs, "room-fail")
	svc := &statsSvc{respond: func(call int, _ *aggregate.Conversation, _ event.TurnEventHandler) (entity.TextReply, error) {
		m, err := entity.NewMessage(enum.RoleAssistant, "working")
		if err != nil {
			return entity.TextReply{}, err
		}
		if call == 1 {
			tc, err := entity.NewToolCall("c1", "quiet", `{}`, enum.TooltypeOrigin)
			if err != nil {
				return entity.TextReply{}, err
			}
			if err := m.AddToolCall(tc); err != nil {
				return entity.TextReply{}, err
			}
			m.SetFinishReason(enum.FinishReasonToolCalls)
			return entity.TextReply{Message: &m}, nil
		}
		return entity.TextReply{Message: &m}, errors.New("provider exploded")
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

// A completed agent turn stamps its closing reply with the model time and
// token count the session's finished report measured; a report without them
// records none. d.Calls stays nil, so no
// telemetry row is written either way.
func TestAgentTurnStampsReplyStats(t *testing.T) {
	for _, tc := range []struct {
		name       string
		promptFn   func(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error
		wantModel  int64
		wantTokens int
	}{
		{
			name: "measured",
			promptFn: func(_ context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
				on(event.NewDeltaEvent("agent "))
				on(event.NewDeltaEvent("says done"))
				on(event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{},
					valueobject.AgentTurnTelemetry{ModelMS: 12, StreamedTokens: 3}, nil))
				m, err := entity.NewMessage(enum.RoleAssistant, "agent says done")
				if err != nil {
					return err
				}
				m.SetFinishReason(enum.FinishReasonStop)
				p.Conversation.Append(m)
				return nil
			},
			wantModel:  12,
			wantTokens: 3,
		},
		{
			name: "unmeasured",
			promptFn: func(_ context.Context, p dservice.AgentPrompt, on event.TurnEventHandler) error {
				on(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
				m, err := entity.NewMessage(enum.RoleAssistant, "agent says done")
				if err != nil {
					return err
				}
				m.SetFinishReason(enum.FinishReasonStop)
				p.Conversation.Append(m)
				return nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			convs := repoconversation.NewConversationRepository(dir)
			stub := &agentJournalStub{}
			stub.promptFn = tc.promptFn
			d := honestDeps(t, stub)
			d.Convs = convs
			conv, input := agentRoom(t, d, "room-agent-stats-"+tc.name, "hello")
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
			if stats.OutputTokens != tc.wantTokens || stats.ModelMS != tc.wantModel {
				t.Fatalf("stats = %+v, want %d tokens over %d ms", stats, tc.wantTokens, tc.wantModel)
			}
		})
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
