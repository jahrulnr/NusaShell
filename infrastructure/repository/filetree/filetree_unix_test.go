//go:build !windows

package repofiletree

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A fifo inside a copied tree must fail naming the file — never be
// opened, which would block the copy forever.
func TestCopyTreeRefusesSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(src, "pipe")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	tree := NewLocal()
	err := tree.CopyTree(context.Background(), src, filepath.Join(dir, "dst"), false, false)
	if err == nil {
		t.Fatal("fifo copy succeeded")
	}
	if !strings.Contains(err.Error(), "pipe") {
		t.Fatalf("error does not name the file: %v", err)
	}
}

// A symlink inside a copied tree is recreated as a link — target text
// preserved, nothing followed.
func TestCopyTreeCopiesLinksAsLinks(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "real.txt"), "data")
	if err := os.Symlink("real.txt", filepath.Join(src, "alias")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	tree := NewLocal()
	dst := filepath.Join(dir, "dst")
	if err := tree.CopyTree(context.Background(), src, dst, false, false); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(filepath.Join(dst, "alias"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("copied link is not a link")
	}
	target, err := os.Readlink(filepath.Join(dst, "alias"))
	if err != nil || target != "real.txt" {
		t.Fatalf("link target = %q, %v", target, err)
	}
}

// a folder already sitting at dst is not ours to merge into or
// delete: the copy is built under a temp sibling and committed with a
// no-replace rename, so dst's own contents survive untouched.
func TestCopyTreeDoesNotMergeIntoExistingDst(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "sub", "f.txt"), "x")
	dst := filepath.Join(dir, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dst, "keep.txt"), "mine")

	err := NewLocal().CopyTree(context.Background(), src, dst, false, false)
	if err == nil {
		t.Fatal("copy merged into an existing dst folder")
	}
	if _, err := os.Lstat(filepath.Join(dst, "sub")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("src contents merged into the foreign dst")
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "keep.txt")); string(got) != "mine" {
		t.Fatal("foreign dst content touched")
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".nusashell-copy-*"))
	if len(left) != 0 {
		t.Fatalf("temp siblings left behind: %v", left)
	}
}

// copying a symlink onto an existing name with replace lands the
// link over it; without replace the name stays taken.
func TestCopyTreeLinkReplace(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src-link")
	target := filepath.Join(dir, "target.txt")
	writeFile(t, target, "data")
	if err := os.Symlink(target, src); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	dst := filepath.Join(dir, "dst")
	writeFile(t, dst, "old")

	if err := NewLocal().CopyTree(context.Background(), src, dst, false, false); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("no-replace link copy = %v, want fs.ErrExist", err)
	}
	if err := NewLocal().CopyTree(context.Background(), src, dst, true, false); err != nil {
		t.Fatalf("replace link copy = %v", err)
	}
	fi, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("dst is not the copied link")
	}
	got, err := os.Readlink(dst)
	if err != nil || got != target {
		t.Fatalf("link target = %q, %v", got, err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".nusashell-copy-*"))
	if len(left) != 0 {
		t.Fatalf("temp siblings left behind: %v", left)
	}
}

// a read-only source folder must not block its own copy: the mode
// lands after the children are written.
func TestCopyTreeReadOnlyDir(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src", "ro")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "child.txt"), "x")
	if err := os.Chmod(src, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(src, 0o755)

	dst := filepath.Join(dir, "dst")
	if err := NewLocal().CopyTree(context.Background(), filepath.Join(dir, "src"), dst, false, false); err != nil {
		t.Fatalf("copy of tree holding a read-only dir = %v", err)
	}
	// The copied read-only dir would defeat TempDir cleanup.
	defer os.Chmod(filepath.Join(dst, "ro"), 0o755)
	info, err := os.Stat(filepath.Join(dst, "ro"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o555 {
		t.Fatalf("dst mode = %o, want 555", info.Mode().Perm())
	}
	if _, err := os.Lstat(filepath.Join(dst, "ro", "child.txt")); err != nil {
		t.Fatal("child missing under read-only dir")
	}
}

// B's other half — a failed copy removes only the temp it built; dst
// never appears at all.
func TestCopyTreeFailureLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "ok.txt"), "x")
	if err := syscall.Mkfifo(filepath.Join(src, "pipe"), 0o644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	dst := filepath.Join(dir, "dst")
	if err := NewLocal().CopyTree(context.Background(), src, dst, false, false); err == nil {
		t.Fatal("fifo copy succeeded")
	}
	if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("failed copy left a dst folder behind")
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".nusashell-copy-*"))
	if len(left) != 0 {
		t.Fatalf("temp siblings left behind: %v", left)
	}
}
