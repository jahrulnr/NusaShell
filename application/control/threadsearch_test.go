package appcontrol

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/application/threadsearch"
)

// fakeThreadSearch stands in for the indexer: it records the query and
// scope and answers a fixed model, hits, or error.
type fakeThreadSearch struct {
	mu      sync.Mutex
	model   string
	hits    []threadsearch.Scored
	err     error
	calls   int
	queries []string
	scopes  [][]string
}

func (f *fakeThreadSearch) Meaning(_ context.Context, query string, convIDs []string) (string, []threadsearch.Scored, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.queries = append(f.queries, query)
	f.scopes = append(f.scopes, append([]string(nil), convIDs...))
	return f.model, f.hits, f.err
}

func (f *fakeThreadSearch) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// With no embedding model behind the searcher the response is the word
// pass alone plus semantic "off" — every hit marked "word".
func TestSearchSemanticOffWithoutEmbedding(t *testing.T) {
	app, _, _ := setup(t)
	search := &fakeThreadSearch{model: ""}
	app.UseThreadSearch(search)

	out, err := app.Search(context.Background(), "c_self", SearchInput{Query: "built"})
	if err != nil {
		t.Fatal(err)
	}
	if out["semantic"] != "off" {
		t.Fatalf("semantic = %v, want off", out["semantic"])
	}
	hits := out["hits"].([]Hit)
	if len(hits) != 1 || hits[0].ThreadID != "c_other" || hits[0].Seq != 1 {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].Match != "word" || hits[0].Score != 0 {
		t.Fatalf("word hit = %+v, want match word and no score", hits[0])
	}
	if search.callCount() != 1 {
		t.Fatalf("meaning calls = %d, want 1", search.callCount())
	}
}

// With an embedding model the meaning pass runs: hits the word pass missed
// follow it, marked "meaning" with their cosine.
func TestSearchMeaningHitsFollowWordHits(t *testing.T) {
	app, _, _ := setup(t)
	search := &fakeThreadSearch{
		model: "prov/m1",
		hits: []threadsearch.Scored{
			{ConversationID: "c_other", Seq: 0, Score: 0.91},
			{ConversationID: "c_self", Seq: 0, Score: 0.4}, // no such message — skipped
		},
	}
	app.UseThreadSearch(search)

	out, err := app.Search(context.Background(), "c_self", SearchInput{Query: "unrelated words"})
	if err != nil {
		t.Fatal(err)
	}
	if out["semantic"] != "on" {
		t.Fatalf("semantic = %v, want on", out["semantic"])
	}
	hits := out["hits"].([]Hit)
	if len(hits) != 1 {
		t.Fatalf("hits = %+v, want only the c_other meaning hit", hits)
	}
	h := hits[0]
	if h.ThreadID != "c_other" || h.Seq != 0 || h.Match != "meaning" || h.Score != 0.91 {
		t.Fatalf("hit = %+v", h)
	}
	if h.Kind != "text" || h.Role != "user" || h.Snippet != "build it" {
		t.Fatalf("hit fields = %+v", h)
	}
	if h.Label != "crow" || h.Title != "Builder" {
		t.Fatalf("hit identity = %+v", h)
	}
}

// A position already answered by the word pass is not repeated as a
// meaning hit; word hits keep the front of the list.
func TestSearchWordHitComesFirstAndDedupes(t *testing.T) {
	app, _, _ := setup(t)
	search := &fakeThreadSearch{
		model: "prov/m1",
		hits: []threadsearch.Scored{
			{ConversationID: "c_other", Seq: 1, Score: 0.99}, // the word hit's own position
			{ConversationID: "c_other", Seq: 0, Score: 0.8},
		},
	}
	app.UseThreadSearch(search)

	out, err := app.Search(context.Background(), "c_self", SearchInput{Query: "built"})
	if err != nil {
		t.Fatal(err)
	}
	hits := out["hits"].([]Hit)
	if len(hits) != 2 {
		t.Fatalf("hits = %+v, want word hit + one meaning hit", hits)
	}
	if hits[0].Match != "word" || hits[0].Seq != 1 || hits[1].Match != "meaning" || hits[1].Seq != 0 {
		t.Fatalf("order = %+v, want word seq 1 then meaning seq 0", hits)
	}
}

// An embedder failure degrades to word hits with semantic "unavailable".
func TestSearchMeaningUnavailableOnEmbedError(t *testing.T) {
	app, _, _ := setup(t)
	search := &fakeThreadSearch{err: errors.New("provider down")}
	app.UseThreadSearch(search)

	out, err := app.Search(context.Background(), "c_self", SearchInput{Query: "built"})
	if err != nil {
		t.Fatal(err)
	}
	if out["semantic"] != "unavailable" {
		t.Fatalf("semantic = %v, want unavailable", out["semantic"])
	}
	hits := out["hits"].([]Hit)
	if len(hits) != 1 || hits[0].Match != "word" {
		t.Fatalf("hits = %+v, want the word hit unchanged", hits)
	}
}

// kinds without "text" skips the meaning pass entirely.
func TestSearchToolKindsSkipMeaning(t *testing.T) {
	app, _, _ := setup(t)
	search := &fakeThreadSearch{model: "prov/m1", hits: []threadsearch.Scored{{ConversationID: "c_other", Seq: 0, Score: 0.9}}}
	app.UseThreadSearch(search)

	out, err := app.Search(context.Background(), "c_self", SearchInput{Query: "built", Kinds: []string{"tool"}})
	if err != nil {
		t.Fatal(err)
	}
	if out["semantic"] != "off" {
		t.Fatalf("semantic = %v, want off", out["semantic"])
	}
	if search.callCount() != 0 {
		t.Fatalf("meaning calls = %d, want 0", search.callCount())
	}
	if hits := out["hits"].([]Hit); len(hits) != 0 {
		t.Fatalf("hits = %+v, want none for tool-only kinds", hits)
	}
}
