package reposecret

import (
	"context"
	"path/filepath"
	"testing"
)

// TestMergeFrom covers the vault merge: source key names win, target-only
// keys and the target's own sealing key are preserved, and everything
// still opens after a close and reopen.
func TestMergeFrom(t *testing.T) {
	ctx := context.Background()
	src, err := New(filepath.Join(t.TempDir(), "src", "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dstPath := filepath.Join(t.TempDir(), "dst", "secrets.db")
	dst, err := New(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	if err := src.Set(ctx, "alpha/key", "source-alpha"); err != nil {
		t.Fatal(err)
	}
	if err := src.Set(ctx, "beta/key", "source-beta"); err != nil {
		t.Fatal(err)
	}
	if err := dst.Set(ctx, "beta/key", "target-beta"); err != nil {
		t.Fatal(err)
	}
	if err := dst.Set(ctx, "gamma/key", "target-gamma"); err != nil {
		t.Fatal(err)
	}

	n, err := dst.MergeFrom(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("MergeFrom merged %d entries, want 2", n)
	}
	for key, want := range map[string]string{
		"alpha/key": "source-alpha", // source-only key imported
		"beta/key":  "source-beta",  // source wins on a shared name
		"gamma/key": "target-gamma", // target-only key preserved
	} {
		got, err := dst.Get(ctx, key)
		if err != nil || got != want {
			t.Fatalf("Get(%q) = %q, %v; want %q", key, got, err, want)
		}
	}
	// The source store is untouched.
	if got, err := src.Get(ctx, "beta/key"); err != nil || got != "source-beta" {
		t.Fatalf("source store changed: %q %v", got, err)
	}

	// Reopen the destination: values were resealed under its own key.
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for key, want := range map[string]string{
		"alpha/key": "source-alpha",
		"beta/key":  "source-beta",
		"gamma/key": "target-gamma",
	} {
		got, err := reopened.Get(ctx, key)
		if err != nil || got != want {
			t.Fatalf("reopened Get(%q) = %q, %v; want %q", key, got, err, want)
		}
	}
}

// TestMergeFromCorruptSource: a source row that cannot be opened fails
// the whole merge before a single write — the target stays as it was.
func TestMergeFromCorruptSource(t *testing.T) {
	ctx := context.Background()
	src, err := New(filepath.Join(t.TempDir(), "src", "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := New(filepath.Join(t.TempDir(), "dst", "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	if err := src.Set(ctx, "good/key", "good-value"); err != nil {
		t.Fatal(err)
	}
	if err := dst.Set(ctx, "keep/key", "keep-value"); err != nil {
		t.Fatal(err)
	}
	// A row sealed under another key — or not sealed at all — is corrupt
	// to this store.
	if _, err := src.db.Exec(`INSERT INTO secrets (key, value, created_at, updated_at)
		VALUES ('bad/key', '%%%not-sealed%%%', 1, 1)`); err != nil {
		t.Fatal(err)
	}

	if _, err := dst.MergeFrom(ctx, src); err == nil {
		t.Fatal("MergeFrom accepted a corrupt source row")
	}
	if got, err := dst.Get(ctx, "keep/key"); err != nil || got != "keep-value" {
		t.Fatalf("target changed by failed merge: %q %v", got, err)
	}
	var n int
	if err := dst.db.QueryRow(`SELECT COUNT(*) FROM secrets`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("target holds %d rows after failed merge, want 1", n)
	}
}

// TestMergeFromSameStore: the obvious self-merge is refused.
func TestMergeFromSameStore(t *testing.T) {
	ctx := context.Background()
	s, err := New(filepath.Join(t.TempDir(), "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.MergeFrom(ctx, s); err == nil {
		t.Fatal("MergeFrom accepted the same store as source and target")
	}
	if _, err := s.MergeFrom(ctx, nil); err == nil {
		t.Fatal("MergeFrom accepted a nil source")
	}
}
