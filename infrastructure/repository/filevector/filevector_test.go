package filevector

import (
	"context"
	"path/filepath"
	"testing"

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

func chunk(root, path string, start, end int, hash, model string, vec []float32) drepo.FileChunkVector {
	return drepo.FileChunkVector{Root: root, Path: path, StartLine: start, EndLine: end, FileHash: hash, Model: model, Vector: vec}
}

func TestFileConsentRoundTrip(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	if on, err := r.FileConsent(ctx, "/w"); err != nil || on {
		t.Fatalf("missing row = %v, %v — want off", on, err)
	}
	if err := r.SetFileConsent(ctx, "/w", true); err != nil {
		t.Fatal(err)
	}
	if on, _ := r.FileConsent(ctx, "/w"); !on {
		t.Fatal("consent not stored")
	}
	if on, _ := r.FileConsent(ctx, "/other"); on {
		t.Fatal("consent leaked across roots")
	}
	if err := r.SetFileConsent(ctx, "/w", false); err != nil {
		t.Fatal(err)
	}
	if on, _ := r.FileConsent(ctx, "/w"); on {
		t.Fatal("consent not cleared")
	}
}

func TestFileChunkVectorsRoundTrip(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	rows := []drepo.FileChunkVector{
		chunk("/w", "a.txt", 1, 3, "h1", "m1", []float32{1, 0}),
		chunk("/w", "a.txt", 4, 6, "h1", "m1", []float32{0, 1}),
		chunk("/w", "b.txt", 1, 2, "h2", "m1", []float32{1, 1}),
		chunk("/w", "c.txt", 1, 3, "h1", "m2", []float32{0, 0}), // other model
		chunk("/other", "a.txt", 1, 3, "h1", "m1", []float32{1, 0}),
	}
	if err := r.PutFileChunks(ctx, rows); err != nil {
		t.Fatal(err)
	}
	got, err := r.FileChunkVectors(ctx, "/w", "m1", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("rows = %d, want 3 (m1 under /w only)", len(got))
	}
	for _, row := range got {
		if row.Model != "m1" || row.Root != "/w" {
			t.Fatalf("row leaked: %+v", row)
		}
	}
	// most recently written first → b.txt (inserted third) leads
	if got[0].Path != "b.txt" || got[1].Path != "a.txt" || got[1].StartLine != 4 || got[2].StartLine != 1 {
		t.Fatalf("order = %+v", got)
	}
	// vector round trip
	found := false
	for _, row := range got {
		if row.Path == "b.txt" && len(row.Vector) == 2 && row.Vector[0] == 1 && row.Vector[1] == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("b.txt vector did not round-trip")
	}
}

func TestFileChunkMarks(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	if err := r.PutFileChunks(ctx, []drepo.FileChunkVector{
		chunk("/w", "a.txt", 1, 2, "h1", "m1", []float32{1}),
		chunk("/w", "a.txt", 3, 4, "h1", "m1", []float32{1}),
		chunk("/w", "b.txt", 1, 2, "h2", "m2", []float32{1}),
		chunk("/w", "c.txt", 1, 2, "h3", "m1", []float32{1}),
		chunk("/w", "c.txt", 3, 4, "h4", "m1", []float32{1}), // mixed marks
	}); err != nil {
		t.Fatal(err)
	}
	marks, err := r.FileChunkMarks(ctx, "/w")
	if err != nil {
		t.Fatal(err)
	}
	if len(marks["a.txt"]) != 1 || marks["a.txt"][0].FileHash != "h1" || marks["a.txt"][0].Model != "m1" {
		t.Fatalf("a marks = %+v", marks["a.txt"])
	}
	if len(marks["b.txt"]) != 1 || marks["b.txt"][0].Model != "m2" {
		t.Fatalf("b marks = %+v", marks["b.txt"])
	}
	if len(marks["c.txt"]) != 2 {
		t.Fatalf("c marks = %+v, want 2 distinct pairs", marks["c.txt"])
	}
	if _, ok := marks["gone.txt"]; ok {
		t.Fatal("marks for absent path")
	}
}

func TestFileChunkDeletes(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	if err := r.PutFileChunks(ctx, []drepo.FileChunkVector{
		chunk("/w", "a.txt", 1, 2, "h1", "m1", []float32{1}),
		chunk("/w", "b.txt", 1, 2, "h1", "m1", []float32{1}),
		chunk("/w", "c.txt", 1, 2, "h1", "m1", []float32{1}),
		chunk("/other", "a.txt", 1, 2, "h1", "m1", []float32{1}),
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteFileChunks(ctx, "/w", []string{"a.txt", "b.txt"}); err != nil {
		t.Fatal(err)
	}
	got, _ := r.FileChunkVectors(ctx, "/w", "m1", 100)
	if len(got) != 1 || got[0].Path != "c.txt" {
		t.Fatalf("after delete = %+v", got)
	}
	// other root untouched
	got, _ = r.FileChunkVectors(ctx, "/other", "m1", 100)
	if len(got) != 1 {
		t.Fatalf("other root rows = %d", len(got))
	}
	// missing-delete keeps only walked paths
	if err := r.DeleteMissingFileChunks(ctx, "/w", map[string]bool{"c.txt": true, "new.txt": true}); err != nil {
		t.Fatal(err)
	}
	got, _ = r.FileChunkVectors(ctx, "/w", "m1", 100)
	if len(got) != 1 || got[0].Path != "c.txt" {
		t.Fatalf("after missing-delete = %+v", got)
	}
	// empty keep clears the root
	if err := r.DeleteMissingFileChunks(ctx, "/w", map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	got, _ = r.FileChunkVectors(ctx, "/w", "m1", 100)
	if len(got) != 0 {
		t.Fatalf("after empty keep = %+v", got)
	}
}

func TestFileChunkWindow(t *testing.T) {
	r, done := open(t)
	defer done()
	ctx := context.Background()
	var rows []drepo.FileChunkVector
	for i := 0; i < 5; i++ {
		rows = append(rows, chunk("/w", "f.txt", i+1, i+1, "h", "m1", []float32{float32(i)}))
	}
	if err := r.PutFileChunks(ctx, rows); err != nil {
		t.Fatal(err)
	}
	got, err := r.FileChunkVectors(ctx, "/w", "m1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("window rows = %d, want 3", len(got))
	}
	// newest first: last inserted (start_line 5) leads
	if got[0].StartLine != 5 || got[2].StartLine != 3 {
		t.Fatalf("order = %d,%d,%d", got[0].StartLine, got[1].StartLine, got[2].StartLine)
	}
}
