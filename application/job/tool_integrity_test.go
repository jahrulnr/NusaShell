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
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// A provider can answer finish_reason=tool_calls while every call it
// streamed had malformed/truncated arguments. Adapters intentionally
// drop incomplete calls, so the appended assistant message carries the
// finish reason but zero calls. That is not "the model is done": nothing
// executable followed, and the turn must fail loudly instead of
// persisting an empty assistant message.
type emptyToolCallSvc struct{}

func (s *emptyToolCallSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	m.SetFinishReason(enum.FinishReasonToolCalls)
	tr.Message = &m
	return tr, nil
}

func TestRunTurnRejectsToolCallFinishWithoutCalls(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, &emptyToolCallSvc{}, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("finish_reason=tool_calls with zero calls must fail the turn")
	}
}

// A canceled stream can append the text that already arrived before the
// caller stopped it. That partial reply must carry an interrupted
// finish marker — otherwise a reload cannot distinguish it from a
// complete answer whose provider omitted finish_reason.
type canceledPartialSvc struct{}

func (s *canceledPartialSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	m, _ := entity.NewMessage(enum.RoleAssistant, "partial answer")
	tr.Message = &m
	return tr, apperror.New(408, "turn canceled", context.Canceled)
}

func TestRunTurnStampsInterruptedFinishOnPartialReply(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, &canceledPartialSvc{}, nil, nil, valueobject.TurnOrigin{})
	if code := apperror.As(err).StatusCode(); code != 408 {
		t.Fatalf("canceled turn → %v (status %d), want 408", err, code)
	}
	if got := conv.Last().FinishReason(); got == "" {
		t.Fatal("persisted partial reply has no interrupted finish marker")
	}
}
