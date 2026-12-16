package boardvector

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func open(t *testing.T) (*Repository, func()) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	return New(db), func() { db.Close() }
}

// addTicket inserts the minimum live board_tickets row the joins need.
var ticketSeq int

func addTicket(t *testing.T, r *Repository, id, project string, archived bool) {
	t.Helper()
	ticketSeq++
	archivedAt := int64(0)
	if archived {
		archivedAt = 1700000000000
	}
	_, err := r.db.ExecContext(context.Background(), `INSERT INTO board_tickets
		(id, project_id, number, title, body, kind, status, priority, labels, files,
		 assignee_kind, assignee_id, assignee_name, reporter_kind, reporter_id, reporter_name,
		 blocked, blocked_reason, owner_unread, archived_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'task', 'todo', 'medium', '[]', '[]',
		 '', '', '', 'thread', 'c1', 'tester', 0, '', 0, ?, 1700000000000, 1700000000000)`,
		id, project, ticketSeq, "title-"+id, "body-"+id, archivedAt)
	if err != nil {
		t.Fatal(err)
	}
}

func TestBoardTicketVectorsRoundTrip(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	at := time.UnixMilli(1700000000000)
	addTicket(t, r, "t1", "p1", false)
	addTicket(t, r, "t2", "p2", false)

	if err := r.PutBoardTicketVectors(ctx, []drepo.BoardTicketVector{
		{TicketID: "t1", Model: "prov/m1", Vector: []float32{1, 0.5}, UpdatedAt: at},
		{TicketID: "t2", Model: "prov/m1", Vector: []float32{0, 1}, UpdatedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	// Upsert replaces the row.
	if err := r.PutBoardTicketVectors(ctx, []drepo.BoardTicketVector{
		{TicketID: "t1", Model: "prov/m2", Vector: []float32{0, 0, 1}, UpdatedAt: at.Add(time.Second)},
	}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := r.BoardTicketVector(ctx, "t1")
	if err != nil || !ok {
		t.Fatalf("get = %v, %v", ok, err)
	}
	if got.Model != "prov/m2" || len(got.Vector) != 3 || got.Vector[2] != 1 || !got.UpdatedAt.Equal(at.Add(time.Second)) {
		t.Fatalf("row = %+v", got)
	}
	if _, ok, err := r.BoardTicketVector(ctx, "missing"); err != nil || ok {
		t.Fatalf("missing = %v, %v", ok, err)
	}
}

func TestBoardTicketVectorsScanScopes(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	at := time.UnixMilli(1700000000000)
	addTicket(t, r, "t1", "p1", false)
	addTicket(t, r, "t2", "p2", false)
	addTicket(t, r, "t3", "p1", true) // archived
	addTicket(t, r, "t4", "p1", false)
	// t4 has a vector for another model only.
	if err := r.PutBoardTicketVectors(ctx, []drepo.BoardTicketVector{
		{TicketID: "t1", Model: "prov/m1", Vector: []float32{1}, UpdatedAt: at},
		{TicketID: "t2", Model: "prov/m1", Vector: []float32{2}, UpdatedAt: at},
		{TicketID: "t3", Model: "prov/m1", Vector: []float32{3}, UpdatedAt: at},
		{TicketID: "t4", Model: "prov/m2", Vector: []float32{4}, UpdatedAt: at},
		{TicketID: "gone", Model: "prov/m1", Vector: []float32{5}, UpdatedAt: at}, // no ticket row
	}); err != nil {
		t.Fatal(err)
	}

	all, err := r.BoardTicketVectors(ctx, "prov/m1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("all-project scan = %+v, want t1+t2 (archived, other-model, orphan excluded)", all)
	}
	p1, err := r.BoardTicketVectors(ctx, "prov/m1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(p1) != 1 || p1[0].TicketID != "t1" {
		t.Fatalf("p1 scan = %+v, want only t1", p1)
	}
}

func TestUnindexedBoardTicketCount(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	addTicket(t, r, "t1", "p1", false)
	addTicket(t, r, "t2", "p1", false)
	addTicket(t, r, "t3", "p1", true) // archived: never counted

	count := func(model string) int {
		t.Helper()
		n, err := r.UnindexedBoardTicketCount(ctx, model)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count("prov/m1"); n != 2 {
		t.Fatalf("no vectors: count = %d, want 2 live tickets", n)
	}
	at := time.UnixMilli(1700000000000)
	if err := r.PutBoardTicketVectors(ctx, []drepo.BoardTicketVector{
		{TicketID: "t1", Model: "prov/m1", Vector: []float32{1}, UpdatedAt: at},
		{TicketID: "t2", Model: "prov/m2", Vector: []float32{2}, UpdatedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	// t1 is indexed for m1; t2's row is another model's, so it still counts.
	if n := count("prov/m1"); n != 1 {
		t.Fatalf("m1 count = %d, want 1 (t2)", n)
	}
	if n := count("prov/m2"); n != 1 {
		t.Fatalf("m2 count = %d, want 1 (t1)", n)
	}
	if n := count("prov/m3"); n != 2 {
		t.Fatalf("m3 count = %d, want 2", n)
	}
}

func TestBoardTicketReadsAndDelete(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	addTicket(t, r, "t1", "p1", false)
	addTicket(t, r, "t2", "p1", true)

	ref, ok, err := r.BoardTicket(ctx, "t1")
	if err != nil || !ok || ref.ID != "t1" || ref.ProjectID != "p1" || ref.Title != "title-t1" {
		t.Fatalf("BoardTicket = %+v, %v, %v", ref, ok, err)
	}
	if _, ok, err := r.BoardTicket(ctx, "t2"); err != nil || ok {
		t.Fatalf("archived ticket read = %v, %v, want not-live", ok, err)
	}
	live, err := r.LiveBoardTickets(ctx)
	if err != nil || len(live) != 1 || live[0].ID != "t1" {
		t.Fatalf("live = %+v, %v", live, err)
	}

	at := time.UnixMilli(1700000000000)
	if err := r.PutBoardTicketVectors(ctx, []drepo.BoardTicketVector{
		{TicketID: "t1", Model: "prov/m1", Vector: []float32{1}, UpdatedAt: at},
		{TicketID: "t2", Model: "prov/m1", Vector: []float32{1}, UpdatedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteBoardTicketVector(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := r.BoardTicketVector(ctx, "t1"); ok {
		t.Fatal("delete left the row")
	}
	// Stale sweep drops other models' rows.
	if err := r.PutBoardTicketVectors(ctx, []drepo.BoardTicketVector{
		{TicketID: "t1", Model: "prov/m2", Vector: []float32{1}, UpdatedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteStaleBoardTicketVectors(ctx, "prov/m1"); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := r.BoardTicketVector(ctx, "t1"); ok && got.Model != "prov/m1" {
		// t1's only row was m2 — now gone.
		t.Fatalf("stale sweep left %+v", got)
	}
	if got, ok, _ := r.BoardTicketVector(ctx, "t2"); !ok || got.Model != "prov/m1" {
		t.Fatalf("current-model row lost: %+v %v", got, ok)
	}
}
