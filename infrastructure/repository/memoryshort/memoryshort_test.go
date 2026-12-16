package repomemoryshort

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func open(t *testing.T) *Repository {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func topic(t *testing.T, label string, now time.Time) *entity.ShortTopic {
	t.Helper()
	topic, err := entity.NewShortTopic("", label, "works on "+label, "2026-03-10", now)
	if err != nil {
		t.Fatal(err)
	}
	return topic
}

func TestShortMemoryRoundTrip(t *testing.T) {
	r, ctx := open(t), context.Background()
	now := time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)
	s := aggregate.NewShortMemory()
	first := topic(t, "deploys", now)
	first.SetWeight(2.5)
	first.SetDaysSeen(4)
	first.SetLastSeen("2026-03-09")
	s.Hydrate(first)
	s.Hydrate(topic(t, "reviews", now))
	if err := r.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	got, err := r.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Topics()) != 2 {
		t.Fatalf("loaded %d topics", len(got.Topics()))
	}
	var found *entity.ShortTopic
	for _, topic := range got.Topics() {
		if topic.Label() == "deploys" {
			found = topic
		}
	}
	if found == nil {
		t.Fatal("the deploys topic did not load")
	}
	if found.Weight() != 2.5 || found.DaysSeen() != 4 || found.LastSeen() != "2026-03-09" {
		t.Fatalf("stored fields lost: weight %v days %d lastSeen %q",
			found.Weight(), found.DaysSeen(), found.LastSeen())
	}
	if !found.CreatedAt().Equal(now) || !found.UpdatedAt().Equal(now) {
		t.Fatal("timestamps did not survive")
	}
}

func TestShortMemorySaveDeletesRemoved(t *testing.T) {
	r, ctx := open(t), context.Background()
	now := time.Now()
	keep := topic(t, "deploys", now)
	drop := topic(t, "reviews", now)
	s := aggregate.NewShortMemory()
	s.Hydrate(keep)
	s.Hydrate(drop)
	if err := r.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Forget(drop.ID())
	if err := r.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	got, err := r.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Topics()) != 1 || got.Topics()[0].ID() != keep.ID() {
		t.Fatalf("the removed topic survived: %+v", got.Topics())
	}
}

func TestShortMemoryForget(t *testing.T) {
	r, ctx := open(t), context.Background()
	s := aggregate.NewShortMemory()
	topic := topic(t, "deploys", time.Now())
	s.Hydrate(topic)
	if err := r.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	ok, err := r.Forget(ctx, topic.ID())
	if err != nil || !ok {
		t.Fatalf("forget: %v %v", ok, err)
	}
	ok, err = r.Forget(ctx, topic.ID())
	if err != nil || ok {
		t.Fatalf("second forget: %v %v", ok, err)
	}
	ok, err = r.Forget(ctx, "stt_missing")
	if err != nil || ok {
		t.Fatalf("missing forget: %v %v", ok, err)
	}
}

func TestShortMemoryEmptyLoad(t *testing.T) {
	r, ctx := open(t), context.Background()
	got, err := r.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Topics()) != 0 {
		t.Fatal("an empty table is not an empty set")
	}
}
