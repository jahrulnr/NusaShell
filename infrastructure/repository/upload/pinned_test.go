package repoupload

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func savePinned(t *testing.T, store *Store, name string, data []byte) (string, valueobject.Attachment) {
	t.Helper()
	id, a, err := store.Save(t.Context(), name, "text/plain", data)
	if err != nil {
		t.Fatal(err)
	}
	return id, a
}

// attachmentAt rebuilds an attachment naming uri while keeping the
// saved pin and name — the shape a caller's stored reference takes.
func attachmentAt(t *testing.T, a valueobject.Attachment, uri, pin string) valueobject.Attachment {
	t.Helper()
	got, err := valueobject.NewAttachment(uri, a.MediaType())
	if err != nil {
		t.Fatal(err)
	}
	got.SetName(a.Name())
	got.SetSHA256(pin)
	return got
}

func wantPinnedErr(t *testing.T, store *Store, a valueobject.Attachment) {
	t.Helper()
	data, err := store.ReadPinnedUpload(t.Context(), a)
	if err == nil {
		t.Fatalf("ReadPinnedUpload accepted %q", a.URI())
	}
	if data != nil {
		t.Fatalf("ReadPinnedUpload returned %d bytes on error", len(data))
	}
}

// The happy path: a saved upload reads back byte-for-byte through the
// pin, including at the 25 MiB boundary.
func TestReadPinnedUploadReturnsTheSavedBytes(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{
		[]byte("small upload"),
		bytes.Repeat([]byte("x"), pinnedUploadLimit),
	} {
		_, a := savePinned(t, store, "a.bin", data)
		got, err := store.ReadPinnedUpload(t.Context(), a)
		if err != nil {
			t.Fatalf("ReadPinnedUpload (%d bytes): %v", len(data), err)
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("ReadPinnedUpload returned %d bytes, want %d", len(got), len(data))
		}
	}
}

// Past the limit the same store refuses the read.
func TestReadPinnedUploadRejectsOversize(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	_, a := savePinned(t, store, "big.bin", bytes.Repeat([]byte("x"), pinnedUploadLimit+1))
	wantPinnedErr(t, store, a)
}

// Every malformed reference answers the same not-found and no bytes:
// missing or invalid pins, non-file URIs, traversal, nesting, the
// metadata document itself, a sibling file, and paths outside the root.
func TestReadPinnedUploadRejectsNonCanonicalReferences(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	id, a := savePinned(t, store, "a.txt", []byte("payload"))
	dir := filepath.Join(root, id)
	pin := a.SHA256()
	canonical := a.URI()

	if err := os.WriteFile(filepath.Join(dir, "sibling.txt"), []byte("sibling"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}

	noPin, err := valueobject.NewAttachment(canonical, a.MediaType())
	if err != nil {
		t.Fatal(err)
	}
	noPin.SetName(a.Name())

	cases := []struct {
		name string
		a    valueobject.Attachment
	}{
		{"no pin", noPin},
		{"non-hex pin", attachmentAt(t, a, canonical, "not-a-sha256")},
		{"uppercase pin", attachmentAt(t, a, canonical, strings.ToUpper(pin))},
		{"wrong pin", attachmentAt(t, a, canonical, strings.Repeat("0", 64))},
		{"https uri", attachmentAt(t, a, "https://example.com/a.txt", pin)},
		{"data uri", attachmentAt(t, a, "data:text/plain;base64,eA==", pin)},
		{"traversal", attachmentAt(t, a, "file://"+filepath.Join(root, id, "..", "..", "etc", "passwd"), pin)},
		{"nested same basename", attachmentAt(t, a, "file://"+filepath.Join(dir, "nested", "a.txt"), pin)},
		{"metadata as payload", attachmentAt(t, a, "file://"+filepath.Join(dir, "meta.json"), pin)},
		{"sibling file", attachmentAt(t, a, "file://"+filepath.Join(dir, "sibling.txt"), pin)},
		{"id dir itself", attachmentAt(t, a, "file://"+dir, pin)},
		{"one component under root", attachmentAt(t, a, "file://"+filepath.Join(root, "a.txt"), pin)},
		{"outside root", attachmentAt(t, a, "file://"+outside, pin)},
		{"missing upload", attachmentAt(t, a, strings.Replace(canonical, id, "u_00000000000000000000000000", 1), pin)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantPinnedErr(t, store, tc.a)
		})
	}
}

// Bytes that no longer hash to the pin — and metadata whose recorded pin
// no longer matches the attachment's — are both refused.
func TestReadPinnedUploadRejectsChangedContent(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}

	id, a := savePinned(t, store, "a.txt", []byte("original"))
	if err := os.WriteFile(filepath.Join(root, id, "a.txt"), []byte("tampered!"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantPinnedErr(t, store, a)

	id2, a2 := savePinned(t, store, "b.txt", []byte("original2"))
	metaPath := filepath.Join(root, id2, "meta.json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	var m meta
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m.SHA256 = strings.Repeat("0", 64)
	raw, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	wantPinnedErr(t, store, a2)
}

// A symlink anywhere in the chain — the id directory, meta.json, or the
// payload — is refused before it is followed.
func TestReadPinnedUploadRejectsSymlinks(t *testing.T) {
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

	t.Run("payload to metadata", func(t *testing.T) {
		id, a := savePinned(t, store, "a.txt", []byte("x"))
		dir := filepath.Join(root, id)
		if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
			t.Fatal(err)
		}
		link(filepath.Join(dir, "meta.json"), filepath.Join(dir, "a.txt"))
		wantPinnedErr(t, store, a)
	})

	t.Run("payload to outside", func(t *testing.T) {
		id, a := savePinned(t, store, "b.txt", []byte("y"))
		dir := filepath.Join(root, id)
		outside := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
			t.Fatal(err)
		}
		link(outside, filepath.Join(dir, "b.txt"))
		wantPinnedErr(t, store, a)
	})

	t.Run("metadata to payload", func(t *testing.T) {
		id, a := savePinned(t, store, "c.txt", []byte("z"))
		dir := filepath.Join(root, id)
		if err := os.Remove(filepath.Join(dir, "meta.json")); err != nil {
			t.Fatal(err)
		}
		link(filepath.Join(dir, "c.txt"), filepath.Join(dir, "meta.json"))
		wantPinnedErr(t, store, a)
	})

	t.Run("id dir to real dir", func(t *testing.T) {
		id, a := savePinned(t, store, "d.txt", []byte("w"))
		dir := filepath.Join(root, id)
		real := dir + "_real"
		if err := os.Rename(dir, real); err != nil {
			t.Fatal(err)
		}
		link(real, dir)
		wantPinnedErr(t, store, a)
	})
}

func TestReadPinnedUploadHonorsContext(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	_, a := savePinned(t, store, "a.txt", []byte("x"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.ReadPinnedUpload(ctx, a); err == nil {
		t.Fatal("canceled context still read the upload")
	}
}
