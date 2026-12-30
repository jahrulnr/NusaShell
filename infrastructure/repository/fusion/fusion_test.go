package repofusion

import (
	"context"
	"path/filepath"
	"strings"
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

func TestFusionRoundTripsAndRefusesAStaleWrite(t *testing.T) {
	r := open(t)
	now := time.Unix(1_700_000_000, 0)
	f, _ := aggregate.NewFusion("", "Opus + Codex", now)
	leadRuntime, _ := valueobject.NewHarnessBinding("openrouter", "deepseek/v4")
	lead, err := valueobject.NewFusionSide(leadRuntime, "low", nil)
	if err != nil {
		t.Fatal(err)
	}
	sideRuntime, _ := valueobject.NewAgentBinding("claude", "opus")
	side, err := valueobject.NewFusionSide(sideRuntime, "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(lead, side); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), f, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(t.Context(), f.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Name() != "Opus + Codex" || got.Lead().Binding() != leadRuntime || got.Lead().Effort() != "low" ||
		got.Sidekick().Binding() != sideRuntime || len(got.Sidekick().Options()) != 1 || got.Sidekick().Options()[0].Value != "plan" {
		t.Fatalf("got lead=%+v sidekick=%+v", got.Lead(), got.Sidekick())
	}
	readAt := got.UpdatedAt()
	got.Touch(now.Add(time.Second))
	if err := r.Save(t.Context(), got, readAt); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), got, readAt); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale write err = %v, want 409", err)
	}
	if err := r.Delete(t.Context(), f.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(t.Context(), f.ID()); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("after delete err = %v", err)
	}
}

