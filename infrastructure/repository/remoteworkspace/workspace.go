// Package reporemoteworkspace implements the workspace port on another
// machine: files over whatever reaches it (SFTP, or Docker's API), and one
// remote command to list a tree, since walking it file by file costs a round
// trip per folder. Every path is the other machine's own.
package reporemoteworkspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/system/patharg"
)

// Files is the machine's file system. Names are absolute.
type Files interface {
	Stat(name string) (fs.FileInfo, error)
	Lstat(name string) (fs.FileInfo, error)
	ReadDir(name string) ([]fs.FileInfo, error)
	Open(name string) (io.ReadCloser, error)
	// Create opens name for writing, truncated. setMode gives it mode also
	// when it exists; a new file always gets it.
	Create(name string, mode fs.FileMode, setMode bool) (io.WriteCloser, error)
	Mkdir(name string, mode fs.FileMode) error
}

// ErrNotDir is a path that goes through a file.
var ErrNotDir = errors.New("a part of the path is not a folder")

// Connection is the target's live connection.
type Connection interface {
	Files() (Files, error)
	Home() string
	// Windows reports whether the target is a Windows OpenSSH host.
	Windows() bool
	// RealPath answers an existing path with every link in it followed.
	RealPath(name string) (string, error)
	// Output runs a script in the machine's script language and returns
	// its stdout.
	Output(ctx context.Context, script string, stdin io.Reader) ([]byte, error)
}

// Remote is a target's file system. Connect answers the live connection,
// dialing when there is none.
type Remote struct {
	Connect func(ctx context.Context) (Connection, error)
	// Windows is what the target's last connect learned; paths methods
	// that cannot connect read it. Expand always connects first, so the
	// dialect is known for every call after it.
	Windows func() bool
	// Scheme and Target name the machine in the reference of a file on it:
	// "ssh" and the target's id, "docker" and the container's.
	Scheme string
	Target string
}

var _ drepo.Workspace = Remote{}

func (r Remote) Paths() drepo.Paths { return paths{r} }

// CheckRoot validates the form only: the folder is opened by the call that
// needs it, which reports a missing one. Both dialects pass — a POSIX
// absolute path, a Windows drive path, or a "~\..." spelling of the
// account's home — because the machine's OS is only known after a connect.
func (r Remote) CheckRoot(dir string) (string, error) {
	if dir == "" || dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		return dir, nil
	}
	if strings.ContainsRune(dir, 0) {
		return "", fmt.Errorf("%q is not an absolute path on the remote machine", dir)
	}
	if valueobject.IsWindowsPath(dir) {
		return cleanWindowsPath(dir), nil
	}
	if !path.IsAbs(dir) {
		return "", fmt.Errorf("%q is not an absolute path on the remote machine", dir)
	}
	return path.Clean(dir), nil
}

func (r Remote) Open(ctx context.Context, dir string) (drepo.WorkspaceSession, error) {
	conn, files, err := r.files(ctx)
	if err != nil {
		return nil, err
	}
	dir = remoteDir(dir, conn)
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
	return &session{conn: conn, files: files, dir: dir, real: real, uri: r.Scheme + "://" + r.Target}, nil
}

// OpenAnchor opens the deepest existing folder at or above name.
func (r Remote) OpenAnchor(ctx context.Context, name string) (drepo.WorkspaceSession, string, error) {
	conn, files, err := r.files(ctx)
	if err != nil {
		return nil, "", err
	}
	win := conn.Windows()
	if win {
		name = valueobject.WindowsToSFTP(name)
	}
	if !path.IsAbs(name) {
		return nil, "", fmt.Errorf("path %q must be absolute", name)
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
			rel, _ := relative(dir, clean, win)
			return s, rel, nil
		case err != nil && !errors.Is(err, fs.ErrNotExist) && !notDir(err):
			return nil, "", err
		case atRoot(dir, win):
			return nil, "", fmt.Errorf("no existing folder above %q", clean)
		}
	}
}

// atRoot reports the last folder a climb may stop at: "/" everywhere,
// and a Windows drive root — "/C:" — on a Windows target, since "/" there
// is the drive list, not a folder to open.
func atRoot(dir string, windows bool) bool {
	if dir == "/" {
		return true
	}
	return windows && len(dir) == 3 && valueobject.IsSFTPDrivePath(dir)
}

