package repoagent

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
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

// A committed record write announces itself once — the agent id and
// whether it was a delete. The model catalog is another surface and
// announces nothing, and a refused write announces nothing either.
func TestChangeNotices(t *testing.T) {
	repo := New(t.TempDir(), nil)
	ctx := t.Context()
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	repo.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })

	a, err := aggregate.NewAgent("claude", "Claude", "claude-agent-acp", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, &a); err != nil {
		t.Fatal(err)
	}
	// The catalog write is silent, as is a refused record write.
	if err := repo.SaveCatalog(ctx, "claude", drepo.AgentCatalog{ProbedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, "ghost"); err == nil {
		t.Fatal("deleting a missing agent succeeded")
	}
	if len(got) != 1 || got[0] != (notice{"claude", false}) {
		t.Fatalf("notices = %+v, want one claude write", got)
	}
	if err := repo.Delete(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1] != (notice{"claude", true}) {
		t.Fatalf("delete notice = %+v, want claude deleted", got)
	}
}
