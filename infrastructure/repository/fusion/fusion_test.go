package repofusion

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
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
	lead, _ := valueobject.NewAgentBinding("claude", "opus")
	side, _ := valueobject.NewHarnessBinding("openrouter", "deepseek/v4")
	if err := f.SetPair(lead, side, "medium"); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), f, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(t.Context(), f.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Lead() != lead || got.Sidekick() != side || got.SidekickEffort() != "medium" || got.Name() != "Opus + Codex" {
		t.Fatalf("got lead=%+v sidekick=%+v effort=%q", got.Lead(), got.Sidekick(), got.SidekickEffort())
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
