// Package repofiletree exposes host filesystem access to the file
// picker and the Files pane's actions: directory metadata, writes,
// copies, moves, trash, and bounded file bodies.
package repofiletree

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Bios-Marcel/wastebasket/v2"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

type Local struct{}

func NewLocal() drepo.FileManager { return Local{} }

func (Local) Stat(path string) (fs.FileInfo, error)  { return os.Stat(path) }
func (Local) Lstat(path string) (fs.FileInfo, error) { return os.Lstat(path) }
func (Local) ReadDir(path string) ([]fs.DirEntry, error) {
	return os.ReadDir(path)
}
func (Local) HomeDir() (string, error) { return os.UserHomeDir() }

func (Local) Resolve(path string) (string, error) { return filepath.EvalSymlinks(path) }

func (Local) MakeDir(path string) (err error) {
	defer func() { err = mapWriteErr(err) }()
	return os.Mkdir(path, 0o777)
}

func (Local) CreateFile(path string) (err error) {
	defer func() { err = mapWriteErr(err) }()
	// 0666 minus umask — a file manager's file, not a private temp.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	return f.Close()
}

// Rename replaces an existing target — the move-with-replace half.
func (l Local) Rename(oldpath, newpath string) error {
	return mapRenameErr(os.Rename(oldpath, newpath))
}

// RenameNoReplace is per-OS: the kernel's no-clobber rename where the
// platform has one, a check-then-rename fallback elsewhere.
func (l Local) RenameNoReplace(oldpath, newpath string) error {
	return mapRenameErr(renameNoReplace(oldpath, newpath))
}

// CopyTree copies src onto dst. dst becomes a copy of src: directories
// recurse, regular files stream through a temp file and a rename so a
// replaced target is never half-written, links are recreated as links,
// and modes and mtimes are kept. A folder src is built under a fresh
// ".nusashell-copy-*" sibling and committed with a no-replace rename —
// a folder that appears at dst meanwhile is never merged into or
// removed, and a failed copy removes only its own temp. replace picks
// the commit rename for a file dst — overwrite or refuse. Anything
// else — fifo, socket, device — fails naming the file rather than
// opening it. durable fsyncs each copied file; only a cross-device
// move asks for it.
func (l Local) CopyTree(ctx context.Context, src, dst string, replace, durable bool) (err error) {
	defer func() { err = mapWriteErr(err) }()
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return copyTreeEntry(ctx, src, dst, info, replace, durable)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".nusashell-copy-")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()
	if err := copyDirChildren(ctx, src, tmp, replace, durable); err != nil {
		return err
	}
	// The temp's own mode and mtime land last, after its children —
	// a read-only folder must not block its own copy.
	if err := os.Chmod(tmp, info.Mode().Perm()); err != nil {
		return err
	}
	if err := os.Chtimes(tmp, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	if err := mapRenameErr(renameNoReplace(tmp, dst)); err != nil {
		return err
	}
	ok = true
	return nil
}

// copyDirChildren fills dst — a fresh empty folder — with src's
// entries, each through copyTreeEntry.
func copyDirChildren(ctx context.Context, src, dst string, replace, durable bool) error {
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := ctx.Err(); err != nil {
			return err
		}
		child, err := os.Lstat(filepath.Join(src, e.Name()))
		if err != nil {
			return err
		}
		if err := copyTreeEntry(ctx, filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), child, replace, durable); err != nil {
			return err
		}
	}
	return nil
}

// copyTreeEntry lands one non-root entry of a copied tree at dst —
// inside the temp sibling every name is fresh, so replace changes
// nothing there.
func copyTreeEntry(ctx context.Context, src, dst string, info fs.FileInfo, replace, durable bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case info.IsDir():
		// Created permissive and stamped after the children — the
		// source's mode may be read-only.
		if err := os.Mkdir(dst, 0o777); err != nil {
			return err
		}
		if err := copyDirChildren(ctx, src, dst, replace, durable); err != nil {
			return err
		}
		if err := os.Chmod(dst, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(dst, info.ModTime(), info.ModTime())
	case info.Mode().IsRegular():
		return copyFile(ctx, src, dst, info, replace, durable)
	case info.Mode()&os.ModeSymlink != 0:
		return copyLink(src, dst, replace)
	default:
		return fmt.Errorf("%s: %w", src, drepo.ErrUnsupportedFile)
	}
}

