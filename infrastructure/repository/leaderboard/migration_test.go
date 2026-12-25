package leaderboard

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestMigrateRekey(t *testing.T) {
	ctx := context.Background()
	// The 0.2.0 shape: sorted digits, so the two GLM rows share one key
	// and flag each other.
	const old = `{"arena":{"entries":[` +
		`{"source":"arena","modelDisplay":"GLM-5.4","key":"4 5 glm","score":1500,"ambiguous":true},` +
		`{"source":"arena","modelDisplay":"GLM-4.5","key":"4 5 glm","score":1430,"ambiguous":true},` +
		`{"source":"arena","modelDisplay":"GPT-5.4 (High)","key":"4 5 gpt","score":1400,"effort":"high"}` +
		`],"fetchedAt":"2026-12-20T00:00:00Z","upstreamDate":"2026-12-18","lastErrorAt":"0001-01-01T00:00:00Z"}}`
	dir, backup := t.TempDir(), filepath.Join(t.TempDir(), "backup")
	path := filepath.Join(dir, "leaderboard", "cache.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := migrateRekey(ctx, dir, backup); err != nil {
		t.Fatal(err)
	}
	store, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		key    string
		effort enum.Effort
	}{{"5 4 glm", ""}, {"4 5 glm", ""}, {"5 4 gpt", "high"}}
	if len(snap.Entries) != len(want) || snap.UpstreamDate != "2026-12-18" || snap.FetchedAt.IsZero() {
		t.Fatalf("snapshot = %+v", snap)
	}
	for i, w := range want {
		if e := snap.Entries[i]; e.Key != w.key || e.Effort != w.effort || e.Ambiguous {
			t.Errorf("row %d = %+v, want key %q effort %q unambiguous", i, e, w.key, w.effort)
		}
	}
	if got, err := os.ReadFile(filepath.Join(backup, "cache.json")); err != nil || string(got) != old {
		t.Errorf("backup = %q, %v; want the original bytes", got, err)
	}

	again := filepath.Join(t.TempDir(), "backup")
	if err := migrateRekey(ctx, dir, again); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(again); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("rerun wrote a backup: %v", err)
	}
}

func TestMigrateRekeyWithoutReadableCache(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := migrateRekey(ctx, dir, filepath.Join(dir, "backup")); err != nil {
		t.Fatalf("no cache: %v", err)
	}
	path := filepath.Join(dir, "leaderboard", "cache.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateRekey(ctx, dir, filepath.Join(dir, "backup")); err != nil {
		t.Fatalf("corrupt cache: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "{" {
		t.Errorf("corrupt cache changed: %q, %v", got, err)
	}
}
