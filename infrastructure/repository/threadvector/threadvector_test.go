package threadvector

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

func TestPutThreadVectorsUpsertsByConversationAndSeq(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	at := time.UnixMilli(1700000000000)
	rows := []drepo.ThreadVector{
		{ConversationID: "c1", Seq: 0, Model: "prov/m1", Vector: []float32{1, 0}, CreatedAt: at},
		{ConversationID: "c1", Seq: 1, Model: "prov/m1", Vector: []float32{0, 1}, CreatedAt: at.Add(time.Second)},
		{ConversationID: "c2", Seq: 0, Model: "prov/m1", Vector: []float32{1, 1}, CreatedAt: at.Add(2 * time.Second)},
	}
	if err := r.PutThreadVectors(ctx, rows); err != nil {
		t.Fatal(err)
	}
	// Same key, new vector: the row is replaced, not duplicated.
	if err := r.PutThreadVectors(ctx, []drepo.ThreadVector{
		{ConversationID: "c1", Seq: 0, Model: "prov/m1", Vector: []float32{0, 0, 1}, CreatedAt: at.Add(3 * time.Second)},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := r.ThreadVectors(ctx, "prov/m1", []string{"c1"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("rows = %d, want 2", len(got))
	}
	// Window order is created_at desc: the rewritten seq 0 leads.
	if got[0].Seq != 0 || len(got[0].Vector) != 3 || got[0].Vector[2] != 1 {
		t.Fatalf("first row = %+v, want the upserted seq 0", got[0])
	}
}

func TestThreadVectorsScopesAndWindow(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	base := time.UnixMilli(1700000000000)
	var rows []drepo.ThreadVector
	for i := 0; i < 5; i++ {
		rows = append(rows, drepo.ThreadVector{
			ConversationID: "c1", Seq: i, Model: "prov/m1",
			Vector: []float32{float32(i)}, CreatedAt: base.Add(time.Duration(i) * time.Second),
		})
	}
	rows = append(rows,
		drepo.ThreadVector{ConversationID: "c2", Seq: 0, Model: "prov/m1", Vector: []float32{9}, CreatedAt: base.Add(10 * time.Second)},
		drepo.ThreadVector{ConversationID: "c1", Seq: 9, Model: "prov/m2", Vector: []float32{8}, CreatedAt: base.Add(11 * time.Second)},
		drepo.ThreadVector{ConversationID: "", Seq: -1, Model: "prov/m1", Vector: []float32{}, CreatedAt: base.Add(12 * time.Second)},
	)
	if err := r.PutThreadVectors(ctx, rows); err != nil {
		t.Fatal(err)
	}

	// The window keeps the most recent rows for the model and scope.
	got, err := r.ThreadVectors(ctx, "prov/m1", []string{"c1"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Seq != 4 || got[1].Seq != 3 {
		t.Fatalf("window = %+v, want seqs 4,3", got)
	}

	// An empty scope means all conversations — minus the sentinel.
	got, err = r.ThreadVectors(ctx, "prov/m1", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 {
		t.Fatalf("all rows = %d, want 6 (5 c1 + 1 c2, no sentinel, no m2)", len(got))
	}
	for _, row := range got {
		if row.ConversationID == "" {
			t.Fatal("the sentinel row leaked into an all-conversations scan")
		}
	}
}

func TestThreadVectorFloor(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	at := time.UnixMilli(1700000000000)

	// No sentinel yet: no floor is recorded.
	if floor, ok, err := r.ThreadVectorFloor(ctx, "prov/m1"); err != nil || ok || !floor.IsZero() {
		t.Fatalf("floor before sentinel = %v, %v, %v", floor, ok, err)
	}

	if err := r.PutThreadVectors(ctx, []drepo.ThreadVector{
		{ConversationID: "", Seq: -1, Model: "prov/m1", Vector: []float32{}, CreatedAt: at},
		{ConversationID: "c1", Seq: 0, Model: "prov/m1", Vector: []float32{1}, CreatedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	floor, ok, err := r.ThreadVectorFloor(ctx, "prov/m1")
	if err != nil || !ok || !floor.Equal(at) {
		t.Fatalf("floor = %v, %v, %v; want %v recorded", floor, ok, err, at)
	}
	// A different model has no floor of its own.
	if _, ok, err := r.ThreadVectorFloor(ctx, "prov/m2"); err != nil || ok {
		t.Fatalf("floor for another model = %v, %v", ok, err)
	}
	// Naming "" in a scan matches nothing — the sentinel never surfaces.
	got, err := r.ThreadVectors(ctx, "prov/m1", []string{""}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("scan naming \"\" = %+v, want no rows", got)
	}
}

func TestDeleteThreadVectorsAndStale(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	at := time.UnixMilli(1700000000000)
	if err := r.PutThreadVectors(ctx, []drepo.ThreadVector{
		{ConversationID: "c1", Seq: 0, Model: "prov/m1", Vector: []float32{1}, CreatedAt: at},
		{ConversationID: "c1", Seq: 1, Model: "prov/m2", Vector: []float32{1}, CreatedAt: at},
		{ConversationID: "c2", Seq: 0, Model: "prov/m1", Vector: []float32{1}, CreatedAt: at},
		{ConversationID: "", Seq: -1, Model: "prov/m2", Vector: []float32{}, CreatedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteThreadVectors(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	got, err := r.ThreadVectors(ctx, "prov/m1", nil, 10)
	if err != nil || len(got) != 1 || got[0].ConversationID != "c2" {
		t.Fatalf("after delete = %+v, %v", got, err)
	}
	// Stale sweep drops other models' rows but never the sentinel.
	if err := r.DeleteStaleThreadVectors(ctx, "prov/m1"); err != nil {
		t.Fatal(err)
	}
	got, err = r.ThreadVectors(ctx, "prov/m1", nil, 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("after stale sweep m1 = %+v, %v", got, err)
	}
	// The stale sweep left the other model's floor sentinel alone.
	if _, ok, err := r.ThreadVectorFloor(ctx, "prov/m2"); err != nil || !ok {
		t.Fatalf("sentinel after stale sweep: ok = %v, %v", ok, err)
	}
}
