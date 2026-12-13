package event

import (
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestTurnEventKinds(t *testing.T) {
	d := NewDeltaEvent("chunk")
	if d.Kind() != enum.TurnEventDelta || d.Delta() != "chunk" {
		t.Fatalf("delta event malformed: %+v", d)
	}
	if d.ToolCall().ID() != "" || d.Err() != nil {
		t.Fatal("delta event must carry only delta payload")
	}

	tc, _ := entity.NewToolCall("c", "n", "{}", enum.TooltypeOrigin)
	te := NewToolCallEvent(tc)
	if te.Kind() != enum.TurnEventToolCall || te.ToolCall().ID() != "c" {
		t.Fatalf("tool call event malformed: %+v", te)
	}
	tr := NewToolResultEvent(tc, true)
	if tr.Kind() != enum.TurnEventToolResult || tr.ToolCall().ID() != "c" || !tr.ToolFailed() {
		t.Fatalf("tool result event malformed: %+v", tr)
	}

	u, _ := valueobject.NewUsage(1, 2, 3, 4)
	fe := NewFinishedEvent(enum.FinishReasonStop, u)
	if fe.Kind() != enum.TurnEventFinished || fe.FinishReason() != enum.FinishReasonStop ||
		fe.Usage().Total() != 10 {
		t.Fatalf("finished event malformed: %+v", fe)
	}

	sent := errors.New("boom")
	ee := NewErrorEvent(sent)
	if ee.Kind() != enum.TurnEventError || !errors.Is(ee.Err(), sent) {
		t.Fatalf("error event malformed: %+v", ee)
	}
}

// An agent finished event keeps the harness finished contract and adds the
// measurement the agent turn made and the cost it reported; ordinary finished
// events stay without either.
func TestAgentFinishedEventCarriesTelemetry(t *testing.T) {
	u, err := valueobject.NewUsage(1, 2, 3, 4)
	if err != nil {
		t.Fatal(err)
	}
	telemetry := valueobject.AgentTurnTelemetry{TTFTMS: 80, OutputEstimate: 12, OutputSpanMS: 900}
	cost := 0.0025
	ev := NewAgentFinishedEvent(enum.FinishReasonStop, u, telemetry, &cost)
	if ev.Kind() != enum.TurnEventFinished || ev.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("finished event malformed: %+v", ev)
	}
	if ev.Usage().Total() != 10 {
		t.Fatalf("usage total = %d, want 10", ev.Usage().Total())
	}
	if ev.AgentTelemetry() != telemetry {
		t.Fatalf("telemetry = %+v, want %+v", ev.AgentTelemetry(), telemetry)
	}
	if ev.CostUSD() == nil || *ev.CostUSD() != cost {
		t.Fatalf("cost = %v, want %v", ev.CostUSD(), cost)
	}
	plain := NewFinishedEvent(enum.FinishReasonStop, u)
	if plain.AgentTelemetry() != (valueobject.AgentTurnTelemetry{}) {
		t.Fatal("a harness finished event must carry no agent telemetry")
	}
	if plain.CostUSD() != nil {
		t.Fatal("a harness finished event must carry no agent cost")
	}
}
