package repopersona

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func open(t *testing.T) *Repository {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func TestListShipsBuiltinsThenOwnByCreation(t *testing.T) {
	r := open(t)
	base := time.Unix(1_700_000_000, 0)
	for i, name := range []string{"Zed", "Alpha"} {
		p, _ := aggregate.NewPersona("persona_"+name, name, base.Add(time.Duration(i)*time.Second))
		if err := r.Save(t.Context(), p, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"default", "agent", "creator", "researcher", "persona_Zed", "persona_Alpha"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i, id := range want {
		if got[i].ID() != id {
			t.Fatalf("order[%d] = %s, want %s", i, got[i].ID(), id)
		}
	}
	if got[1].Instructions() == "" || got[0].Instructions() != "" {
		t.Fatal("agent ships instructions; default ships none")
	}
}

// A built-in persona's first save is its rewrite; deleting the rewrite
// returns the shipped one.
func TestBuiltinRewriteAndReset(t *testing.T) {
	r := open(t)
	p, err := r.Get(t.Context(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	readAt := p.UpdatedAt()
	_ = p.SetInstructions("Only Go.")
	p.Touch(time.Now())
	if err := r.Save(t.Context(), p, readAt); err != nil {
		t.Fatal(err)
	}
	got, _ := r.Get(t.Context(), "agent")
	if got.Instructions() != "Only Go." || got.UpdatedAt().IsZero() {
		t.Fatalf("rewrite not stored: %q", got.Instructions())
	}
	// A second writer still holding the shipped read is refused.
	stale, _ := Shipped("agent")
	if err := r.Save(t.Context(), stale, time.Time{}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale save = %v, want 409", err)
	}
	if err := r.Delete(t.Context(), "agent"); err != nil {
		t.Fatal(err)
	}
	back, _ := r.Get(t.Context(), "agent")
	if back.Instructions() == "Only Go." || !back.UpdatedAt().IsZero() {
		t.Fatal("reset must return the shipped persona")
	}
}

func TestOwnPersonaRoundTripsDefaults(t *testing.T) {
	r := open(t)
	p, _ := aggregate.NewPersona("", "Reviewer", time.Now())
	_ = p.SetIcon("shield")
	if err := r.Save(t.Context(), p, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(t.Context(), p.ID())
	if err != nil || got.Icon() != "shield" || got.Builtin() {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := r.Delete(t.Context(), p.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(t.Context(), p.ID()); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("deleted persona read = %v", err)
	}
}

// The picks riding a suggested model survive the store in their apply order:
// an agent's session options, and a provider model's effort and upstream.
func TestPersonaRoundTripsModelPicks(t *testing.T) {
	r := open(t)
	agent, _ := aggregate.NewPersona("", "Planner", time.Now())
	b, _ := valueobject.NewAgentBinding("claude", "opus[fast=true]")
	options := valueobject.ConfigSelections{{ID: "mode", Value: "plan"}, {ID: "thought_level", Value: "high"}}
	if err := agent.SetDefaults(b, "", "", options); err != nil {
		t.Fatal(err)
	}
	route, _ := aggregate.NewPersona("", "Fast", time.Now())
	h, _ := valueobject.NewHarnessBinding("openrouter", "m")
	if err := route.SetDefaults(h, enum.EffortLow, "groq", nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*aggregate.Persona{agent, route} {
		if err := r.Save(t.Context(), p, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.Get(t.Context(), agent.ID())
	if err != nil || got.Binding().AgentModel() != "opus[fast=true]" || !slices.Equal(got.AgentOptions(), options) {
		t.Fatalf("agent persona = %v %v, %v", got.Binding(), got.AgentOptions(), err)
	}
	got, err = r.Get(t.Context(), route.ID())
	if err != nil || got.Effort() != enum.EffortLow || got.Upstream() != "groq" || got.AgentOptions() != nil {
		t.Fatalf("route persona = %q %q %v, %v", got.Effort(), got.Upstream(), got.AgentOptions(), err)
	}
}

func TestLearnedStyleShippedDefaults(t *testing.T) {
	for id, want := range map[string]bool{
		aggregate.DefaultPersonaID: true,
		"agent":                    false,
		"creator":                  false,
		"researcher":               false,
	} {
		p, ok := Shipped(id)
		if !ok {
			t.Fatalf("Shipped(%q) = false", id)
		}
		if p.LearnedStyle() != want {
			t.Fatalf("Shipped(%q).LearnedStyle() = %v, want %v", id, p.LearnedStyle(), want)
		}
	}
	// An owner-made persona defaults off.
	p, err := aggregate.NewPersona("persona_mine", "Mine", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p.LearnedStyle() {
		t.Fatal("a new persona ships with learned style on")
	}
}

func TestLearnedStyleRoundTrips(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	p, err := aggregate.NewPersona("persona_style", "Stylist", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p.SetLearnedStyle(true)
	if err := r.Save(ctx, p, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, "persona_style")
	if err != nil {
		t.Fatal(err)
	}
	if !got.LearnedStyle() {
		t.Fatal("learned_style did not survive the save")
	}
	// Off is the stored default and round-trips as off.
	p2, err := aggregate.NewPersona("persona_plain", "Plain", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, p2, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got2, err := r.Get(ctx, "persona_plain")
	if err != nil {
		t.Fatal(err)
	}
	if got2.LearnedStyle() {
		t.Fatal("an unset learned_style read as on")
	}
}

// A committed write announces itself once — the persona id and whether it
// was a delete — while a refused write announces nothing.
func TestChangeNotices(t *testing.T) {
	r := open(t)
	ctx := t.Context()
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	r.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })

	p, err := aggregate.NewPersona("persona_n1", "N", time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, p, time.Time{}); err != nil {
		t.Fatal(err)
	}
	readAt := p.UpdatedAt()
	p.Touch(time.Unix(1_700_000_001, 0))
	if err := r.Save(ctx, p, readAt); err != nil {
		t.Fatal(err)
	}
	// A stale readAt is refused and announces nothing; so is a missing id.
	if err := r.Save(ctx, p, readAt); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale save = %v, want 409", err)
	}
	if err := r.Delete(ctx, "persona_missing"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing delete = %v, want 404", err)
	}
	if len(got) != 2 || got[0] != (notice{"persona_n1", false}) || got[1] != (notice{"persona_n1", false}) {
		t.Fatalf("notices = %+v, want two persona_n1 writes", got)
	}
	if err := r.Delete(ctx, "persona_n1"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != (notice{"persona_n1", true}) {
		t.Fatalf("delete notice = %+v, want persona_n1 deleted", got)
	}
}
