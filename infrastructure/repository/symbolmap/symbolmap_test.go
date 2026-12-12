package symbolmap

import (
	"os"
	"testing"
	"time"

	svc "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestLoadOldRecordFallsBackToModtime(t *testing.T) {
	store := New(t.TempDir())
	key := "/ws-old"
	if err := os.MkdirAll(store.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A record written before BuiltAt existed: no built_at field at all.
	body := `{"root":"/ws-old","file_hash":"abc","symbols":[{"path":"a.go","lang":"go","kind":"function","name":"A","line":3,"public":true}],"files":1,"total":1}`
	if err := os.WriteFile(store.file(key), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2025, 6, 7, 8, 9, 10, 0, time.UTC)
	if err := os.Chtimes(store.file(key), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	idx, ok := store.Load(key)
	if !ok {
		t.Fatal("old record must load")
	}
	if diff := idx.BuiltAt.Sub(stamp); diff < -time.Second || diff > time.Second {
		t.Fatalf("zero BuiltAt must fall back to file modtime %v, got %v", stamp, idx.BuiltAt)
	}
}

func TestBuiltAtPreservedAndFileSizesRoundTrip(t *testing.T) {
	store := New(t.TempDir())
	built := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	want := svc.CachedIndex{
		Root: "/ws", FileHash: "h1", BuiltAt: built,
		FileSizes: map[string]int64{"a.go": 10, "sub/b.go": 20},
		Symbols:   []svc.Symbol{{Path: "a.go", Lang: "go", Kind: "function", Name: "A", Line: 3}},
		Files:     2, Total: 2,
	}
	if err := store.Save("/ws", want); err != nil {
		t.Fatal(err)
	}
	got, ok := store.Load("/ws")
	if !ok {
		t.Fatal("saved record must load")
	}
	if !got.BuiltAt.Equal(built) {
		t.Fatalf("built_at must be preserved, got %v want %v", got.BuiltAt, built)
	}
	if len(got.FileSizes) != 2 || got.FileSizes["a.go"] != 10 || got.FileSizes["sub/b.go"] != 20 {
		t.Fatalf("file_sizes must round-trip, got %v", got.FileSizes)
	}
}
