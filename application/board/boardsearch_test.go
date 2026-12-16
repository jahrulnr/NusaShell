package appboard

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeBoardSearch is a canned BoardIndexer for the list merge and hooks.
type fakeBoardSearch struct {
	mu           sync.Mutex
	model        string
	hits         []dservice.BoardMeaningHit
	err          error
	reindexed    []string
	dropped      []string
	meaningCalls int
}

func (f *fakeBoardSearch) Reindex(_ context.Context, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reindexed = append(f.reindexed, id)
}

func (f *fakeBoardSearch) Drop(_ context.Context, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropped = append(f.dropped, id)
}

func (f *fakeBoardSearch) Meaning(_ context.Context, _, _ string) (string, []dservice.BoardMeaningHit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.meaningCalls++
	return f.model, f.hits, f.err
}

func (f *fakeBoardSearch) hasReindexed(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.reindexed {
		if x == id {
			return true
		}
	}
	return false
}

func (f *fakeBoardSearch) hasDropped(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.dropped {
		if x == id {
			return true
		}
	}
	return false
}

func mkTicket(t *testing.T, fx boardFixture, title, body string) TicketView {
	t.Helper()
	v, err := fx.app.Create(context.Background(), "p_1", valueobject.OwnerActor(), CreateInput{Title: title, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestListSemanticStates(t *testing.T) {
	ctx := context.Background()

	// No indexer wired: off, word hits marked.
	fx := setupBoard(t)
	mkTicket(t, fx, "alpha report", "")
	out, err := fx.app.List(ctx, "p_1", drepo.TicketFilter{Query: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Semantic != "off" || len(out.Tickets) != 1 || out.Tickets[0].Match != "word" {
		t.Fatalf("off list = semantic %q, %+v", out.Semantic, out.Tickets)
	}

	// Empty query: byte-identical — no semantic, no match fields.
	out, err = fx.app.List(ctx, "p_1", drepo.TicketFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Semantic != "" || out.Tickets[0].Match != "" || out.Tickets[0].Score != 0 {
		t.Fatalf("empty query leaked search fields: %+v", out)
	}
}

func TestListMeaningMerge(t *testing.T) {
	ctx := context.Background()
	fx := setupBoard(t)
	word := mkTicket(t, fx, "alpha report", "words about alpha")
	mean := mkTicket(t, fx, "beta popup", "folder picker work")
	dup := mkTicket(t, fx, "gamma notes", "")

	fake := &fakeBoardSearch{model: "prov/m1", hits: []dservice.BoardMeaningHit{
		{TicketID: mean.ID, Score: 0.9},
		{TicketID: word.ID, Score: 0.8},  // already a word hit: deduplicated
		{TicketID: dup.ID, Score: 0.29},  // below threshold: filtered
		{TicketID: "ghost", Score: 0.99}, // no such ticket: skipped
	}}
	fx.app.UseBoardSearch(fake)

	out, err := fx.app.List(ctx, "p_1", drepo.TicketFilter{Query: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Semantic != "on" {
		t.Fatalf("semantic = %q, want on", out.Semantic)
	}
	if len(out.Tickets) != 2 {
		t.Fatalf("tickets = %d, want word + one meaning hit: %+v", len(out.Tickets), out.Tickets)
	}
	if out.Tickets[0].ID != word.ID || out.Tickets[0].Match != "word" {
		t.Fatalf("first = %+v, want the word hit", out.Tickets[0])
	}
	last := out.Tickets[1]
	if last.ID != mean.ID || last.Match != "meaning" || last.Score != 0.9 {
		t.Fatalf("meaning hit = %+v", last)
	}
	if out.Total != 2 {
		t.Fatalf("total = %d, want 2 (1 word + 1 appended meaning)", out.Total)
	}
}

func TestListExactRefStaysFirst(t *testing.T) {
	ctx := context.Background()
	fx := setupBoard(t)
	mkTicket(t, fx, "alpha one", "")
	target := mkTicket(t, fx, "beta two", "")

	fake := &fakeBoardSearch{model: "prov/m1", hits: []dservice.BoardMeaningHit{
		{TicketID: target.ID, Score: 0.5},
	}}
	fx.app.UseBoardSearch(fake)

	out, err := fx.app.List(ctx, "p_1", drepo.TicketFilter{Query: "#" + strconv.Itoa(target.Number)})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Tickets) == 0 || out.Tickets[0].ID != target.ID {
		t.Fatalf("exact ref did not lead: %+v", out.Tickets)
	}
}

func TestListMeaningUnavailable(t *testing.T) {
	ctx := context.Background()
	fx := setupBoard(t)
	mkTicket(t, fx, "alpha report", "")
	fx.app.UseBoardSearch(&fakeBoardSearch{err: errors.New("embed down")})

	out, err := fx.app.List(ctx, "p_1", drepo.TicketFilter{Query: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Semantic != "unavailable" || len(out.Tickets) != 1 || out.Tickets[0].Match != "word" {
		t.Fatalf("unavailable list = %q %+v", out.Semantic, out.Tickets)
	}
}

func TestListNoModelIsOff(t *testing.T) {
	ctx := context.Background()
	fx := setupBoard(t)
	mkTicket(t, fx, "alpha report", "")
	fx.app.UseBoardSearch(&fakeBoardSearch{model: ""})

	out, err := fx.app.List(ctx, "p_1", drepo.TicketFilter{Query: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Semantic != "off" || len(out.Tickets) != 1 {
		t.Fatalf("off list = %q %+v", out.Semantic, out.Tickets)
	}
}

func TestWriteHooksReindexAndDrop(t *testing.T) {
	ctx := context.Background()
	fx := setupBoard(t)
	fake := &fakeBoardSearch{}
	fx.app.UseBoardSearch(fake)

	v := mkTicket(t, fx, "hooked ticket", "body")
	if !fake.hasReindexed(v.ID) {
		t.Fatal("create did not reindex")
	}
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), "#"+strconv.Itoa(v.Number), UpdateInput{Title: ptr("hooked ticket v2")}); err != nil {
		t.Fatal(err)
	}
	if got := countReindexed(fake, v.ID); got != 2 {
		t.Fatalf("reindex calls for %s = %d, want 2 (create+update)", v.ID, got)
	}
	if _, err := fx.app.Archive(ctx, "p_1", valueobject.OwnerActor(), "#"+strconv.Itoa(v.Number)); err != nil {
		t.Fatal(err)
	}
	if !fake.hasDropped(v.ID) {
		t.Fatal("archive did not drop")
	}
	if _, err := fx.app.Restore(ctx, "p_1", valueobject.OwnerActor(), "#"+strconv.Itoa(v.Number)); err != nil {
		t.Fatal(err)
	}
	if got := countReindexed(fake, v.ID); got != 3 {
		t.Fatalf("reindex calls after restore = %d, want 3", got)
	}
	if err := fx.app.Delete(ctx, "p_1", valueobject.OwnerActor(), "#"+strconv.Itoa(v.Number)); err != nil {
		t.Fatal(err)
	}
	if got := countDropped(fake, v.ID); got != 2 {
		t.Fatalf("drop calls = %d, want 2 (archive+delete)", got)
	}
}

func countReindexed(f *fakeBoardSearch, id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, x := range f.reindexed {
		if x == id {
			n++
		}
	}
	return n
}

func countDropped(f *fakeBoardSearch, id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, x := range f.dropped {
		if x == id {
			n++
		}
	}
	return n
}
