package repository

import (
	"context"
	"errors"
	"io"
	"io/fs"
)

// ErrLiveDatabase refuses a path that names a SQLite database the server
// process holds open, or its -wal, -shm, or -journal companion: opening and
// closing it in-process would drop SQLite's locks on it.
var ErrLiveDatabase = errors.New("this is a live NusaShell database file: opening it inside the server would drop SQLite's locks, so use the nusashell CLI or API instead")

// ErrPathEscapes reports a confined path that resolves outside its
// session's folder — a link leading out, or a ".." the confinement
// refused. Callers decide what the escape means; the adapters translate
// their own escape failures (os.Root's refusal, an SFTP real-path check)
// onto it.
var ErrPathEscapes = errors.New("path escapes the workspace folder")

// Workspace provides storage access inside a selected workspace. A different
// implementation may place that workspace on another machine; tools do not
// open host files themselves.
type Workspace interface {
	// Paths is the path language of the machine the files are on. A caller
	// never applies its own machine's rules to a workspace path.
	Paths() Paths
	CheckRoot(dir string) (string, error)
	Open(ctx context.Context, dir string) (WorkspaceSession, error)
	// OpenAnchor opens path's deepest existing parent directory and returns
	// path relative to that anchor. File services use it when a request names
	// a regular absolute path outside every session folder: confinement stays
	// bounded to one existing directory instead of opening the filesystem
	// root.
	OpenAnchor(ctx context.Context, path string) (WorkspaceSession, string, error)
	// OpenHost opens a regular file by absolute host path, bypassing the
	// workspace confinement — read tools opt in when a call names an
	// absolute path; writes never ride it. A path that names a live
	// database file (livedb) fails with ErrLiveDatabase before any handle
	// is opened.
	OpenHost(ctx context.Context, path string) (io.ReadCloser, fs.FileInfo, error)
	// HostURI mints the file:// reference for a host-opened file — send-time
	// resolution re-opens it directly and still enforces the sha256 pin.
	HostURI(path string) string
	// Entries walks the tree under dir in lexical order, calling visit
	// with each entry's path relative to dir. It leaves out what the
	// tree's version control ignores, and .git itself — outside version
	// control, the usual dependency and cache folders; a symlink reports
	// what it points at. visit returns fs.SkipDir or fs.SkipAll to steer.
	Entries(ctx context.Context, dir string, visit func(rel string, isDir bool) error) error
	// Scan reads the files req names under dir, in order, and hands each
	// one's bytes to visit. data is nil for a file with nothing to search:
	// unreadable, over the size limit, or — a driver may tell cheaply —
	// without any of the literals. visit returns fs.SkipAll to stop.
	Scan(ctx context.Context, dir string, req TextScan, visit func(name string, data []byte) error) error
}

// Paths reads and builds paths for the machine a workspace is on.
type Paths interface {
	// Expand turns a path as a model or the owner wrote it into a real one:
	// a file: URL and a leading ~ for the account's home there.
	Expand(ctx context.Context, name string) (string, error)
	IsAbs(name string) bool
	Clean(name string) string
	Join(elem ...string) string
	Dir(name string) string
	Base(name string) string
	ToSlash(name string) string
	// Rel answers target relative to base, and false when target is not
	// base or inside it.
	Rel(base, target string) (string, bool)
}

// TextScan names the files one content search reads.
type TextScan struct {
	Names    []string // relative to the scanned folder
	MaxBytes int64
	// Literals are texts one of which every matching file must contain; no
	// literals means any file may match. FoldCase compares ASCII letters in
	// either case.
	Literals []string
	FoldCase bool
}

// WorkspaceSession is one open workspace's confined file access. A path
// that names a live database file (livedb) fails with ErrLiveDatabase
// before any handle is opened.
type WorkspaceSession interface {
	// FS is the session's tree as an fs.FS. It reports a directory it
	// cannot list as an error, never as an empty listing: a caller reading
	// absence from a listing (the symbol-map gate) would otherwise turn a
	// permission or transport failure into "this root has no marker".
	FS() fs.FS
	CreateFile(name string) (io.WriteCloser, error)
	// Stat reports a missing name as an error wrapping fs.ErrNotExist.
	// Callers that must tell "absent" from "unreadable" — the symbol-map
	// gate decides whether a root proves a project — read only that
	// sentinel as absence; any other error means the session could not
	// answer, so a remote driver maps its own not-found onto it.
	Stat(name string) (fs.FileInfo, error)
	OpenRegular(name string) (io.ReadCloser, fs.FileInfo, error)
	ReadFile(name string) ([]byte, error)
	WriteFile(name string, data []byte, perm fs.FileMode) error
	MkdirAll(name string, perm fs.FileMode) error
	AttachmentURI(name string) string
	Close() error
}
