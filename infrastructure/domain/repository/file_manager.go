package repository

import (
	"context"
	"errors"
	"io"
	"io/fs"
)

// File-action sentinels. They live here so callers route on identity
// (errors.Is) and never see an OS-specific error.
var (
	// ErrCrossDevice reports a rename the kernel refused across mount
	// points — the caller falls back to copy-then-remove.
	ErrCrossDevice = errors.New("file manager: cross-device link")
	// ErrTrashUnavailable reports a place with no system trash — the
	// caller reports trash_unavailable and never falls back to a delete.
	ErrTrashUnavailable = errors.New("file manager: no system trash here")
	// ErrTooLarge reports content past the caller's byte cap.
	ErrTooLarge = errors.New("file manager: content exceeds the limit")
	// ErrNoSpace reports the volume refusing bytes — ENOSPC/EDQUOT on
	// unix, the disk-full family on Windows.
	ErrNoSpace = errors.New("file manager: no space left on the volume")
	// ErrUnsupportedFile reports a copy source that is not a regular
	// file, folder, or link — a fifo, socket, or device node.
	ErrUnsupportedFile = errors.New("file manager: not a regular file or folder")
)

// FileManager extends FileTree with the writes the Files pane's actions
// need: create, rename, copy, move, trash, delete, and the two file
// bodies (streamed upload, bounded text). Implementations translate OS
// errors into the sentinels above and io/fs's portable ones; callers
// never see syscall detail.
type FileManager interface {
	FileTree

	// Lstat is Stat without following the final link.
	Lstat(path string) (fs.FileInfo, error)
	// Resolve returns the path with every link evaluated.
	Resolve(path string) (string, error)
	// MakeDir creates one directory — it fails when the path exists.
	MakeDir(path string) error
	// CreateFile creates an empty file — it fails when the path exists.
	CreateFile(path string) error
	// Rename moves oldpath to newpath, replacing an existing file.
	// A cross-device move answers ErrCrossDevice.
	Rename(oldpath, newpath string) error
	// RenameNoReplace is Rename that refuses an existing target with
	// fs.ErrExist — the no-clobber half of the rename rule.
	RenameNoReplace(oldpath, newpath string) error
	// CopyTree copies src onto dst — dst becomes a copy of src, links
	// stay links, modes and mtimes are kept, and a special file (fifo,
	// socket, device) fails naming it. A folder src is built under a
	// temp sibling and committed with a no-replace rename, so a folder
	// appearing at dst is never merged into or removed; a failed copy
	// cleans up only its own temp. replace lets an existing file dst
	// be overwritten atomically; inside a copied tree names are always
	// fresh. durable fsyncs each copied file — a cross-device move
	// sets it so the source is never removed ahead of its copy; an
	// ordinary copy does not pay for it. ctx stops the walk.
	CopyTree(ctx context.Context, src, dst string, replace, durable bool) error
	// RemoveAll removes path; a link removes the link only.
	RemoveAll(path string) error
	// Trash moves path to the system trash and verifies it is gone —
	// ErrTrashUnavailable covers "no trash here" and every failure of
	// the move itself; there is no delete fallback.
	Trash(path string) error
	// WriteStream streams r into dst through a hidden temp file beside
	// the target, capped at max bytes (ErrTooLarge beyond it), committed
	// by rename — replace=true overwrites, false refuses an existing
	// target with fs.ErrExist. A canceled ctx or failed copy removes
	// only the temp it made.
	WriteStream(ctx context.Context, dst string, r io.Reader, max int64, replace bool) error
	// ReadFile reads up to max bytes — ErrTooLarge when the file holds
	// more.
	ReadFile(path string, max int64) ([]byte, error)
	// WriteFile replaces path's bytes atomically — temp, fsync, rename —
	// keeping the file's mode and following a link to its target.
	WriteFile(path string, data []byte) error
}
