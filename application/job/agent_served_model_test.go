package job

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// agentSend runs one Send turn on a fresh agent-bound room and returns the
// finished fact the surface journaled plus the turn's error. The room is
// created by the send itself, the way a first message opens it.
func agentSend(t *testing.T, d Deps, model string) (valueobject.TurnFact, error) {
	t.Helper()
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		ModelID: model, Message: "hello", Opts: SendOptions{Agent: "claude"}}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(t.Context())
	return surface.last(t), <-j.Result
}

// agentReply is the stub's successful attempt: one finished report carrying
// the served model the test names ("" for none) and the assistant line the
// turn closes with.
func agentReply(served string) func(dservice.AgentPrompt, int, event.TurnEventHandler) error {
	return func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
		p.Conversation.SetAgentSession("sess-1")
		on(event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{},
			valueobject.AgentTurnTelemetry{Model: served}, nil))
		m, err := entity.NewMessage(enum.RoleAssistant, "agent reply")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
}

// A real Send.Execute: the agent's finished report names served-model while
// the room was picked to picked-model — the fact keeps both apart, and its
// dispatched binding answers the served one. No call store is wired: the
// served model reaches the fact without the ledger.
func TestAgentSendFactNamesServedModel(t *testing.T) {
	stub := &promptStub{}
	stub.fn = agentReply("served-model")
	d := honestDeps(t, stub)

	fact, err := agentSend(t, d, "picked-model")
	if err != nil {
		t.Fatal(err)
	}
	if fact.ServedModelID != "served-model" {
		t.Fatalf("ServedModelID = %q, want served-model", fact.ServedModelID)
	}
	if fact.ModelID != "picked-model" {
		t.Fatalf("ModelID = %q, want the intended pick untouched", fact.ModelID)
	}
	if fact.Resolution != enum.TurnFactResolved || fact.Runtime != enum.RuntimeAgent || fact.AgentID != "claude" {
		t.Fatalf("fact = %+v", fact)
	}
	b, ok := fact.DispatchedBinding()
	if !ok || b.Kind() != enum.RuntimeAgent || b.AgentID() != "claude" || b.AgentModel() != "served-model" {
		t.Fatalf("binding = %+v ok %v, want agent claude/served-model", b, ok)
	}
}

// A default selection names no model; the report's served model is still
// the binding's answer — there is no pick to fall back to.
func TestAgentSendFactServedModelWithoutPick(t *testing.T) {
	stub := &promptStub{}
	stub.fn = agentReply("served-model")
	d := honestDeps(t, stub)

	fact, err := agentSend(t, d, "")
	if err != nil {
		t.Fatal(err)
	}
	if fact.ModelID != "" || fact.ServedModelID != "served-model" {
		t.Fatalf("binding fields = model %q served %q", fact.ModelID, fact.ServedModelID)
	}
	b, ok := fact.DispatchedBinding()
	if !ok || b.AgentModel() != "served-model" {
		t.Fatalf("binding = %+v ok %v, want agent served-model", b, ok)
	}
}

// A report that names no model leaves the intended pick as the attempted
// selection — the binding answers what the turn asked for.
func TestAgentSendFactFallsBackToPickedModel(t *testing.T) {
	stub := &promptStub{}
	stub.fn = agentReply("")
	d := honestDeps(t, stub)

	fact, err := agentSend(t, d, "picked-model")
	if err != nil {
		t.Fatal(err)
	}
	if fact.ServedModelID != "" {
		t.Fatalf("ServedModelID = %q, want empty — no report named a model", fact.ServedModelID)
	}
	b, ok := fact.DispatchedBinding()
	if !ok || b.AgentModel() != "picked-model" {
		t.Fatalf("binding = %+v ok %v, want agent picked-model", b, ok)
	}
}

// Neither a report nor a pick leaves the agent turn with no dispatched
// model to name — the fact stays resolved but reports no binding.
func TestAgentSendFactNoBindingWithoutEither(t *testing.T) {
	stub := &promptStub{}
	stub.fn = agentReply("")
	d := honestDeps(t, stub)

	fact, err := agentSend(t, d, "")
	if err != nil {
		t.Fatal(err)
	}
	if fact.Resolution != enum.TurnFactResolved {
		t.Fatalf("resolution = %q, want resolved — the turn did dispatch", fact.Resolution)
	}
	if _, ok := fact.DispatchedBinding(); ok {
		t.Fatal("DispatchedBinding reported a route with no served and no picked model")
	}
}

// Two finished reports in one attempt: the last nonempty served model is
// the one the binding names.
func TestAgentSendFactServedModelLastReportWins(t *testing.T) {
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
		p.Conversation.SetAgentSession("sess-1")
		on(event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{},
			valueobject.AgentTurnTelemetry{Model: "served-a"}, nil))
		on(event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{},
			valueobject.AgentTurnTelemetry{Model: "served-b"}, nil))
		m, err := entity.NewMessage(enum.RoleAssistant, "agent reply")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)

	fact, err := agentSend(t, d, "picked-model")
	if err != nil {
		t.Fatal(err)
	}
	if fact.ServedModelID != "served-b" {
		t.Fatalf("ServedModelID = %q, want the last report's served-b", fact.ServedModelID)
	}
	b, ok := fact.DispatchedBinding()
	if !ok || b.AgentModel() != "served-b" {
		t.Fatalf("binding = %+v ok %v, want agent served-b", b, ok)
	}
}

// A rate-limited first attempt that reported served-a retries; the second
// attempt's served-b is the last actual served model the fact carries.
func TestAgentSendFactServedModelAcrossRetry(t *testing.T) {
	shortenBackoff(t, time.Millisecond)
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, n int, on event.TurnEventHandler) error {
		p.Conversation.SetAgentSession("sess-1")
		if n == 0 {
			on(event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{},
				valueobject.AgentTurnTelemetry{Model: "served-a"}, nil))
			return rateLimited("slow down", time.Millisecond)
		}
		on(event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{},
			valueobject.AgentTurnTelemetry{Model: "served-b"}, nil))
		m, err := entity.NewMessage(enum.RoleAssistant, "agent reply")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)

	fact, err := agentSend(t, d, "picked-model")
	if err != nil {
		t.Fatal(err)
	}
	if stub.callCount() != 2 {
		t.Fatalf("Prompt calls = %d, want the retried second attempt", stub.callCount())
	}
	if fact.ServedModelID != "served-b" {
		t.Fatalf("ServedModelID = %q, want the retry's served-b", fact.ServedModelID)
	}
	b, ok := fact.DispatchedBinding()
	if !ok || b.AgentModel() != "served-b" {
		t.Fatalf("binding = %+v ok %v, want agent served-b", b, ok)
	}
}

// A send refused before dispatch — the agent is gone — keeps the intended
// resolution and names no served model and no binding.
func TestAgentSendFactNoBindingBeforeDispatch(t *testing.T) {
	stub := &promptStub{}
	d := honestDeps(t, stub)
	if err := d.Agents.Delete(t.Context(), "claude"); err != nil {
		t.Fatal(err)
	}

	fact, err := agentSend(t, d, "picked-model")
	if err == nil {
		t.Fatal("a send on a deleted agent succeeded")
	}
	if fact.Resolution != enum.TurnFactIntended {
		t.Fatalf("resolution = %q, want intended — the room was read, nothing ran", fact.Resolution)
	}
	if fact.ServedModelID != "" {
		t.Fatalf("ServedModelID = %q, want empty before dispatch", fact.ServedModelID)
	}
	if _, ok := fact.DispatchedBinding(); ok {
		t.Fatal("DispatchedBinding reported a route for a turn that never dispatched")
	}
}
