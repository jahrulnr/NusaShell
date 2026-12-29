package aggregate

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// TestPluginHooksApproval pins ADR-0023 §9: the answer is a content digest,
// it holds for exactly that digest, stopping withdraws it, and hydration
// carries it back.
func TestPluginHooksApproval(t *testing.T) {
	id, err := valueobject.NewPluginID("demo", "direct")
	if err != nil {
		t.Fatal(err)
	}
	source := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: "/tmp/demo"}
	p, err := NewPlugin(id, "1", source, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if p.HooksApproved() != "" || p.HooksAllowed("") || p.HooksAllowed("d1") {
		t.Fatalf("a new plugin allows hooks: %q", p.HooksApproved())
	}
	p.AllowHooks("d1")
	if p.HooksApproved() != "d1" || !p.HooksAllowed("d1") {
		t.Fatalf("allowed digest did not hold: %q", p.HooksApproved())
	}
	if p.HooksAllowed("d2") || p.HooksAllowed("") {
		t.Fatal("the answer held for another digest")
	}
	p.StopHooks()
	if p.HooksApproved() != "" || p.HooksAllowed("d1") {
		t.Fatalf("StopHooks left the answer: %q", p.HooksApproved())
	}
	// Hydration restores the answer with the rest of the row's state.
	p.AllowHooks("d1")
	restored, err := NewPlugin(id, "1", source, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	restored.HydrateState(true, time.Unix(200, 0), time.Unix(300, 0), p.HooksApproved())
	if restored.HooksApproved() != "d1" || !restored.HooksAllowed("d1") || !restored.Enabled() {
		t.Fatalf("hydrated plugin = %+v", restored)
	}
}

func TestPluginStateTransitions(t *testing.T) {
	id, err := valueobject.NewPluginID("demo", "direct")
	if err != nil {
		t.Fatal(err)
	}
	source := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: "/tmp/demo"}
	now := time.Unix(100, 0)
	p, err := NewPlugin(id, "1", source, now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Enabled() || p.InstalledAt() != now || p.UpdatedAt() != now {
		t.Fatalf("initial = %+v", p)
	}
	p.Enable()
	p.Touch(now.Add(time.Second))
	if !p.Enabled() || p.UpdatedAt() != now.Add(time.Second) {
		t.Fatal("enable did not apply")
	}
	p.Disable()
	p.Touch(now.Add(2 * time.Second))
	if p.Enabled() || p.UpdatedAt() != now.Add(2*time.Second) {
		t.Fatal("disable did not apply")
	}
	p.SetInstalled("2", now.Add(3*time.Second))
	if p.Version() != "2" || p.Problem() != "" {
		t.Fatalf("installed version/problem = %q/%q", p.Version(), p.Problem())
	}
}
