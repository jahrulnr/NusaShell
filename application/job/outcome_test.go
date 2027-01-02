package job

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// toolThenAnswerSvc asks for one tool, then answers, recording the stored
// terminal word each call reads — what a list would show had the process
// died at that moment.
type toolThenAnswerSvc struct {
	convs *repoconversation.ConversationRepository
	seen  []string
}

func (s *toolThenAnswerSvc) Send(ctx context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	info, err := s.convs.Info(ctx, conv.ID())
	if err != nil {
		return tr, err
	}
	s.seen = append(s.seen, info.Terminal)
	if len(s.seen) == 1 {
		m, err := entity.NewMessage(enum.RoleAssistant, "")
		if err != nil {
			return tr, err
		}
		call, err := entity.NewToolCall("t1", "not_offered", `{}`, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		if err := m.AddToolCall(call); err != nil {
			return tr, err
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
		tr.Message = &m
		return tr, nil
	}
	m, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		return tr, err
	}
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

func outcomeRoom(t *testing.T, d Deps, prior string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetTerminal(prior)
	user, err := entity.NewMessage(enum.RoleUser, "check the disk")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), user); err != nil {
		t.Fatal(err)
	}
	return conv
}

// A turn is running on disk from its first step until it records its
// outcome: a process that dies before the model's request, or while the
// tools it asked for run, must not leave the previous turn's completed —
// or this step's tool request — reading as a finished turn.
func TestATurnStoresRunningUntilItsOutcome(t *testing.T) {
	convs := repoconversation.NewConversationRepository(t.TempDir())
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), SummaryTool: mustSummaryTool(t), Convs: convs, Config: config.ConversationConfig{MaxTurnStep: 4}}
	conv := outcomeRoom(t, d, "completed")
	svc := &toolThenAnswerSvc{convs: convs}
	if err := d.runTurn(t.Context(), conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if len(svc.seen) != 2 || svc.seen[0] != "running" || svc.seen[1] != "running" {
		t.Fatalf("stored terminal during the turn = %v, want [running running]", svc.seen)
	}
	info, err := convs.Info(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.Terminal != "completed" {
		t.Fatalf("terminal after the answer = %q, want completed", info.Terminal)
	}
}

// brokenSvc fails before writing anything.
type brokenSvc struct{ err error }

func (b brokenSvc) Send(_ context.Context, _ *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	return tr, b.err
}

// A turn that returns before recording an outcome — here a cancel caught at
// the top of a step — never leaves running behind.
func TestACanceledTurnSettlesRunning(t *testing.T) {
	convs := repoconversation.NewConversationRepository(t.TempDir())
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), SummaryTool: mustSummaryTool(t), Convs: convs, Config: config.ConversationConfig{MaxTurnStep: 2}}
	conv := outcomeRoom(t, d, "completed")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.runTurn(ctx, conv.ID(), conv, EnvironmentBundle{}, nil, entity.Model{}, brokenSvc{err: context.Canceled}, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("a canceled turn reported success")
	}
	if info, err := convs.Info(t.Context(), conv.ID()); err != nil || info.Terminal != "interrupted" {
		t.Fatalf("canceled turn terminal = %q (%v), want interrupted", info.Terminal, err)
	}
}
