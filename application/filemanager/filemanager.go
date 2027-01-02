// Package filemanager owns the Files pane's file actions: listing,
// creating, renaming, copying, moving, trashing, deleting, uploading,
// and the bounded text read/write. Every rule the contract names —
// protected paths, name collisions, keep-both naming, self-nesting,
// cross-device moves, stop-at-first-failure, the digest check — lives
// here; the HTTP boundary only parses and renders.
package filemanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	// maxPaths is the contract's per-request entry cap.
	maxPaths = 1000
	// uploadMaxBytes caps an uploaded body — 4 GiB.
	uploadMaxBytes = 4 << 30
	// fileNameMax mirrors the name rule's byte cap for keep-both naming.
	fileNameMax = 255
)

// EntryKind is FileEntry.kind's closed set.
type EntryKind string

const (
	KindFolder EntryKind = "folder"
	KindFile   EntryKind = "file"
)

// Entry is one FileEntry.
type Entry struct {
	Name       string
	Path       string
	Kind       EntryKind
	Size       *int64
	ModifiedAt *time.Time
	Hidden     bool
}

// Listing is one FileListing page. Parent is empty at a file system
// root, matching browse.
type Listing struct {
	Path    string
	Parent  string
	Entries []Entry
	Total   int
	Offset  int
	Limit   int
	HasMore bool
}

// Failure is FileResult.failed — the entry that stopped the batch.
type Failure struct {
	Path   string
	Code   string
	Detail string
}

// Result is a FileResult: what was done, and the first failure if one
// stopped the rest.
type Result struct {
	Done   []Entry
	Failed *Failure
}

// CodeWorkspaceCodec owns the on-disk workspace format; the application keeps
// stat, digest, and write sequencing.
type CodeWorkspaceCodec interface {
	Parse(text, workspacePath string) (valueobject.CodeWorkspace, []valueobject.WorkspaceFolder, error)
	Serialize(existingText *string, targetPath string, folders []string, project valueobject.WorkspaceProject) ([]byte, error)
}

// TextFile is the /fs/text body — the text and the digest a save names.
type TextFile struct {
	Path   string
	Text   string
	Digest string
}

// App is the file-actions use case. protected lists the folders no
// action may touch — home, the data dir, the config dir — and goos picks
// the name rule and case folding; the app never reads config itself.
type App struct {
	fm        drepo.FileManager
	protected []protectedRoot
	caseFold  bool
	goos      string
	codec     CodeWorkspaceCodec
	paths     paths
}

// paths is the path language of the machine the files are on.
type paths struct {
	Join             func(elem ...string) string
	Dir, Base, Clean func(name string) string
	IsAbs            func(name string) bool
}

var (
	hostPaths  = paths{Join: filepath.Join, Dir: filepath.Dir, Base: filepath.Base, Clean: filepath.Clean, IsAbs: filepath.IsAbs}
	posixPaths = paths{Join: path.Join, Dir: path.Dir, Base: path.Base, Clean: path.Clean, IsAbs: path.IsAbs}
)

// sep is the separator Clean leaves in a path.
func (a *App) sep() string { return a.paths.Clean("/") }

// protectedRoot keeps every spelling a protected path answers to — the
// cleaned input and the resolved one.
type protectedRoot struct{ forms []string }

// New wires the use case. protected paths are resolved once here so a
// link in one cannot smuggle an action past the check later.
func New(fm drepo.FileManager, protected []string, goos string, codec CodeWorkspaceCodec) *App {
	return build(hostPaths, fm, protected, goos, codec)
}

// NewContainer wires the use case over the files of a Linux container.
func NewContainer(fm drepo.FileManager, protected []string, codec CodeWorkspaceCodec) *App {
	return build(posixPaths, fm, protected, "linux", codec)
}

func build(language paths, fm drepo.FileManager, protected []string, goos string, codec CodeWorkspaceCodec) *App {
	a := &App{fm: fm, goos: goos, caseFold: goos == "windows" || goos == "darwin", codec: codec, paths: language}
	for _, p := range protected {
		forms := []string{a.paths.Clean(p)}
		if r, err := fm.Resolve(p); err == nil {
			forms = append(forms, r)
		}
		a.protected = append(a.protected, protectedRoot{forms: forms})
	}
	return a
}

// List answers one page of a directory: names filtered before any stat,
// folders first then case-insensitive name with the exact name as tie
// break, and only the page's entries pay for a stat.
func (a *App) List(ctx context.Context, path, q string, hidden bool, offset, limit int) (Listing, error) {
	dir, err := a.abs(path)
	if err != nil {
		return Listing{}, err
	}
	if _, err := a.requireDir(dir); err != nil {
		return Listing{}, err
	}
	ents, err := a.fm.ReadDir(dir)
	if err != nil {
		return Listing{}, a.ioErr(err, dir, "read")
	}

	type item struct {
		name  string
		path  string
		isDir bool
		info  fs.FileInfo // set when classification already statted
	}
	var items []item
	for _, e := range ents {
		if err := ctx.Err(); err != nil {
			return Listing{}, interrupted(err)
		}
		name := e.Name()
		if !hidden && strings.HasPrefix(name, ".") {
			continue
		}
		if !matchQuery(name, q) {
			continue
		}
		kind, info, ok := a.classify(dir, e)
		if !ok {
			continue
		}
		items = append(items, item{name: name, path: a.paths.Join(dir, name), isDir: kind == KindFolder, info: info})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].isDir != items[j].isDir {
			return items[i].isDir
		}
		li, lj := strings.ToLower(items[i].name), strings.ToLower(items[j].name)
		if li != lj {
			return li < lj
		}
		return items[i].name < items[j].name
	})

	total := len(items)
	start := min(offset, total)
	end := min(offset+limit, total)
	entries := make([]Entry, 0, end-start)
	for _, it := range items[start:end] {
		entries = append(entries, a.pageEntry(it.path, it.name, it.isDir, it.info))
	}

	l := Listing{Path: dir, Entries: entries, Total: total, Offset: offset, Limit: limit}
	l.HasMore = offset+limit < total
	if !isFSRoot(dir) {
		l.Parent = a.paths.Dir(dir)
	}
	return l, nil
}

