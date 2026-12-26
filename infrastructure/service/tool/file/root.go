package toolfile

import (
	"context"
	"errors"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// checkDir validates the tool's configured sandbox directory at
// construction — the root itself opens per call.
func checkDir(store drepo.Workspace, root string) (string, error) {
	if store == nil {
		return "", errors.New("workspace repository is required")
	}
	return store.CheckRoot(root)
}

// callRoot opens the workspace session path lives in, and returns path
// relative to it (see placeOf). The session still confines symlinks and
// `..` to the folder it opened. The caller owns Close.
func callRoot(ctx context.Context, store drepo.Workspace, fallback, path string) (drepo.WorkspaceSession, string, error) {
	_, rel, s, err := placeOf(ctx, store, fallback, path)
	return s, rel, err
}

// placeOf opens the folder path lives in and answers that folder, path
// relative to it, and the open session. The path is expanded first, in the
// language of the machine the workspace is on (see drepo.Paths): file:
// URLs, a leading ~ and, on Windows, %VAR% become real paths before any
// folder decision. A relative path then resolves in the turn-scoped
// workspace dir (the ctx value the application sets), which wins over the
// tool's configured directory. An absolute path inside the workspace dir or
// one of the turn's extra folders (a project's others) resolves there; an
// absolute path anywhere else anchors at its own deepest existing folder —
// a plan under ~/.memory, a file in /tmp, or a file several missing levels
// deep, which write_file creates — so naming a path outside the thread's
// folders is a normal call, not a refusal.
func placeOf(ctx context.Context, store drepo.Workspace, fallback, name string) (dir, rel string, s drepo.WorkspaceSession, err error) {
	paths := store.Paths()
	name, err = paths.Expand(ctx, name)
	if err != nil {
		return "", "", nil, err
	}
	confined := service.ConfinedWorkspace(ctx)
	dir = service.WorkspaceDir(ctx)
	if dir == "" && !confined {
		dir = fallback
	}
	// Only a default folder can still be written as ~.
	if !paths.IsAbs(dir) {
		if dir, err = paths.Expand(ctx, dir); err != nil {
			return "", "", nil, err
		}
	}
	outside := errors.New("path is outside this room's workspace")
	if !paths.IsAbs(name) {
		if confined && dir == "" {
			return "", "", nil, outside
		}
		s, err = store.Open(ctx, dir)
		return dir, name, s, err
	}
	name = paths.Clean(name)
	for _, root := range append([]string{dir}, service.ExtraFolders(ctx)...) {
		if rel, ok := paths.Rel(root, name); ok {
			s, err = store.Open(ctx, root)
			return root, rel, s, err
		}
	}
	// A confined call never anchors outside the granted roots — the
	// deepest-existing-folder walk is the unscoped path's privilege.
	if confined {
		return "", "", nil, outside
	}
	s, rel, err = store.OpenAnchor(ctx, name)
	if err != nil {
		return "", "", nil, err
	}
	if dir = name; rel != "." {
		dir = paths.Clean(strings.TrimSuffix(name, rel))
	}
	return dir, rel, s, nil
}
