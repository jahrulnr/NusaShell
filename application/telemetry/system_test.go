package apptelemetry

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// seedStorageTree builds a storage dir shaped like production's: the
// app DB files, a whatsapp sidecar, secrets, room dirs, and one stray
// file.
func seedStorageTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"nusashell.db":         "0123456789", // 10
		"nusashell.db-wal":     "01234",      // 5
		"nusashell.db-shm":     "01",         // 2
		"whatsapp.db-shm":      "0123456",    // 7
		"secrets.key":          "0123456789", // 10
		"stray.png":            "0123456789", // 10 → other
		"conversations/a/meta": "0123456789", // 10
		"logs/active.jsonl":    "0123456789", // 10
	}
	for rel, content := range files {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A symlink to a sibling dir must not be followed (no double count).
	if err := os.Symlink(filepath.Join(root, "conversations"), filepath.Join(root, "linkdir")); err != nil {
		t.Logf("symlink unavailable: %v", err)
	}
	return root
}

func partByName(parts []StoragePart, name string) (StoragePart, bool) {
	for _, p := range parts {
		if p.Name == name {
			return p, true
		}
	}
	return StoragePart{}, false
}

func TestSystemStorageGroupingAndCache(t *testing.T) {
	root := seedStorageTree(t)
	loc := time.FixedZone("Asia/Jakarta", 7*3600)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, loc)
	clock := now
	app := New(Options{StorageDir: root, Version: "9.9.9-test"})
	app.zone = loc
	app.now = func() time.Time { return clock }

	view, err := app.System(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if view.Version != "9.9.9-test" || view.GoVersion == "" || view.PID == 0 || view.Goroutines < 1 {
		t.Fatalf("identity: %+v", view)
	}
	if view.StorageDir != root {
		t.Fatalf("storageDir = %q", view.StorageDir)
	}
	db, ok := partByName(view.Storage, "database")
	if !ok || db.Bytes != 17 || db.Files != 3 {
		t.Fatalf("database part = %+v ok=%v, want 17 bytes/3 files (db+wal+shm)", db, ok)
	}
	wa, _ := partByName(view.Storage, "whatsapp")
	if wa.Bytes != 7 || wa.Files != 1 {
		t.Fatalf("whatsapp part = %+v, want 7/1", wa)
	}
	sec, _ := partByName(view.Storage, "secrets")
	if sec.Bytes != 10 || sec.Files != 1 {
		t.Fatalf("secrets part = %+v, want 10/1", sec)
	}
	other, _ := partByName(view.Storage, "other")
	if other.Bytes != 10 || other.Files != 1 {
		t.Fatalf("other part = %+v, want the stray png 10/1", other)
	}
	conv, _ := partByName(view.Storage, "conversations")
	if conv.Bytes != 10 || conv.Files != 1 {
		t.Fatalf("conversations part = %+v, want 10/1", conv)
	}
	logs, _ := partByName(view.Storage, "logs")
	if logs.Bytes != 10 {
		t.Fatalf("logs part = %+v", logs)
	}
	if view.StorageTotal != 64 {
		t.Fatalf("total = %d, want 64 (10+5+2+7+10+10+10+10; symlink not followed)", view.StorageTotal)
	}
	for i := 1; i < len(view.Storage); i++ {
		if view.Storage[i].Bytes > view.Storage[i-1].Bytes {
			t.Fatalf("storage not bytes-desc: %+v", view.Storage)
		}
	}

	// Grow the tree: within the cache window the answer must not move.
	if err := os.WriteFile(filepath.Join(root, "conversations", "b"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	clock = now.Add(30 * time.Second)
	view2, _ := app.System(t.Context())
	if view2.StorageTotal != 64 {
		t.Fatalf("cached total = %d, want 64 within 60s", view2.StorageTotal)
	}
	// Past the TTL the walk runs again and sees the new file.
	clock = now.Add(61 * time.Second)
	view3, _ := app.System(t.Context())
	if view3.StorageTotal != 74 {
		t.Fatalf("refreshed total = %d, want 74 after TTL", view3.StorageTotal)
	}
	// Runtime stats stay fresh regardless of the storage cache.
	if view3.MeasuredAt != clock {
		t.Fatalf("measuredAt = %v, want the injected now %v", view3.MeasuredAt, clock)
	}
}

func TestSystemEmptyStorageDir(t *testing.T) {
	app := New(Options{StorageDir: filepath.Join(t.TempDir(), "does-not-exist")})
	app.now = time.Now
	view, err := app.System(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if view.StorageTotal != 0 || len(view.Storage) != 0 {
		t.Fatalf("missing dir must read empty, got %+v", view.Storage)
	}
	if view.Storage == nil {
		t.Fatal("storage must be non-nil")
	}
}
