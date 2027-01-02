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
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
)

// The one mapping every interrupted seal site shares: the context's named
// cause decides restart and owner-stop, a plain cancel is the caller
// leaving, and a live context that still failed is a broken stream.
func TestInterruptCauseMapping(t *testing.T) {
	live := context.Background()

	restartCtx, restart := context.WithCancelCause(context.Background())
	restart(dservice.ErrServerRestarted)
	userCtx, user := context.WithCancelCause(context.Background())
	user(dservice.ErrInterruptedByUser)
	plainCtx, plain := context.WithCancel(context.Background())
	plain()
	deadlineCtx, deadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer deadline()

	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want enum.InterruptCause
	}{
		{"restart", restartCtx, nil, enum.InterruptCauseRestart},
		{"owner stop", userCtx, nil, enum.InterruptCauseUser},
		{"plain cancel", plainCtx, nil, enum.InterruptCauseCallerGone},
		{"deadline", deadlineCtx, nil, enum.InterruptCauseCallerGone},
		{"dead ctx unnamed cause", plainCtx, context.Canceled, enum.InterruptCauseCallerGone},
		{"live ctx transport failure", live, errors.New("upstream reset"), enum.InterruptCauseTransient},
		{"nothing at all", live, nil, enum.InterruptCauseCallerGone},
	} {
		if got := interruptCause(tc.ctx, tc.err); got != tc.want {
			t.Fatalf("%s: interruptCause = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A settled provider reply the reply contract refused for carrying no
// deliverable answer is not a transport failure: the cause read from the
// contract's code is no-answer, never transient.
func TestInterruptCauseNoAnswerFromReplyContract(t *testing.T) {
	live := context.Background()
	msg, err := entity.NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	msg.SetFinishReason(enum.FinishReasonLength)
	refused := coretext.EmptyAnswerError(live, msg, false, "", nil)
	if refused == nil {
		t.Fatal("an answer-less reply settled with no refusal")
	}
	if got := interruptCause(live, refused); got != enum.InterruptCauseNoAnswer {
		t.Fatalf("interruptCause(empty answer refusal) = %q, want %q", got, enum.InterruptCauseNoAnswer)
	}
}

// turnTerminal precedence: a real error decides failed before any partial
// assistant transcript can claim interrupted; only a clean return lets an
// interrupted reply speak, and only a stop/restart/cancel interrupts an
// errored turn outright.
func TestTurnTerminalPrecedence(t *testing.T) {
	interruptedAssistant := func(t *testing.T) *aggregate.Conversation {
		t.Helper()
		conv, err := aggregate.NewConversation("room")
		if err != nil {
			t.Fatal(err)
		}
		msg, err := entity.NewMessage(enum.RoleAssistant, "partial answer")
		if err != nil {
			t.Fatal(err)
		}
		msg.SetFinishReason(enum.FinishReasonInterrupted)
		conv.Append(msg)
		return conv
	}
	completeAssistant := func(t *testing.T) *aggregate.Conversation {
		t.Helper()
		conv, err := aggregate.NewConversation("room")
		if err != nil {
			t.Fatal(err)
		}
		msg, err := entity.NewMessage(enum.RoleAssistant, "full answer")
		if err != nil {
			t.Fatal(err)
		}
		msg.SetFinishReason(enum.FinishReasonStop)
		conv.Append(msg)
		return conv
	}

	for _, tc := range []struct {
		name string
		err  error
		conv func(t *testing.T) *aggregate.Conversation
		want string
	}{
		{"non-upstream 502 with interrupted reply", apperror.New(502, "upstream died", errors.New("boom")), interruptedAssistant, "failed"},
		{"upstream 408 with interrupted reply", apperror.FromStatus(408, "provider request timed out", context.DeadlineExceeded), interruptedAssistant, "failed"},
		{"owner stop with interrupted reply", dservice.ErrInterruptedByUser, interruptedAssistant, "interrupted"},
		{"context cancel with interrupted reply", context.Canceled, interruptedAssistant, "interrupted"},
		{"clean return with interrupted reply", nil, interruptedAssistant, "interrupted"},
		{"clean return with complete reply", nil, completeAssistant, "completed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv := tc.conv(t)
			if got := turnTerminal(tc.err, conv, 0); got != tc.want {
				t.Fatalf("turnTerminal = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUpstream408IsFailedRatherThanInterrupted(t *testing.T) {
	err := apperror.FromStatus(408, "provider request timed out", context.DeadlineExceeded)
	if interruptedTurn(err) {
		t.Fatal("an upstream HTTP 408 must not be classified as a canceled turn")
	}
	conv, _ := aggregate.NewConversation("room")
	if got := turnTerminal(err, conv, 0); got != "failed" {
		t.Fatalf("upstream 408 terminal = %q, want failed", got)
	}
}

// A turn cut while its tools run seals the room interrupted with the cause
// the context names, and the stored record carries it for the reload a
// client makes before it offers Continue. The owner's Stop names itself;
// a plain cancel — a closed tab, a dropped socket — is caller-gone.
func TestRunTurnCancelStoresNamedInterruption(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(context.CancelCauseFunc)
		want enum.InterruptCause
	}{
		{"owner stop", func(c context.CancelCauseFunc) { c(dservice.ErrInterruptedByUser) }, enum.InterruptCauseUser},
		{"caller gone", func(c context.CancelCauseFunc) { c(nil) }, enum.InterruptCauseCallerGone},
		{"restart", func(c context.CancelCauseFunc) { c(dservice.ErrServerRestarted) }, enum.InterruptCauseRestart},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := canceledTurnInterruption(t, tc.stop)
			if got.Cause != tc.want {
				t.Fatalf("stored cause = %q, want %q", got.Cause, tc.want)
			}
			if got.At.IsZero() {
				t.Fatal("stored interruption has no time")
			}
		})
	}
}

// canceledTurnInterruption drives one turn whose first tool cancels the ctx
// with the given stop, then reads the room's stored outcome back.
func canceledTurnInterruption(t *testing.T, stop func(context.CancelCauseFunc)) valueobject.TurnInterruption {
	t.Helper()
	repo := repoconversation.NewConversationRepository(t.TempDir())
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       honoringConvs{repo},
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv, _ := aggregate.NewConversation("room")
	user, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(user)
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(t.Context(), "room", user); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"push": cancelCauseTool{schema: schema, do: func() { stop(cancel) }},
	}}
	svc := &twoPendingSvc{}
	_ = d.runTurn(ctx, "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
	stored, err := repo.Load(context.Background(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Terminal() != "interrupted" {
		t.Fatalf("terminal = %q, want interrupted", stored.Terminal())
	}
	got, ok := stored.Interruption()
	if !ok {
		t.Fatal("no stored interruption")
	}
	return got
}

// cancelCauseTool cancels the turn ctx mid-execution — the shape of a stop
// landing inside a running tool.
type cancelCauseTool struct {
	schema valueobject.ToolSchema
	do     func()
}

func (t cancelCauseTool) Schema() valueobject.ToolSchema { return t.schema }
func (t cancelCauseTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.do()
	return dservice.ToolResult{}, ctx.Err()
}