// classify decides an entry's kind without a stat where the dirent's
// type bits already answer — links are followed, and a type the
// filesystem could not report (^FileMode(0)) falls back to Stat.
func (a *App) classify(dir string, e fs.DirEntry) (EntryKind, fs.FileInfo, bool) {
	p := a.paths.Join(dir, e.Name())
	typ := e.Type()
	// Another machine's listing already brought each entry's stat.
	known, _ := e.(fs.FileInfo)
	if typ == ^fs.FileMode(0) {
		info, err := a.fm.Stat(p)
		if err != nil {
			return "", nil, false
		}
		k := kindOf(info)
		return k, info, k != ""
	}
	switch {
	case typ&fs.ModeSymlink != 0:
		info, err := a.fm.Stat(p)
		if err != nil {
			return "", nil, false
		}
		k := kindOf(info)
		return k, info, k != ""
	case typ.IsDir():
		return KindFolder, known, true
	case typ.IsRegular():
		return KindFile, known, true
	default:
		return "", nil, false
	}
}

// kindOf maps a followed stat to the entry kind — only folders and
// regular files list.
func kindOf(info fs.FileInfo) EntryKind {
	switch {
	case info.IsDir():
		return KindFolder
	case info.Mode().IsRegular():
		return KindFile
	default:
		return ""
	}
}

// pageEntry renders one listed entry; info is the classification stat
// when one was paid for, otherwise the page pays one stat for size and
// modifiedAt.
func (a *App) pageEntry(path, name string, isDir bool, info fs.FileInfo) Entry {
	if info == nil {
		info, _ = a.fm.Stat(path)
	}
	e := Entry{Name: name, Path: path, Hidden: strings.HasPrefix(name, ".")}
	if isDir {
		e.Kind = KindFolder
	} else {
		e.Kind = KindFile
	}
	if info != nil {
		mt := info.ModTime()
		e.ModifiedAt = &mt
		if !isDir {
			sz := info.Size()
			e.Size = &sz
		}
	}
	return e
}

// Create makes an empty folder or file under dir.
func (a *App) Create(ctx context.Context, dir, name, kind string) (Entry, error) {
	d, err := a.abs(dir)
	if err != nil {
		return Entry{}, err
	}
	if _, err := a.requireDir(d); err != nil {
		return Entry{}, err
	}
	fn, err := valueobject.NewFileName(name, a.goos)
	if err != nil {
		return Entry{}, invalidName(name, err)
	}
	var want EntryKind
	switch kind {
	case string(KindFolder):
		want = KindFolder
	case string(KindFile):
		want = KindFile
	default:
		return Entry{}, invalidArg("kind must be folder or file")
	}
	target := a.paths.Join(d, fn.String())
	if _, err := a.fm.Lstat(target); err == nil {
		return Entry{}, nameExists(target)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Entry{}, a.ioErr(err, target, "read")
	}

	var cerr error
	if want == KindFolder {
		cerr = a.fm.MakeDir(target)
	} else {
		cerr = a.fm.CreateFile(target)
	}
	if cerr != nil {
		if errors.Is(cerr, fs.ErrExist) {
			return Entry{}, nameExists(target)
		}
		return Entry{}, a.ioErr(cerr, target, "write")
	}
	return a.entryOf(target), nil
}

// Rename moves path to a new name in the same folder. A case-only
// rename on a case-folding file system is allowed — it is the same
// file — and everything else must find the name free.
func (a *App) Rename(ctx context.Context, path, name string) (Entry, error) {
	p, err := a.abs(path)
	if err != nil {
		return Entry{}, err
	}
	if _, err := a.fm.Lstat(p); err != nil {
		return Entry{}, a.ioErr(err, p, "read")
	}
	if a.protectedPath(p) {
		return Entry{}, protectedPathErr(p)
	}
	fn, err := valueobject.NewFileName(name, a.goos)
	if err != nil {
		return Entry{}, invalidName(name, err)
	}
	target := a.paths.Join(a.paths.Dir(p), fn.String())
	if a.protectedPath(target) {
		return Entry{}, protectedPathErr(target)
	}
	if target == p {
		return a.entryOf(p), nil
	}

	_, err = a.fm.Lstat(target)
	switch {
	case err == nil:
		// The name answers to something already. Only a case-variant
		// of the same directory entry may replace: Lstat on both sides
		// proves one inode without following a link — a link renamed
		// onto its target's name is a taken name, not a same file —
		// and the names must differ by case alone.
		same, serr := sameFile(a.fm, p, target)
		if serr == nil && same &&
			strings.EqualFold(a.paths.Base(p), a.paths.Base(target)) {
			if rerr := a.fm.Rename(p, target); rerr != nil {
				return Entry{}, a.renameErr(rerr, target)
			}
			return a.entryOf(target), nil
		}
		return Entry{}, nameExists(target)
	case !errors.Is(err, fs.ErrNotExist):
		return Entry{}, a.ioErr(err, target, "read")
	}

	if rerr := a.fm.RenameNoReplace(p, target); rerr != nil {
		return Entry{}, a.renameErr(rerr, target)
	}
	return a.entryOf(target), nil
}

