package repository

import "io"

// InstalledBinary is the executable the next launch runs, e.g.
// ~/.local/bin/nusashell. An update replaces it in one rename: the new bytes are
// staged beside it, then committed over it.
type InstalledBinary interface {
	Path() string
	Stage() (BinaryStaging, error)
}

// BinaryStaging is a new executable being written beside the installed one.
// Exactly one of Commit or Discard ends it.
type BinaryStaging interface {
	io.Writer
	// Commit makes the staged file executable and puts it at the installed
	// path. Every OS has the new file at the path when Commit returns: on
	// Unix it renames over the path — a running process keeps the old
	// inode; on Windows the running image moves aside first, since a
	// running executable there cannot be replaced, only renamed.
	Commit() error
	// Discard drops the staged file and leaves the installed path alone.
	Discard() error
}
