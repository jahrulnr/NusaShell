package appconversation

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"regexp"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// lineSuffix is an editor position ("main.go:12" or "main.go:12:4") an
// agent appends to a path it links.
var lineSuffix = regexp.MustCompile(`(?::[0-9]+){1,2}$`)

// fragSuffix is a heading fragment ("guide.md#install") a document link
// carries. It is tried only after the path as written and the :line
// candidate, so a real "a#b.md" name still wins — and "a#b.md:12:4"
// resolves to "a#b.md", never to "a".
var fragSuffix = regexp.MustCompile(`#[^/\\]*$`)

// linkedBare lists the paths a missing linked path is retried as: the
// path minus an editor :line suffix, then minus a #fragment. Each strip
// applies to the previous answer, so ":12" inside a fragment tail still
// comes off first.
func linkedBare(path string) []string {
	var out []string
	for _, re := range []*regexp.Regexp{lineSuffix, fragSuffix} {
		if bare := re.ReplaceAllString(path, ""); bare != path {
			path = bare
			out = append(out, bare)
		}
	}
	return out
}

// LinkedPath is what a linked path resolves to for the owner's surfaces:
// a file the preview serves, or a folder inside the place's workspace
// roots the Files tab can list.
type LinkedPath struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

// OpenFile opens a local file a thread links to: an absolute path, or one
// relative to the place's primary folder. A path that is missing as
// written is retried without an editor :line suffix or a #fragment. The
// owner sees what the server can read — this serves the owner's own
// machine to them.
func (app *ConversationApp) OpenFile(ctx context.Context, p Place, path string) (io.ReadCloser, fs.FileInfo, string, error) {
	ws, roots, err := app.Roots(ctx, p)
	if err != nil {
		return nil, nil, "", err
	}
	path, err = linkedAbs(ctx, ws, roots, path)
	if err != nil {
		return nil, nil, "", err
	}
	rc, info, err := ws.OpenHost(ctx, path)
	if err != nil {
		for _, bare := range linkedBare(path) {
			path = bare
			rc, info, err = ws.OpenHost(ctx, path)
			if err == nil {
				break
			}
		}
	}
	if err != nil {
		if errors.Is(err, drepo.ErrLiveDatabase) {
			return nil, nil, "", apperror.NewCoded(409, "live_database_file", drepo.ErrLiveDatabase.Error(), err)
		}
		return nil, nil, "", apperror.New(404, "the file is missing, unreadable, or not a regular file", err)
	}
	return rc, info, path, nil
}

// AnchorFile opens path's deepest existing parent as a confined session
// and answers path relative to it — OpenFile's own resolution rules, so
// a document's reads, writes, and folder assets stay inside the file's
// directory on whatever machine the place runs.
func (app *ConversationApp) AnchorFile(ctx context.Context, p Place, path string) (drepo.WorkspaceSession, string, error) {
	ws, roots, err := app.Roots(ctx, p)
	if err != nil {
		return nil, "", err
	}
	abs, err := linkedAbs(ctx, ws, roots, path)
	if err != nil {
		return nil, "", err
	}
	return ws.OpenAnchor(ctx, abs)
}

// PlaceMachine is the environment target the place's files live on — ""
// for this computer — the machine a document capability records.
func (app *ConversationApp) PlaceMachine(ctx context.Context, p Place) (string, error) {
	deps := app.depsSnapshot()
	b, err := placeBinding(ctx, deps, p)
	if err != nil {
		return "", err
	}
	return b.targetID, nil
}

// ResolveLinkedPath answers what a linked path is without streaming it.
// The file case is OpenFile's own arbiter — the host open decides, so a
// path the preview serves resolves "file" and a live database keeps its
// 409. What the open refuses may still be a folder: one inside a
// workspace root, statted through that root's confined session so a
// symlink cannot lead the answer out of it, resolves "folder" with the
// canonical absolute path the Files tab lists. A folder outside every
// root is refused the same as a missing path — the Files tab's folders
// are the place's roots — and a folder on a remote place is refused
// outright: that tab lists this machine's disk only.
func (app *ConversationApp) ResolveLinkedPath(ctx context.Context, p Place, path string) (LinkedPath, error) {
	deps := app.depsSnapshot()
	b, err := placeBinding(ctx, deps, p)
	if err != nil {
		return LinkedPath{}, err
	}
	ws, roots, _, err := placeRoots(ctx, deps, p, b)
	if err != nil {
		return LinkedPath{}, err
	}
	remote := b.environment != enum.EnvironmentLocal
	abs, err := linkedAbs(ctx, ws, roots, path)
	if err != nil {
		return LinkedPath{}, err
	}
	lp, err := linkedKind(ctx, ws, roots, remote, abs)
	if err != nil && apperror.As(err).StatusCode() == apperror.StatusNotFound {
		for _, bare := range linkedBare(abs) {
			lp, err = linkedKind(ctx, ws, roots, remote, bare)
			if err == nil || apperror.As(err).StatusCode() != apperror.StatusNotFound {
				break
			}
		}
	}
	return lp, err
}