// Transfer copies or moves paths into dir, entries handled deepest
// first so an overlapping pair cannot strand a child, stopping at the
// first failure. onConflict picks what a taken name means: fail answers
// 409 before anything is done, replace overwrites files only, keep_both
// numbers the name.
func (a *App) Transfer(ctx context.Context, action string, paths []string, dir, onConflict string) (Result, error) {
	var act transferAction
	switch action {
	case "copy":
		act = actionCopy
	case "move":
		act = actionMove
	default:
		return Result{}, invalidArg("action must be copy or move")
	}
	conflict, err := parseConflict(onConflict)
	if err != nil {
		return Result{}, err
	}
	if len(paths) == 0 || len(paths) > maxPaths {
		return Result{}, invalidArg("paths must hold 1 to 1000 entries")
	}
	d, err := a.abs(dir)
	if err != nil {
		return Result{}, err
	}
	if _, err := a.requireDir(d); err != nil {
		return Result{}, err
	}

	// Dedupe cleaned paths — the same entry twice in one request is
	// one entry.
	seen := map[string]bool{}
	srcs := make([]srcRef, 0, len(paths))
	for _, raw := range paths {
		p, err := a.abs(raw)
		if err != nil {
			return Result{}, err
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		// A filesystem or drive root is never a transfer source —
		// copying it is as impossible as moving it. Protection
		// itself only guards rename, move, and delete: copying a
		// protected folder elsewhere is allowed.
		if isFSRoot(p) {
			return Result{}, protectedPathErr(p)
		}
		if act == actionMove && a.protectedPath(p) {
			return Result{}, protectedPathErr(p)
		}
		s := srcRef{path: p}
		if l, lerr := a.fm.Lstat(p); lerr == nil {
			s.linfo = l
		}
		if r, rerr := a.fm.Resolve(p); rerr == nil {
			s.resolved = r
		} else {
			s.resolved = a.paths.Clean(p)
		}
		srcs = append(srcs, s)
	}

	// Self-nesting: a real folder cannot land inside itself or a
	// descendant — checked on resolved paths so a link in dir cannot
	// smuggle it past.
	dirResolved, err := a.fm.Resolve(d)
	if err != nil {
		dirResolved = a.paths.Clean(d)
	}
	for _, s := range srcs {
		if s.linfo == nil || !s.linfo.IsDir() {
			continue
		}
		if a.pathWithin(s.resolved, dirResolved) {
			return Result{}, invalidArg("a folder cannot go into itself: " + s.path)
		}
	}

	// Each source's first-choice target and whether it is the source
	// itself — copy-into-own-folder always keeps both, move-into-own-
	// folder is a no-op that still reports done. Self is the same
	// directory ENTRY: the parent is resolved but the final link is
	// never followed, so a link moved beside its target is a real
	// move, not a no-op.
	for i := range srcs {
		s := &srcs[i]
		dst0 := a.paths.Join(d, a.paths.Base(s.path))
		s.dst0 = dst0
		if s.linfo == nil {
			continue
		}
		parent, err := a.fm.Resolve(a.paths.Dir(s.path))
		if err != nil {
			parent = a.paths.Dir(s.path)
		}
		s.self = a.fold(a.paths.Join(parent, a.paths.Base(s.path))) ==
			a.fold(a.paths.Join(dirResolved, a.paths.Base(s.path)))
	}

	if err := a.precheck(act, conflict, d, srcs); err != nil {
		return Result{}, err
	}

	// Deepest first: a folder and something inside it both make it —
	// the inner entry lands before its parent moves or copies away.
	ordered := slices.Clone(srcs)
	sort.SliceStable(ordered, func(i, j int) bool {
		return strings.Count(ordered[i].path, a.sep()) >
			strings.Count(ordered[j].path, a.sep())
	})

	res := Result{Done: []Entry{}}
	claimed := map[string]bool{}
	for _, s := range ordered {
		if err := ctx.Err(); err != nil {
			return res, interrupted(err)
		}
		dup := claimed[s.dst0]
		claimed[s.dst0] = true
		if act == actionMove && s.self {
			res.Done = append(res.Done, a.entryOf(s.path))
			continue
		}
		eff := conflict
		if act == actionCopy && s.self {
			eff = conflictKeepBoth
		}
		// Under replace a second source with the same first-choice
		// name keeps both — it must not overwrite the first.
		if eff == conflictReplace && dup {
			eff = conflictKeepBoth
		}
		done, err := a.transferOne(ctx, act, s, d, eff)
		if err != nil {
			res.Failed = &Failure{Path: s.path, Code: failureCode(err), Detail: failureDetail(act.String(), s.path, err)}
			return res, nil
		}
		// The name actually landed is claimed too — a keep-both result
		// like "f (2).txt" must not be renamed over by a later source
		// whose own first choice is that name.
		claimed[done.Path] = true
		res.Done = append(res.Done, done)
	}
	return res, nil
}

// precheck runs every check that must answer before the first byte
// moves: fail-mode name collisions across the request and against the
// disk, and replace-mode folder conflicts.
func (a *App) precheck(act transferAction, conflict conflictMode, dir string, srcs []srcRef) error {
	if conflict == conflictReplace {
		var folders []string
		for _, s := range srcs {
			if s.self {
				continue
			}
			// A link that points at a folder lists as a folder, so it
			// counts on either side of the conflict.
			sIsDir := false
			if si, serr := a.fm.Stat(s.path); serr == nil {
				sIsDir = si.IsDir()
			}
			li, err := a.fm.Stat(s.dst0)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					return a.ioErr(err, s.dst0, "read")
				}
				continue
			}
			if sIsDir || li.IsDir() {
				folders = append(folders, s.dst0)
			}
		}
		if len(folders) > 0 {
			return folderConflict(folders)
		}
		return nil
	}
	if conflict != conflictFail {
		return nil
	}

	// fail: every planned name must be free — on disk and inside the
	// request itself.
	planned := map[string]bool{}
	var taken []string
	for _, s := range srcs {
		if s.self && act == actionMove {
			continue
		}
		name := a.paths.Base(s.path)
		if s.self {
			// The forced keep-both name is the first free "(n)".
			name = a.keepBothName(dir, name, s.linfo.IsDir())
		}
		dst := a.paths.Join(dir, name)
		if planned[dst] {
			taken = append(taken, name)
			continue
		}
		planned[dst] = true
		if _, err := a.fm.Lstat(dst); err == nil {
			taken = append(taken, name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return a.ioErr(err, dst, "read")
		}
	}
	if len(taken) > 0 {
		return nameExistsList(taken)
	}
	return nil
}

