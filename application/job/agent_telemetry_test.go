package job

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// telemetryFake captures the model_calls rows a turn records.
type telemetryFake struct{ recs []valueobject.ModelCall }

func (f *telemetryFake) Record(_ context.Context, c valueobject.ModelCall) error {
	f.recs = append(f.recs, c)
	return nil
}

func (f *telemetryFake) List(context.Context, drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	return nil, nil
}

func (f *telemetryFake) Usage(context.Context, drepo.UsageQuery) (valueobject.UsageReport, error) {
	return valueobject.UsageReport{}, nil
}

func (f *telemetryFake) Prune(context.Context, time.Time) (int64, error) { return 0, nil }

// An agent turn records one agent row whose usage is the sum of the
// finished reports that attempt applied — through the real job path.
func TestAgentTurnRecordsTelemetryRow(t *testing.T) {
	u1 := mustUsage(t, 100, 900, 30, 50)
	u2 := mustUsage(t, 10, 0, 0, 5)
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
		p.Conversation.SetAgentSession("sess-1")
		on(event.NewFinishedEvent(enum.FinishReasonStop, u1))
		on(event.NewFinishedEvent(enum.FinishReasonStop, u2))
		m, err := entity.NewMessage(enum.RoleAssistant, "agent reply")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)
	calls := &telemetryFake{}
	d.Calls = calls
	conv, input := agentRoom(t, d, "room-telemetry", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, "opus-4"); err != nil {
		t.Fatal(err)
	}
	if len(calls.recs) != 1 {
		t.Fatalf("recorded rows = %d, want one per Prompt attempt", len(calls.recs))
	}
	rec := calls.recs[0]
	if rec.Runtime != enum.RuntimeAgent || rec.RuntimeID != "claude" {
		t.Fatalf("runtime attribution: %+v", rec)
	}
	if rec.Model != "opus-4" || rec.ConversationID != "room-telemetry" || rec.Purpose != enum.CallPurposeTurn {
		t.Fatalf("identity: %+v", rec)
	}
	if rec.Failed || rec.StatusCode != 0 || rec.CostUSD != nil {
		t.Fatalf("success row must carry no failure and no cost: %+v", rec)
	}
	if rec.Input != 110 || rec.CacheRead != 900 || rec.CacheWrite != 30 || rec.Output != 55 {
		t.Fatalf("summed usage: %+v", rec)
	}
	if rec.At.IsZero() || rec.DurationMS < 0 {
		t.Fatalf("timing: %+v", rec)
	}
}

// A failed attempt records a failed row with the status/kind/message,
// through the same path.
func TestAgentTurnRecordsFailedRow(t *testing.T) {
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
		p.Conversation.SetAgentSession("sess-1")
		return apperror.New(502, "agent turn failed", nil)
	}
	d := honestDeps(t, stub)
	calls := &telemetryFake{}
	d.Calls = calls
	conv, input := agentRoom(t, d, "room-telemetry-fail", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err == nil {
		t.Fatal("a failed prompt returned nil")
	}
	if len(calls.recs) != 1 {
		t.Fatalf("recorded rows = %d, want 1", len(calls.recs))
	}
	rec := calls.recs[0]
	if !rec.Failed || rec.StatusCode != 502 || rec.ErrorKind != "bad_gateway" || rec.Error != "agent turn failed" {
		t.Fatalf("failed row: %+v", rec)
	}
	if rec.RuntimeID != "claude" || rec.Purpose != enum.CallPurposeTurn {
		t.Fatalf("attribution: %+v", rec)
	}
}
