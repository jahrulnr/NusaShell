package repolearned

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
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

func profile(t *testing.T) *aggregate.LearnedProfile {
	t.Helper()
	p := aggregate.NewLearnedProfile()
	now := time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)
	if err := p.Add(enum.LearnedKindAbout, "Writes in casual Indonesian.", "casual Indonesian", "m_1", now); err != nil {
		t.Fatal(err)
	}
	if err := p.Add(enum.LearnedKindStyle, "Keep answers short.", "keep answers short", "m_2", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLearnedLinesRoundTrip(t *testing.T) {
	r, ctx := open(t), context.Background()
	if err := r.Save(ctx, profile(t)); err != nil {
		t.Fatal(err)
	}
	lines, err := r.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 {
		t.Fatalf("listed %d lines", len(lines))
	}
	var about, style bool
	for _, l := range lines {
		switch l.Kind() {
		case enum.LearnedKindAbout:
			about = true
			if l.Text() != "Writes in casual Indonesian." || l.Evidence() != "casual Indonesian" || l.EvidenceMessageID() != "m_1" {
				t.Fatalf("about line = %+v", l)
			}
		case enum.LearnedKindStyle:
			style = true
			if l.Text() != "Keep answers short." {
				t.Fatalf("style line = %+v", l)
			}
		}
	}
	if !about || !style {
		t.Fatalf("kinds missing: %+v", lines)
	}

	// Get by id and Delete.
	id := lines[0].ID()
	got, found, err := r.Get(ctx, id)
	if err != nil || !found || got.ID() != id {
		t.Fatalf("Get = %+v, %v, %v", got, found, err)
	}
	if _, found, _ := r.Get(ctx, "ll_missing"); found {
		t.Fatal("Get answered a missing id as found")
	}
	if ok, err := r.Delete(ctx, id); err != nil || !ok {
		t.Fatalf("Delete = %v, %v", ok, err)
	}
	if ok, _ := r.Delete(ctx, id); ok {
		t.Fatal("second Delete reported true")
	}
}

func TestLearnedLinesSaveReplacesWholeSet(t *testing.T) {
	r, ctx := open(t), context.Background()
	if err := r.Save(ctx, profile(t)); err != nil {
		t.Fatal(err)
	}
	// A second save with only one line removes the other.
	p := aggregate.NewLearnedProfile()
	now := time.Date(2026, 3, 11, 4, 0, 0, 0, time.UTC)
	if err := p.Add(enum.LearnedKindAbout, "Keeps only this.", "only this", "m_3", now); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	lines, err := r.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].Text() != "Keeps only this." {
		t.Fatalf("set after replace = %+v", lines)
	}
	// Saving the empty profile empties the table.
	if err := r.Save(ctx, aggregate.NewLearnedProfile()); err != nil {
		t.Fatal(err)
	}
	if lines, _ := r.List(ctx); len(lines) != 0 {
		t.Fatalf("empty save left %d lines", len(lines))
	}
}

func TestChangeNotices(t *testing.T) {
	r, ctx := open(t), context.Background()
	var seen [][2]any
	r.OnChange(func(id string, deleted bool) { seen = append(seen, [2]any{id, deleted}) })

	// A whole-set save carries no single id, like the memory store's
	// bulk writes.
	if err := r.Save(ctx, profile(t)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != [2]any{"", false} {
		t.Fatalf("save notices = %v, want one (\"\", false)", seen)
	}

	lines, err := r.List(ctx)
	if err != nil || len(lines) == 0 {
		t.Fatalf("List = %v, %v", lines, err)
	}
	if ok, err := r.Delete(ctx, lines[0].ID()); err != nil || !ok {
		t.Fatalf("Delete = %v, %v", ok, err)
	}
	if len(seen) != 2 || seen[1] != [2]any{lines[0].ID(), true} {
		t.Fatalf("delete notices = %v, want (%s, true)", seen, lines[0].ID())
	}

	// A delete of a gone line announces nothing.
	if ok, _ := r.Delete(ctx, lines[0].ID()); ok {
		t.Fatal("second Delete reported true")
	}
	if len(seen) != 2 {
		t.Fatalf("a gone delete announced %v", seen[2:])
	}
}