// transferOne lands one source under dir and renders its done entry.
func (a *App) transferOne(ctx context.Context, act transferAction, s srcRef, dir string, conflict conflictMode) (Entry, error) {
	srcIsDir := s.linfo != nil && s.linfo.IsDir()
	var dst string
	// commitReplace is the rename mode for the final commit — true
	// only when dst is the first-choice name under replace; a name the
	// guard picked commits no-replace so a file appearing meanwhile
	// cannot be clobbered.
	commitReplace := false
	switch conflict {
	case conflictFail:
		dst = s.dst0
		if _, err := a.fm.Lstat(dst); err == nil {
			return Entry{}, fs.ErrExist
		} else if !errors.Is(err, fs.ErrNotExist) {
			return Entry{}, err
		}
	case conflictKeepBoth:
		dst = a.paths.Join(dir, a.freeName(dir, a.paths.Base(s.path), srcIsDir))
	default: // replace
		dst = s.dst0
		commitReplace = true
		// Source and target the same file by Stat — a link to it, a
		// hard link — must keep both, never rename over it: a moved
		// link would destroy its target, a copied one would land a
		// self-pointing link in its place.
		if _, err := a.fm.Lstat(dst); err == nil {
			if same, serr := sameFileStat(a.fm, s.path, dst); serr == nil && same {
				dst = a.paths.Join(dir, a.freeName(dir, a.paths.Base(s.path), srcIsDir))
				commitReplace = false
			}
		}
	}

	if act == actionCopy {
		if err := a.fm.CopyTree(ctx, s.path, dst, commitReplace, false); err != nil {
			return Entry{}, err
		}
		return a.entryOf(dst), nil
	}

	// move: same filesystem is a rename; a cross-device refusal falls
	// back to copy-then-remove.
	var rerr error
	if commitReplace {
		rerr = a.fm.Rename(s.path, dst)
	} else {
		rerr = a.fm.RenameNoReplace(s.path, dst)
	}
	if errors.Is(rerr, drepo.ErrCrossDevice) {
		if err := a.moveAcross(ctx, s.path, dst, commitReplace); err != nil {
			return Entry{}, err
		}
		return a.entryOf(dst), nil
	}
	if rerr != nil {
		return Entry{}, rerr
	}
	return a.entryOf(dst), nil
}

// moveAcross is the cross-device move: copy onto the target, rename
// into place, then remove the source. A source that refuses to go away
// reports a failure whose detail says the copy exists — the copy is
// never deleted for it. The copy is durable — fsynced — before the
// source is removed.
func (a *App) moveAcross(ctx context.Context, src, dst string, replace bool) error {
	if err := a.fm.CopyTree(ctx, src, dst, replace, true); err != nil {
		return err
	}
	if err := a.fm.RemoveAll(src); err != nil {
		return errors.Join(err, errSourceKept)
	}
	return nil
}

// errSourceKept marks "the copy exists but the source would not go" —
// failureDetail words it for the owner.
var errSourceKept = errors.New("source kept")

// entryOf renders the FileEntry for a path — kind follows links like
// the listing does, and a path whose target is gone (a relative link
// left dangling by a move) still answers from its Lstat.
func (a *App) entryOf(path string) Entry {
	base := a.paths.Base(path)
	e := Entry{Name: base, Path: path, Hidden: strings.HasPrefix(base, ".")}
	info, err := a.fm.Stat(path)
	if err != nil {
		if l, lerr := a.fm.Lstat(path); lerr == nil && l.IsDir() {
			e.Kind = KindFolder
		} else {
			e.Kind = KindFile
		}
		return e
	}
	if info.IsDir() {
		e.Kind = KindFolder
	} else {
		e.Kind = KindFile
	}
	mt := info.ModTime()
	e.ModifiedAt = &mt
	if e.Kind == KindFile {
		sz := info.Size()
		e.Size = &sz
	}
	return e
}

// Delete trashes paths — or removes them for good with permanent —
// stopping at the first failure. done lists what was actually removed.
func (a *App) Delete(ctx context.Context, paths []string, permanent bool) (Result, error) {
	if len(paths) == 0 || len(paths) > maxPaths {
		return Result{}, invalidArg("paths must hold 1 to 1000 entries")
	}
	seen := map[string]bool{}
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		p, err := a.abs(raw)
		if err != nil {
			return Result{}, err
		}
		if a.protectedPath(p) {
			return Result{}, protectedPathErr(p)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}

	// Deepest first, same overlap rule as transfer: a folder and
	// something inside it both make it.
	ordered := slices.Clone(cleaned)
	sort.SliceStable(ordered, func(i, j int) bool {
		return strings.Count(ordered[i], a.sep()) >
			strings.Count(ordered[j], a.sep())
	})

	res := Result{Done: []Entry{}}
	for _, p := range ordered {
		if err := ctx.Err(); err != nil {
			return res, interrupted(err)
		}
		if _, err := a.fm.Lstat(p); err != nil {
			res.Failed = &Failure{Path: p, Code: failureCode(err), Detail: failureDetail("delete", p, err)}
			return res, nil
		}
		entry := a.entryOf(p)
		var derr error
		if permanent {
			derr = a.fm.RemoveAll(p)
		} else {
			derr = a.fm.Trash(p)
		}
		if derr != nil {
			res.Failed = &Failure{Path: p, Code: failureCode(derr), Detail: failureDetail("delete", p, derr)}
			return res, nil
		}
		res.Done = append(res.Done, entry)
	}
	return res, nil
}

