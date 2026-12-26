// Package reposshworkspace implements the workspace port on a remote
// machine: files over SFTP, and one remote command to list a tree, since
// walking it over SFTP costs a round trip per folder. Every path is the
// remote machine's own.
package reposshworkspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/pkg/sftp"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/system/patharg"
)

// Connection is the target's live connection.
type Connection interface {
	SFTP() (*sftp.Client, error)
	Home() string
	// RealPath answers an existing path with every link in it followed.
	RealPath(name string) (string, error)
	// Output runs a POSIX shell script and returns its stdout.
	Output(ctx context.Context, script string, stdin io.Reader) ([]byte, error)
}

// Remote is a target's file system. Connect answers the live connection,
// dialing when there is none.
type Remote struct {
	Connect func(ctx context.Context) (Connection, error)
	// Target names the machine in the reference of a file on it.
	Target string
}

var _ drepo.Workspace = Remote{}

func (r Remote) Paths() drepo.Paths { return paths{r} }

// CheckRoot validates the form only: the folder is opened by the call that
// needs it, which reports a missing one.
func (r Remote) CheckRoot(dir string) (string, error) {
	if dir == "" || dir == "~" || strings.HasPrefix(dir, "~/") {
		return dir, nil
	}
	if strings.ContainsRune(dir, 0) || !path.IsAbs(dir) {
		return "", fmt.Errorf("%q is not an absolute path on the remote machine", dir)
	}
	return path.Clean(dir), nil
}

func (r Remote) Open(ctx context.Context, dir string) (drepo.WorkspaceSession, error) {
	conn, files, err := r.files(ctx)
	if err != nil {
		return nil, err
	}
	dir = expandHome(dir, conn.Home())
	if !path.IsAbs(dir) {
		return nil, fmt.Errorf("%q is not an absolute path on the remote machine", dir)
	}
	real, err := conn.RealPath(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace %q: %w", dir, err)
	}
	info, err := files.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("workspace %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace %q is not a folder", dir)
	}
	return &session{conn: conn, files: files, dir: dir, real: real, target: r.Target}, nil
}

// OpenAnchor opens the deepest existing folder at or above name.
func (r Remote) OpenAnchor(ctx context.Context, name string) (drepo.WorkspaceSession, string, error) {
	if !path.IsAbs(name) {
		return nil, "", fmt.Errorf("path %q must be absolute", name)
	}
	_, files, err := r.files(ctx)
	if err != nil {
		return nil, "", err
	}
	clean := path.Clean(name)
	for dir := clean; ; dir = path.Dir(dir) {
		info, err := files.Stat(dir)
		switch {
		case err == nil && info.IsDir():
			s, err := r.Open(ctx, dir)
			if err != nil {
				return nil, "", err
			}
			rel, _ := relative(dir, clean)
			return s, rel, nil
		case err != nil && !errors.Is(err, fs.ErrNotExist) && !notDir(err):
			return nil, "", err
		case dir == "/":
			return nil, "", fmt.Errorf("no existing folder above %q", clean)
		}
	}
}

// notDir reports SFTP's plain failure: a server has no code for "a parent
// of this path is a file", so a climb goes past it.
func notDir(err error) bool {
	e, ok := errors.AsType[*sftp.StatusError](err)
	return ok && e.FxCode() == sftp.ErrSSHFxFailure
}

func (r Remote) OpenHost(ctx context.Context, name string) (io.ReadCloser, fs.FileInfo, error) {
	if !path.IsAbs(name) {
		return nil, nil, fmt.Errorf("path %q must be absolute", name)
	}
	_, files, err := r.files(ctx)
	if err != nil {
		return nil, nil, err
	}
	return openRegular(files, name)
}

// HostURI names a file on the target. Nothing resolves it: a file that
// reaches a model or the owner is copied to the owner's machine first.
func (r Remote) HostURI(name string) string { return "ssh://" + r.Target + path.Clean("/"+name) }

func (r Remote) files(ctx context.Context) (Connection, *sftp.Client, error) {
	conn, err := r.Connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	files, err := conn.SFTP()
	return conn, files, err
}

// session is one folder's files. SFTP has no confined open, so every name
// is resolved on the machine and refused when it leads outside the folder.
type session struct {
	conn   Connection
	files  *sftp.Client
	dir    string
	real   string
	target string
}

// at answers the full path of name after checking that it, or its deepest
// existing parent, stays inside the folder once links are followed.
func (s *session) at(name string) (string, error) {
	clean := path.Clean(name)
	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") || strings.ContainsRune(name, 0) {
		return "", &fs.PathError{Op: "open", Path: name, Err: errors.New("path escapes the folder")}
	}
	full := path.Join(s.real, clean)
	for probe := full; probe != s.real; probe = path.Dir(probe) {
		// Lstat first: some servers resolve a missing path without an error.
		if _, err := s.files.Lstat(probe); err != nil {
			if errors.Is(err, fs.ErrNotExist) || notDir(err) {
				continue
			}
			return "", err
		}
		real, err := s.conn.RealPath(probe)
		if err != nil {
			return "", err
		}
		if _, inside := relative(s.real, real); !inside {
			return "", &fs.PathError{Op: "open", Path: name, Err: errors.New("path escapes the folder")}
		}
		break
	}
	return full, nil
}

func (s *session) Close() error { return nil } // the file channel is shared

func (s *session) FS() fs.FS { return tree{s} }

func (s *session) Stat(name string) (fs.FileInfo, error) {
	full, err := s.at(name)
	if err != nil {
		return nil, err
	}
	return s.files.Stat(full)
}

func (s *session) OpenRegular(name string) (io.ReadCloser, fs.FileInfo, error) {
	full, err := s.at(name)
	if err != nil {
		return nil, nil, err
	}
	return openRegular(s.files, full)
}

