package filemanager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repocodeworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/codeworkspace"
	repofiletree "github.com/jahrulnr/nusashell/infrastructure/repository/filetree"
)

// newApp builds the use case on a real local file tree. protected
// paths are extra roots the tests mark off-limits.
func newApp(t *testing.T, protected ...string) (*App, string) {
	t.Helper()
	root := t.TempDir()
	fm := repofiletree.NewLocal()
	return New(fm, protected, "linux", repocodeworkspace.Codec{}), root
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func statusOf(t *testing.T, err error) int {
	t.Helper()
	ae := apperror.As(err)
	return ae.StatusCode()
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	return apperror.As(err).Code()
}

// --- listing -------------------------------------------------------

func TestListSortsFoldersFirstThenName(t *testing.T) {
	app, root := newApp(t)
	mkdir(t, filepath.Join(root, "Beta"))
	mkdir(t, filepath.Join(root, "alpha"))
	write(t, filepath.Join(root, "Gamma.txt"), "g")
	write(t, filepath.Join(root, "beta.txt"), "b")
	write(t, filepath.Join(root, ".hidden"), "h")

	l, err := app.List(context.Background(), root, "", false, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range l.Entries {
		names = append(names, e.Name)
	}
	// folders first (alpha, Beta — case-insensitive), then files
	// (beta.txt, Gamma.txt), dotfile hidden by default.
	want := []string{"alpha", "Beta", "beta.txt", "Gamma.txt"}
	if fmt.Sprint(names) != fmt.Sprint(want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
	if l.Total != 4 {
		t.Fatalf("total = %d, want 4", l.Total)
	}
	if l.HasMore {
		t.Fatal("hasMore on a small listing")
	}
	if l.Parent == "" {
		t.Fatal("parent missing below root")
	}
}

func TestListHiddenAndQuery(t *testing.T) {
	app, root := newApp(t)
	write(t, filepath.Join(root, ".env"), "x")
	write(t, filepath.Join(root, "notes.txt"), "x")
	write(t, filepath.Join(root, "todo.md"), "x")

	l, err := app.List(context.Background(), root, "", true, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	if l.Total != 3 {
		t.Fatalf("hidden total = %d, want 3", l.Total)
	}
	l, err = app.List(context.Background(), root, "note todo", false, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	if l.Total != 0 {
		t.Fatalf("two-word query total = %d, want 0 (no name holds both)", l.Total)
	}
	l, err = app.List(context.Background(), root, "to", false, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	if l.Total != 1 || l.Entries[0].Name != "todo.md" {
		t.Fatalf("query 'to' = %+v", l.Entries)
	}
}

func TestListSkipsNonFilesAndDeadLinks(t *testing.T) {
	app, root := newApp(t)
	write(t, filepath.Join(root, "ok.txt"), "x")
	if err := os.Symlink("missing-target", filepath.Join(root, "dead")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("ok.txt", filepath.Join(root, "alive")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	mkdir(t, filepath.Join(root, "realdir"))
	if err := os.Symlink("realdir", filepath.Join(root, "dirlink")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	l, err := app.List(context.Background(), root, "", true, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range l.Entries {
		kinds = append(kinds, e.Name+":"+string(e.Kind))
	}
	// dead link dropped, symlink-to-file lists as file, symlink-to-dir
	// as folder.
	want := map[string]bool{
		"ok.txt:file": true, "alive:file": true, "dirlink:folder": true,
		"realdir:folder": true,
	}
	if len(l.Entries) != len(want) {
		t.Fatalf("entries = %v", kinds)
	}
	for _, k := range kinds {
		if !want[k] {
			t.Fatalf("unexpected entry %q in %v", k, kinds)
		}
	}
}

func TestListPagingHasNoGapsOrDuplicates(t *testing.T) {
	app, root := newApp(t)
	const n = 5000
	for i := range n {
		write(t, filepath.Join(root, fmt.Sprintf("f%05d.txt", i)), "x")
	}

	var seen []string
	for offset := 0; ; {
		l, err := app.List(context.Background(), root, "", false, offset, 500)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range l.Entries {
			seen = append(seen, e.Name)
		}
		if !l.HasMore {
			break
		}
		offset += l.Limit
	}
	if len(seen) != n {
		t.Fatalf("paged %d entries, want %d", len(seen), n)
	}
	uniq := map[string]bool{}
	for i, name := range seen {
		if uniq[name] {
			t.Fatalf("duplicate %q at page position %d", name, i)
		}
		uniq[name] = true
		if name != fmt.Sprintf("f%05d.txt", i) {
			t.Fatalf("position %d = %q, want f%05d.txt (sorted order broken)", i, name, i)
		}
	}
}

func TestListErrors(t *testing.T) {
	app, root := newApp(t)
	write(t, filepath.Join(root, "file.txt"), "x")

	if _, err := app.List(context.Background(), "relative/path", "", false, 0, 10); statusOf(t, err) != 400 {
		t.Fatalf("relative path = %v", err)
	}
	if _, err := app.List(context.Background(), filepath.Join(root, "missing"), "", false, 0, 10); statusOf(t, err) != 404 {
		t.Fatalf("missing dir = %v", err)
	}
	if _, err := app.List(context.Background(), filepath.Join(root, "file.txt"), "", false, 0, 10); statusOf(t, err) != 404 {
		t.Fatalf("file as dir = %v", err)
	}
}

// --- create / rename ------------------------------------------------

func TestCreateEntry(t *testing.T) {
	app, root := newApp(t)

	e, err := app.Create(context.Background(), root, "newdir", "folder")
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindFolder || e.Name != "newdir" {
		t.Fatalf("entry = %+v", e)
	}
	e, err = app.Create(context.Background(), root, "new.txt", "file")
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindFile {
		t.Fatalf("entry = %+v", e)
	}

	// name taken → 409 name_exists
	if _, err := app.Create(context.Background(), root, "new.txt", "file"); statusOf(t, err) != 409 || codeOf(t, err) != "name_exists" {
		t.Fatalf("duplicate create = %v", err)
	}
	// bad name → 400
	if _, err := app.Create(context.Background(), root, "a/b", "file"); statusOf(t, err) != 400 {
		t.Fatalf("slash name = %v", err)
	}
	// bad kind → 400
	if _, err := app.Create(context.Background(), root, "x", "weird"); statusOf(t, err) != 400 {
		t.Fatalf("bad kind = %v", err)
	}
	// missing dir → 404
	if _, err := app.Create(context.Background(), filepath.Join(root, "nope"), "x", "file"); statusOf(t, err) != 404 {
		t.Fatalf("missing dir = %v", err)
	}
}

func TestRenameEntry(t *testing.T) {
	app, root := newApp(t)
	write(t, filepath.Join(root, "old.txt"), "x")

	e, err := app.Rename(context.Background(), filepath.Join(root, "old.txt"), "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if e.Name != "new.txt" || e.Path != filepath.Join(root, "new.txt") {
		t.Fatalf("entry = %+v", e)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err != nil {
		t.Fatal("renamed file missing")
	}

	// taken name → 409 name_exists
	write(t, filepath.Join(root, "taken.txt"), "x")
	if _, err := app.Rename(context.Background(), filepath.Join(root, "new.txt"), "taken.txt"); statusOf(t, err) != 409 || codeOf(t, err) != "name_exists" {
		t.Fatalf("rename onto taken = %v", err)
	}
	// same name → no-op success
	e, err = app.Rename(context.Background(), filepath.Join(root, "new.txt"), "new.txt")
	if err != nil || e.Name != "new.txt" {
		t.Fatalf("same-name rename = %+v, %v", e, err)
	}
	// missing → 404
	if _, err := app.Rename(context.Background(), filepath.Join(root, "gone.txt"), "x"); statusOf(t, err) != 404 {
		t.Fatalf("missing rename = %v", err)
	}
}

// a link renamed onto the name of what it points at must not
// overwrite the target with a link to itself.
func TestRenameLinkOntoItsTargetNameIsTaken(t *testing.T) {
	app, root := newApp(t)
	write(t, filepath.Join(root, "y.txt"), "real")
	if err := os.Symlink("y.txt", filepath.Join(root, "x.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	_, err := app.Rename(context.Background(), filepath.Join(root, "x.txt"), "y.txt")
	if statusOf(t, err) != 409 || codeOf(t, err) != "name_exists" {
		t.Fatalf("rename link onto target = %v, want 409 name_exists", err)
	}
	info, err := os.Lstat(filepath.Join(root, "y.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("target was replaced by a self-referential link")
	}
	if got, _ := os.ReadFile(filepath.Join(root, "y.txt")); string(got) != "real" {
		t.Fatal("target content lost")
	}
}

// A's allowed half: two names for one file differing only by case may
// replace each other — proven here with a hard link, which Lstat sees
// as the same file on every platform that has hard links.
func TestRenameCaseVariantOfSameFile(t *testing.T) {
	app, root := newApp(t)
	upper := filepath.Join(root, "Foo.txt")
	lower := filepath.Join(root, "foo.txt")
	write(t, upper, "x")
	if err := os.Link(upper, lower); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	e, err := app.Rename(context.Background(), upper, "foo.txt")
	if err != nil {
		t.Fatalf("case-variant rename = %v", err)
	}
	if e.Name != "foo.txt" {
		t.Fatalf("entry = %+v", e)
	}
}

// --- protection -----------------------------------------------------

func TestProtectedPaths(t *testing.T) {
	home := t.TempDir()
	app, root := newApp(t, home)
	write(t, filepath.Join(home, "keep.txt"), "x")

	// The protected root itself cannot be deleted, renamed, or moved.
	for _, paths := range [][]string{{home}, {filepath.Dir(home)}} {
		res, err := app.Delete(context.Background(), paths, true)
		if err == nil || statusOf(t, err) != 400 || codeOf(t, err) != "protected_path" {
			t.Fatalf("delete %v = %v, %v", paths, res, err)
		}
	}
	if _, err := app.Rename(context.Background(), home, "elsewhere"); statusOf(t, err) != 400 || codeOf(t, err) != "protected_path" {
		t.Fatalf("rename home = %v", err)
	}
	// Moving INTO home is allowed — children of home are fine.
	write(t, filepath.Join(root, "moveme.txt"), "x")
	res, err := app.Transfer(context.Background(), "move", []string{filepath.Join(root, "moveme.txt")}, home, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("move into home = %+v", res)
	}
	// The filesystem root is always protected.
	if _, err := app.Delete(context.Background(), []string{"/"}, true); statusOf(t, err) != 400 || codeOf(t, err) != "protected_path" {
		t.Fatalf("delete / = %v", err)
	}
}

func TestProtectedSymlinkLinkItselfIsTouched(t *testing.T) {
	home := t.TempDir()
	app, root := newApp(t, home)
	link := filepath.Join(root, "linkhome")
	if err := os.Symlink(home, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// The link points at a protected folder, but deleting it removes
	// the link — allowed.
	res, err := app.Delete(context.Background(), []string{link}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("delete link = %+v", res)
	}
	if _, err := os.Lstat(home); err != nil {
		t.Fatal("protected home was harmed through its link")
	}
}

// --- transfer --------------------------------------------------------

func TestTransferCopyIntoOwnFolderKeepsBoth(t *testing.T) {
	app, root := newApp(t)
	write(t, filepath.Join(root, "a", "file.txt"), "x")
	dir := filepath.Join(root, "a")

	// Even onConflict=fail keeps both — copying an entry into the
	// folder it is in always does.
	res, err := app.Transfer(context.Background(), "copy", []string{filepath.Join(dir, "file.txt")}, dir, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Done[0].Name != "file (2).txt" {
		t.Fatalf("done = %+v", res.Done)
	}
	if _, err := os.Stat(filepath.Join(dir, "file (2).txt")); err != nil {
		t.Fatal("keep-both copy missing")
	}
}

func TestTransferMoveIntoOwnFolderIsNoop(t *testing.T) {
	app, root := newApp(t)
	write(t, filepath.Join(root, "a", "file.txt"), "x")
	dir := filepath.Join(root, "a")

	res, err := app.Transfer(context.Background(), "move", []string{filepath.Join(dir, "file.txt")}, dir, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Done[0].Name != "file.txt" {
		t.Fatalf("done = %+v", res.Done)
	}
	// Still there, still the same file — nothing happened.
	if _, err := os.Stat(filepath.Join(dir, "file.txt")); err != nil {
		t.Fatal("no-op move removed the file")
	}
}

func TestTransferSelfNestingRefused(t *testing.T) {
	app, root := newApp(t)
	mkdir(t, filepath.Join(root, "tree", "sub"))

	for _, dst := range []string{filepath.Join(root, "tree"), filepath.Join(root, "tree", "sub")} {
		if _, err := app.Transfer(context.Background(), "copy", []string{filepath.Join(root, "tree")}, dst, "fail"); statusOf(t, err) != 400 {
			t.Fatalf("copy tree into %s = %v", dst, err)
		}
		if _, err := app.Transfer(context.Background(), "move", []string{filepath.Join(root, "tree")}, dst, "fail"); statusOf(t, err) != 400 {
			t.Fatalf("move tree into %s = %v", dst, err)
		}
	}
	// Via a symlinked destination the resolved check still catches it.
	linkdir := filepath.Join(root, "linkdir")
	if err := os.Symlink(filepath.Join(root, "tree", "sub"), linkdir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := app.Transfer(context.Background(), "copy", []string{filepath.Join(root, "tree")}, linkdir, "fail"); statusOf(t, err) != 400 {
		t.Fatalf("copy tree through link = %v", err)
	}
}

func TestTransferFailPrecheckNothingDone(t *testing.T) {
	app, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	write(t, filepath.Join(dst, "taken.txt"), "x")
	write(t, filepath.Join(root, "free.txt"), "f")
	write(t, filepath.Join(root, "taken.txt"), "1")

	// A taken name stops EVERYTHING — even the free entries that would
	// have succeeded first in request order.
	_, err := app.Transfer(context.Background(), "copy",
		[]string{filepath.Join(root, "free.txt"), filepath.Join(root, "taken.txt")}, dst, "fail")
	if statusOf(t, err) != 409 || codeOf(t, err) != "name_exists" {
		t.Fatalf("fail transfer = %v", err)
	}
	for _, name := range []string{"free.txt", "taken (2).txt"} {
		if _, err := os.Stat(filepath.Join(dst, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("fail mode still produced %s", name)
		}
	}
}

func TestTransferSameBasenameRequest(t *testing.T) {
	app, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	mkdir(t, a)
	mkdir(t, b)
	write(t, filepath.Join(a, "same.txt"), "A")
	write(t, filepath.Join(b, "same.txt"), "B")

	// fail detects the in-request collision before anything moves.
	_, err := app.Transfer(context.Background(), "copy",
		[]string{filepath.Join(a, "same.txt"), filepath.Join(b, "same.txt")}, dst, "fail")
	if statusOf(t, err) != 409 || codeOf(t, err) != "name_exists" {
		t.Fatalf("same-basename fail = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "same.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("fail copied anyway")
	}

	// keep_both numbers them.
	res, err := app.Transfer(context.Background(), "copy",
		[]string{filepath.Join(a, "same.txt"), filepath.Join(b, "same.txt")}, dst, "keep_both")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 2 {
		t.Fatalf("done = %+v", res.Done)
	}
	got, _ := os.ReadFile(filepath.Join(dst, "same.txt"))
	got2, _ := os.ReadFile(filepath.Join(dst, "same (2).txt"))
	if string(got)+string(got2) != "AB" {
		t.Fatalf("keep-both contents = %q %q", got, got2)
	}
}

func TestTransferReplaceFolderConflict(t *testing.T) {
	app, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	write(t, filepath.Join(root, "file.txt"), "x")

	// dst name is a folder → folder_conflict before anything happens,
	// even though the source is a file.
	mkdir(t, filepath.Join(dst, "file.txt"))
	_, err := app.Transfer(context.Background(), "copy", []string{filepath.Join(root, "file.txt")}, dst, "replace")
	if statusOf(t, err) != 409 || codeOf(t, err) != "folder_conflict" {
		t.Fatalf("folder conflict = %v", err)
	}
	// And a folder source onto a file dst is also a conflict.
	mkdir(t, filepath.Join(root, "srcdir"))
	write(t, filepath.Join(dst, "srcdir"), "x")
	_, err = app.Transfer(context.Background(), "copy", []string{filepath.Join(root, "srcdir")}, dst, "replace")
	if statusOf(t, err) != 409 || codeOf(t, err) != "folder_conflict" {
		t.Fatalf("folder-onto-file conflict = %v", err)
	}
}

func TestTransferReplaceFileAtomic(t *testing.T) {
	app, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	write(t, filepath.Join(dst, "f.txt"), "old")
	write(t, filepath.Join(root, "f.txt"), "new-content")

	res, err := app.Transfer(context.Background(), "copy", []string{filepath.Join(root, "f.txt")}, dst, "replace")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("done = %+v", res)
	}
	got, _ := os.ReadFile(filepath.Join(dst, "f.txt"))
	if string(got) != "new-content" {
		t.Fatalf("replaced content = %q", got)
	}
}

// two sources sharing a base name under replace: the second must
// keep both, never overwrite the first.
func TestTransferReplaceDuplicateBasenamesKeepBoth(t *testing.T) {
	app, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	mkdir(t, a)
	mkdir(t, b)
	write(t, filepath.Join(a, "same.txt"), "A")
	write(t, filepath.Join(b, "same.txt"), "B")

	res, err := app.Transfer(context.Background(), "copy",
		[]string{filepath.Join(a, "same.txt"), filepath.Join(b, "same.txt")}, dst, "replace")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 2 {
		t.Fatalf("done = %+v", res.Done)
	}
	got, _ := os.ReadFile(filepath.Join(dst, "same.txt"))
	got2, _ := os.ReadFile(filepath.Join(dst, "same (2).txt"))
	if string(got)+string(got2) != "AB" {
		t.Fatalf("replace dup contents = %q %q — second clobbered the first", got, got2)
	}
}

// C's deeper cut — a keep-both result is itself a name later sources
// must not rename over under replace.
func TestTransferReplaceKeepBothNameIsClaimed(t *testing.T) {
	app, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	c := filepath.Join(root, "c")
	for _, d := range []string{a, b, c} {
		mkdir(t, d)
	}
	write(t, filepath.Join(a, "f.txt"), "A")
	write(t, filepath.Join(b, "f.txt"), "B")
	write(t, filepath.Join(c, "f (2).txt"), "C")

	res, err := app.Transfer(context.Background(), "copy",
		[]string{filepath.Join(a, "f.txt"), filepath.Join(b, "f.txt"), filepath.Join(c, "f (2).txt")},
		dst, "replace")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 3 {
		t.Fatalf("done = %+v", res.Done)
	}
	for name, want := range map[string]string{
		"f.txt":         "A",
		"f (2).txt":     "B",
		"f (2) (2).txt": "C",
	} {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v — want %q", name, got, err, want)
		}
	}
}

// the same-file guard covers copy too: copying a link onto the
// name of what it points at with replace must keep both, never rename
// a self-pointing link over the real file.
func TestTransferCopyReplaceLinkOntoTargetKeepsBoth(t *testing.T) {
	app, root := newApp(t)
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	mkdir(t, a)
	mkdir(t, b)
	write(t, filepath.Join(a, "f.txt"), "data")
	link := filepath.Join(b, "f.txt")
	if err := os.Symlink(filepath.Join(a, "f.txt"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	res, err := app.Transfer(context.Background(), "copy",
		[]string{link}, a, "replace")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Done[0].Name != "f (2).txt" {
		t.Fatalf("done = %+v, want f (2).txt", res.Done)
	}
	if got, _ := os.ReadFile(filepath.Join(a, "f.txt")); string(got) != "data" {
		t.Fatal("target was renamed over by a self-pointing link")
	}
	fi, err := os.Lstat(filepath.Join(a, "f.txt"))
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("target is no longer the plain file")
	}
	copied, err := os.Lstat(filepath.Join(a, "f (2).txt"))
	if err != nil || copied.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link copy did not land")
	}
}

// a link is its own directory entry: moving /b/real.txt (a link
// to /a/real.txt) into /a is a real move onto a taken name, not a self
// no-op — keep_both must land it beside the target.
func TestTransferMoveLinkIntoTargetDirIsNotSelf(t *testing.T) {
	app, root := newApp(t)
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	mkdir(t, a)
	mkdir(t, b)
	write(t, filepath.Join(a, "real.txt"), "data")
	target := filepath.Join(a, "real.txt")
	link := filepath.Join(b, "real.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	res, err := app.Transfer(context.Background(), "move",
		[]string{link}, a, "keep_both")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Done[0].Name != "real (2).txt" {
		t.Fatalf("done = %+v, want real (2).txt", res.Done)
	}
	moved, err := os.Lstat(filepath.Join(a, "real (2).txt"))
	if err != nil {
		t.Fatal("link was not moved — self check resolved the final link")
	}
	if moved.Mode()&os.ModeSymlink == 0 {
		t.Fatal("moved entry lost its link")
	}
	if got, _ := os.ReadFile(target); string(got) != "data" {
		t.Fatal("target content lost")
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("source link still in place after move")
	}
}

// D's guard — with replace, a source that is the same file as the
// target by Stat (a link to it, or a hard link) must keep both, never
// rename over it.
func TestTransferMoveReplaceLinkOntoTargetKeepsBoth(t *testing.T) {
	app, root := newApp(t)
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	mkdir(t, a)
	mkdir(t, b)
	write(t, filepath.Join(a, "f.txt"), "data")
	link := filepath.Join(b, "f.txt")
	if err := os.Symlink(filepath.Join(a, "f.txt"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	res, err := app.Transfer(context.Background(), "move",
		[]string{link}, a, "replace")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Done[0].Name != "f (2).txt" {
		t.Fatalf("done = %+v, want f (2).txt", res.Done)
	}
	if got, _ := os.ReadFile(filepath.Join(a, "f.txt")); string(got) != "data" {
		t.Fatal("target was renamed over")
	}
	if fi, err := os.Lstat(filepath.Join(a, "f.txt")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("target is no longer the plain file")
	}
}

// the filesystem root is inside everything: pathWithin must see
// it, and a root is never a transfer source.
func TestPathWithinAndRootSource(t *testing.T) {
	app, _ := newApp(t)
	if !app.pathWithin("/", "/tmp") {
		t.Fatal("pathWithin(/, /tmp) = false — the '//' prefix bug")
	}
	if app.pathWithin("/tmp", "/") {
		t.Fatal("pathWithin(/tmp, /) = true — backwards")
	}

	_, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	for _, act := range []string{"copy", "move"} {
		if _, err := app.Transfer(context.Background(), act, []string{"/"}, dst, "fail"); statusOf(t, err) != 400 || codeOf(t, err) != "protected_path" {
			t.Fatalf("%s / = %v, want 400 protected_path", act, err)
		}
	}
}

func TestTransferOverlappingPaths(t *testing.T) {
	app, root := newApp(t)
	src := filepath.Join(root, "tree")
	mkdir(t, filepath.Join(src, "inner"))
	write(t, filepath.Join(src, "inner", "deep.txt"), "d")
	write(t, filepath.Join(src, "top.txt"), "t")
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)

	// Move a folder AND something inside it — deepest first means the
	// inner file lands before its parent goes.
	res, err := app.Transfer(context.Background(), "move",
		[]string{src, filepath.Join(src, "inner", "deep.txt")}, dst, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != nil {
		t.Fatalf("overlap failed = %+v", res.Failed)
	}
	if len(res.Done) != 2 {
		t.Fatalf("done = %+v", res.Done)
	}
	if _, err := os.Stat(filepath.Join(dst, "deep.txt")); err != nil {
		t.Fatal("inner file missing at destination")
	}
	if _, err := os.Stat(filepath.Join(dst, "tree", "top.txt")); err != nil {
		t.Fatal("tree missing at destination")
	}
}

func TestTransferStopsAtFirstFailure(t *testing.T) {
	app, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	write(t, filepath.Join(root, "ok.txt"), "x")
	write(t, filepath.Join(root, "gone-src-does-not-exist-marker"), "")
	// First path works, second is missing → done has one, failed has two.
	res, err := app.Transfer(context.Background(), "copy",
		[]string{filepath.Join(root, "ok.txt"), filepath.Join(root, "missing.txt")}, dst, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("done = %+v", res.Done)
	}
	if res.Failed == nil || res.Failed.Code != "not_found" {
		t.Fatalf("failed = %+v", res.Failed)
	}
}

// crossDeviceFM wraps the local tree but refuses renames as
// cross-device — exercising the copy-then-remove fallback.
type crossDeviceFM struct {
	drepo.FileManager
	removeErr error
}

func (c crossDeviceFM) Rename(old, new string) error {
	return drepo.ErrCrossDevice
}
func (c crossDeviceFM) RenameNoReplace(old, new string) error {
	return drepo.ErrCrossDevice
}
func (c crossDeviceFM) RemoveAll(path string) error {
	if c.removeErr != nil {
		return c.removeErr
	}
	return c.FileManager.RemoveAll(path)
}

func TestTransferMoveAcrossDevices(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "f.txt"), "content")
	mkdir(t, filepath.Join(root, "tree", "sub"))
	write(t, filepath.Join(root, "tree", "sub", "d.txt"), "d")
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)

	fm := crossDeviceFM{FileManager: repofiletree.NewLocal()}
	app := New(fm, nil, "linux", repocodeworkspace.Codec{})

	res, err := app.Transfer(context.Background(), "move",
		[]string{filepath.Join(root, "f.txt"), filepath.Join(root, "tree")}, dst, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != nil {
		t.Fatalf("failed = %+v", res.Failed)
	}
	if len(res.Done) != 2 {
		t.Fatalf("done = %+v", res.Done)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "f.txt")); string(got) != "content" {
		t.Fatal("file copy missing")
	}
	if _, err := os.Stat(filepath.Join(root, "f.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("source file still exists after cross-device move")
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "tree", "sub", "d.txt")); string(got) != "d" {
		t.Fatal("tree copy missing")
	}
	if _, err := os.Stat(filepath.Join(root, "tree")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("source tree still exists after cross-device move")
	}
}

func TestTransferMoveAcrossKeepsCopyWhenSourceStays(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "f.txt"), "content")
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)

	fm := crossDeviceFM{FileManager: repofiletree.NewLocal(), removeErr: errors.New("busy")}
	app := New(fm, nil, "linux", repocodeworkspace.Codec{})

	res, err := app.Transfer(context.Background(), "move",
		[]string{filepath.Join(root, "f.txt")}, dst, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed == nil {
		t.Fatal("expected failure when source cannot be removed")
	}
	if res.Failed.Code != "source_kept" {
		t.Fatalf("code %q, want source_kept", res.Failed.Code)
	}
	if !strings.Contains(res.Failed.Detail, "original could not be removed") {
		t.Fatalf("detail = %q", res.Failed.Detail)
	}
	// The copy exists and is NOT deleted; the source is still there.
	if got, _ := os.ReadFile(filepath.Join(dst, "f.txt")); string(got) != "content" {
		t.Fatal("copy was wrongly removed")
	}
	if _, err := os.Stat(filepath.Join(root, "f.txt")); err != nil {
		t.Fatal("source wrongly removed")
	}
}

// --- keep-both naming -----------------------------------------------

func TestKeepBothNaming(t *testing.T) {
	cases := []struct {
		name  string
		isDir bool
		want  string
	}{
		{"x.tar.gz", false, "x (2).tar.gz"},
		{".env", false, ".env (2)"},
		{"a.b", true, "a.b (2)"},
		{"noext", false, "noext (2)"},
		{"file.txt", false, "file (2).txt"},
	}
	for _, tc := range cases {
		if got := keepBoth(tc.name, tc.isDir, 2); got != tc.want {
			t.Errorf("keepBoth(%q, %v, 2) = %q, want %q", tc.name, tc.isDir, got, tc.want)
		}
	}
	// The 255-byte cap shortens the stem, never the suffix+ext.
	long := strings.Repeat("a", 250) + ".txt"
	got := keepBoth(long, false, 2)
	if len(got) > 255 {
		t.Fatalf("keep-both result %d bytes > 255", len(got))
	}
	if !strings.HasSuffix(got, " (2).txt") {
		t.Fatalf("suffix/ext mangled: %q", got[len(got)-12:])
	}
}

func TestTransferKeepBothProgression(t *testing.T) {
	app, root := newApp(t)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	write(t, filepath.Join(dst, "n.txt"), "0")
	write(t, filepath.Join(dst, "n (2).txt"), "1")
	write(t, filepath.Join(root, "n.txt"), "new")

	res, err := app.Transfer(context.Background(), "copy", []string{filepath.Join(root, "n.txt")}, dst, "keep_both")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Done[0].Name != "n (3).txt" {
		t.Fatalf("done = %+v", res.Done)
	}
}

// --- delete -----------------------------------------------------------

func TestDeleteTrashesAndPermanent(t *testing.T) {
	// Fake trash env so nothing touches the real trash.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg"))

	app, root := newApp(t)
	write(t, filepath.Join(root, "a.txt"), "x")
	write(t, filepath.Join(root, "b.txt"), "y")

	res, err := app.Delete(context.Background(), []string{filepath.Join(root, "a.txt")}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("done = %+v", res.Done)
	}
	if _, err := os.Lstat(filepath.Join(root, "a.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("trashed file still in place")
	}

	res, err = app.Delete(context.Background(), []string{filepath.Join(root, "b.txt")}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "b.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("permanent delete left the file")
	}
}

func TestDeleteMissingAndProtected(t *testing.T) {
	app, root := newApp(t)
	res, err := app.Delete(context.Background(), []string{filepath.Join(root, "missing.txt")}, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed == nil || res.Failed.Code != "not_found" {
		t.Fatalf("missing delete = %+v", res)
	}
	// Missing under trash mode also reports, never panics.
	res, err = app.Delete(context.Background(), []string{filepath.Join(root, "missing.txt")}, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed == nil {
		t.Fatal("trash of missing reported success")
	}
}

func TestDeleteSymlinkRemovesLinkOnly(t *testing.T) {
	app, root := newApp(t)
	target := filepath.Join(root, "real")
	mkdir(t, target)
	write(t, filepath.Join(target, "keep.txt"), "k")
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	res, err := app.Delete(context.Background(), []string{link}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("done = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(target, "keep.txt")); err != nil {
		t.Fatal("delete followed the link")
	}
}

func TestDeleteTrashUnavailable(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "f.txt"), "x")
	fm := trashFailFM{FileManager: repofiletree.NewLocal()}
	app := New(fm, nil, "linux", repocodeworkspace.Codec{})

	res, err := app.Delete(context.Background(), []string{filepath.Join(root, "f.txt")}, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed == nil || res.Failed.Code != "trash_unavailable" {
		t.Fatalf("failed = %+v", res.Failed)
	}
	// File untouched — trash_unavailable never falls back to delete.
	if _, err := os.Stat(filepath.Join(root, "f.txt")); err != nil {
		t.Fatal("file deleted despite trash_unavailable")
	}
}

type trashFailFM struct{ drepo.FileManager }

func (trashFailFM) Trash(string) error { return drepo.ErrTrashUnavailable }

// --- upload ----------------------------------------------------------

func TestUpload(t *testing.T) {
	app, root := newApp(t)

	e, err := app.Upload(context.Background(), root, "up.bin", "fail", strings.NewReader("data"))
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindFile || e.Size == nil || *e.Size != 4 {
		t.Fatalf("entry = %+v", e)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "up.bin")); string(got) != "data" {
		t.Fatal("uploaded content wrong")
	}

	// fail on a taken name answers before reading the body.
	exploding := &explodeReader{}
	_, err = app.Upload(context.Background(), root, "up.bin", "fail", exploding)
	if statusOf(t, err) != 409 || codeOf(t, err) != "name_exists" {
		t.Fatalf("upload conflict = %v", err)
	}
	if exploding.read {
		t.Fatal("body was read before the conflict answer")
	}

	// keep_both picks the next free name.
	e, err = app.Upload(context.Background(), root, "up.bin", "keep_both", strings.NewReader("v2"))
	if err != nil {
		t.Fatal(err)
	}
	if e.Name != "up (2).bin" {
		t.Fatalf("keep-both name = %q", e.Name)
	}

	// replace overwrites the file.
	e, err = app.Upload(context.Background(), root, "up.bin", "replace", strings.NewReader("v3"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "up.bin")); string(got) != "v3" {
		t.Fatal("replace upload wrong")
	}

	// replace onto a folder → folder_conflict.
	mkdir(t, filepath.Join(root, "adir"))
	_, err = app.Upload(context.Background(), root, "adir", "replace", strings.NewReader("x"))
	if statusOf(t, err) != 409 || codeOf(t, err) != "folder_conflict" {
		t.Fatalf("upload onto folder = %v", err)
	}

	// bad name → 400; a stream past the cap → 413 via ErrTooLarge (the
	// real 4 GiB stream is covered by the repository's WriteStream test —
	// here the port reports the sentinel directly).
	if _, err := app.Upload(context.Background(), root, "a/b", "fail", strings.NewReader("x")); statusOf(t, err) != 400 {
		t.Fatalf("slash name = %v", err)
	}
	bigApp := New(tooLargeFM{FileManager: repofiletree.NewLocal()}, nil, "linux", repocodeworkspace.Codec{})
	_, err = bigApp.Upload(context.Background(), root, "huge.bin", "fail", strings.NewReader("x"))
	if statusOf(t, err) != 413 {
		t.Fatalf("oversize = %v", err)
	}
}

type tooLargeFM struct{ drepo.FileManager }

func (tooLargeFM) WriteStream(context.Context, string, io.Reader, int64, bool) error {
	return drepo.ErrTooLarge
}

type explodeReader struct{ read bool }

func (e *explodeReader) Read(p []byte) (int, error) {
	e.read = true
	return 0, errors.New("body must not be read")
}

// --- text --------------------------------------------------------------

func TestReadText(t *testing.T) {
	app, root := newApp(t)
	write(t, filepath.Join(root, "note.txt"), "hello\r\nworld\n")

	tf, err := app.ReadText(context.Background(), filepath.Join(root, "note.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if tf.Text != "hello\r\nworld\n" {
		t.Fatalf("text = %q — CRLF must survive byte for byte", tf.Text)
	}
	if tf.Digest == "" {
		t.Fatal("empty digest")
	}
}

func TestReadTextRejections(t *testing.T) {
	app, root := newApp(t)
	mkdir(t, filepath.Join(root, "adir"))
	write(t, filepath.Join(root, "bin.dat"), string([]byte{0xff, 0xfe, 0x00}))
	write(t, filepath.Join(root, "nul.txt"), "a\x00b")
	write(t, filepath.Join(root, "big.txt"), strings.Repeat("x", dservice.TextMaxBytes+1))

	if _, err := app.ReadText(context.Background(), filepath.Join(root, "adir")); statusOf(t, err) != 400 {
		t.Fatalf("folder = %v", err)
	}
	if _, err := app.ReadText(context.Background(), filepath.Join(root, "bin.dat")); statusOf(t, err) != 400 || codeOf(t, err) != "not_text" {
		t.Fatalf("binary = %v", err)
	}
	if _, err := app.ReadText(context.Background(), filepath.Join(root, "nul.txt")); statusOf(t, err) != 400 || codeOf(t, err) != "not_text" {
		t.Fatalf("NUL = %v", err)
	}
	if _, err := app.ReadText(context.Background(), filepath.Join(root, "big.txt")); statusOf(t, err) != 413 {
		t.Fatalf("oversize = %v", err)
	}
	if _, err := app.ReadText(context.Background(), filepath.Join(root, "missing.txt")); statusOf(t, err) != 404 {
		t.Fatalf("missing = %v", err)
	}
	if _, err := app.ReadText(context.Background(), "relative"); statusOf(t, err) != 400 {
		t.Fatalf("relative = %v", err)
	}
}

func TestWriteText(t *testing.T) {
	app, root := newApp(t)
	p := filepath.Join(root, "note.txt")
	write(t, p, "original")
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}

	tf, err := app.ReadText(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := app.WriteText(context.Background(), p, "updated\n", tf.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if out.Text != "updated\n" || out.Digest == tf.Digest {
		t.Fatalf("out = %+v", out)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "updated\n" {
		t.Fatal("file not written")
	}
	info, _ := os.Stat(p)
	if info.Mode().Perm() != 0o600 {
		t.Fatal("mode not preserved")
	}

	// A stale digest → 409 file_changed, file untouched.
	_, err = app.WriteText(context.Background(), p, "clobber", tf.Digest)
	if statusOf(t, err) != 409 || codeOf(t, err) != "file_changed" {
		t.Fatalf("stale digest = %v", err)
	}
	got, _ = os.ReadFile(p)
	if string(got) != "updated\n" {
		t.Fatal("file_changed still wrote")
	}

	// Oversize text → 413; missing file → 404; folder → 400.
	if _, err := app.WriteText(context.Background(), p, strings.Repeat("x", dservice.TextMaxBytes+1), out.Digest); statusOf(t, err) != 413 {
		t.Fatalf("oversize text = %v", err)
	}
	if _, err := app.WriteText(context.Background(), filepath.Join(root, "missing.txt"), "x", "d"); statusOf(t, err) != 404 {
		t.Fatalf("missing write = %v", err)
	}
	mkdir(t, filepath.Join(root, "adir2"))
	if _, err := app.WriteText(context.Background(), filepath.Join(root, "adir2"), "x", "d"); statusOf(t, err) != 400 {
		t.Fatalf("folder write = %v", err)
	}
}

// --- review fixes ----------------------------------------------------

// protection guards rename, move, and delete only: copying a
// protected folder's contents elsewhere is allowed.
func TestTransferCopyOfProtectedPathAllowed(t *testing.T) {
	protectedDir := t.TempDir()
	write(t, filepath.Join(protectedDir, "f.txt"), "x")
	app, root := newApp(t, protectedDir)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)

	res, err := app.Transfer(context.Background(), "copy",
		[]string{filepath.Join(protectedDir, "f.txt")}, dst, "fail")
	if err != nil {
		t.Fatalf("copy of protected path = %v", err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("done = %+v", res.Done)
	}
	if _, err := os.Lstat(filepath.Join(dst, "f.txt")); err != nil {
		t.Fatal("copy did not land")
	}

	if _, err := app.Transfer(context.Background(), "move",
		[]string{protectedDir}, dst, "fail"); statusOf(t, err) != 400 || codeOf(t, err) != "protected_path" {
		t.Fatalf("move of protected path = %v, want 400 protected_path", err)
	}
}

// the keep-both naming rule on its tricky shapes.
func TestKeepBothNamingRule(t *testing.T) {
	cases := []struct {
		name  string
		isDir bool
		want  string
	}{
		{"My report v1.2 final.pdf", false, "My report v1.2 final (2).pdf"},
		{"x.tar.gz", false, "x (2).tar.gz"},
		{"a. long sentence", false, "a. long sentence (2)"},
		{".env", false, ".env (2)"},
		{".tar.gz", false, ".tar.gz (2)"},
		{"a.b", true, "a.b (2)"},
		{"plain", false, "plain (2)"},
		{"report.final.txt", false, "report.final (2).txt"},
	}
	for _, c := range cases {
		if got := keepBoth(c.name, c.isDir, 2); got != c.want {
			t.Errorf("keepBoth(%q, %v) = %q, want %q", c.name, c.isDir, got, c.want)
		}
	}

	// A 255-byte name with an early dot and a multi-byte stem: the
	// result must stay within the cap on a rune boundary.
	long := strings.Repeat("a", 100) + "." + strings.Repeat("b", 154)
	if len(long) != 255 {
		t.Fatalf("fixture len = %d", len(long))
	}
	got := keepBoth(long, false, 2)
	if len(got) > fileNameMax {
		t.Fatalf("keepBoth overflowed: %d bytes", len(got))
	}
	if !strings.HasSuffix(got, " (2)") {
		t.Fatalf("keepBoth lost its suffix: %q", got[len(got)-20:])
	}
	mb := strings.Repeat("é", 100) + ".txt"
	got = keepBoth(mb, false, 2)
	if !utf8.ValidString(got) {
		t.Fatal("keepBoth split a rune")
	}
	if got != strings.Repeat("é", 100)+" (2).txt" {
		t.Fatalf("multibyte keepBoth = %q", got)
	}
}

// a relative link left dangling by a move still reports its done
// entry: the entry falls back to Lstat instead of failing the action.
func TestTransferMoveLeavesDanglingLinkEntry(t *testing.T) {
	app, root := newApp(t)
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	mkdir(t, a)
	mkdir(t, b)
	write(t, filepath.Join(a, "gone.txt"), "x")
	link := filepath.Join(a, "link")
	if err := os.Symlink("gone.txt", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	res, err := app.Transfer(context.Background(), "move", []string{link}, b, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Failed != nil {
		t.Fatalf("res = %+v — dangling link reported as failure", res)
	}
	if res.Done[0].Name != "link" || res.Done[0].Kind != KindFile {
		t.Fatalf("done entry = %+v", res.Done[0])
	}
}

// a link that points at a folder counts as a folder for
// folder_conflict, on the transfer side and the upload side.
func TestFolderConflictFollowsLinks(t *testing.T) {
	app, root := newApp(t)
	realdir := filepath.Join(root, "realdir")
	mkdir(t, realdir)
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)
	if err := os.Symlink(realdir, filepath.Join(dst, "linkdir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	src := filepath.Join(root, "src")
	mkdir(t, src)
	write(t, filepath.Join(src, "linkdir"), "x")

	if _, err := app.Transfer(context.Background(), "copy",
		[]string{filepath.Join(src, "linkdir")}, dst, "replace"); statusOf(t, err) != 409 || codeOf(t, err) != "folder_conflict" {
		t.Fatalf("transfer replace over link-to-folder = %v", err)
	}
	if _, err := app.Upload(context.Background(), dst, "linkdir", "replace", strings.NewReader("x")); statusOf(t, err) != 409 || codeOf(t, err) != "folder_conflict" {
		t.Fatalf("upload replace over link-to-folder = %v", err)
	}
}

// the same cleaned path twice in one request is one entry.
func TestTransferAndDeleteDeduplicatePaths(t *testing.T) {
	app, root := newApp(t)
	src := filepath.Join(root, "f.txt")
	write(t, src, "x")
	dst := filepath.Join(root, "dst")
	mkdir(t, dst)

	res, err := app.Transfer(context.Background(), "copy",
		[]string{src, src, filepath.Join(root, ".", "f.txt")}, dst, "fail")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("copy done = %+v, want 1", res.Done)
	}

	res, err = app.Delete(context.Background(), []string{src, src}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 {
		t.Fatalf("delete done = %+v, want 1", res.Done)
	}
}

// failureDetail words each sentinel in plain English; unknown
// errors are a 500 that names the direction, not access_denied.
func TestFailureDetailAndIOErr(t *testing.T) {
	app, _ := newApp(t)
	p := "/tmp/f.txt"
	cases := []struct {
		err  error
		want string
	}{
		{fs.ErrNotExist, "no longer exists"},
		{fs.ErrPermission, "no permission"},
		{fs.ErrExist, "name is taken"},
		{drepo.ErrNoSpace, "the disk is full"},
		{drepo.ErrUnsupportedFile, "not a regular file or folder"},
	}
	for _, c := range cases {
		got := failureDetail("copy", p, c.err)
		if !strings.Contains(got, c.want) || !strings.HasSuffix(got, "f.txt") {
			t.Errorf("failureDetail(%v) = %q, want %q + name", c.err, got, c.want)
		}
	}
	if code := failureCode(drepo.ErrNoSpace); code != "no_space" {
		t.Errorf("failureCode(ErrNoSpace) = %q", code)
	}
	if code := failureCode(drepo.ErrUnsupportedFile); code != "unsupported_file" {
		t.Errorf("failureCode(ErrUnsupportedFile) = %q", code)
	}

	boom := errors.New("boom")
	if err := app.ioErr(boom, p, "write"); statusOf(t, err) != 500 ||
		!strings.Contains(err.Error(), "could not write") {
		t.Fatalf("unknown write error = %v", err)
	}
	if err := app.ioErr(boom, p, "read"); statusOf(t, err) != 500 ||
		!strings.Contains(err.Error(), "could not read") {
		t.Fatalf("unknown read error = %v", err)
	}
	if err := app.ioErr(drepo.ErrNoSpace, p, "write"); statusOf(t, err) != 507 || codeOf(t, err) != "no_space" {
		t.Fatalf("no space = %v, want 507 no_space", err)
	}
}

// WriteText refuses NUL as not_text, answers file_changed from the
// stat alone past 1 MiB, and a read-only file is access_denied rather
// than replaced through the rename.
func TestWriteTextReviewRules(t *testing.T) {
	app, root := newApp(t)
	p := filepath.Join(root, "note.txt")
	write(t, p, "hello")
	tf, err := app.ReadText(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := app.WriteText(context.Background(), p, "a\x00b", tf.Digest); statusOf(t, err) != 400 || codeOf(t, err) != "not_text" {
		t.Fatalf("NUL text = %v, want 400 not_text", err)
	}

	big := filepath.Join(root, "big.txt")
	write(t, big, strings.Repeat("x", dservice.TextMaxBytes+1))
	if _, err := app.WriteText(context.Background(), big, "x", "d"); statusOf(t, err) != 409 || codeOf(t, err) != "file_changed" {
		t.Fatalf("oversize current file = %v, want 409 file_changed", err)
	}

	ro := filepath.Join(root, "ro.txt")
	write(t, ro, "locked")
	rt, err := app.ReadText(context.Background(), ro)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(ro, 0o644)
	if _, err := app.WriteText(context.Background(), ro, "new", rt.Digest); statusOf(t, err) != 403 || codeOf(t, err) != "access_denied" {
		t.Fatalf("read-only write = %v, want 403 access_denied", err)
	}
	if got, _ := os.ReadFile(ro); string(got) != "locked" {
		t.Fatal("read-only file was replaced")
	}
}

// --- misc rules -------------------------------------------------------

func TestAbsolutePathRequired(t *testing.T) {
	app, _ := newApp(t)
	if _, err := app.Create(context.Background(), "rel", "x", "file"); statusOf(t, err) != 400 {
		t.Fatalf("create rel dir = %v", err)
	}
	if _, err := app.Rename(context.Background(), "rel/x", "y"); statusOf(t, err) != 400 {
		t.Fatalf("rename rel = %v", err)
	}
	if _, err := app.Transfer(context.Background(), "copy", []string{"rel/x"}, "/tmp", "fail"); statusOf(t, err) != 400 {
		t.Fatalf("transfer rel src = %v", err)
	}
	if _, err := app.Delete(context.Background(), []string{"rel/x"}, true); statusOf(t, err) != 400 {
		t.Fatalf("delete rel = %v", err)
	}
	if _, err := app.Upload(context.Background(), "rel", "x", "fail", strings.NewReader("x")); statusOf(t, err) != 400 {
		t.Fatalf("upload rel dir = %v", err)
	}
}

func TestListMeasuresFiveThousandQuickly(t *testing.T) {
	app, root := newApp(t)
	for i := range 5000 {
		write(t, filepath.Join(root, fmt.Sprintf("f%05d.txt", i)), "x")
	}
	start := time.Now()
	l, err := app.List(context.Background(), root, "", false, 0, 500)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if l.Total != 5000 {
		t.Fatalf("total = %d", l.Total)
	}
	t.Logf("5000-entry list: %v", elapsed)
	if elapsed > 200*time.Millisecond {
		t.Fatalf("5000-entry list took %v (>200ms)", elapsed)
	}
}

// BenchmarkList measures one page over a large directory — the pane's
// paging contract is that even 50,000 entries answer promptly.
func BenchmarkList(b *testing.B) {
	for _, n := range []int{5000, 50000} {
		b.Run(fmt.Sprintf("entries=%d", n), func(b *testing.B) {
			root := b.TempDir()
			fm := repofiletree.NewLocal()
			app := New(fm, nil, "linux", repocodeworkspace.Codec{})
			for i := range n {
				p := filepath.Join(root, fmt.Sprintf("f%06d.txt", i))
				if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
					b.Fatal(err)
				}
			}
			b.ResetTimer()
			for b.Loop() {
				if _, err := app.List(context.Background(), root, "", false, 0, 500); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// --- .code-workspace ------------------------------------------------

func wsProject(name, instructions string, pinned bool) valueobject.WorkspaceProject {
	return valueobject.WorkspaceProject{Name: &name, Instructions: &instructions, Pinned: &pinned}
}

func TestReadCodeWorkspaceResolvesAndSkipsInOrder(t *testing.T) {
	app, root := newApp(t)
	one := filepath.Join(root, "one")
	two := filepath.Join(root, "two")
	mkdir(t, one)
	mkdir(t, two)
	ws := filepath.Join(root, "team.code-workspace")
	write(t, ws, `{
  // comments are part of VS Code workspace files
  "folders": [
    {"path":"one"},
    {"path":"missing"},
    {"path":"https://example.test/remote"},
    {"path":"`+filepath.ToSlash(two)+`"},
    {"path":"./one"}
  ],
  "nusashell":{"name":"","pinned":false}
}`)

	out, err := app.ReadCodeWorkspace(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(out.Folders) != fmt.Sprint([]string{one, two}) {
		t.Fatalf("folders = %v, want %v", out.Folders, []string{one, two})
	}
	if fmt.Sprint(out.Skipped) != fmt.Sprint([]string{"missing", "https://example.test/remote"}) {
		t.Fatalf("skipped = %v", out.Skipped)
	}
	if out.Project.Name == nil || *out.Project.Name != "" || out.Project.Pinned == nil || *out.Project.Pinned != false {
		t.Fatalf("project scalars = %+v", out.Project)
	}
}

func TestReadCodeWorkspaceMalformedAndNoUsableRoots(t *testing.T) {
	app, root := newApp(t)
	bad := filepath.Join(root, "bad.code-workspace")
	write(t, bad, `{"folders":`)
	if _, err := app.ReadCodeWorkspace(context.Background(), bad); statusOf(t, err) != 400 {
		t.Fatalf("malformed status = %d err = %v", statusOf(t, err), err)
	}

	empty := filepath.Join(root, "empty.code-workspace")
	write(t, empty, `{"folders":[{"path":"missing"},{"path":"https://example.test/x"}]}`)
	if _, err := app.ReadCodeWorkspace(context.Background(), empty); statusOf(t, err) != 400 {
		t.Fatalf("no usable roots status = %d err = %v", statusOf(t, err), err)
	}
}

func TestWriteCodeWorkspaceCreateConflictAndConfirmedReplace(t *testing.T) {
	app, root := newApp(t)
	one := filepath.Join(root, "one")
	two := filepath.Join(root, "two")
	mkdir(t, one)
	mkdir(t, two)
	in := CodeWorkspaceSave{Dir: root, Name: "team.code-workspace", Folders: []string{one, two}, Project: wsProject("Team", "", false)}

	path, err := app.WriteCodeWorkspace(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(root, "team.code-workspace") {
		t.Fatalf("path = %q", path)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), `"path": "one"`) || !strings.Contains(string(first), `"name": "Team"`) {
		t.Fatalf("written workspace = %s", first)
	}

	_, err = app.WriteCodeWorkspace(context.Background(), in)
	if statusOf(t, err) != 409 || codeOf(t, err) != "name_exists" {
		t.Fatalf("second create err = %v", err)
	}
	digest, _ := apperror.ExtraFields(err)["digest"].(string)
	if digest == "" {
		t.Fatalf("name_exists lacks digest: %v", apperror.ExtraFields(err))
	}
	if _, err := app.WriteCodeWorkspace(context.Background(), CodeWorkspaceSave{Dir: root, Name: in.Name, Folders: in.Folders, Project: in.Project, Digest: "wrong"}); statusOf(t, err) != 409 || codeOf(t, err) != "file_changed" {
		t.Fatalf("stale digest err = %v", err)
	}
	before, _ := os.ReadFile(path)
	if string(before) != string(first) {
		t.Fatal("stale digest changed the file")
	}

	if _, err := app.WriteCodeWorkspace(context.Background(), CodeWorkspaceSave{Dir: root, Name: in.Name, Folders: []string{two, one}, Project: in.Project, Digest: digest}); err != nil {
		t.Fatal(err)
	}
	replaced, _ := os.ReadFile(path)
	text := string(replaced)
	if strings.Index(text, `"path": "two"`) > strings.Index(text, `"path": "one"`) {
		t.Fatalf("folder order not replaced: %s", text)
	}
}

func TestWriteCodeWorkspacePreservesSettingsAndRefusesMalformedExisting(t *testing.T) {
	app, root := newApp(t)
	folder := filepath.Join(root, "folder")
	mkdir(t, folder)
	target := filepath.Join(root, "team.code-workspace")
	write(t, target, `{
  "folders":[{"path":"old"}],
  "settings":{"editor.tabSize":2},
  "extensions":{"recommendations":["golang.go"]},
  "nusashell":{"name":"old"}
}`)
	tf, err := app.ReadText(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	in := CodeWorkspaceSave{Dir: root, Name: "team.code-workspace", Folders: []string{folder}, Project: wsProject("Team", "", false), Digest: tf.Digest}
	if _, err := app.WriteCodeWorkspace(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(target)
	text := string(data)
	if !strings.Contains(text, `"editor.tabSize": 2`) || !strings.Contains(text, `"extensions"`) {
		t.Fatalf("unrelated fields were not preserved: %s", text)
	}

	write(t, target, `{"settings":`)
	tf, err = app.ReadText(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	in.Digest = tf.Digest
	if _, err := app.WriteCodeWorkspace(context.Background(), in); statusOf(t, err) != 400 {
		t.Fatalf("malformed existing err = %v", err)
	}
	after, _ := os.ReadFile(target)
	if string(after) != `{"settings":` {
		t.Fatal("malformed existing file was overwritten")
	}
}

func TestWriteCodeWorkspaceRejectsInvalidInput(t *testing.T) {
	app, root := newApp(t)
	folder := filepath.Join(root, "folder")
	mkdir(t, folder)
	base := CodeWorkspaceSave{Dir: root, Name: "team.code-workspace", Folders: []string{folder}, Project: wsProject("Team", "", false)}

	bad := base
	bad.Name = "team.txt"
	if _, err := app.WriteCodeWorkspace(context.Background(), bad); statusOf(t, err) != 400 {
		t.Fatalf("suffix err = %v", err)
	}
	bad = base
	bad.Folders = nil
	if _, err := app.WriteCodeWorkspace(context.Background(), bad); statusOf(t, err) != 400 {
		t.Fatalf("zero folders err = %v", err)
	}
	bad = base
	bad.Folders = []string{"relative"}
	if _, err := app.WriteCodeWorkspace(context.Background(), bad); statusOf(t, err) != 400 {
		t.Fatalf("relative folder err = %v", err)
	}
	bad = base
	long := strings.Repeat("x", 16*1024+1)
	bad.Project.Instructions = &long
	if _, err := app.WriteCodeWorkspace(context.Background(), bad); statusOf(t, err) != 400 {
		t.Fatalf("long instructions err = %v", err)
	}
}