func notDir(err error) bool { return errors.Is(err, ErrNotDir) }

func (r Remote) OpenHost(ctx context.Context, name string) (io.ReadCloser, fs.FileInfo, error) {
	conn, files, err := r.files(ctx)
	if err != nil {
		return nil, nil, err
	}
	if conn.Windows() {
		name = valueobject.WindowsToSFTP(name)
	}
	if !path.IsAbs(name) {
		return nil, nil, fmt.Errorf("path %q must be absolute", name)
	}
	return openRegular(files, name)
}

// HostURI names a file on the target. Nothing resolves it: a file that
// reaches a model or the owner is copied to the owner's machine first.
func (r Remote) HostURI(name string) string {
	if r.Windows != nil && r.Windows() {
		name = valueobject.WindowsToSFTP(name)
	}
	return r.Scheme + "://" + r.Target + path.Clean("/"+name)
}

func (r Remote) files(ctx context.Context) (Connection, Files, error) {
	conn, err := r.Connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	files, err := conn.Files()
	return conn, files, err
}

// session is one folder's files. Neither SFTP nor Docker has a confined
// open, so every name is resolved on the machine and refused when it leads
// outside the folder.
type session struct {
	conn  Connection
	files Files
	dir   string
	real  string
	uri   string // the machine's part of a reference
}

