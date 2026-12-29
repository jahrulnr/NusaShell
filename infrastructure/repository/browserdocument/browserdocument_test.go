package repobrowserdocument

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if docs, err := store.Load(ctx); err != nil || docs != nil {
		t.Fatalf("empty load = %v, %v; want nil, nil", docs, err)
	}
	want := []drepo.BrowserDocument{
		{Key: "k1", ConversationID: "c1", Path: "/a/b.pdf", Machine: "vm1"},
		{Key: "k2", ConversationID: "c1", Path: "/a/c.txt", Dirty: true},
	}
	if err := store.Save(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("load = %+v, want %+v", got, want)
	}
	// The file lives at <dir>/browser-documents.json.
	if _, err := os.Stat(filepath.Join(dir, "browser-documents.json")); err != nil {
		t.Fatalf("document file missing: %v", err)
	}
}

func TestSaveKeepsNewest200(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	docs := make([]drepo.BrowserDocument, 0, 250)
	for i := 0; i < 250; i++ {
		docs = append(docs, drepo.BrowserDocument{Key: fmt.Sprintf("k%03d", i), ConversationID: "c1", Path: fmt.Sprintf("/f%d", i)})
	}
	if err := store.Save(ctx, docs); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 200 {
		t.Fatalf("kept %d records, want 200", len(got))
	}
	if got[0].Key != "k050" || got[199].Key != "k249" {
		t.Fatalf("kept %q..%q, want k050..k249", got[0].Key, got[199].Key)
	}
}

func TestSaveEmptyWritesArray(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("load after empty save = %v, %v", got, err)
	}
}
