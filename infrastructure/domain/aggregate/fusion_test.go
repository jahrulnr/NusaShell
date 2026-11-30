package aggregate

import (
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestFusionNeedsBothSides(t *testing.T) {
	f, err := NewFusion("", "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	agent, _ := valueobject.NewAgentBinding("claude", "")
	model, _ := valueobject.NewHarnessBinding("prov", "m1")
	if err := f.SetPair(valueobject.RuntimeBinding{}, model, ""); err == nil {
		t.Fatal("a fusion without a lead was accepted")
	}
	if err := f.SetPair(agent, valueobject.RuntimeBinding{}, ""); err == nil {
		t.Fatal("a fusion without a sidekick was accepted")
	}
	for _, pair := range [][2]valueobject.RuntimeBinding{{agent, agent}, {agent, model}, {model, agent}, {model, model}} {
		if err := f.SetPair(pair[0], pair[1], ""); err != nil {
			t.Fatalf("%s lead with %s sidekick refused: %v", pair[0].Kind(), pair[1].Kind(), err)
		}
	}
}

func TestFusionEffortRidesAProviderSidekickOnly(t *testing.T) {
	f, _ := NewFusion("", "Pair", time.Now())
	agent, _ := valueobject.NewAgentBinding("claude", "")
	model, _ := valueobject.NewHarnessBinding("prov", "m1")
	if err := f.SetPair(model, agent, enum.Effort("high")); err == nil {
		t.Fatal("an agent sidekick took a reasoning effort")
	}
	if err := f.SetPair(agent, model, enum.Effort("high")); err != nil || f.SidekickEffort() != "high" {
		t.Fatalf("provider sidekick effort = %q, %v", f.SidekickEffort(), err)
	}
}

func TestSidekickRoomNeverLeadsAFusion(t *testing.T) {
	c, _ := NewConversation("")
	if err := c.SetSidekickOf("c_lead"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetFusion("fusion_x"); !errors.Is(err, ErrSidekickLeads) {
		t.Fatalf("err = %v, want ErrSidekickLeads", err)
	}
	if err := c.SetSidekickOf(c.ID()); err == nil {
		t.Fatal("a room became its own sidekick")
	}
}

func TestForkOfALeadKeepsItsFusion(t *testing.T) {
	c, _ := NewConversation("")
	if err := c.SetFusion("fusion_x"); err != nil {
		t.Fatal(err)
	}
	fork, err := c.Fork()
	if err != nil || fork.FusionID() != "fusion_x" || fork.SidekickOf() != "" {
		t.Fatalf("fork fusion=%q sidekickOf=%q err=%v", fork.FusionID(), fork.SidekickOf(), err)
	}
}