// Upload streams body to name under dir through the conflict rule —
// the name collision is answered before a byte of the body is read.
func (a *App) Upload(ctx context.Context, dir, name, onConflict string, body io.Reader) (Entry, error) {
	d, err := a.abs(dir)
	if err != nil {
		return Entry{}, err
	}
	if _, err := a.requireDir(d); err != nil {
		return Entry{}, err
	}
	fn, err := valueobject.NewFileName(name, a.goos)
	if err != nil {
		return Entry{}, invalidName(name, err)
	}
	conflict, err := parseConflict(onConflict)
	if err != nil {
		return Entry{}, err
	}

	dst := a.paths.Join(d, fn.String())
	switch conflict {
	case conflictFail:
		if _, err := a.fm.Lstat(dst); err == nil {
			return Entry{}, nameExists(dst)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return Entry{}, a.ioErr(err, dst, "read")
		}
	case conflictKeepBoth:
		dst = a.paths.Join(d, a.freeName(d, fn.String(), false))
	case conflictReplace:
		// Stat follows links — a link to a folder is a folder here.
		if li, err := a.fm.Stat(dst); err == nil {
			if li.IsDir() {
				return Entry{}, folderConflict([]string{dst})
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return Entry{}, a.ioErr(err, dst, "read")
		}
	}

	if err := a.fm.WriteStream(ctx, dst, body, uploadMaxBytes, conflict == conflictReplace); err != nil {
		return Entry{}, a.uploadErr(err, dst)
	}
	return a.entryOf(dst), nil
}

// ReadText returns a text file's bytes as a string plus the digest a
// save will name. Only regular files up to 1 MiB of valid UTF-8 without
// NUL answer; a folder is an invalid argument and anything else not
// text.
func (a *App) ReadText(ctx context.Context, path string) (TextFile, error) {
	p, err := a.abs(path)
	if err != nil {
		return TextFile{}, err
	}
	info, err := a.fm.Stat(p)
	if err != nil {
		return TextFile{}, a.ioErr(err, p, "read")
	}
	if info.IsDir() {
		return TextFile{}, invalidArg(p + " is a folder, not a text file")
	}
	if !info.Mode().IsRegular() {
		return TextFile{}, notText(p)
	}
	if info.Size() > dservice.TextMaxBytes {
		return TextFile{}, apperror.New(http.StatusRequestEntityTooLarge, "file is larger than 1 MiB", nil)
	}
	data, err := a.fm.ReadFile(p, dservice.TextMaxBytes)
	if err != nil {
		return TextFile{}, a.ioErr(err, p, "read")
	}
	if !dservice.TextBytes(data) {
		return TextFile{}, notText(p)
	}
	return TextFile{Path: p, Text: string(data), Digest: dservice.Revision(data)}, nil
}

// WriteText saves text over path atomically — but only when the file's
// current bytes still hash to digest, checked right before the write.
func (a *App) WriteText(ctx context.Context, path, text, digest string) (TextFile, error) {
	p, err := a.abs(path)
	if err != nil {
		return TextFile{}, err
	}
	if len(digest) == 0 {
		return TextFile{}, invalidArg("digest is required")
	}
	info, err := a.fm.Stat(p)
	if err != nil {
		return TextFile{}, a.ioErr(err, p, "read")
	}
	if info.IsDir() {
		return TextFile{}, invalidArg(p + " is a folder, not a text file")
	}
	if !info.Mode().IsRegular() {
		return TextFile{}, notText(p)
	}
	if len(text) > dservice.TextMaxBytes {
		return TextFile{}, apperror.New(http.StatusRequestEntityTooLarge, "text is larger than 1 MiB", nil)
	}
	if strings.IndexByte(text, 0) >= 0 {
		return TextFile{}, notText(p)
	}

	// A file already past the text cap cannot be verified against the
	// digest — it is file_changed from the stat alone.
	if info.Size() > dservice.TextMaxBytes {
		return TextFile{}, fileChanged(p)
	}
	current, err := a.fm.ReadFile(p, dservice.TextMaxBytes)
	if err != nil {
		if errors.Is(err, drepo.ErrTooLarge) {
			return TextFile{}, fileChanged(p)
		}
		return TextFile{}, a.ioErr(err, p, "read")
	}
	if dservice.Revision(current) != digest {
		return TextFile{}, fileChanged(p)
	}
	if err := a.fm.WriteFile(p, []byte(text)); err != nil {
		return TextFile{}, a.ioErr(err, p, "write")
	}
	return TextFile{Path: p, Text: text, Digest: dservice.Revision([]byte(text))}, nil
}

// CodeWorkspaceImport is the successful read of one workspace file: the
// usable resolved roots in file order, the NusaShell fields present in the
// document, and the entries skipped as non-local or unusable.
type CodeWorkspaceImport struct {
	Folders []string
	Project valueobject.WorkspaceProject
	Skipped []string
}

// CodeWorkspaceSave is one workspace-file write. Name is the target file
// name, not the project name; the project fields live in Project.
type CodeWorkspaceSave struct {
	Dir     string
	Name    string
	Folders []string
	Project valueobject.WorkspaceProject
	Digest  string
}

// ReadCodeWorkspace resolves a workspace file into existing, readable
// directories. Unusable entries stay visible as skipped spellings; a file
// with no usable root is a failed import rather than an empty project.
func (a *App) ReadCodeWorkspace(ctx context.Context, path string) (CodeWorkspaceImport, error) {
	p, err := a.abs(path)
	if err != nil {
		return CodeWorkspaceImport{}, err
	}
	if !strings.HasSuffix(strings.ToLower(p), ".code-workspace") {
		return CodeWorkspaceImport{}, invalidArg("path must name a .code-workspace file")
	}
	text, err := a.ReadText(ctx, p)
	if err != nil {
		return CodeWorkspaceImport{}, err
	}
	parsed, entries, err := a.codec.Parse(text.Text, p)
	if err != nil {
		return CodeWorkspaceImport{}, apperror.New(http.StatusBadRequest, "the workspace file is malformed", err)
	}
	folders := make([]string, 0, len(parsed.Folders))
	skipped := make([]string, 0)
	for _, folder := range entries {
		if err := ctx.Err(); err != nil {
			return CodeWorkspaceImport{}, interrupted(err)
		}
		if folder.Path == "" {
			skipped = append(skipped, folder.Original)
			continue
		}
		info, err := a.fm.Stat(folder.Path)
		if err != nil || !info.IsDir() {
			skipped = append(skipped, folder.Original)
			continue
		}
		if _, err := a.fm.ReadDir(folder.Path); err != nil {
			skipped = append(skipped, folder.Original)
			continue
		}
		folders = append(folders, folder.Path)
	}
	if len(folders) == 0 {
		return CodeWorkspaceImport{}, invalidArg("the workspace file names no usable folders")
	}
	return CodeWorkspaceImport{Folders: folders, Project: parsed.Project, Skipped: skipped}, nil
}

// WriteCodeWorkspace writes the current project draft in VS Code's
// workspace shape. An absent target is created no-clobber; an existing one
// is replaced only against the exact digest the owner confirmed, with all
// unrelated top-level fields preserved.
func (a *App) WriteCodeWorkspace(ctx context.Context, in CodeWorkspaceSave) (string, error) {
	dir, err := a.abs(in.Dir)
	if err != nil {
		return "", err
	}
	if _, err := a.requireDir(dir); err != nil {
		return "", err
	}
	fn, err := valueobject.NewFileName(in.Name, a.goos)
	if err != nil {
		return "", invalidName(in.Name, err)
	}
	if !strings.HasSuffix(strings.ToLower(fn.String()), ".code-workspace") {
		return "", invalidArg("the file name must end in .code-workspace")
	}
	projectName := ""
	if in.Project.Name != nil {
		projectName = *in.Project.Name
	}
	validated, err := aggregate.NewProject("", projectName, in.Folders, time.Now())
	if err != nil {
		return "", apperror.New(http.StatusBadRequest, "invalid workspace folders", err)
	}
	if in.Project.Instructions != nil {
		if err := validated.SetInstructions(*in.Project.Instructions); err != nil {
			return "", apperror.New(http.StatusBadRequest, "invalid workspace project: "+err.Error(), err)
		}
	}
	roots := validated.Folders()
	for _, folder := range roots {
		info, err := a.fm.Stat(folder)
		if err != nil || !info.IsDir() {
			return "", invalidArg("folder does not exist or is not a directory: " + folder)
		}
	}

	target := a.paths.Join(dir, fn.String())
	if in.Digest == "" {
		data, err := a.codec.Serialize(nil, target, roots, in.Project)
		if err != nil {
			return "", err
		}
		if len(data) > dservice.TextMaxBytes {
			return "", apperror.New(http.StatusRequestEntityTooLarge, "workspace file is larger than 1 MiB", nil)
		}
		if _, err := a.Upload(ctx, dir, fn.String(), "fail", bytes.NewReader(data)); err != nil {
			if apperror.As(err).Code() == "name_exists" {
				if existing, rerr := a.ReadText(ctx, target); rerr == nil {
					return "", apperror.NewCodedExtra(http.StatusConflict, "name_exists", "the name is taken: "+a.paths.Base(target), map[string]any{"digest": existing.Digest}, nil)
				}
			}
			return "", err
		}
		return target, nil
	}

	existing, err := a.ReadText(ctx, target)
	if err != nil {
		return "", err
	}
	if existing.Digest != in.Digest {
		return "", fileChanged(target)
	}
	data, err := a.codec.Serialize(&existing.Text, target, roots, in.Project)
	if err != nil {
		return "", apperror.New(http.StatusBadRequest, "the existing workspace file is malformed", err)
	}
	if len(data) > dservice.TextMaxBytes {
		return "", apperror.New(http.StatusRequestEntityTooLarge, "workspace file is larger than 1 MiB", nil)
	}
	if _, err := a.WriteText(ctx, target, string(data), in.Digest); err != nil {
		return "", err
	}
	return target, nil
}

// abs normalizes an input path — absolute or invalid_argument.
func (a *App) abs(path string) (string, error) {
	if !a.paths.IsAbs(path) {
		return "", invalidArg("path must be absolute: " + path)
	}
	return a.paths.Clean(path), nil
}

// requireDir stats path and insists on a readable directory — missing
// and not-a-directory both answer 404, an unreadable one 403.
func (a *App) requireDir(path string) (fs.FileInfo, error) {
	info, err := a.fm.Stat(path)
	if err != nil {
		return nil, a.ioErr(err, path, "read")
	}
	if !info.IsDir() {
		return nil, apperror.New(http.StatusNotFound, "no such folder: "+path, nil)
	}
	return info, nil
}

// ioErr maps a host file error onto the contract's status and code —
// 404 for missing, 403 access_denied for the OS refusing, 413 for the
// byte cap, 408 for a dead request, 507 for a full disk. verb names
// the direction in the fallback's plain-words detail.
func (a *App) ioErr(err error, path, verb string) apperror.IAppError {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return apperror.New(http.StatusNotFound, path+" does not exist", err)
	case errors.Is(err, fs.ErrPermission):
		return accessDenied(path, err)
	case errors.Is(err, drepo.ErrTooLarge):
		return apperror.New(http.StatusRequestEntityTooLarge, "file is larger than the limit", err)
	case errors.Is(err, drepo.ErrNoSpace):
		return apperror.NewCoded(http.StatusInsufficientStorage, "no_space",
			"the disk is full: "+path, err)
	case errors.Is(err, drepo.ErrUnsupportedFile):
		return apperror.NewCoded(http.StatusBadRequest, "unsupported_file",
			"not a regular file or folder: "+a.paths.Base(path), err)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return interrupted(err)
	default:
		return apperror.New(http.StatusInternalServerError,
			"could not "+verb+" "+path, err)
	}
}

