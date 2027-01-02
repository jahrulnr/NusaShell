package reporemoteworkspace

import (
	"context"
	"errors"
	"io"
	"io/fs"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// WithOwnerFiles answers remote with a few folders of the owner's machine
// readable at their own paths: what the server itself hands a thread by
// path — the owner's uploads, a long command's full output — is stored
// there and exists nowhere on the target.
func WithOwnerFiles(remote, local drepo.Workspace, folders ...string) drepo.Workspace {
	return overlay{Workspace: remote, local: local, folders: folders}
}

type overlay struct {
	drepo.Workspace // the target
	local           drepo.Workspace
	folders         []string
}

func (o overlay) owned(name string) bool {
	paths := o.local.Paths()
	if !paths.IsAbs(name) {
		return false
	}
	for _, folder := range o.folders {
		if _, inside := paths.Rel(folder, paths.Clean(name)); inside {
			return true
		}
	}
	return false
}

func (o overlay) on(name string) drepo.Workspace {
	if o.owned(name) {
		return o.local
	}
	return o.Workspace
}

func (o overlay) Paths() drepo.Paths { return overlayPaths{o.Workspace.Paths(), o} }

func (o overlay) CheckRoot(dir string) (string, error) { return o.on(dir).CheckRoot(dir) }

func (o overlay) Open(ctx context.Context, dir string) (drepo.WorkspaceSession, error) {
	s, err := o.on(dir).Open(ctx, dir)
	if err == nil && o.owned(dir) {
		s = readOnly{s}
	}
	return s, err
}

func (o overlay) OpenAnchor(ctx context.Context, name string) (drepo.WorkspaceSession, string, error) {
	s, rel, err := o.on(name).OpenAnchor(ctx, name)
	if err == nil && o.owned(name) {
		s = readOnly{s}
	}
	return s, rel, err
}

func (o overlay) OpenHost(ctx context.Context, name string) (io.ReadCloser, fs.FileInfo, error) {
	return o.on(name).OpenHost(ctx, name)
}

func (o overlay) HostURI(name string) string { return o.on(name).HostURI(name) }

func (o overlay) Entries(ctx context.Context, dir string, visit func(rel string, isDir bool) error) error {
	return o.on(dir).Entries(ctx, dir, visit)
}

func (o overlay) Scan(ctx context.Context, dir string, req drepo.TextScan, visit func(name string, data []byte) error) error {
	return o.on(dir).Scan(ctx, dir, req, visit)
}

// readOnly keeps a thread on another machine from writing on the owner's.
type readOnly struct{ drepo.WorkspaceSession }

var errOwnerFiles = errors.New("this folder belongs to NusaShell on the owner's machine and is read-only here")

func (readOnly) CreateFile(string) (io.WriteCloser, error)   { return nil, errOwnerFiles }
func (readOnly) WriteFile(string, []byte, fs.FileMode) error { return errOwnerFiles }
func (readOnly) MkdirAll(string, fs.FileMode) error          { return errOwnerFiles }

// overlayPaths reads an owner-side path by the owner's machine's rules:
// a Windows path stays one while the target speaks POSIX.
type overlayPaths struct {
	drepo.Paths
	o overlay
}

func (p overlayPaths) on(name string) drepo.Paths {
	if p.o.owned(name) {
		return p.o.local.Paths()
	}
	return p.Paths
}

func (p overlayPaths) Expand(ctx context.Context, name string) (string, error) {
	return p.on(name).Expand(ctx, name)
}
func (p overlayPaths) IsAbs(name string) bool     { return p.on(name).IsAbs(name) }
func (p overlayPaths) Clean(name string) string   { return p.on(name).Clean(name) }
func (p overlayPaths) Dir(name string) string     { return p.on(name).Dir(name) }
func (p overlayPaths) Base(name string) string    { return p.on(name).Base(name) }
func (p overlayPaths) ToSlash(name string) string { return p.on(name).ToSlash(name) }
func (p overlayPaths) Join(elem ...string) string {
	if len(elem) == 0 {
		return ""
	}
	return p.on(elem[0]).Join(elem...)
}

func (p overlayPaths) Rel(base, target string) (string, bool) {
	if p.o.owned(base) != p.o.owned(target) {
		return "", false
	}
	return p.on(base).Rel(base, target)
}
