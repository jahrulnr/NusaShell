package appfusion

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repofusion "github.com/jahrulnr/nusashell/infrastructure/repository/fusion"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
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
	return New(repo, nil, nil), repo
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
	in.WaitTargetMinutes = new(30)
	in.WaitUnlimitedWithProgress = new(false)
	updated, err := app.Update(ctx, v.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if updated.WaitTargetMinutes != 30 || updated.WaitUnlimitedWithProgress {
		t.Fatalf("updated = %d/%v, want 30/false", updated.WaitTargetMinutes, updated.WaitUnlimitedWithProgress)
	}

	// A new use case over the same store — the restart path — reads the
	// stored values back.
	reopened := New(repo, nil, nil)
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
		in.WaitTargetMinutes = new(target)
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
	bad.WaitTargetMinutes = new(1441)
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

// The critic is optional over the use case: an edit that leaves it out
// clears it, an empty or runtime-less critic side means none, and any side
// saves — the sidekick's own model included. The critic never marks the
// fusion away: a cloud critic beside local sides leaves a local-models-only
// project admitted.
func TestCriticIsOptionalAndNeverSetsAway(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	localProv, err := aggregate.NewProvider("local", "Local", "http://127.0.0.1:11434/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	localModel, _ := entity.NewModel("llama3")
	localProv.SetModels([]entity.Model{localModel})
	if err := providers.Save(t.Context(), &localProv); err != nil {
		t.Fatal(err)
	}
	cloudProv, err := aggregate.NewProvider("cloud", "Cloud", "https://api.openai.com/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	cloudModel, _ := entity.NewModel("gpt-4o")
	cloudProv.SetModels([]entity.Model{cloudModel})
	if err := providers.Save(t.Context(), &cloudProv); err != nil {
		t.Fatal(err)
	}
	app := New(repofusion.New(db), providers, nil)
	ctx := t.Context()

	in := Input{
		Name: "Local pair",
		Lead: Side{ProviderID: "local", ModelID: "llama3"},
		// The critic may repeat a side's model: here the sidekick's own.
		Sidekick: Side{ProviderID: "local", ModelID: "llama3"},
	}
	v, err := app.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if v.Critic != nil || v.Away != "" {
		t.Fatalf("created without a critic = critic %+v away %q", v.Critic, v.Away)
	}

	same, err := app.Create(ctx, Input{Name: "Critic repeats sidekick", Lead: in.Lead, Sidekick: in.Sidekick,
		Critic: &Side{ProviderID: "local", ModelID: "llama3"}})
	if err != nil {
		t.Fatalf("critic equal to the sidekick refused: %v", err)
	}
	if same.Critic == nil || same.Critic.ProviderID != "local" || same.Critic.ModelID != "llama3" {
		t.Fatalf("critic = %+v, want the sidekick's model", same.Critic)
	}

	// A cloud critic never marks the fusion away while its pair runs locally.
	cloudCritic, err := app.Create(ctx, Input{Name: "Cloud critic", Lead: in.Lead, Sidekick: in.Sidekick,
		Critic: &Side{ProviderID: "cloud", ModelID: "gpt-4o", Effort: "high"}})
	if err != nil {
		t.Fatal(err)
	}
	if cloudCritic.Away != "" {
		t.Fatalf("a cloud critic set away=%q; the critic never sets away", cloudCritic.Away)
	}
	if cloudCritic.Critic == nil || cloudCritic.Critic.Effort != "high" {
		t.Fatalf("cloud critic = %+v", cloudCritic.Critic)
	}

	// An edit without the critic clears it; a runtime-less critic is none.
	cleared := in
	cleared.UpdatedAt = cloudCritic.UpdatedAt
	got, err := app.Update(ctx, cloudCritic.ID, cleared)
	if err != nil {
		t.Fatal(err)
	}
	if got.Critic != nil {
		t.Fatalf("an edit leaving the critic out kept %+v", got.Critic)
	}
	empty := in
	empty.Critic = &Side{Effort: "high"}
	got, err = app.Update(ctx, cloudCritic.ID, empty)
	if err != nil {
		t.Fatal(err)
	}
	if got.Critic != nil {
		t.Fatalf("a critic object naming no runtime stored %+v", got.Critic)
	}

	// A half-set critic side is a 400 naming critic.
	bad := in
	bad.Critic = &Side{AgentID: "claude", ProviderID: "cloud", ModelID: "gpt-4o"}
	if _, err := app.Create(ctx, bad); apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "critic") {
		t.Fatalf("mixed critic err = %v, want a 400 naming critic", err)
	}
	badCritic := in
	badCritic.Critic = &Side{ProviderID: "cloud"}
	if _, err := app.Create(ctx, badCritic); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("provider-only critic err = %v, want 400", err)
	}
}

// The critic room mode round-trips through create, read, and update: an
// absent value means "new", "reuse" persists, and an unknown value is a
// 400 with the domain rule's text.
func TestCriticRoomRoundTripsAndRefusesUnknown(t *testing.T) {
	app, _ := newApp(t)
	ctx := t.Context()

	// Absent means new.
	v, err := app.Create(ctx, pairInput())
	if err != nil {
		t.Fatal(err)
	}
	if v.CriticRoom != "new" {
		t.Fatalf("default criticRoom = %q, want new", v.CriticRoom)
	}

	// Reuse persists through a re-read and an update.
	in := pairInput()
	in.CriticRoom = "reuse"
	in.Name = "Reuse pair"
	v, err = app.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if v.CriticRoom != "reuse" {
		t.Fatalf("created criticRoom = %q, want reuse", v.CriticRoom)
	}
	views, err := app.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got View
	for _, view := range views {
		if view.ID == v.ID {
			got = view
		}
	}
	if got.CriticRoom != "reuse" {
		t.Fatalf("read criticRoom = %q, want reuse", got.CriticRoom)
	}
	in.UpdatedAt = got.UpdatedAt
	in.CriticRoom = "new"
	got, err = app.Update(ctx, v.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.CriticRoom != "new" {
		t.Fatalf("updated criticRoom = %q, want new", got.CriticRoom)
	}

	// An unknown value is refused before anything stores.
	bad := pairInput()
	bad.CriticRoom = "keep"
	if _, err := app.Create(ctx, bad); apperror.As(err).StatusCode() != 400 ||
		!strings.Contains(err.Error(), "critic room must be new or reuse") {
		t.Fatalf("unknown criticRoom err = %v, want a 400 naming the rule", err)
	}
}