// uploadErr is ioErr plus the no-clobber commit's name_exists.
func (a *App) uploadErr(err error, path string) apperror.IAppError {
	if errors.Is(err, fs.ErrExist) {
		return nameExists(path)
	}
	return a.ioErr(err, path, "write")
}

// renameErr maps a rename failure — an existing target is name_exists,
// a cross-device surprise is still a refusal.
func (a *App) renameErr(err error, path string) apperror.IAppError {
	if errors.Is(err, fs.ErrExist) {
		return nameExists(path)
	}
	if errors.Is(err, drepo.ErrCrossDevice) {
		return accessDenied(path, err)
	}
	return a.ioErr(err, path, "write")
}

// freeName is keep-both resolution: the plain name while it is free,
// then the first free "name (n).ext".
func (a *App) freeName(dir, name string, isDir bool) string {
	if _, err := a.fm.Lstat(a.paths.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
		return name
	}
	return a.keepBothName(dir, name, isDir)
}

// keepBothName finds the first free "name (n).ext" — the keep-both rule
// applied until the name is free.
func (a *App) keepBothName(dir, name string, isDir bool) string {
	for i := 2; i < 10000; i++ {
		candidate := keepBoth(name, isDir, i)
		if _, err := a.fm.Lstat(a.paths.Join(dir, candidate)); errors.Is(err, fs.ErrNotExist) {
			return candidate
		}
	}
	return keepBoth(name, isDir, 2)
}