func storedFusion(t *testing.T, name string) *aggregate.Fusion {
	t.Helper()
	f, err := aggregate.NewFusion("", name, time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	agent, _ := valueobject.NewAgentBinding("claude", "opus")
	model, _ := valueobject.NewHarnessBinding("gw", "m1")
	side := func(b valueobject.RuntimeBinding, effort string) valueobject.FusionSide {
		s, err := valueobject.NewFusionSide(b, enum.Effort(effort), nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if err := f.SetPair(side(agent, ""), side(model, "high")); err != nil {
		t.Fatal(err)
	}
	return f
}

// The wait settings persist with the fusion: a pair that never set them
// reads back the defaults, an explicit pair — including false — survives
// save, update, and reload.
func TestFusionWaitSettingsRoundTrip(t *testing.T) {
	r := open(t)
	ctx := t.Context()

	plain := storedFusion(t, "Defaults")
	if err := r.Save(ctx, plain, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, plain.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.WaitTargetMinutes() != 5 || !got.WaitUnlimitedWithProgress() {
		t.Fatalf("defaults round-trip = %d/%v", got.WaitTargetMinutes(), got.WaitUnlimitedWithProgress())
	}

	custom := storedFusion(t, "Custom")
	if err := custom.SetWaitSettings(30, false); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, custom, time.Time{}); err != nil {
		t.Fatal(err)
	}
	stored, err := r.Get(ctx, custom.ID())
	if err != nil {
		t.Fatal(err)
	}
	custom.Touch(stored.UpdatedAt().Add(time.Second))
	if err := r.Save(ctx, custom, stored.UpdatedAt()); err != nil {
		t.Fatalf("update save: %v", err)
	}
	got, err = r.Get(ctx, custom.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.WaitTargetMinutes() != 30 || got.WaitUnlimitedWithProgress() {
		t.Fatalf("custom round-trip = %d/%v, want 30/false", got.WaitTargetMinutes(), got.WaitUnlimitedWithProgress())
	}
}

// A stored wait target outside the domain's range reads as corruption, not
// as a silently clamped value.
func TestFusionWaitSettingsHydrationRejectsOutOfRange(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := New(db)
	ctx := t.Context()

	f := storedFusion(t, "Corrupt")
	if err := r.Save(ctx, f, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE fusions SET wait_target_minutes = 0 WHERE id = ?`, f.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(ctx, f.ID()); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("out-of-range stored target err = %v, want a corrupt record", err)
	}
}

// A committed write announces itself once — the fusion id and whether it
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

	f := storedFusion(t, "Notices")
	if err := r.Save(ctx, f, time.Time{}); err != nil {
		t.Fatal(err)
	}
	stored, err := r.Get(ctx, f.ID())
	if err != nil {
		t.Fatal(err)
	}
	readAt := stored.UpdatedAt()
	f.Touch(readAt.Add(time.Second))
	if err := r.Save(ctx, f, readAt); err != nil {
		t.Fatal(err)
	}
	// A stale readAt is refused and announces nothing; so is a missing id.
	if err := r.Save(ctx, f, readAt); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale save = %v, want 409", err)
	}
	if err := r.Delete(ctx, "fusion_missing"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing delete = %v, want 404", err)
	}
	want := notice{f.ID(), false}
	if len(got) != 2 || got[0] != want || got[1] != want {
		t.Fatalf("notices = %+v, want two %s writes", got, f.ID())
	}
	if err := r.Delete(ctx, f.ID()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != (notice{f.ID(), true}) {
		t.Fatalf("delete notice = %+v, want %s deleted", got, f.ID())
	}
}

// A fusion without a critic reads as one, and a critic round-trips for both
// an API model side and an ACP agent side — the same model as the sidekick
// included — then clears again: no critic is the zero side.
func TestFusionCriticRoundTrip(t *testing.T) {
	r := open(t)
	ctx := t.Context()

	plain := storedFusion(t, "No critic")
	if err := r.Save(ctx, plain, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, plain.ID())
	if err != nil {
		t.Fatal(err)
	}
	if critic, ok := got.Critic(); ok || !critic.Binding().IsZero() {
		t.Fatalf("a fusion saved without a critic read critic=%+v ok=%v", critic, ok)
	}

	// A provider critic repeating the sidekick's own model and effort.
	repeated := storedFusion(t, "Same model")
	repeated.SetCritic(repeated.Sidekick())
	if err := r.Save(ctx, repeated, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err = r.Get(ctx, repeated.ID())
	if err != nil {
		t.Fatal(err)
	}
	critic, ok := got.Critic()
	if !ok || critic.Binding() != got.Sidekick().Binding() || critic.Effort() != "high" {
		t.Fatalf("provider critic round-trip = %+v ok=%v, want the sidekick's own side", critic, ok)
	}

	// An agent critic keeps its session options.
	agentSide, err := valueobject.NewFusionSide(func() valueobject.RuntimeBinding {
		b, _ := valueobject.NewAgentBinding("claude", "sonnet")
		return b
	}(), "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}, {ID: "effort", Value: "high"}})
	if err != nil {
		t.Fatal(err)
	}
	readAt := got.UpdatedAt()
	got.SetCritic(agentSide)
	got.Touch(readAt.Add(time.Second))
	if err := r.Save(ctx, got, readAt); err != nil {
		t.Fatal(err)
	}
	loaded, err := r.Get(ctx, got.ID())
	if err != nil {
		t.Fatal(err)
	}
	critic, ok = loaded.Critic()
	if !ok || critic.Binding().Kind() != enum.RuntimeAgent || critic.Binding().AgentID() != "claude" ||
		critic.Binding().AgentModel() != "sonnet" || len(critic.Options()) != 2 || critic.Options()[0].Value != "plan" {
		t.Fatalf("agent critic round-trip = %+v ok=%v", critic, ok)
	}

	// Clearing the critic drops all six columns again.
	readAt = loaded.UpdatedAt()
	loaded.SetCritic(valueobject.FusionSide{})
	loaded.Touch(readAt.Add(time.Second))
	if err := r.Save(ctx, loaded, readAt); err != nil {
		t.Fatal(err)
	}
	cleared, err := r.Get(ctx, loaded.ID())
	if err != nil {
		t.Fatal(err)
	}
	if critic, ok := cleared.Critic(); ok {
		t.Fatalf("cleared critic still reads %+v", critic)
	}
	var cols int
	if err := r.db.QueryRowContext(ctx, `SELECT (critic_agent_id != '') + (critic_agent_model != '') + (critic_provider_id != '') + (critic_model_id != '') + (critic_effort != '') + (critic_options != '') FROM fusions WHERE id = ?`, loaded.ID()).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if cols != 0 {
		t.Fatalf("cleared critic left %d non-empty columns", cols)
	}
}

// The critic room mode persists with the fusion: a pair that never set it
// reads back "new", an explicit "reuse" survives save, update, and reload,
// and an unknown stored value fails hydration like any other corrupt field.
func TestFusionCriticRoomRoundTrip(t *testing.T) {
	r := open(t)
	ctx := t.Context()

	plain := storedFusion(t, "Default room")
	if err := r.Save(ctx, plain, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, plain.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.CriticRoom() != enum.CriticRoomNew {
		t.Fatalf("default critic room = %q, want new", got.CriticRoom())
	}

	reuse := storedFusion(t, "Reuse room")
	if err := reuse.SetCriticRoom(enum.CriticRoomReuse); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, reuse, time.Time{}); err != nil {
		t.Fatal(err)
	}
	stored, err := r.Get(ctx, reuse.ID())
	if err != nil {
		t.Fatal(err)
	}
	reuse.Touch(stored.UpdatedAt().Add(time.Second))
	if err := r.Save(ctx, reuse, stored.UpdatedAt()); err != nil {
		t.Fatalf("update save: %v", err)
	}
	got, err = r.Get(ctx, reuse.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.CriticRoom() != enum.CriticRoomReuse {
		t.Fatalf("critic room round-trip = %q, want reuse", got.CriticRoom())
	}
}
