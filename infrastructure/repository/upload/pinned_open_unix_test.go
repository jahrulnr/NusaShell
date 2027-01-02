//go:build unix

package repoupload

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A leaf swapped to a FIFO between Lstat and open must not block the
// read: the helper's open is nonblocking, so it returns promptly and the
// caller's regular-file check — not the open — is what rejects it.
func TestOpenPinnedEntryFIFO(t *testing.T) {
	dir := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(dir, "meta.json"), 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	dirInfo, err := root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}

	type result struct {
		file *os.File
		err  error
	}
	done := make(chan result, 1)
	go func() {
		f, err := openPinnedEntry(root, "meta.json", dirInfo)
		done <- result{f, err}
	}()
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("openPinnedEntry on a FIFO: %v", res.err)
		}
		defer res.file.Close()
		info, err := res.file.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().IsRegular() {
			t.Fatal("a FIFO opened as a regular file")
		}
		if info.Mode()&os.ModeNamedPipe == 0 {
			t.Fatalf("mode = %v, want a named pipe the caller rejects", info.Mode())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("openPinnedEntry blocked on a FIFO")
	}
}

// The directory path itself can be swapped between the root's open and
// the helper's reopen: a FIFO parked at dirRoot's name must fail the
// directory open promptly — O_DIRECTORY refuses it outright — rather
// than block the way a plain os.Open on a pipe would.
func TestOpenPinnedEntryDirPathFIFO(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	dirInfo, err := root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}

	// Move the real directory aside and leave a FIFO at its path; the
	// opened root still pins the real inode, but Name() now resolves to
	// the pipe.
	moved := dir + "_moved"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(dir, 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		f, err := openPinnedEntry(root, "meta.json", dirInfo)
		if f != nil {
			_ = f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("openPinnedEntry opened a FIFO at the directory path")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("openPinnedEntry blocked on a FIFO at the directory path")
	}
}

// A payload swapped to a FIFO is rejected promptly end to end: the
// nonblocking open returns, the regular-file check refuses it, and the
// preview read answers not-found instead of hanging the request.
func TestReadPreviewUploadRejectsFIFOPayload(t *testing.T) {
	root := t.TempDir() + "/uploads"
	store, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := store.Save(t.Context(), "pipe.txt", "text/plain", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(root, id, "pipe.txt")
	if err := os.Remove(payload); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(payload, 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, _, _, err := store.ReadPreviewUpload(t.Context(), id)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("ReadPreviewUpload served a FIFO payload")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ReadPreviewUpload blocked on a FIFO payload")
	}
}
