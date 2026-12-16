package boardsearch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// fakeStore is an in-memory BoardVectorStore.
type fakeStore struct {
	mu      sync.Mutex
	vectors map[string]drepo.BoardTicketVector
	tickets map[string]drepo.BoardTicketRef
}

func newFakeStore() *fakeStore {
	return &fakeStore{vectors: map[string]drepo.BoardTicketVector{}, tickets: map[string]drepo.BoardTicketRef{}}
}

func (s *fakeStore) PutBoardTicketVectors(_ context.Context, rows []drepo.BoardTicketVector) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range rows {
		s.vectors[r.TicketID] = r
	}
	return nil
}

func (s *fakeStore) BoardTicketVector(_ context.Context, id string) (drepo.BoardTicketVector, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.vectors[id]
	return v, ok, nil
}

func (s *fakeStore) BoardTicketVectors(_ context.Context, model, projectID string) ([]drepo.BoardTicketVector, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []drepo.BoardTicketVector
	for _, v := range s.vectors {
		if v.Model != model {
			continue
		}
		t, live := s.tickets[v.TicketID]
		if !live || (projectID != "" && t.ProjectID != projectID) {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *fakeStore) UnindexedBoardTicketCount(_ context.Context, model string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id := range s.tickets {
		if v, ok := s.vectors[id]; !ok || v.Model != model {
			n++
		}
	}
	return n, nil
}

func (s *fakeStore) DeleteBoardTicketVector(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.vectors, id)
	return nil
}

func (s *fakeStore) DeleteStaleBoardTicketVectors(_ context.Context, model string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, v := range s.vectors {
		if v.Model != model {
			delete(s.vectors, id)
		}
	}
	return nil
}

func (s *fakeStore) BoardTicket(_ context.Context, id string) (drepo.BoardTicketRef, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[id]
	return t, ok, nil
}

func (s *fakeStore) LiveBoardTickets(context.Context) ([]drepo.BoardTicketRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []drepo.BoardTicketRef
	for _, t := range s.tickets {
		out = append(out, t)
	}
	return out, nil
}

func (s *fakeStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.vectors)
}

// fakeEmbedder returns deterministic vectors: dim 0 carries a hash-ish
// value so different texts score differently under Cosine.
type fakeEmbedder struct {
	mu    sync.Mutex
	model string
	err   error
	calls int
	texts []string
}

func (e *fakeEmbedder) Embed(_ context.Context, texts []string, _ dservice.EmbedPurpose) ([][]float32, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls++
	e.texts = append(e.texts, texts...)
	if e.err != nil {
		return nil, "", e.err
	}
	if e.model == "" {
		return nil, "", nil
	}
	vecs := make([][]float32, len(texts))
	for i, t := range texts {
		vecs[i] = []float32{float32(len(t) % 7), 1, 0}
	}
	return vecs, e.model, nil
}

func (e *fakeEmbedder) embedCalls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

func seedStore() *fakeStore {
	s := newFakeStore()
	for _, id := range []string{"t1", "t2", "t3"} {
		s.tickets[id] = drepo.BoardTicketRef{ID: id, ProjectID: "p1", Title: "title " + id, Body: "body " + id}
	}
	return s
}

func TestSweepIndexesEveryLiveTicketOnce(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: "prov/m1"}
	x := New(store, embed, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	x.Run(ctx)

	if got := store.count(); got != 3 {
		t.Fatalf("vectors after sweep = %d, want 3", got)
	}
	// A second sweep embeds nothing new: every live ticket already has a
	// row for the current model.
	calls := embed.embedCalls()
	x.sweep(ctx)
	if embed.embedCalls() != calls {
		t.Fatalf("second sweep made %d embed calls, want 0", embed.embedCalls()-calls)
	}
	if got := store.count(); got != 3 {
		t.Fatalf("vectors after second sweep = %d, want 3", got)
	}
}

func TestSweepNoModelEmbedsNothing(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: ""} // embedding role unset
	x := New(store, embed, nil)
	x.sweep(context.Background())
	if store.count() != 0 {
		t.Fatalf("vectors = %d, want 0 with no embedding model", store.count())
	}
}

func TestFailingEmbedderLeavesTicketUnindexed(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: "prov/m1", err: errors.New("provider down")}
	x := New(store, embed, nil)
	x.Reindex(context.Background(), "t1")
	// The worker is async; give it a beat, then check nothing was written
	// and nothing panicked — the write path itself never saw an error.
	time.Sleep(50 * time.Millisecond)
	if store.count() != 0 {
		t.Fatalf("vectors = %d, want 0 after embed failure", store.count())
	}
}

// waitEmbedCalls polls until the fake embedder has been called want times.
func waitEmbedCalls(t *testing.T, embed *fakeEmbedder, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if embed.embedCalls() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("embed calls = %d, want %d", embed.embedCalls(), want)
}

// waitVector polls until ticket id has a stored vector.
func waitVector(t *testing.T, store *fakeStore, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok, _ := store.BoardTicketVector(context.Background(), id); ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("ticket %s has no vector", id)
}

func TestFailedEmbedStaysPending(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: "prov/m1", err: errors.New("provider down")}
	x := New(store, embed, nil)
	ctx := context.Background()

	x.Reindex(ctx, "t1")
	waitEmbedCalls(t, embed, 1)
	time.Sleep(50 * time.Millisecond) // let indexDirty re-mark the failure

	// The embedder recovers; a later write's drain retries the pending
	// ticket — no sweep ran, so only a kept-dirty id can produce this.
	embed.mu.Lock()
	embed.err = nil
	embed.mu.Unlock()
	x.Reindex(ctx, "t2")
	waitVector(t, store, "t1")
	waitVector(t, store, "t2")
}