// LinkFrom answers the absolute path a link written in document `from`
// names: `path` expanded on the place's machine, an absolute one returned
// cleaned, a relative one joined under the document's own folder — parent
// folders included — instead of the place's primary folder. `from` itself
// resolves the way any linked path does, so a relative document name lands
// on the primary root and a file: URL names its file. There is no
// existence check and no confinement: OpenFile and ResolveLinkedPath keep
// their own rules on the answer.
func (app *ConversationApp) LinkFrom(ctx context.Context, p Place, from, path string) (string, error) {
	ws, roots, err := app.Roots(ctx, p)
	if err != nil {
		return "", err
	}
	paths := ws.Paths()
	expanded, err := paths.Expand(ctx, path)
	if err != nil {
		return "", apperror.New(400, "the path cannot be read", err)
	}
	if expanded == "" {
		return "", apperror.New(400, "a file path is required", nil)
	}
	if paths.IsAbs(expanded) {
		return paths.Clean(expanded), nil
	}
	fromAbs, err := linkedAbs(ctx, ws, roots, from)
	if err != nil {
		return "", err
	}
	return paths.Clean(paths.Join(paths.Dir(fromAbs), expanded)), nil
}

// linkedAbs resolves a linked path to the absolute cleaned path OpenFile
// and ResolveLinkedPath both work on: the place's expansion, the primary
// root for a relative name.
func linkedAbs(ctx context.Context, ws drepo.Workspace, roots []string, path string) (string, error) {
	paths := ws.Paths()
	expanded, err := paths.Expand(ctx, path)
	if err != nil {
		return "", apperror.New(400, "the path cannot be read", err)
	}
	if expanded == "" {
		return "", apperror.New(400, "a file path is required", nil)
	}
	if !paths.IsAbs(expanded) {
		if len(roots) == 0 {
			return "", apperror.New(400, "a relative path needs a workspace", nil)
		}
		expanded = paths.Join(roots[0], expanded)
	}
	return paths.Clean(expanded), nil
}

// linkedKind classifies one absolute path for a link. The host open is
// the file arbiter — it serves what OpenFile would and names the live
// database — and only its refusal reaches the folder question. A
// directory answers "folder" only from inside a root's confined session
// on a place whose files are this machine's; every other directory —
// outside the roots, behind a symlink that leaves them, or on a remote
// machine — is the refusal the Files tab cannot list.
func linkedKind(ctx context.Context, ws drepo.Workspace, roots []string, remote bool, abs string) (LinkedPath, error) {
	if rc, _, err := ws.OpenHost(ctx, abs); err == nil {
		_ = rc.Close()
		return LinkedPath{Kind: "file", Path: abs}, nil
	} else if errors.Is(err, drepo.ErrLiveDatabase) {
		return LinkedPath{}, apperror.NewCoded(409, "live_database_file", drepo.ErrLiveDatabase.Error(), err)
	}
	isDir, inside := linkedDir(ctx, ws, roots, abs)
	switch {
	case remote && isDir:
		return LinkedPath{}, apperror.New(400, "The Files tab is not available on a remote thread.", nil)
	case isDir && inside:
		return LinkedPath{Kind: "folder", Path: abs}, nil
	default:
		return LinkedPath{}, apperror.New(404, "The linked path is missing, unreadable, or outside the workspace folders.", nil)
	}
}

// linkedDir stats abs as a directory candidate. inside reports whether
// abs sits under one of the place's roots — only there may a directory
// answer "folder", because the Files tab's folders are the place's
// roots. A path under a root is statted through the root's confined
// session, so a symlink leading out answers missing like one that is not
// there; a path under none is statted through the deepest existing
// anchor only to learn it is a directory at all — it is never accepted.
func linkedDir(ctx context.Context, ws drepo.Workspace, roots []string, abs string) (isDir, inside bool) {
	paths := ws.Paths()
	for _, root := range roots {
		rel, ok := paths.Rel(root, abs)
		if !ok {
			continue
		}
		sess, err := ws.Open(ctx, root)
		if err != nil {
			continue
		}
		if rel == "." {
			_ = sess.Close()
			return true, true
		}
		info, serr := sess.Stat(rel)
		_ = sess.Close()
		if serr != nil {
			return false, true
		}
		return info.IsDir(), true
	}
	sess, rel, err := ws.OpenAnchor(ctx, abs)
	if err != nil {
		return false, false
	}
	defer sess.Close()
	if rel == "." {
		return true, false
	}
	info, err := sess.Stat(rel)
	if err != nil {
		return false, false
	}
	return info.IsDir(), false
}
