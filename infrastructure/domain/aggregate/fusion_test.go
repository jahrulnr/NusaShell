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

// A new fusion waits on the default target and lets progress-capable
// clients wait past the window. SetWaitSettings takes whole minutes
// 1–1440, keeps an explicit false, and refuses an out-of-range target
// without moving either field.
func TestFusionWaitSettings(t *testing.T) {
	f, err := NewFusion("", "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if f.WaitTargetMinutes() != 5 || !f.WaitUnlimitedWithProgress() {
		t.Fatalf("defaults = %d/%v, want 5/true", f.WaitTargetMinutes(), f.WaitUnlimitedWithProgress())
	}
	for _, tc := range []struct {
		target    int
		unlimited bool
	}{
		{1, false},
		{30, false},
		{1440, true},
	} {
		if err := f.SetWaitSettings(tc.target, tc.unlimited); err != nil {
			t.Fatalf("SetWaitSettings(%d, %v): %v", tc.target, tc.unlimited, err)
		}
		if f.WaitTargetMinutes() != tc.target || f.WaitUnlimitedWithProgress() != tc.unlimited {
			t.Fatalf("after (%d, %v) got %d/%v", tc.target, tc.unlimited,
				f.WaitTargetMinutes(), f.WaitUnlimitedWithProgress())
		}
	}
	for _, target := range []int{0, 1441, -5} {
		err := f.SetWaitSettings(target, false)
		if err == nil || err.Error() != "wait target must be between 1 and 1440 minutes" {
			t.Fatalf("SetWaitSettings(%d) err = %v", target, err)
		}
		if f.WaitTargetMinutes() != 1440 || !f.WaitUnlimitedWithProgress() {
			t.Fatalf("refused target %d moved the settings: %d/%v",
				target, f.WaitTargetMinutes(), f.WaitUnlimitedWithProgress())
		}
	}
}

// A fusion with an agent on either side runs only on this machine — the
// agents do; a provider pair runs wherever the room does.
func TestFusionCheckEnvironment(t *testing.T) {
	agent, _ := valueobject.NewAgentBinding("claude", "")
	model, _ := valueobject.NewHarnessBinding("prov", "m1")
	side := func(b valueobject.RuntimeBinding) valueobject.FusionSide {
		s, err := valueobject.NewFusionSide(b, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, tc := range []struct {
		name           string
		lead, sidekick valueobject.RuntimeBinding
		sshRefuses     bool
	}{
		{"provider+provider", model, model, false},
		{"agent+provider", agent, model, true},
		{"provider+agent", model, agent, true},
		{"agent+agent", agent, agent, true},
	} {
		f, err := NewFusion("", "Pair", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetPair(side(tc.lead), side(tc.sidekick)); err != nil {
			t.Fatal(err)
		}
		if err := f.CheckEnvironment(enum.EnvironmentLocal); err != nil {
			t.Fatalf("%s local CheckEnvironment = %v, want nil", tc.name, err)
		}
		err = f.CheckEnvironment(enum.EnvironmentSSH)
		if tc.sshRefuses && !errors.Is(err, ErrFusionNeedsLocal) {
			t.Fatalf("%s ssh CheckEnvironment = %v, want ErrFusionNeedsLocal", tc.name, err)
		}
		if !tc.sshRefuses && err != nil {
			t.Fatalf("%s ssh CheckEnvironment = %v, want nil", tc.name, err)
		}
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
