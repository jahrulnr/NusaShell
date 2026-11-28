package repoagent

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestAutoStartAndDefaultsPersist(t *testing.T) {
	repo := New(t.TempDir(), nil)
	a, err := aggregate.NewAgent("claude", "Claude", "claude-agent-acp", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	a.SetAutoStart(true)
	if err := a.SetDefaults(valueobject.ConfigSelections{{ID: "thought_level", Value: "high"}, {ID: "mode", Value: "plan"}}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Inspect(t.Context(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	mode, _ := got.Defaults().Value("mode")
	lvl, _ := got.Defaults().Value("thought_level")
	if !got.AutoStart() || mode != "plan" || lvl != "high" {
		t.Fatalf("loaded autoStart=%v defaults=%v", got.AutoStart(), got.Defaults())
	}
	if defaults := got.Defaults(); len(defaults) != 2 || defaults[0].ID != "thought_level" || defaults[1].ID != "mode" {
		t.Fatalf("default order after reload = %v", defaults)
	}

	// Turning them off leaves nothing behind.
	a.SetAutoStart(false)
	if err := a.SetDefaults(nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.Inspect(t.Context(), "claude")
	if got.AutoStart() || len(got.Defaults()) != 0 {
		t.Fatalf("loaded autoStart=%v defaults=%v", got.AutoStart(), got.Defaults())
	}
}

// A stored {id: value} object is corrupt now: the record must fail loudly
// rather than invent an apply order for unordered picks.
func TestDefaultsObjectFormIsCorrupt(t *testing.T) {
	repo := New(t.TempDir(), nil)
	a, err := aggregate.NewAgent("claude", "Claude", "claude-agent-acp", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	path := repo.file("claude")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["defaults"] = map[string]string{"mode": "plan"}
	raw, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = repo.Inspect(t.Context(), "claude")
	if err == nil {
		t.Fatal("object-form defaults loaded")
	}
	if !strings.Contains(err.Error(), "cannot unmarshal object") || !strings.Contains(err.Error(), "defaults") {
		t.Fatalf("object-form error is not clear: %v", err)
	}
}
