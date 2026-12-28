package repository

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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

// RestoreStorage is the storage side of one boot-time restore: the staging
// area with its marker, trees, saved config and journal, the result record,
// and the application databases. It keeps layout and encoding to itself. The
// use case decides the order of steps and every rollback, and moves files
// through RestoreFS.
type RestoreStorage interface {
	// Marker reads the pending marker; nil when no restore is waiting.
	Marker() (*valueobject.RestoreMarker, error)
	// SaveMarker replaces the marker atomically.
	SaveMarker(m *valueobject.RestoreMarker) error
	// Commit decides the restore: the marker goes first, then the rest of the
	// staging area. leftover is a staging area that could not be removed after
	// the marker was gone; the restore is decided all the same.
	Commit() (leftover error, err error)
	// SaveResult writes the outcome record into the live storage root.
	SaveResult(r *valueobject.RestoreResult) error
	// PreRestoreDir names the folder the current install's files are parked in.
	PreRestoreDir(at time.Time) string

	// ReplaceTree and ReplaceConfig locate the staged tree and config of a
	// replace restore; ExtendTree and ExtendConfig those of an extend restore.
	ReplaceTree() string
	ReplaceConfig() string
	ExtendTree() string
	ExtendConfig() string
	// ExtendItem locates one staged item by the name the journal records.
	ExtendItem(name string) string

	// SavePreviousConfig keeps the config document this restore replaces.
	// PreviousConfig reads it back.
	SavePreviousConfig(doc []byte) error
	PreviousConfig() ([]byte, error)
	// MergeConfig is the archive's config document with this install's
	// storage folder and server settings.
	MergeConfig(archive, current []byte) ([]byte, error)

	// AppendJournal records one move durably before it runs. Journal reads
	// the moves back in order.
	AppendJournal(op valueobject.RestoreJournalOp) error
	Journal() ([]valueobject.RestoreJournalOp, error)

	// CurrentLogin reads who can sign in to the current install, and nothing
	// when it has no database. RestoredLogin opens the restored database,
	// brought to the current schema; the caller closes it.
	CurrentLogin(ctx context.Context) (valueobject.RestoreLogin, error)
	RestoredLogin(ctx context.Context) (RestoredLogin, error)
	// PrepareExtend brings the staged files to the current format and builds
	// the merged databases of an extend restore, all under staging. The live
	// files are only read.
	PrepareExtend(ctx context.Context, sel valueobject.RestoreSelection) (valueobject.RestoreWork, error)
}

// RestoredLogin is the login state of a restored database.
type RestoredLogin interface {
	Auth
	Close() error
}