// keepBoth is the pure naming rule: the suffix goes before the
// extension — "My report v1.2 final.pdf" -> "My report v1.2 final
// (2).pdf", "x.tar.gz" -> "x (2).tar.gz" (a ".tar" stem tail rejoins
// the extension) — while a dotfile, a folder, or a name whose tail
// does not read as an extension keeps the whole stem — ".env" ->
// ".env (2)", "a. long sentence" -> "a. long sentence (2)". An
// extension counts only when it is at most 16 bytes and holds no
// space. The result never passes 255 bytes; the stem shortens on a
// rune boundary.
func keepBoth(name string, isDir bool, n int) string {
	suffix := fmt.Sprintf(" (%d)", n)
	stem, ext := name, ""
	if !isDir && !strings.HasPrefix(name, ".") {
		if e := filepath.Ext(name); len(e) <= 16 && !strings.Contains(e, " ") && len(e) < len(name) {
			stem, ext = strings.TrimSuffix(name, e), e
			if before, ok := strings.CutSuffix(stem, ".tar"); ok {
				stem = before
				ext = ".tar" + ext
			}
		}
	}
	budget := max(fileNameMax-len(suffix)-len(ext), 0)
	if len(stem) > budget {
		stem = stem[:runeFloor(stem, budget)]
	}
	return stem + suffix + ext
}