// openRegular stats before it opens: opening a FIFO on the remote side
// would park the file channel every thread on the target shares.
func openRegular(files *sftp.Client, full string) (io.ReadCloser, fs.FileInfo, error) {
	info, err := files.Stat(full)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("path is not a regular file")
	}
	f, err := files.Open(full)
	if err != nil {
		return nil, nil, err
	}
	return f, info, nil
}

func (s *session) ReadFile(name string) ([]byte, error) {
	f, _, err := s.OpenRegular(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (s *session) CreateFile(name string) (io.WriteCloser, error) {
	return s.create(name, 0o600, true)
}

// create opens name for writing, truncated. mode applies to a new file,
// and to an existing one when clamp asks.
func (s *session) create(name string, mode fs.FileMode, clamp bool) (*sftp.File, error) {
	full, err := s.at(name)
	if err != nil {
		return nil, err
	}
	info, err := s.files.Stat(full)
	fresh := errors.Is(err, fs.ErrNotExist)
	if err != nil && !fresh {
		return nil, err
	}
	if err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("path is not a regular file")
	}
	f, err := s.files.Create(full)
	if err != nil {
		return nil, err
	}
	if fresh || clamp {
		if err := f.Chmod(mode); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}

func (s *session) WriteFile(name string, data []byte, perm fs.FileMode) error {
	f, err := s.create(name, perm, false)
	if err != nil {
		return err
	}
	if _, err := f.ReadFrom(bytes.NewReader(data)); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// MkdirAll creates the missing folders of name; perm applies to those.
func (s *session) MkdirAll(name string, perm fs.FileMode) error {
	full, err := s.at(name)
	if err != nil {
		return err
	}
	var missing []string
	for dir := full; dir != s.real; dir = path.Dir(dir) {
		info, err := s.files.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				return &fs.PathError{Op: "mkdir", Path: name, Err: errors.New("not a directory")}
			}
			break
		}
		if !errors.Is(err, fs.ErrNotExist) && !notDir(err) {
			return err
		}
		missing = append(missing, dir)
	}
	for _, dir := range slices.Backward(missing) {
		if err := s.files.Mkdir(dir); err != nil {
			if info, statErr := s.files.Stat(dir); statErr == nil && info.IsDir() {
				continue // made by someone else meanwhile
			}
			return err
		}
		if err := s.files.Chmod(dir, perm); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) AttachmentURI(name string) string {
	return "ssh://" + s.target + path.Join(s.dir, name)
}

// tree is the session as an fs.FS.
type tree struct{ s *session }

func (t tree) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	info, err := t.s.Stat(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	if info.IsDir() {
		return &folder{info: info, list: func() ([]fs.DirEntry, error) { return t.ReadDir(name) }}, nil
	}
	f, info, err := t.s.OpenRegular(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return &file{ReadCloser: f, info: info}, nil
}

func (t tree) ReadDir(name string) ([]fs.DirEntry, error) {
	full, err := t.s.at(name)
	if err != nil {
		return nil, err
	}
	infos, err := t.s.files.ReadDir(full)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: err}
	}
	out := make([]fs.DirEntry, len(infos))
	for i, info := range infos {
		out[i] = fs.FileInfoToDirEntry(info)
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return out, nil
}

type file struct {
	io.ReadCloser
	info fs.FileInfo
}

func (f *file) Stat() (fs.FileInfo, error) { return f.info, nil }

type folder struct {
	info fs.FileInfo
	list func() ([]fs.DirEntry, error)
	rest []fs.DirEntry
	read bool
}

func (d *folder) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *folder) Close() error               { return nil }
func (d *folder) Read([]byte) (int, error)   { return 0, errors.New("is a directory") }

func (d *folder) ReadDir(n int) ([]fs.DirEntry, error) {
	if !d.read {
		rest, err := d.list()
		if err != nil {
			return nil, err
		}
		d.rest, d.read = rest, true
	}
	if n <= 0 {
		out := d.rest
		d.rest = nil
		return out, nil
	}
	if len(d.rest) == 0 {
		return nil, io.EOF
	}
	n = min(n, len(d.rest))
	out := d.rest[:n]
	d.rest = d.rest[n:]
	return out, nil
}

// paths is the remote machine's path language: POSIX, with ~ as the remote
// account's home.
type paths struct{ r Remote }

func (p paths) Expand(ctx context.Context, name string) (string, error) {
	home := ""
	if strings.HasPrefix(name, "~") {
		conn, err := p.r.Connect(ctx)
		if err != nil {
			return "", err
		}
		home = conn.Home()
	}
	return patharg.ExpandPOSIX(home, name)
}

func (paths) IsAbs(name string) bool                 { return path.IsAbs(name) }
func (paths) Clean(name string) string               { return path.Clean(name) }
func (paths) Join(elem ...string) string             { return path.Join(elem...) }
func (paths) Dir(name string) string                 { return path.Dir(name) }
func (paths) Base(name string) string                { return path.Base(name) }
func (paths) ToSlash(name string) string             { return name }
func (paths) Rel(base, target string) (string, bool) { return relative(base, target) }

func expandHome(name, home string) string {
	switch {
	case name == "" || name == "~":
		return home
	case strings.HasPrefix(name, "~/"):
		return path.Join(home, name[2:])
	}
	return name
}

// relative answers target as seen from base, and whether it is base or
// inside it. Both are absolute.
func relative(base, target string) (string, bool) {
	base, target = path.Clean(base), path.Clean(target)
	if target == base {
		return ".", true
	}
	if rel, ok := strings.CutPrefix(target, strings.TrimSuffix(base, "/")+"/"); ok {
		return rel, true
	}
	return "", false
}
