package repository

import (
	"io"
	"os"
)

// RestoreFS is the filesystem port the restore apply uses for its
// mechanics — marker files, renames, atomic writes, and the staged tree
// swap. It carries no policy: the application decides what to write and
// when; the adapter owns how.
type RestoreFS interface {
	// Exists reports whether path exists.
	Exists(path string) (bool, error)
	// Lstat describes path without following symlinks — the extend apply
	// proves live parents are real directories before a staged item may
	// land under them.
	Lstat(path string) (os.FileInfo, error)
	// ReadFile returns the file's whole contents.
	ReadFile(path string) ([]byte, error)
	// ReadDir lists the names directly inside dir.
	ReadDir(path string) ([]string, error)
	// MkdirAll creates dir and parents with the given permission.
	MkdirAll(path string, perm os.FileMode) error
	// Create opens path for writing, creating parents as needed; the
	// returned writer is closed by the caller.
	Create(path string) (io.WriteCloser, error)
	// WriteFileAtomic writes data to path through a temp file, fsync,
	// and rename — readers never see a partial document.
	WriteFileAtomic(path string, data []byte) error
	// AppendFile appends data to path (creating it and parents),
	// fsyncs, and returns — the extend apply's journal relies on every
	// appended line being durable before the operation it records runs.
	AppendFile(path string, data []byte) error
	// Rename moves oldpath to newpath.
	Rename(oldpath, newpath string) error
	// RemoveAll deletes path and everything under it; a missing path is
	// not an error.
	RemoveAll(path string) error
}
