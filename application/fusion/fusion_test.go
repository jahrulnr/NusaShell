package appfusion

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repofusion "github.com/jahrulnr/nusashell/infrastructure/repository/fusion"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func newApp(t *testing.T) (*App, *repofusion.Repository) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repofusion.New(db)
	return New(repo), repo
}

func pairInput() Input {
	return Input{
		Name:        "Opus leads, gateway sides",
		Description: "the pairing under test",
		Lead: Side{
			AgentID: "claude", ModelID: "opus",
			Options: []valueobject.ConfigSelection{{ID: "mode", Value: "plan"}},
		},
		Sidekick: Side{ProviderID: "gw", ModelID: "m1", Effort: "high"},
	}
}

func ptr[T any](v T) *T { return &v }

// A created fusion round-trips through the store with each side's
// runtime-specific settings intact: the agent side keeps its session
// options, the provider side keeps its effort.
func TestCreateRoundTripsSideSettings(t *testing.T) {
	app, _ := newApp(t)
	ctx := t.Context()

	v, err := app.Create(ctx, pairInput())
	if err != nil {
		t.Fatal(err)
	}
	if v.Lead.AgentID != "claude" || v.Lead.ModelID != "opus" ||
		len(v.Lead.Options) != 1 || v.Lead.Options[0].Value != "plan" ||
		v.Sidekick.ProviderID != "gw" || v.Sidekick.ModelID != "m1" ||
		v.Sidekick.Effort != "high" {
		t.Fatalf("created view = %+v", v)
	}

	views, err := app.List(ctx)
	if err != nil || len(views) != 1 {
		t.Fatalf("list = %+v, %v", views, err)
	}
	got := views[0]
	if got.ID != v.ID || got.Lead.Options[0].ID != "mode" || got.Sidekick.Effort != "high" {
		t.Fatalf("round-trip view = %+v", got)
	}
}

// Each runtime takes only its own settings: effort on an agent side and
// session options on a provider side are refused as 400s, not stored.
func TestCreateRejectsWrongKindSettings(t *testing.T) {
	app, _ := newApp(t)
	ctx := t.Context()

	in := pairInput()
	in.Lead.Effort = "high"
	if _, err := app.Create(ctx, in); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("agent side + effort err = %v, want 400", err)
	}

	in = pairInput()
	in.Sidekick.Options = []valueobject.ConfigSelection{{ID: "mode", Value: "plan"}}
	if _, err := app.Create(ctx, in); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("provider side + options err = %v, want 400", err)
	}
}

// An edit based on the version the caller read replaces the fusion; one
// based on an older version is refused 409 and changes nothing. A zero
// UpdatedAt skips the check entirely.
func TestUpdateGuardsOnReadVersion(t *testing.T) {
	app, _ := newApp(t)
	ctx := t.Context()

	v, err := app.Create(ctx, pairInput())
	if err != nil {
		t.Fatal(err)
	}

	stale := pairInput()
	stale.Name = "Renamed"
	stale.UpdatedAt = v.UpdatedAt.Add(-time.Hour)
	if _, err := app.Update(ctx, v.ID, stale); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale update err = %v, want 409", err)
	}
	views, _ := app.List(ctx)
	if views[0].Name != "Opus leads, gateway sides" {
		t.Fatalf("stale update moved the fusion: %+v", views[0])
	}

	fresh := pairInput()
	fresh.Name = "Renamed"
	fresh.UpdatedAt = v.UpdatedAt
	updated, err := app.Update(ctx, v.ID, fresh)
	if err != nil || updated.Name != "Renamed" {
		t.Fatalf("fresh update = %+v, %v", updated, err)
	}

	unchecked := pairInput()
	unchecked.Description = "no version carried"
	if _, err := app.Update(ctx, v.ID, unchecked); err != nil {
		t.Fatalf("zero UpdatedAt must skip the check: %v", err)
	}
}