func TestRecoveredEmbedderSweepIndexesPending(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: "prov/m1", err: errors.New("provider down")}
	x := New(store, embed, nil)
	ctx := context.Background()

	x.Reindex(ctx, "t1")
	waitEmbedCalls(t, embed, 1)
	time.Sleep(50 * time.Millisecond) // let indexDirty re-mark the failure

	embed.mu.Lock()
	embed.err = nil
	embed.mu.Unlock()
	// The periodic path — no write to the ticket — indexes what the
	// failed embed left pending.
	x.retrySweep(ctx)
	if _, ok, _ := store.BoardTicketVector(ctx, "t1"); !ok {
		t.Fatal("recovered sweep did not index the pending ticket")
	}
}

func TestRetrySweepIndexesOnlyMissing(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: "prov/m1"}
	x := New(store, embed, nil)
	ctx := context.Background()

	x.sweep(ctx)
	if got := store.count(); got != 3 {
		t.Fatalf("sweep = %d, want 3", got)
	}
	// Every live ticket has a row for the current model: the gate's count
	// is zero, so the re-sweep embeds nothing.
	calls := embed.embedCalls()
	x.retrySweep(ctx)
	if embed.embedCalls() != calls {
		t.Fatalf("retrySweep with nothing missing made %d embed calls, want 0", embed.embedCalls()-calls)
	}

	// A ticket loses its row — the shape a failed embed leaves — and the
	// next re-sweep indexes it without any write to it.
	if err := store.DeleteBoardTicketVector(ctx, "t2"); err != nil {
		t.Fatal(err)
	}
	x.retrySweep(ctx)
	if _, ok, _ := store.BoardTicketVector(ctx, "t2"); !ok {
		t.Fatal("retrySweep did not index the missing ticket")
	}
	if got := store.count(); got != 3 {
		t.Fatalf("vectors after retrySweep = %d, want 3", got)
	}
}

func TestSweepEmbedsEachPendingTicketOnce(t *testing.T) {
	store := newFakeStore()
	for i := 0; i < 40; i++ {
		id := fmt.Sprintf("t%02d", i)
		store.tickets[id] = drepo.BoardTicketRef{ID: id, ProjectID: "p1", Title: "title " + id, Body: "body " + id}
	}
	embed := &fakeEmbedder{model: "prov/m1"}
	x := New(store, embed, nil)
	ctx := context.Background()

	x.sweep(ctx)
	if got := store.count(); got != 40 {
		t.Fatalf("vectors = %d, want 40", got)
	}
	// 40 tickets cross the 32-ticket batch boundary; each text must reach
	// the embedder exactly once.
	if got := len(embed.texts); got != 40 {
		t.Fatalf("embedded texts = %d, want 40", got)
	}
	seen := map[string]int{}
	for _, tx := range embed.texts {
		seen[tx]++
	}
	for id, ref := range store.tickets {
		if n := seen[vectorText(ref)]; n != 1 {
			t.Fatalf("ticket %s embedded %d times, want 1", id, n)
		}
	}

	calls := embed.embedCalls()
	x.sweep(ctx)
	if embed.embedCalls() != calls {
		t.Fatalf("second sweep made %d embed calls, want 0", embed.embedCalls()-calls)
	}
}

func TestReindexIndexesTicket(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: "prov/m1"}
	x := New(store, embed, nil)
	ctx := context.Background()
	// No sweep: the dirty worker alone must index the ticket.
	x.Reindex(ctx, "t1")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if v, ok, _ := store.BoardTicketVector(ctx, "t1"); ok && v.Model == "prov/m1" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("reindexed ticket has no vector")
}

func TestDropRemovesVector(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: "prov/m1"}
	x := New(store, embed, nil)
	ctx := context.Background()
	x.sweep(ctx)
	if store.count() != 3 {
		t.Fatalf("sweep = %d", store.count())
	}
	x.Drop(ctx, "t1")
	if _, ok, _ := store.BoardTicketVector(ctx, "t1"); ok {
		t.Fatal("drop left the vector")
	}
	if got := store.count(); got != 2 {
		t.Fatalf("after drop = %d, want 2", got)
	}
}

func TestModelChangeReembeds(t *testing.T) {
	store := seedStore()
	embed := &fakeEmbedder{model: "prov/m1"}
	x := New(store, embed, nil)
	ctx := context.Background()
	x.sweep(ctx)
	if store.count() != 3 {
		t.Fatalf("sweep = %d", store.count())
	}
	// The role moves to another model: the sweep sees no current-model rows
	// and re-embeds everything; stale rows are swept after.
	embed.mu.Lock()
	embed.model = "prov/m2"
	embed.mu.Unlock()
	x.mu.Lock()
	x.model = ""
	x.mu.Unlock()
	x.sweep(ctx)
	x.deleteStale(ctx, "prov/m2")
	for id := range store.tickets {
		v, ok, _ := store.BoardTicketVector(ctx, id)
		if !ok || v.Model != "prov/m2" {
			t.Fatalf("%s vector = %+v %v, want prov/m2", id, v, ok)
		}
	}
}

func TestMeaningReportsStates(t *testing.T) {
	store := seedStore()
	x := New(store, &fakeEmbedder{model: ""}, nil)
	model, hits, err := x.Meaning(context.Background(), "p1", "q")
	if err != nil || model != "" || hits != nil {
		t.Fatalf("no model: %q %+v %v", model, hits, err)
	}

	x2 := New(store, &fakeEmbedder{model: "prov/m1", err: errors.New("down")}, nil)
	if _, _, err := x2.Meaning(context.Background(), "p1", "q"); err == nil {
		t.Fatal("embed error did not surface")
	}
}
