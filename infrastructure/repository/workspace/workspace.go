package repoworkspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/system/livedb"
)

type Local struct{}

func NewLocal() drepo.Workspace { return Local{} }

func (Local) CheckRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return "", err
	}
	return abs, root.Close()
}

func (Local) Open(ctx context.Context, dir string) (drepo.WorkspaceSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace %q: %w", dir, err)
	}
	return &session{root: root, dir: dir}, nil
}

// OpenAnchor anchors an absolute path at the deepest existing directory on
// it — the path itself when it is an existing directory, else its deepest
// existing parent — and returns the target's slash-separated path relative
// to that root. The opened os.Root still confines every later operation,
// but the root is the narrowest evidence-backed directory rather than the
// filesystem root.
func (l Local) OpenAnchor(ctx context.Context, path string) (drepo.WorkspaceSession, string, error) {
	if !filepath.IsAbs(path) {
		return nil, "", fmt.Errorf("path %q must be absolute", path)
	}
	clean := filepath.Clean(path)
	root := clean
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		root = filepath.Dir(root)
	}
	for {
		if st, err := os.Stat(root); err == nil && st.IsDir() {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			return nil, "", fmt.Errorf("no existing directory anchors %q", clean)
		}
		root = parent
	}
	sess, err := l.Open(ctx, root)
	if err != nil {
		return nil, "", err
	}
	rel, err := filepath.Rel(root, clean)
	if err != nil {
		_ = sess.Close()
		return nil, "", err
	}
	return sess, rel, nil
}

// OpenHost reads a regular file by absolute host path — the workspace
// os.Root never enters the picture, and the sha256 pin remains the only
// guarantee the caller gets about what send-time serves.
func (Local) OpenHost(ctx context.Context, path string) (io.ReadCloser, fs.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !filepath.IsAbs(path) {
		return nil, nil, fmt.Errorf("host path %q must be absolute", path)
	}
	if livedb.Holds(path) {
		return nil, nil, drepo.ErrLiveDatabase
	}
	// O_NONBLOCK like OpenRegular below: a blocking open on a FIFO or
	// device waits for a writer that may never come — the regular-file
	// check must run before the handle can park.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if err == nil {
			err = fmt.Errorf("path is not a regular file")
		}
		return nil, nil, err
	}
	return f, info, nil
}

func (Local) HostURI(path string) string { return "file://" + path }

type session struct {
	root *os.Root
	dir  string
}

// liveDBPath resolves name against the session directory for the livedb
// check — absolute, so a relative session dir still stats the same file.
func (s *session) liveDBPath(name string) string {
	p := filepath.Join(s.dir, name)
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func (s *session) Close() error { return s.root.Close() }

func (s *session) FS() fs.FS { return s.root.FS() }

// escapeErr translates os.Root's unexported escape refusal — its leaf
// error reads "path escapes from parent" — into the port's sentinel, so
// a caller can tell "a link leaves the folder" from every other failure.
func escapeErr(err error) error {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if e.Error() == "path escapes from parent" {
			return fmt.Errorf("%w: %w", drepo.ErrPathEscapes, err)
		}
	}
	return err
}

func (s *session) CreateFile(name string) (io.WriteCloser, error) {
	if livedb.Holds(s.liveDBPath(name)) {
		return nil, drepo.ErrLiveDatabase
	}
	// Create is OpenFile with mode 0666, i.e. whatever the umask lets
	// through. This path exports transcripts — pasted secrets travel
	// with them — so the file is owner-only regardless of the process
	// umask. Mode applies only when the name is created; truncating an
	// existing export leaves its old mode, so clamp the descriptor too.
	f, err := s.root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, escapeErr(err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (s *session) Stat(name string) (fs.FileInfo, error) {
	info, err := s.root.Stat(name)
	return info, escapeErr(err)
}

func (s *session) OpenRegular(name string) (io.ReadCloser, fs.FileInfo, error) {
	if livedb.Holds(s.liveDBPath(name)) {
		return nil, nil, drepo.ErrLiveDatabase
	}
	f, err := s.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, escapeErr(err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("path is not a regular file")
	}
	return f, info, nil
}

func (s *session) ReadFile(name string) ([]byte, error) {
	if livedb.Holds(s.liveDBPath(name)) {
		return nil, drepo.ErrLiveDatabase
	}
	data, err := s.root.ReadFile(name)
	return data, escapeErr(err)
}

func (s *session) WriteFile(name string, data []byte, perm fs.FileMode) error {
	if livedb.Holds(s.liveDBPath(name)) {
		return drepo.ErrLiveDatabase
	}
	// O_NONBLOCK like OpenRegular, plus the regular-file check on the
	// opened fd — a stat-then-open pair would leave a window for a FIFO
	// to be swapped in and park the writer (ENXIO beats that race).
	f, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NONBLOCK, perm)
	if err != nil {
		return escapeErr(err)
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if err == nil {
			err = fmt.Errorf("path is not a regular file")
		}
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

func (s *session) MkdirAll(name string, perm fs.FileMode) error {
	err := s.root.MkdirAll(name, perm)
	return escapeErr(err)
}

func (s *session) AttachmentURI(name string) string {
	return "file://" + filepath.Join(s.dir, name)
}