// The wait settings are whole-record fields: absent ones take the fusion
// defaults on create and update alike, an explicit pair — including false —
// persists, and a fresh use case over the same store reads it back.
func TestWaitSettingsDefaultExplicitAndReset(t *testing.T) {
	app, repo := newApp(t)
	ctx := t.Context()

	v, err := app.Create(ctx, pairInput())
	if err != nil {
		t.Fatal(err)
	}
	if v.WaitTargetMinutes != 5 || !v.WaitUnlimitedWithProgress {
		t.Fatalf("created defaults = %d/%v, want 5/true", v.WaitTargetMinutes, v.WaitUnlimitedWithProgress)
	}

	in := pairInput()
	in.WaitTargetMinutes = ptr(30)
	in.WaitUnlimitedWithProgress = ptr(false)
	updated, err := app.Update(ctx, v.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if updated.WaitTargetMinutes != 30 || updated.WaitUnlimitedWithProgress {
		t.Fatalf("updated = %d/%v, want 30/false", updated.WaitTargetMinutes, updated.WaitUnlimitedWithProgress)
	}

	// A new use case over the same store — the restart path — reads the
	// stored values back.
	reopened := New(repo)
	views, err := reopened.List(ctx)
	if err != nil || len(views) != 1 {
		t.Fatalf("reopened list = %+v, %v", views, err)
	}
	if views[0].WaitTargetMinutes != 30 || views[0].WaitUnlimitedWithProgress {
		t.Fatalf("persisted = %d/%v, want 30/false", views[0].WaitTargetMinutes, views[0].WaitUnlimitedWithProgress)
	}

	// A whole-record update that omits the fields resets them to the
	// defaults, not to the stored values.
	reset, err := app.Update(ctx, v.ID, pairInput())
	if err != nil {
		t.Fatal(err)
	}
	if reset.WaitTargetMinutes != 5 || !reset.WaitUnlimitedWithProgress {
		t.Fatalf("reset = %d/%v, want 5/true", reset.WaitTargetMinutes, reset.WaitUnlimitedWithProgress)
	}
}

// An out-of-range wait target is a 400 that stores nothing on create and
// moves nothing on update.
func TestWaitSettingsRejectOutOfRange(t *testing.T) {
	app, _ := newApp(t)
	ctx := t.Context()

	for _, target := range []int{0, 1441} {
		in := pairInput()
		in.WaitTargetMinutes = ptr(target)
		if _, err := app.Create(ctx, in); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("create target %d err = %v, want 400", target, err)
		}
	}
	if views, err := app.List(ctx); err != nil || len(views) != 0 {
		t.Fatalf("rejected creates stored fusions: %+v, %v", views, err)
	}

	v, err := app.Create(ctx, pairInput())
	if err != nil {
		t.Fatal(err)
	}
	bad := pairInput()
	bad.Name = "Renamed"
	bad.WaitTargetMinutes = ptr(1441)
	if _, err := app.Update(ctx, v.ID, bad); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("update target 1441 err = %v, want 400", err)
	}
	views, err := app.List(ctx)
	if err != nil || len(views) != 1 {
		t.Fatalf("list = %+v, %v", views, err)
	}
	if views[0].Name != "Opus leads, gateway sides" || views[0].WaitTargetMinutes != 5 {
		t.Fatalf("rejected update moved the fusion: %+v", views[0])
	}
}

// Delete removes the definition; the store answers 404 for it afterwards,
// and a second delete is the same not-found.
func TestDeleteRemovesTheDefinition(t *testing.T) {
	app, repo := newApp(t)
	ctx := t.Context()

	v, err := app.Create(ctx, pairInput())
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, v.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("get after delete err = %v, want 404", err)
	}
	if err := app.Delete(ctx, v.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("second delete err = %v, want 404", err)
	}
	if views, err := app.List(ctx); err != nil || len(views) != 0 {
		t.Fatalf("list after delete = %+v, %v", views, err)
	}
}
