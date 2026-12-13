package leaderboard

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func newStore(t *testing.T) (drepo.Leaderboard, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nested", "leaderboard.json")
	store, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return store, path
}

func snap(entries int, at time.Time) valueobject.SourceSnapshot {
	es := make([]valueobject.BenchmarkEntry, entries)
	for i := range es {
		es[i] = valueobject.BenchmarkEntry{
			Source: valueobject.SourceSwebench, ModelDisplay: "M", Key: "k",
			Score: float64(i), Agent: "A",
		}
	}
	return valueobject.SourceSnapshot{Entries: es, FetchedAt: at, UpstreamDate: "2026-11-22"}
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	store, _ := newStore(t)
	cache, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cache) != 0 {
		t.Fatalf("cache = %+v, want empty", cache)
	}
}

func TestSaveMergesOneSource(t *testing.T) {
	store, path := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 1, 2, 3, 0, time.UTC)

	if err := store.Save(ctx, valueobject.SourceSwebench, snap(2, at)); err != nil {
		t.Fatalf("Save swebench: %v", err)
	}
	if err := store.Save(ctx, valueobject.SourceArena, snap(3, at.Add(time.Hour))); err != nil {
		t.Fatalf("Save arena: %v", err)
	}

	cache, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cache[valueobject.SourceSwebench].Entries) != 2 ||
		len(cache[valueobject.SourceArena].Entries) != 3 {
		t.Fatalf("cache = %+v", cache)
	}
	if !cache[valueobject.SourceSwebench].FetchedAt.Equal(at) {
		t.Fatalf("swebench fetchedAt = %v", cache[valueobject.SourceSwebench].FetchedAt)
	}

	// The file is one JSON document keyed by source.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || raw[0] != '{' {
		t.Fatalf("cache file is not a JSON object: %q", raw[:40])
	}
}

func TestSaveReplacesSameSource(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()
	at := time.Now()
	if err := store.Save(ctx, valueobject.SourceSwebench, snap(5, at)); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, valueobject.SourceSwebench, snap(1, at.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	cache, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cache[valueobject.SourceSwebench].Entries) != 1 {
		t.Fatalf("entries = %d, want replaced 1", len(cache[valueobject.SourceSwebench].Entries))
	}
}

func TestLoadCorruptFileIsError(t *testing.T) {
	store, path := newStore(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(context.Background()); err == nil {
		t.Fatal("corrupt cache must error, not read as empty")
	}
	if err := store.Save(context.Background(), valueobject.SourceArena, snap(1, time.Now())); err == nil {
		t.Fatal("Save over a corrupt cache must error too — the merge cannot read it")
	}
}

func TestSaveConcurrentSources(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()
	done := make(chan error, 2)
	go func() { done <- store.Save(ctx, valueobject.SourceSwebench, snap(1, time.Now())) }()
	go func() { done <- store.Save(ctx, valueobject.SourceArena, snap(1, time.Now())) }()
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
	cache, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cache) != 2 {
		t.Fatalf("cache lost a source: %+v", cache)
	}
}

func TestSaveLoadKeepsEntryFields(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()
	lower, upper := 1500.0, 1600.0
	votes := 4255
	snapshot := valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{{
			Source: valueobject.SourceArena, ModelDisplay: "Claude Opus 5 (High)",
			Key: "5 claude opus", Score: 1550, Effort: enum.EffortHigh,
			Submitted: "2026-11-22", RatingLower: &lower, RatingUpper: &upper,
			VoteCount: &votes, Ambiguous: true,
		}},
		FetchedAt: time.Now(),
	}
	if err := store.Save(ctx, valueobject.SourceArena, snapshot); err != nil {
		t.Fatalf("Save: %v", err)
	}
	cache, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := cache[valueobject.SourceArena].Entries[0]
	if got.Effort != enum.EffortHigh || got.Submitted != "2026-11-22" ||
		got.RatingLower == nil || *got.RatingLower != lower ||
		got.RatingUpper == nil || *got.RatingUpper != upper ||
		got.VoteCount == nil || *got.VoteCount != votes || !got.Ambiguous {
		t.Fatalf("round-trip entry = %+v", got)
	}
}
