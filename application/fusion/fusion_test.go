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
