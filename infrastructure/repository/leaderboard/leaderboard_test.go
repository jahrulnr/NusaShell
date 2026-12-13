package leaderboard

import (
	"bytes"
	"context"
	"encoding/json"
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
			Source: valueobject.SourceArena, ModelDisplay: "M", Key: "k",
			Score: float64(i),
		}
	}
	return valueobject.SourceSnapshot{Entries: es, FetchedAt: at, UpstreamDate: "2026-11-22"}
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	store, _ := newStore(t)
	snap, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !snap.FetchedAt.IsZero() || len(snap.Entries) != 0 {
		t.Fatalf("snapshot = %+v, want empty", snap)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	store, path := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 1, 2, 3, 0, time.UTC)

	if err := store.Save(ctx, snap(3, at)); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(got.Entries))
	}
	if !got.FetchedAt.Equal(at) || got.UpstreamDate != "2026-11-22" {
		t.Fatalf("snapshot = %+v", got)
	}

	// The file is one JSON document with the arena subsection.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || raw[0] != '{' {
		t.Fatalf("cache file is not a JSON object: %q", raw[:40])
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("cache file is not a JSON object: %v", err)
	}
	if _, ok := doc["arena"]; !ok {
		t.Fatalf("cache document has no arena key: %s", raw)
	}
}

func TestSaveReplacesSnapshot(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()
	at := time.Now()
	if err := store.Save(ctx, snap(5, at)); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, snap(1, at.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 1 {
		t.Fatalf("entries = %d, want replaced 1", len(got.Entries))
	}
}

func TestLoadIgnoresUnknownSourceKeys(t *testing.T) {
	store, path := newStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 1, 2, 3, 0, time.UTC)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// A document written while a second source existed: the dropped
	// key is ignored on read and gone after the next save.
	raw := []byte(`{"swebench":{"entries":[],"fetchedAt":"2026-12-01T00:00:00Z"},"arena":{"entries":[],"fetchedAt":"2026-12-13T01:02:03Z","upstreamDate":"2026-11-22"}}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.FetchedAt.Equal(at) || got.UpstreamDate != "2026-11-22" {
		t.Fatalf("snapshot = %+v", got)
	}
	if err := store.Save(ctx, got); err != nil {
		t.Fatalf("Save: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(after, []byte("swebench")) {
		t.Fatalf("dropped source key survived a save: %s", after)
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
	// Save does not read the document — it rewrites it whole, so a
	// corrupt cache is replaced rather than propagated.
	if err := store.Save(context.Background(), snap(1, time.Now())); err != nil {
		t.Fatalf("Save over a corrupt cache must succeed — the write replaces it: %v", err)
	}
	if _, err := store.Load(context.Background()); err != nil {
		t.Fatalf("Load after repair: %v", err)
	}
}

func TestSaveConcurrent(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()
	done := make(chan error, 2)
	go func() { done <- store.Save(ctx, snap(1, time.Now())) }()
	go func() { done <- store.Save(ctx, snap(2, time.Now())) }()
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
	got, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 1 && len(got.Entries) != 2 {
		t.Fatalf("snapshot = %+v, want one of the two writes", got)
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
			Submitted:   "2026-11-22",
			RatingLower: &lower, RatingUpper: &upper,
			VoteCount: &votes, Ambiguous: true,
		}},
		FetchedAt: time.Now(),
	}
	if err := store.Save(ctx, snapshot); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := store.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	entry := got.Entries[0]
	if entry.Effort != enum.EffortHigh || entry.Submitted != "2026-11-22" ||
		entry.RatingLower == nil || *entry.RatingLower != lower ||
		entry.RatingUpper == nil || *entry.RatingUpper != upper ||
		entry.VoteCount == nil || *entry.VoteCount != votes || !entry.Ambiguous {
		t.Fatalf("round-trip entry = %+v", entry)
	}
}