// runeFloor returns the largest prefix length ≤ max that ends on a
// rune boundary.
func runeFloor(s string, max int) int {
	if max >= len(s) {
		return len(s)
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return max
}

// matchQuery reports whether name holds every word of q,
// case-insensitively.
func matchQuery(name, q string) bool {
	if q == "" {
		return true
	}
	lower := strings.ToLower(name)
	for w := range strings.FieldsSeq(q) {
		if !strings.Contains(lower, strings.ToLower(w)) {
			return false
		}
	}
	return true
}

// sameFile reports whether two paths name the same directory entry —
// Lstat on both sides proves one inode without following a link, the
// proof a case-only rename needs.
func sameFile(fm drepo.FileManager, x, y string) (bool, error) {
	xi, err := fm.Lstat(x)
	if err != nil {
		return false, err
	}
	yi, err := fm.Lstat(y)
	if err != nil {
		return false, err
	}
	return os.SameFile(xi, yi), nil
}

// sameFileStat is the followed-stat half — a link and its target, or
// two hard links, answer the same file here.
func sameFileStat(fm drepo.FileManager, x, y string) (bool, error) {
	xi, err := fm.Stat(x)
	if err != nil {
		return false, err
	}
	yi, err := fm.Stat(y)
	if err != nil {
		return false, err
	}
	return os.SameFile(xi, yi), nil
}

// protectedPath reports whether acting on p would touch a protected
// root or a folder holding one. Both the cleaned path and the
// parent-resolved spelling are checked — the final link is never
// resolved, so a link to a protected folder can still be renamed or
// deleted: the link is what is touched.
func (a *App) protectedPath(p string) bool {
	if isFSRoot(p) {
		return true
	}
	cands := []string{a.paths.Clean(p)}
	if dir, err := a.fm.Resolve(a.paths.Dir(p)); err == nil {
		cands = append(cands, a.paths.Join(dir, a.paths.Base(p)))
	}
	for _, c := range cands {
		for _, r := range a.protected {
			for _, f := range r.forms {
				if a.holdsProtected(f, c) {
					return true
				}
			}
		}
	}
	return false
}

// holdsProtected reports whether root equals p or lives inside it —
// p is then a folder that holds a protected path.
func (a *App) holdsProtected(root, p string) bool {
	fr, fp := a.fold(root), a.fold(p)
	return fr == fp || strings.HasPrefix(fr, fp+a.sep())
}

// pathWithin reports whether inner is root or lives inside it. A root
// already ends in the separator — appending another would never match.
func (a *App) pathWithin(root, inner string) bool {
	fr, fi := a.fold(root), a.fold(inner)
	if fr == fi {
		return true
	}
	sep := a.sep()
	if strings.HasSuffix(fr, sep) {
		return strings.HasPrefix(fi, fr)
	}
	return strings.HasPrefix(fi, fr+sep)
}

// fold applies the platform's case rule to a whole path.
func (a *App) fold(p string) string {
	if a.caseFold {
		return strings.ToLower(p)
	}
	return p
}

// isFSRoot reports whether p is a filesystem or drive root — those are
// always protected.
func isFSRoot(p string) bool {
	rest := strings.TrimPrefix(p, filepath.VolumeName(p))
	return len(rest) == 1 && (rest[0] == '/' || rest[0] == '\\')
}

func interrupted(err error) apperror.IAppError {
	return apperror.New(http.StatusRequestTimeout, "the request was interrupted", err)
}

func invalidArg(detail string) apperror.IAppError {
	return apperror.New(http.StatusBadRequest, detail, nil)
}

func invalidName(name string, err error) apperror.IAppError {
	return apperror.New(http.StatusBadRequest, "cannot use the name "+name+": "+err.Error(), nil)
}

func nameExists(path string) apperror.IAppError {
	return apperror.NewCoded(http.StatusConflict, "name_exists", "the name is taken: "+filepath.Base(path), nil)
}

func nameExistsList(names []string) apperror.IAppError {
	return apperror.NewCoded(http.StatusConflict, "name_exists",
		"these names are taken: "+strings.Join(names, ", "), nil)
}

func folderConflict(paths []string) apperror.IAppError {
	return apperror.NewCoded(http.StatusConflict, "folder_conflict",
		"a folder is in the way: "+strings.Join(paths, ", "), nil)
}

func fileChanged(path string) apperror.IAppError {
	return apperror.NewCoded(http.StatusConflict, "file_changed",
		"the file changed since it was read: "+filepath.Base(path), nil)
}

func notText(path string) apperror.IAppError {
	return apperror.NewCoded(http.StatusBadRequest, "not_text",
		"not a text file: "+filepath.Base(path), nil)
}

func protectedPathErr(path string) apperror.IAppError {
	return apperror.NewCoded(http.StatusBadRequest, "protected_path",
		"this path is protected: "+path, nil)
}

func accessDenied(path string, err error) apperror.IAppError {
	return apperror.NewCoded(http.StatusForbidden, "access_denied",
		"access denied: "+path, err)
}

// failureCode maps a per-entry failure onto the catalog code FileResult
// carries.
func failureCode(err error) string {
	switch {
	// First: the joined remove error would answer access_denied and
	// hide that the copy exists.
	case errors.Is(err, errSourceKept):
		return "source_kept"
	case errors.Is(err, fs.ErrNotExist):
		return "not_found"
	case errors.Is(err, fs.ErrPermission):
		return "access_denied"
	case errors.Is(err, fs.ErrExist):
		return "name_exists"
	case errors.Is(err, drepo.ErrTrashUnavailable):
		return "trash_unavailable"
	case errors.Is(err, drepo.ErrNoSpace):
		return "no_space"
	case errors.Is(err, drepo.ErrUnsupportedFile):
		return "unsupported_file"
	default:
		return "internal"
	}
}

// failureDetail words a per-entry failure for the owner — the reason
// in plain words and the file's name, never a Go error chain.
func failureDetail(verb, path string, err error) string {
	base := filepath.Base(path)
	switch {
	case errors.Is(err, errSourceKept):
		return "copied, but the original could not be removed: " + base
	case errors.Is(err, drepo.ErrTrashUnavailable):
		return "no system trash here: " + base
	case errors.Is(err, fs.ErrNotExist):
		return "no longer exists: " + base
	case errors.Is(err, fs.ErrPermission):
		return "no permission: " + base
	case errors.Is(err, fs.ErrExist):
		return "name is taken: " + base
	case errors.Is(err, drepo.ErrNoSpace):
		return "the disk is full: " + base
	case errors.Is(err, drepo.ErrUnsupportedFile):
		return "not a regular file or folder: " + base
	default:
		return "could not " + verb + " " + base
	}
}

// transferAction is the closed copy|move set.
type transferAction int

const (
	actionCopy transferAction = iota
	actionMove
)

func (t transferAction) String() string {
	if t == actionCopy {
		return "copy"
	}
	return "move"
}

// conflictMode is the closed fail|replace|keep_both set.
type conflictMode int

const (
	conflictFail conflictMode = iota
	conflictReplace
	conflictKeepBoth
)

func parseConflict(s string) (conflictMode, error) {
	switch s {
	case "", "fail":
		return conflictFail, nil
	case "replace":
		return conflictReplace, nil
	case "keep_both":
		return conflictKeepBoth, nil
	default:
		return 0, invalidArg("onConflict must be fail, replace, or keep_both")
	}
}

// srcRef is one transfer source after the request-level checks — its
// lstat when it exists, its resolved spelling, its first-choice target,
// and whether that target is the source itself.
type srcRef struct {
	path     string
	linfo    fs.FileInfo
	resolved string
	dst0     string
	self     bool
}
