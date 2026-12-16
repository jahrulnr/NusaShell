package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestFusionSideEffortRidesAProviderSideOnly(t *testing.T) {
	agent, _ := NewAgentBinding("claude", "")
	model, _ := NewHarnessBinding("prov", "m1")
	if _, err := NewFusionSide(agent, enum.Effort("high"), nil); err == nil {
		t.Fatal("an agent side took a reasoning effort")
	}
	s, err := NewFusionSide(model, enum.Effort("high"), nil)
	if err != nil || s.Effort() != "high" {
		t.Fatalf("provider side effort = %q, %v", s.Effort(), err)
	}
	if s, _ := NewFusionSide(model, enum.Effort(""), nil); s.Effort() != "" {
		t.Fatalf("an unset effort normalizes to empty, got %q", s.Effort())
	}
}

func TestFusionSideOptionsRideAnAgentSideOnly(t *testing.T) {
	agent, _ := NewAgentBinding("claude", "")
	model, _ := NewHarnessBinding("prov", "m1")
	opts := ConfigSelections{{ID: "mode", Value: "plan"}}
	if _, err := NewFusionSide(model, "", opts); err == nil {
		t.Fatal("a provider side took agent options")
	}
	s, err := NewFusionSide(agent, "", opts)
	if err != nil || len(s.Options()) != 1 {
		t.Fatalf("agent side options = %v, %v", s.Options(), err)
	}
	s.Options()[0].Value = "changed"
	if s.Options()[0].Value != "plan" {
		t.Fatal("Options must return a copy")
	}
	if _, err := NewFusionSide(agent, "", ConfigSelections{{ID: "mode", Value: "a"}, {ID: "mode", Value: "b"}}); err == nil {
		t.Fatal("an option picked twice was accepted")
	}
	if _, err := NewFusionSide(RuntimeBinding{}, "", nil); err == nil {
		t.Fatal("a side without a runtime was accepted")
	}
}

// A bracketed agent model id passes through verbatim — the runtime resolves
// split and member ids against the agent's catalog (#285 design B) — so the
// side derives no picks from the brackets and keeps only the explicit
// options.
func TestFusionSidePassesBracketedModelVerbatim(t *testing.T) {
	agent, err := NewAgentBinding("codex", "gpt-5[reasoning_effort=max,fast=true]")
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewFusionSide(agent, "", ConfigSelections{{ID: "fast", Value: "false"}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Binding().AgentModel() != "gpt-5[reasoning_effort=max,fast=true]" {
		t.Fatalf("model = %q, want the verbatim id", s.Binding().AgentModel())
	}
	if v, _ := s.Options().Value("reasoning_effort"); v != "" {
		t.Fatalf("reasoning_effort = %q, want no pick derived from the brackets", v)
	}
	if v, _ := s.Options().Value("fast"); v != "false" {
		t.Fatalf("explicit option fast = %q, want false", v)
	}
}
