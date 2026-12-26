package repoworkspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/system/patharg"
)

func (Local) Paths() drepo.Paths { return paths{} }

// paths is this machine's path language.
type paths struct{}

func (paths) Expand(_ context.Context, name string) (string, error) { return patharg.Expand(name) }
func (paths) IsAbs(name string) bool                                { return filepath.IsAbs(name) }
func (paths) Clean(name string) string                              { return filepath.Clean(name) }
func (paths) Join(elem ...string) string                            { return filepath.Join(elem...) }
func (paths) Dir(name string) string                                { return filepath.Dir(name) }
func (paths) Base(name string) string                               { return filepath.Base(name) }
func (paths) ToSlash(name string) string                            { return filepath.ToSlash(name) }

func (paths) Rel(base, target string) (string, bool) {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// Scan reads each file in turn: on a local disk the caller's own match is
// as cheap as a literal check, so Literals are left alone.
func (l Local) Scan(ctx context.Context, dir string, req drepo.TextScan, visit func(name string, data []byte) error) error {
	s, err := l.Open(ctx, dir)
	if err != nil {
		return err
	}
	defer s.Close()
	for _, name := range req.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := visit(name, readText(s, name, req.MaxBytes)); errors.Is(err, fs.SkipAll) {
			return nil
		} else if err != nil {
			return err
		}
	}
	return nil
}

// readText answers a regular file's bytes, or nil for one that cannot be
// read or is larger than limit.
func readText(s drepo.WorkspaceSession, name string, limit int64) []byte {
	f, info, err := s.OpenRegular(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	if info.Size() > limit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil
	}
	return data
}
