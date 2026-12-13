package repoupload

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func resolveFixture(t *testing.T) (*Store, string, string) {
	t.Helper()
	ctx := context.Background()
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, att, err := store.Save(ctx, "photo one.png", "image/png", []byte("synthetic-png-bytes"))
	if err != nil {
		t.Fatal(err)
	}
	return store, id, att.Name()
}

func TestResolveImportUploadRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, id, name := resolveFixture(t)

	att, ok, err := store.ResolveImportUpload(ctx, id, name)
	if err != nil || !ok {
		t.Fatalf("resolve = ok=%v err=%v", ok, err)
	}
	if att.Name() != name || att.MediaType() != "image/png" || att.SHA256() == "" {
		t.Fatalf("attachment = %+v", att)
	}
	// The answered URI is this store's canonical form, never the caller's.
	want := "file://" + filepath.Join(store.root, id, name)
	if att.URI() != want {
		t.Fatalf("uri = %q, want %q", att.URI(), want)
	}
}

func TestResolveImportUploadMisses(t *testing.T) {
	ctx := context.Background()
	store, id, name := resolveFixture(t)

	for _, tc := range []struct {
		name string
		id   string
		file string
	}{
		{"unknown id", "u_doesnotexist01", name},
		{"wrong file", id, "other.png"},
		{"meta.json is not the payload", id, "meta.json"},
		{"bad id", "../escape", name},
		{"non-upload id", "room1", name},
		{"empty id", "", name},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok, err := store.ResolveImportUpload(ctx, tc.id, tc.file); err != nil || ok {
				t.Fatalf("resolve = ok=%v err=%v, want ok=false", ok, err)
			}
		})
	}
}

func TestResolveImportUploadRefusesSymlinks(t *testing.T) {
	ctx := context.Background()
	store, id, name := resolveFixture(t)
	dir := filepath.Join(store.root, id)

	// A symlinked payload file is not a regular file.
	payload := filepath.Join(dir, name)
	if err := os.Remove(payload); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "meta.json"), payload); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ResolveImportUpload(ctx, id, name); err != nil || ok {
		t.Fatalf("symlinked file resolve = ok=%v err=%v", ok, err)
	}
	if err := os.Remove(payload); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(payload, []byte("back"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A symlinked id directory is not a real directory.
	if err := os.Rename(dir, dir+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+".real", dir); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ResolveImportUpload(ctx, id, name); err != nil || ok {
		t.Fatalf("symlinked dir resolve = ok=%v err=%v", ok, err)
	}
}

// A meta.json that is a symlink — even to a byte-identical record outside
// the root — is refused before its bytes are ever read. The payload stays
// real and matching, so only the confined metadata check stands between
// this and a resolved attachment.
func TestResolveImportUploadRefusesEscapingMeta(t *testing.T) {
	ctx := context.Background()
	store, id, name := resolveFixture(t)
	dir := filepath.Join(store.root, id)

	outside := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "meta.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "meta.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "meta.json"), filepath.Join(dir, "meta.json")); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ResolveImportUpload(ctx, id, name); err != nil || ok {
		t.Fatalf("symlinked meta resolve = ok=%v err=%v, want refused", ok, err)
	}
}

// meta.json that is not a regular file — here a directory — is refused
// before it can be opened, so nothing stalls or reads it.
func TestResolveImportUploadRefusesNonRegularMeta(t *testing.T) {
	ctx := context.Background()
	store, id, name := resolveFixture(t)
	dir := filepath.Join(store.root, id)

	if err := os.Remove(filepath.Join(dir, "meta.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "meta.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ResolveImportUpload(ctx, id, name); err != nil || ok {
		t.Fatalf("non-regular meta resolve = ok=%v err=%v, want refused", ok, err)
	}
}

func TestResolveImportUploadRequiresPin(t *testing.T) {
	ctx := context.Background()
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Hand-write a record with no content pin: metadata exists but cannot
	// vouch for the bytes, so the reference stays unresolved.
	dir := filepath.Join(store.root, "u_nopin00000001")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"),
		[]byte(`{"name":"blob.bin","mediaType":"application/octet-stream","sha256":"","file":"blob.bin"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ResolveImportUpload(ctx, "u_nopin00000001", "blob.bin"); err != nil || ok {
		t.Fatalf("unpinned resolve = ok=%v err=%v", ok, err)
	}
}
