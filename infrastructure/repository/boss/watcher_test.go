package repoboss

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func legacyRecord() watcherRecord {
	created := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	return watcherRecord{ID: "wa_old", Name: "old", Check: "command", Target: "printf old > proof.txt", Every: 5 * time.Minute,
		FireOn: "match", Pattern: "old", Wake: "now", Note: "owner note", Enabled: true, Status: "firing", Detail: "old output",
		Digest: "old-digest", LastRunAt: created.Add(time.Hour), FiringSince: created.Add(time.Hour), CreatedAt: created, UpdatedAt: created.Add(2 * time.Hour)}
}

func writeWatcherRecords(t *testing.T, path string, recs ...watcherRecord) []byte {
	t.Helper()
	raw, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWatcherMigrationIsPersistedAndIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watchers.json")
	before := legacyRecord()
	writeWatcherRecords(t, path, before)
	store := NewWatchers(path)

	list, err := store.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("watchers = %d, want 1", len(list))
	}
	w := list[0]
	if w.ID() != before.ID || w.Name() != before.Name || w.Check() != enum.WatchCommand || w.Target() != before.Target ||
		w.Every() != before.Every || w.FireOn() != enum.WatchFire(before.FireOn) || w.Pattern() != before.Pattern ||
		w.Wake() != enum.WatchWake(before.Wake) || w.Note() != before.Note || !w.CreatedAt().Equal(before.CreatedAt) || !w.UpdatedAt().Equal(before.UpdatedAt) {
		t.Fatalf("legacy metadata changed: %+v", w)
	}
	if w.Enabled() || w.Status() != enum.WatchUnsupported || w.Detail() != aggregate.UnsupportedWatchDetail ||
		!w.LastRunAt().IsZero() || !w.FiringSince().IsZero() || w.Digest() != "" || w.Due(time.Now()) {
		t.Fatalf("legacy runtime state survived migration: %+v", w)
	}

	persisted, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var recs []watcherRecord
	if err := json.Unmarshal(persisted, &recs); err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Enabled || recs[0].Status != "unsupported" || recs[0].Detail != aggregate.UnsupportedWatchDetail ||
		recs[0].Target != before.Target || !recs[0].LastRunAt.IsZero() || !recs[0].FiringSince.IsZero() || recs[0].Digest != "" {
		t.Fatalf("persisted migration = %+v", recs)
	}

	again, err := NewWatchers(path).List(context.Background())
	if err != nil || len(again) != 1 || !again[0].Unsupported() || again[0].Enabled() {
		t.Fatalf("second load = %+v, %v", again, err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(persisted, after) {
		t.Fatalf("second migration changed the record:\n%s\n%s", persisted, after)
	}
}

func TestWatcherMigrationWriteFailureStillReturnsSafeRecords(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directory permissions are not a portable failure injector")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "watchers.json")
	writeWatcherRecords(t, path, legacyRecord())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)

	list, err := NewWatchers(path).List(context.Background())
	if err == nil {
		t.Skip("this user can write a read-only directory; failure injection is unavailable")
	}
	if len(list) != 1 || list[0].Enabled() || !list[0].Unsupported() || list[0].Status() != enum.WatchUnsupported {
		t.Fatalf("failed migration lost safe in-memory state: %+v, %v", list, err)
	}
}
