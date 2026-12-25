package repofiletree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func writeFile(t testing.TB, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLocalStats(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "x")

	tree := NewLocal()
	info, err := tree.Lstat(filepath.Join(dir, "a.txt"))
	if err != nil || info.IsDir() {
		t.Fatalf("Lstat = %v, %v", info, err)
	}
	if _, err := tree.Lstat(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Lstat(missing) = %v, want ErrNotExist", err)
	}
	resolved, err := tree.Resolve(dir)
	if err != nil || resolved == "" {
		t.Fatalf("Resolve = %q, %v", resolved, err)
	}
}

func TestMakeDirAndCreateFileAreExclusive(t *testing.T) {
	dir := t.TempDir()
	tree := NewLocal()

	target := filepath.Join(dir, "sub")
	if err := tree.MakeDir(target); err != nil {
		t.Fatal(err)
	}
	if err := tree.MakeDir(target); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second MakeDir = %v, want ErrExist", err)
	}

	file := filepath.Join(dir, "f.txt")
	if err := tree.CreateFile(file); err != nil {
		t.Fatal(err)
	}
	if err := tree.CreateFile(file); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second CreateFile = %v, want ErrExist", err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Size() != 0 {
		t.Fatalf("created file = %v, %v", info, err)
	}
}

func TestRenameNoReplace(t *testing.T) {
	dir := t.TempDir()
	tree := NewLocal()
	src := filepath.Join(dir, "a.txt")
	dst := filepath.Join(dir, "b.txt")
	writeFile(t, src, "data")

	if err := tree.RenameNoReplace(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("source still exists after rename")
	}

	// An existing target refuses with fs.ErrExist — no clobber.
	writeFile(t, src, "new")
	if err := tree.RenameNoReplace(src, dst); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("RenameNoReplace onto existing = %v, want ErrExist", err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "data" {
		t.Fatalf("target was clobbered: %q", got)
	}
}

func TestRenameReplacesFile(t *testing.T) {
	dir := t.TempDir()
	tree := NewLocal()
	src := filepath.Join(dir, "a.txt")
	dst := filepath.Join(dir, "b.txt")
	writeFile(t, src, "new")
	writeFile(t, dst, "old")

	if err := tree.Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "new" {
		t.Fatalf("dst = %q, want new", got)
	}
}

func TestCopyTreePreservesTree(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")

	writeFile(t, filepath.Join(src, "sub", "deep.txt"), "deep")
	writeFile(t, filepath.Join(src, "top.txt"), "top")
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(src, "top.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "top.txt"), 0o600); err != nil {
		t.Fatal(err)
	}

	tree := NewLocal()
	if err := tree.CopyTree(context.Background(), src, dst, false, false); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(dst, "sub", "deep.txt"))
	if err != nil || string(got) != "deep" {
		t.Fatalf("deep.txt = %q, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(dst, "top.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	if !info.ModTime().Equal(old) {
		t.Fatalf("mtime = %v, want %v", info.ModTime(), old)
	}

	// replace=false refuses an existing file dst; replace=true lands it.
	srcFile := filepath.Join(src, "top.txt")
	dstFile := filepath.Join(dir, "copy.txt")
	writeFile(t, dstFile, "existing")
	if err := tree.CopyTree(context.Background(), srcFile, dstFile, false, false); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("copy file nreplace = %v, want ErrExist", err)
	}
	if got, _ := os.ReadFile(dstFile); string(got) != "existing" {
		t.Fatal("nreplace clobbered the target")
	}
	if err := tree.CopyTree(context.Background(), srcFile, dstFile, true, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dstFile); string(got) != "top" {
		t.Fatalf("replace copy = %q", got)
	}
}

func TestCopyTreeCancelStops(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	for i := range 50 {
		writeFile(t, filepath.Join(src, fmt.Sprintf("f%03d.txt", i)), "x")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tree := NewLocal()
	if err := tree.CopyTree(ctx, src, filepath.Join(dir, "dst"), false, false); err == nil {
		t.Fatal("canceled copy succeeded")
	}
}

func TestRemoveAllDropsLinkOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("symlink semantics are unix-shaped here")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real")
	writeFile(t, filepath.Join(target, "keep.txt"), "keep")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := NewLocal().RemoveAll(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("link still exists")
	}
	if _, err := os.Stat(filepath.Join(target, "keep.txt")); err != nil {
		t.Fatal("RemoveAll followed the link and removed the target")
	}
}

func TestWriteStream(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "up.bin")
	tree := NewLocal()

	// Streams to the name only when complete.
	if err := tree.WriteStream(context.Background(), dst, strings.NewReader("hello"), 1<<20, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "hello" {
		t.Fatalf("dst = %q", got)
	}

	// Over the cap: ErrTooLarge and no file appears.
	big := filepath.Join(dir, "big.bin")
	if err := tree.WriteStream(context.Background(), big, strings.NewReader(strings.Repeat("x", 100)), 10, false); !errors.Is(err, drepo.ErrTooLarge) {
		t.Fatalf("oversize = %v, want ErrTooLarge", err)
	}
	if _, err := os.Lstat(big); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("oversize upload left a file")
	}

	// No-replace refuses an existing name; replace lands over it.
	if err := tree.WriteStream(context.Background(), dst, strings.NewReader("v2"), 1<<20, false); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("nreplace = %v, want ErrExist", err)
	}
	if err := tree.WriteStream(context.Background(), dst, strings.NewReader("v2"), 1<<20, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "v2" {
		t.Fatalf("replace = %q", got)
	}

	// A canceled context leaves no temp behind.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = tree.WriteStream(ctx, filepath.Join(dir, "cancel.bin"), strings.NewReader("x"), 1<<20, false)
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".nusashell-upload-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left: %v", leftovers)
	}
}

