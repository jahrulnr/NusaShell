package aggregate

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestPersonaBuiltinIsResettableNotDeletable(t *testing.T) {
	p, err := NewPersona("agent", "Agent", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Builtin() {
		t.Fatal("agent must be built-in")
	}
	if !errors.Is(p.Deletable(), ErrPersonaBuiltin) {
		t.Fatalf("Deletable = %v, want ErrPersonaBuiltin", p.Deletable())
	}
	if err := p.Resettable(); err != nil {
		t.Fatalf("Resettable = %v", err)
	}
	own, err := NewPersona("", "Reviewer", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if own.Builtin() || !strings.HasPrefix(own.ID(), "persona_") {
		t.Fatalf("owner persona id=%q builtin=%v", own.ID(), own.Builtin())
	}
	if own.Deletable() != nil || !errors.Is(own.Resettable(), ErrPersonaNotBuiltin) {
		t.Fatal("an owner persona is deletable and has nothing to reset to")
	}
}

func TestPersonaFieldRules(t *testing.T) {
	p, _ := NewPersona("", "Writer", time.Now())
	if err := p.Rename("   "); err == nil {
		t.Fatal("an empty name must be refused")
	}
	if err := p.Rename(strings.Repeat("x", PersonaNameMax+1)); err == nil {
		t.Fatal("a long name must be refused")
	}
	if err := p.Rename("  Two \n words "); err != nil || p.Name() != "Two words" {
		t.Fatalf("name = %q, %v", p.Name(), err)
	}
	if err := p.SetIcon("not-an-icon"); err == nil {
		t.Fatal("an unknown icon must be refused")
	}
	if err := p.SetInstructions(strings.Repeat("a", PersonaInstructionsMax+1)); err == nil {
		t.Fatal("instructions over the limit must be refused")
	}
}

func TestPersonaDefaults(t *testing.T) {
	p, _ := NewPersona("", "Writer", time.Now())
	agent, _ := valueobject.NewAgentBinding("claude", "opus")
	if err := p.SetDefaults(agent, enum.EffortHigh, "", nil); err == nil {
		t.Fatal("an agent takes no effort")
	}
	if err := p.SetDefaults(agent, "", "groq", nil); err == nil {
		t.Fatal("an agent takes no upstream")
	}
	if err := p.SetDefaults(agent, "", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}, {ID: "mode", Value: "code"}}); err == nil {
		t.Fatal("an option picked twice must be refused")
	}
	options := valueobject.ConfigSelections{{ID: "mode", Value: "plan"}, {ID: "thought_level", Value: "high"}}
	if err := p.SetDefaults(agent, "", "", options); err != nil || len(p.AgentOptions()) != 2 || p.AgentOptions()[1].ID != "thought_level" {
		t.Fatalf("options = %v, %v", p.AgentOptions(), err)
	}
	route, _ := valueobject.NewHarnessBinding("openrouter", "m")
	if err := p.SetDefaults(route, "", "", options); err == nil {
		t.Fatal("a provider model takes no agent options")
	}
	if err := p.SetDefaults(route, enum.EffortHigh, " groq ", nil); err != nil || p.Effort() != enum.EffortHigh || p.Upstream() != "groq" || p.AgentOptions() != nil {
		t.Fatalf("effort = %q upstream = %q options = %v, %v", p.Effort(), p.Upstream(), p.AgentOptions(), err)
	}
	// No model, nothing riding it: a pick alone would land on whatever runs.
	if err := p.SetDefaults(valueobject.RuntimeBinding{}, enum.EffortHigh, "groq", options); err != nil || p.Effort() != "" || p.Upstream() != "" || p.AgentOptions() != nil || !p.Binding().IsZero() {
		t.Fatalf("zero binding kept effort %q upstream %q", p.Effort(), p.Upstream())
	}
}

func TestPersonaPrompt(t *testing.T) {
	p, _ := NewPersona("", "Reviewer", time.Now())
	if p.Prompt() != "" {
		t.Fatal("a persona without instructions adds nothing")
	}
	_ = p.SetInstructions("Review hard.")
	if got := p.Prompt(); !strings.HasPrefix(got, "# Persona: Reviewer") || !strings.HasSuffix(got, "Review hard.") {
		t.Fatalf("prompt = %q", got)
	}
}

func TestConversationPersonaDefaultsAndForks(t *testing.T) {
	c, _ := NewConversation("")
	if c.PersonaID() != DefaultPersonaID {
		t.Fatalf("new room persona = %q", c.PersonaID())
	}
	if err := c.SetPersona("../x"); err == nil {
		t.Fatal("a path id must be refused")
	}
	if err := c.SetPersona("researcher"); err != nil {
		t.Fatal(err)
	}
	fork, err := c.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if fork.PersonaID() != "researcher" {
		t.Fatalf("fork persona = %q", fork.PersonaID())
	}
	if err := c.SetPersona(DefaultPersonaID); err != nil || c.personaID != "" {
		t.Fatalf("default stored as %q, %v", c.personaID, err)
	}
}
