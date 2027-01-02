//go:build windows

package patharg

import (
	"path/filepath"
	"testing"
)

// On a real Windows host the upload store's canonical URI is
// "file://" + filepath.Join(root, id, name) — a drive in the authority
// seat with backslash separators. Expand must read it back as the same
// local path, and a plain absolute path must stay untouched.
func TestExpandWindowsStoreURI(t *testing.T) {
	path := filepath.Join(`C:\nusashell`, "uploads", "u_1", "photo.png")
	uri := "file://" + path

	got, err := Expand(uri)
	if err != nil {
		t.Fatalf("Expand(%q): %v", uri, err)
	}
	if got != path {
		t.Fatalf("Expand(%q) = %q; want %q", uri, got, path)
	}

	got, err = Expand(path)
	if err != nil {
		t.Fatalf("Expand(%q): %v", path, err)
	}
	if got != path {
		t.Fatalf("Expand(%q) = %q; want %q", path, got, path)
	}
}