func TestReadFileCap(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	writeFile(t, p, "12345")
	tree := NewLocal()

	data, err := tree.ReadFile(p, 10)
	if err != nil || string(data) != "12345" {
		t.Fatalf("ReadFile = %q, %v", data, err)
	}
	if _, err := tree.ReadFile(p, 4); !errors.Is(err, drepo.ErrTooLarge) {
		t.Fatalf("over cap = %v, want ErrTooLarge", err)
	}
}

func TestWriteFileAtomicKeepsMode(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	writeFile(t, p, "old")
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	tree := NewLocal()
	if err := tree.WriteFile(p, []byte("new content")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != "new content" {
		t.Fatalf("content = %q, %v", got, err)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", info, err)
	}
	// No temp files left behind.
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".nusashell-write-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left: %v", leftovers)
	}
}

func TestWriteFileFollowsLink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	link := filepath.Join(dir, "link.txt")
	writeFile(t, target, "old")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	tree := NewLocal()
	if err := tree.WriteFile(link, []byte("via link")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "via link" {
		t.Fatalf("target = %q, want write through the link", got)
	}
	// The link itself survives — the rename landed on the target.
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("link was replaced instead of followed")
	}
}

// the chunked copy checks ctx between chunks: a cancel landing
// mid-file stops the copy with context.Canceled, not a silent finish.
type cancelAfterReader struct {
	r         io.Reader
	left      int64
	cancel    context.CancelFunc
	cancelled bool
}

func (c *cancelAfterReader) Read(p []byte) (int, error) {
	if c.left <= 0 && !c.cancelled {
		c.cancelled = true
		c.cancel()
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

func TestCopyChunksChecksContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 40 MiB — past the first 32 MiB chunk boundary.
	data := make([]byte, 40<<20)
	cr := &cancelAfterReader{r: bytes.NewReader(data), left: 1 << 20, cancel: cancel}
	var out bytes.Buffer
	if err := copyChunks(ctx, &out, cr); !errors.Is(err, context.Canceled) {
		t.Fatalf("copyChunks = %v, want context.Canceled", err)
	}
}

// created and uploaded files are 0666 minus umask, and an upload
// that replaces keeps the overwritten file's mode.
func TestCreateFileAndUploadModes(t *testing.T) {
	dir := t.TempDir()
	tree := NewLocal()

	// Probe the umask-adjusted 0666 with a plain OpenFile — the created
	// file must match it exactly.
	probe, err := os.OpenFile(filepath.Join(dir, "probe"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	probe.Close()
	pinfo, err := os.Stat(filepath.Join(dir, "probe"))
	if err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(dir, "new.txt")
	if err := tree.CreateFile(target); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != pinfo.Mode().Perm() {
		t.Fatalf("CreateFile mode = %o, want umask-adjusted 0666 = %o", info.Mode().Perm(), pinfo.Mode().Perm())
	}

	up := filepath.Join(dir, "up.bin")
	if err := tree.WriteStream(context.Background(), up, strings.NewReader("data"), 1<<20, false); err != nil {
		t.Fatal(err)
	}
	uinfo, err := os.Stat(up)
	if err != nil {
		t.Fatal(err)
	}
	if uinfo.Mode().Perm() != pinfo.Mode().Perm() {
		t.Fatalf("upload mode = %o, want %o", uinfo.Mode().Perm(), pinfo.Mode().Perm())
	}

	// Replace keeps the old file's mode.
	if err := os.Chmod(up, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tree.WriteStream(context.Background(), up, strings.NewReader("more"), 1<<20, true); err != nil {
		t.Fatal(err)
	}
	rinfo, err := os.Stat(up)
	if err != nil {
		t.Fatal(err)
	}
	if rinfo.Mode().Perm() != 0o600 {
		t.Fatalf("replace upload mode = %o, want 600 kept", rinfo.Mode().Perm())
	}
}
