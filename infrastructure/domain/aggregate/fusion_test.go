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
	side := func(b valueobject.RuntimeBinding) valueobject.FusionSide {
		s, err := valueobject.NewFusionSide(b, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if err := f.SetPair(valueobject.FusionSide{}, side(model)); err == nil {
		t.Fatal("a fusion without a lead was accepted")
	}
	if err := f.SetPair(side(agent), valueobject.FusionSide{}); err == nil {
		t.Fatal("a fusion without a sidekick was accepted")
	}
	for _, pair := range [][2]valueobject.RuntimeBinding{{agent, agent}, {agent, model}, {model, agent}, {model, model}} {
		if err := f.SetPair(side(pair[0]), side(pair[1])); err != nil {
			t.Fatalf("%s lead with %s sidekick refused: %v", pair[0].Kind(), pair[1].Kind(), err)
		}
	}
}

// Each side keeps the settings the owner set on it: the fusion owns them.
func TestFusionSidesKeepTheirOwnSettings(t *testing.T) {
	f, _ := NewFusion("", "Pair", time.Now())
	agent, _ := valueobject.NewAgentBinding("claude", "")
	model, _ := valueobject.NewHarnessBinding("prov", "m1")
	lead, err := valueobject.NewFusionSide(model, enum.Effort("low"), nil)
	if err != nil {
		t.Fatal(err)
	}
	options := valueobject.ConfigSelections{{ID: "mode", Value: "bypassPermissions"}}
	sidekick, err := valueobject.NewFusionSide(agent, "", options)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(lead, sidekick); err != nil {
		t.Fatal(err)
	}
	if f.Lead().Effort() != "low" || f.Sidekick().Effort() != "" || len(f.Sidekick().Options()) != 1 {
		t.Fatalf("lead %+v, sidekick %+v", f.Lead(), f.Sidekick())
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