// at answers the full path of name after checking that it, or its deepest
// existing parent, stays inside the folder once links are followed.
func (s *session) at(name string) (string, error) {
	clean := path.Clean(name)
	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") || strings.ContainsRune(name, 0) {
		return "", &fs.PathError{Op: "open", Path: name, Err: drepo.ErrPathEscapes}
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
		if _, inside := relative(s.real, real, s.conn.Windows()); !inside {
			return "", &fs.PathError{Op: "open", Path: name, Err: drepo.ErrPathEscapes}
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
func openRegular(files Files, full string) (io.ReadCloser, fs.FileInfo, error) {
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
func (s *session) create(name string, mode fs.FileMode, clamp bool) (io.WriteCloser, error) {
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
	return s.files.Create(full, mode, fresh || clamp)
}

func (s *session) WriteFile(name string, data []byte, perm fs.FileMode) error {
	f, err := s.create(name, perm, false)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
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
		if err := s.files.Mkdir(dir, perm); err != nil {
			if info, statErr := s.files.Stat(dir); statErr == nil && info.IsDir() {
				continue // made by someone else meanwhile
			}
			return err
		}
	}
	return nil
}

func (s *session) AttachmentURI(name string) string {
	return s.uri + path.Join(s.dir, name)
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

// paths is the remote machine's path language: POSIX with ~ as the
// account's home, or Windows drive paths when the target is Windows. The
// model and the owner always see the native spelling; the SFTP server's
// /C:/... form exists only inside this package.
type paths struct{ r Remote }

func (p paths) win() bool { return p.r.Windows != nil && p.r.Windows() }

func (p paths) Expand(ctx context.Context, name string) (string, error) {
	// The dialect decides the rules, so the connection is learned first —
	// for every path, not only the ~ ones.
	conn, err := p.r.Connect(ctx)
	if err != nil {
		return "", err
	}
	if conn.Windows() {
		out, err := patharg.ExpandWindows(valueobject.SFTPToWindows(conn.Home()), name)
		if err != nil {
			return "", err
		}
		if !valueobject.IsWindowsPath(out) && !valueobject.IsSFTPDrivePath(out) && !path.IsAbs(out) {
			// A relative name's separators are the session's, which are "/".
			out = strings.ReplaceAll(out, `\`, "/")
		}
		return out, nil
	}
	home := ""
	if strings.HasPrefix(name, "~") {
		home = conn.Home()
	}
	return patharg.ExpandPOSIX(home, name)
}

func (p paths) IsAbs(name string) bool {
	return path.IsAbs(name) || (p.win() && valueobject.IsWindowsPath(name))
}

func (p paths) Clean(name string) string {
	if !p.win() {
		return path.Clean(name)
	}
	switch {
	case valueobject.IsWindowsPath(name):
		return cleanWindowsPath(name)
	case valueobject.IsSFTPDrivePath(name):
		return cleanWindowsPath(valueobject.SFTPToWindows(path.Clean(name)))
	default:
		return path.Clean(strings.ReplaceAll(name, `\`, "/"))
	}
}

func (p paths) Join(elem ...string) string {
	if !p.win() {
		return path.Join(elem...)
	}
	// path.Join knows "/" only; a "..\x" element would stay literal.
	conv := make([]string, len(elem))
	for i, e := range elem {
		conv[i] = strings.ReplaceAll(e, `\`, "/")
	}
	joined := path.Join(conv...)
	if valueobject.IsWindowsPath(joined) || valueobject.IsSFTPDrivePath(joined) {
		return cleanWindowsPath(valueobject.SFTPToWindows(joined))
	}
	return joined
}

func (p paths) Dir(name string) string {
	if p.win() && (valueobject.IsWindowsPath(name) || valueobject.IsSFTPDrivePath(name)) {
		native := strings.ReplaceAll(valueobject.SFTPToWindows(name), "/", `\`)
		rest := strings.TrimLeft(native[2:], `\`)
		if i := strings.LastIndexByte(rest, '\\'); i >= 0 {
			return strings.ToUpper(native[:1]) + `:\` + rest[:i]
		}
		return strings.ToUpper(native[:1]) + `:\`
	}
	if p.win() {
		return path.Dir(strings.ReplaceAll(name, `\`, "/"))
	}
	return path.Dir(name)
}

func (p paths) Base(name string) string {
	if p.win() && (valueobject.IsWindowsPath(name) || valueobject.IsSFTPDrivePath(name)) {
		native := strings.ReplaceAll(valueobject.SFTPToWindows(name), "/", `\`)
		if i := strings.LastIndexByte(native, '\\'); i >= 0 {
			return native[i+1:]
		}
		return native
	}
	if p.win() {
		return path.Base(strings.ReplaceAll(name, `\`, "/"))
	}
	return path.Base(name)
}

func (p paths) ToSlash(name string) string {
	if p.win() {
		return strings.ReplaceAll(name, `\`, "/")
	}
	return name
}

// Rel answers target as seen from base, "/"-joined and — on Windows —
// compared without case, the way the filesystem reads it.
func (p paths) Rel(base, target string) (string, bool) {
	if !p.win() {
		return relative(base, target, false)
	}
	return relative(valueobject.WindowsToSFTP(base), valueobject.WindowsToSFTP(target), true)
}

func expandHome(name, home string) string {
	switch {
	case name == "" || name == "~":
		return home
	case strings.HasPrefix(name, "~/"):
		return path.Join(home, name[2:])
	}
	return name
}

// expandHomeWindows is expandHome for a Windows target: "~\x" counts as
// much as "~/x", and the answer stays in the SFTP server's spelling.
func expandHomeWindows(name, home string) string {
	switch {
	case name == "" || name == "~":
		return home
	case strings.HasPrefix(name, "~/") || strings.HasPrefix(name, `~\`):
		return path.Join(home, strings.ReplaceAll(name[2:], `\`, "/"))
	}
	return name
}

// remoteDir answers dir in the SFTP server's spelling: ~ becomes the
// account's home, and a native Windows path its /C:/... form.
func remoteDir(dir string, conn Connection) string {
	if conn.Windows() {
		return valueobject.WindowsToSFTP(expandHomeWindows(dir, conn.Home()))
	}
	return expandHome(dir, conn.Home())
}

// cleanWindowsPath is the canonical native spelling of a drive path:
// upper-case drive letter, backslashes, "." and ".." resolved.
func cleanWindowsPath(dir string) string {
	drive := strings.ToUpper(dir[:1]) + ":"
	rest := path.Clean("/" + strings.ReplaceAll(dir[3:], `\`, "/"))
	return drive + `\` + strings.ReplaceAll(strings.TrimPrefix(rest, "/"), "/", `\`)
}

// relative answers target as seen from base, and whether it is base or
// inside it. Both are absolute; fold compares without case, the way a
// Windows filesystem reads its paths.
func relative(base, target string, fold bool) (string, bool) {
	base, target = path.Clean(base), path.Clean(target)
	same := func(x, y string) bool {
		if fold {
			return strings.EqualFold(x, y)
		}
		return x == y
	}
	if same(target, base) {
		return ".", true
	}
	prefix := strings.TrimSuffix(base, "/") + "/"
	if len(target) > len(prefix) && same(target[:len(prefix)], prefix) {
		return target[len(prefix):], true
	}
	return "", false
}