// copyLink recreates src's link at dst. replace lands the link under a
// temp name and renames it over — a direct Symlink would fail EEXIST.
func copyLink(src, dst string, replace bool) error {
	target, err := os.Readlink(src)
	if err != nil {
		return err
	}
	if !replace {
		return os.Symlink(target, dst)
	}
	tmp, err := tempPath(filepath.Dir(dst), ".nusashell-copy-")
	if err != nil {
		return err
	}
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := mapRenameErr(os.Rename(tmp, dst)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// copyFile streams src to a temp name beside dst and renames it over —
// dst is never truncated in place, and mode and mtime come from src.
// replace picks the commit rename; inside a copied tree it changes
// nothing because child names are always fresh. durable fsyncs the
// temp before the rename — the cross-device move's promise that the
// copy is on disk before the source goes away.
func copyFile(ctx context.Context, src, dst string, info fs.FileInfo, replace, durable bool) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".nusashell-copy-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()

	if err := copyChunks(ctx, tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if durable {
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chtimes(tmpName, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	var rerr error
	if replace {
		rerr = mapRenameErr(os.Rename(tmpName, dst))
	} else {
		rerr = mapRenameErr(renameNoReplace(tmpName, dst))
	}
	if rerr != nil {
		return rerr
	}
	ok = true
	return nil
}

// copyChunks streams in→out in 32 MiB chunks, checking ctx between
// them — io.Copy alone never looks at the context, and each chunk
// still rides the kernel's copy_file_range/sendfile fast path.
func copyChunks(ctx context.Context, out io.Writer, in io.Reader) error {
	const chunk = 32 << 20
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := io.CopyN(out, in, chunk)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (Local) RemoveAll(path string) error { return os.RemoveAll(path) }

// Trash moves path to the system trash and proves it is gone. Every
// failure — no trash for this place, a refused move, a path that is
// still there afterwards — is ErrTrashUnavailable; there is no fallback
// delete.
func (Local) Trash(path string) error {
	if !trashSupported(path) {
		return drepo.ErrTrashUnavailable
	}
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	if err := wastebasket.Trash(path); err != nil {
		return drepo.ErrTrashUnavailable
	}
	if _, err := os.Lstat(path); err == nil {
		return drepo.ErrTrashUnavailable
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// WriteStream lands r at dst through a hidden temp file beside the
// target: the name appears only once the bytes are complete. max caps
// the body; replace picks the commit rename and keeps the overwritten
// file's mode. A canceled ctx or a failed copy removes only the temp
// this call created.
func (l Local) WriteStream(ctx context.Context, dst string, r io.Reader, max int64, replace bool) (err error) {
	defer func() { err = mapWriteErr(err) }()
	dir, err := filepath.EvalSymlinks(filepath.Dir(dst))
	if err != nil {
		return err
	}
	tmp, err := createTempFile(dir, ".nusashell-upload-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()

	// A replace keeps the mode of the file it overwrites — the temp
	// starts at 0666&~umask like any new file.
	if replace {
		if li, lerr := os.Lstat(dst); lerr == nil && li.Mode().IsRegular() {
			if err := tmp.Chmod(li.Mode().Perm()); err != nil {
				_ = tmp.Close()
				return err
			}
		}
	}

	body := &ctxReader{ctx: ctx, r: r}
	n, err := io.Copy(tmp, io.LimitReader(body, max+1))
	if err != nil {
		_ = tmp.Close()
		return err
	}
	if n > max {
		_ = tmp.Close()
		return drepo.ErrTooLarge
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	var rerr error
	if replace {
		rerr = mapRenameErr(os.Rename(tmpName, dst))
	} else {
		rerr = mapRenameErr(renameNoReplace(tmpName, dst))
	}
	if rerr != nil {
		return rerr
	}
	ok = true
	return nil
}

// ctxReader fails the copy the moment the request's context dies — a
// client disconnect must not leave a half-written temp behind.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// ReadFile reads at most max bytes — ErrTooLarge when the file holds
// more, so the caller never mistakes a cut-off read for the whole file.
func (Local) ReadFile(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, drepo.ErrTooLarge
	}
	return data, nil
}

// WriteFile replaces path's bytes atomically — temp beside the resolved
// target, fsync, rename — keeping the file's mode and following a link
// to what it points at. A file that is not writable is refused before
// the rename: replacing through rename would bypass its permission.
func (Local) WriteFile(path string, data []byte) (err error) {
	defer func() { err = mapWriteErr(err) }()
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".nusashell-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := mapRenameErr(os.Rename(tmpName, target)); err != nil {
		return err
	}
	ok = true
	return nil
}

// createTempFile makes a hidden temp file with an explicit mode —
// os.CreateTemp fixes 0600, but a file manager's files are 0666 minus
// umask, so the temp is opened O_EXCL under a random name instead.
func createTempFile(dir, prefix string) (*os.File, error) {
	for range 100 {
		name, err := tempPath(dir, prefix)
		if err != nil {
			return nil, err
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	return nil, fs.ErrExist
}

// tempPath returns a random sibling path without creating it — for
// things that must appear atomically (a symlink) rather than as a
// pre-opened file.
func tempPath(dir, prefix string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return filepath.Join(dir, prefix+hex.EncodeToString(b[:])), nil
}

// mapWriteErr translates the host's "volume full" errnos into the
// domain sentinel; every other error keeps its portable identity.
func mapWriteErr(err error) error {
	if err != nil && noSpaceErr(err) {
		return drepo.ErrNoSpace
	}
	return err
}

// mapRenameErr translates the one rename failure callers route on —
// a cross-device move — into the domain sentinel; everything else keeps
// its portable io/fs identity.
func mapRenameErr(err error) error {
	if err == nil {
		return nil
	}
	if isCrossDevice(err) {
		return drepo.ErrCrossDevice
	}
	return err
}
