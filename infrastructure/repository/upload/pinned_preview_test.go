package repoupload

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func wantPreviewErr(t *testing.T, store *Store, id string) {
	t.Helper()
	data, name, mediaType, err := store.ReadPreviewUpload(t.Context(), id)
	if err == nil {
		t.Fatalf("ReadPreviewUpload(%q) succeeded", id)
	}
	if data != nil || name != "" || mediaType != "" {
		t.Fatalf("ReadPreviewUpload(%q) returned values on error", id)
	}
}

// The happy path: the preview read returns the exact stored bytes plus
// the recorded name and media type, whatever the name's shape.
func TestReadPreviewUploadReturnsTheSavedFile(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("\x89PNG\r\n\x1a\npixels")
	id, _, err := store.Save(t.Context(), "A B.png", "image/png", want)
	if err != nil {
		t.Fatal(err)
	}
	data, name, mediaType, err := store.ReadPreviewUpload(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatalf("ReadPreviewUpload returned %d bytes, want %d", len(data), len(want))
	}
	if name != "A B.png" || mediaType != "image/png" {
		t.Fatalf("ReadPreviewUpload name/mediaType = %q/%q", name, mediaType)
	}
}

// Anything that is not a live u_ id — malformed, outside the store's id
// space, or simply never saved — is the same not-found.
func TestReadPreviewUploadRejectsBadIDs(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	gone, _, err := store.Save(t.Context(), "a.txt", "text/plain", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), gone); err != nil {
		t.Fatal(err)
	}
	fresh, err := valueobject.NewID("u", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "nope", "../etc", "u_../../etc", "meta.json", gone, fresh.String()} {
		wantPreviewErr(t, store, id)
	}
}

// A payload that is gone, linked, or not a regular file is not a readable
// upload — and a link is never followed out of the store.
func TestReadPreviewUploadRejectsBadPayloads(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	link := func(oldname, newname string) {
		t.Helper()
		if err := os.Symlink(oldname, newname); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}

	t.Run("missing payload", func(t *testing.T) {
		id, _, err := store.Save(t.Context(), "gone.txt", "text/plain", []byte("x"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, id, "gone.txt")); err != nil {
			t.Fatal(err)
		}
		wantPreviewErr(t, store, id)
	})

	t.Run("payload symlink to outside", func(t *testing.T) {
		id, _, err := store.Save(t.Context(), "out.txt", "text/plain", []byte("y"))
		if err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, id)
		if err := os.Remove(filepath.Join(dir, "out.txt")); err != nil {
			t.Fatal(err)
		}
		link(outside, filepath.Join(dir, "out.txt"))
		wantPreviewErr(t, store, id)
	})

	t.Run("payload is a directory", func(t *testing.T) {
		id, _, err := store.Save(t.Context(), "dir.txt", "text/plain", []byte("z"))
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, id)
		if err := os.Remove(filepath.Join(dir, "dir.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, "dir.txt"), 0o700); err != nil {
			t.Fatal(err)
		}
		wantPreviewErr(t, store, id)
	})

	t.Run("metadata symlink", func(t *testing.T) {
		id, _, err := store.Save(t.Context(), "meta.txt", "text/plain", []byte("w"))
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, id)
		if err := os.Remove(filepath.Join(dir, "meta.json")); err != nil {
			t.Fatal(err)
		}
		link(filepath.Join(dir, "meta.txt"), filepath.Join(dir, "meta.json"))
		wantPreviewErr(t, store, id)
	})
}

// Bytes that no longer match the stored pin are refused, not served.
func TestReadPreviewUploadRejectsChangedContent(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := store.Save(t.Context(), "a.txt", "text/plain", []byte("original"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, id, "a.txt"), []byte("tampered!"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantPreviewErr(t, store, id)
}

// Past the pinned bound the preview refuses like the pinned read does.
func TestReadPreviewUploadRejectsOversize(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := store.Save(t.Context(), "big.bin", "application/octet-stream",
		bytes.Repeat([]byte("x"), pinnedUploadLimit+1))
	if err != nil {
		t.Fatal(err)
	}
	wantPreviewErr(t, store, id)
}

func TestReadPreviewUploadHonorsContext(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := store.Save(t.Context(), "a.txt", "text/plain", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, _, err := store.ReadPreviewUpload(ctx, id); err == nil {
		t.Fatal("canceled context still read the upload")
	}
}
