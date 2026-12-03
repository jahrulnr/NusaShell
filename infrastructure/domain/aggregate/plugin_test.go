package aggregate

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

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
