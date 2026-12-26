package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// These tests run the real git binary in repositories under t.TempDir(). They
// do not run in parallel: hermetic sets the process environment.

func TestLocate(t *testing.T) {
	ctx := context.Background()
	local := Local{}

	t.Run("subfolder resolves to the repository root", func(t *testing.T) {
		root := repo(t)
		nested := filepath.Join(root, "a", "b")
		mkdir(t, nested)
		got, err := local.Locate(ctx, nested)
		if err != nil {
			t.Fatal(err)
		}
		assertSameDir(t, got.Root, root)
	})

	t.Run("nested repository answers for itself", func(t *testing.T) {
		outer := repo(t)
		inner := filepath.Join(outer, "inner")
		mkdir(t, inner)
		run(t, inner, "init", "--quiet")
		sub := filepath.Join(inner, "sub")
		mkdir(t, sub)
		got, err := local.Locate(ctx, sub)
		if err != nil {
			t.Fatal(err)
		}
		assertSameDir(t, got.Root, inner)
	})

	t.Run("plain folder is not a repository", func(t *testing.T) {
		hermetic(t)
		_, err := local.Locate(ctx, t.TempDir())
		assertUnavailable(t, err, dservice.GitNotRepo)
	})

	t.Run("missing folder", func(t *testing.T) {
		hermetic(t)
		_, err := local.Locate(ctx, filepath.Join(t.TempDir(), "gone"))
		assertUnavailable(t, err, dservice.GitMissingDir)
	})

	t.Run("git binary absent", func(t *testing.T) {
		dir := repo(t)
		absent := Local{LookPath: func(string) (string, error) { return "", exec.ErrNotFound }}
		_, err := absent.Locate(ctx, dir)
		assertUnavailable(t, err, dservice.GitMissingBinary)
		_, err = absent.Status(ctx, dir)
		assertUnavailable(t, err, dservice.GitMissingBinary)
	})
}

func TestStatus(t *testing.T) {
	t.Run("clean repository", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "base")
		st := readStatus(t, dir)
		if st.Root != dir || st.Branch != "main" || st.Detached || st.Upstream != "" || st.Truncated {
			t.Fatalf("status = %+v", st)
		}
		assertChanges(t, st.Changes)
	})

	t.Run("unborn repository", func(t *testing.T) {
		dir := repo(t)
		st := readStatus(t, dir)
		if st.Branch != "main" {
			t.Fatalf("branch = %q, want main", st.Branch)
		}
		assertChanges(t, st.Changes)

		write(t, dir, "new.txt", "n\n")
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "new.txt", Untracked: true})

		run(t, dir, "add", "new.txt")
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "new.txt", Index: "A"})
	})

	t.Run("detached HEAD", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "base")
		run(t, dir, "checkout", "--quiet", "--detach")
		st := readStatus(t, dir)
		if !st.Detached || st.Branch != "" {
			t.Fatalf("detached = %v, branch = %q", st.Detached, st.Branch)
		}
	})

	t.Run("upstream position", func(t *testing.T) {
		work, _ := remote(t)
		write(t, work, "b.txt", "b\n")
		commitAll(t, work, "ahead")
		st := readStatus(t, work)
		if st.Upstream != "origin/main" || st.Ahead != 1 || st.Behind != 0 {
			t.Fatalf("upstream %q ahead %d behind %d", st.Upstream, st.Ahead, st.Behind)
		}
	})

	t.Run("untracked folder lists files not the folder", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, ".gitignore", "*.log\n")
		write(t, dir, "dir/a.txt", "a\n")
		write(t, dir, "dir/sub/b.txt", "b\n")
		write(t, dir, "dir/c.log", "ignored\n")
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: ".gitignore", Untracked: true},
			dservice.GitChange{Path: "dir/a.txt", Untracked: true},
			dservice.GitChange{Path: "dir/sub/b.txt", Untracked: true},
		)
	})

	t.Run("empty untracked folder yields no path", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		mkdir(t, filepath.Join(dir, "empty"))
		assertChanges(t, readStatus(t, dir).Changes)
	})

	t.Run("nested repository folder is not an untracked path", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		nested := filepath.Join(dir, "vendor", "lib")
		mkdir(t, nested)
		run(t, nested, "init", "--quiet")
		write(t, nested, "pkg.go", "package lib\n")
		st := readStatus(t, dir)
		for _, c := range st.Changes {
			if c.Untracked && strings.HasSuffix(c.Path, "/") {
				t.Fatalf("untracked folder path %q, want only files", c.Path)
			}
		}
		// Files inside a nested repository belong to that repository's own reading.
		if len(st.Changes) != 0 {
			t.Fatalf("changes = %+v, want none from the nested repo", st.Changes)
		}
	})

	t.Run("combined working tree", func(t *testing.T) {
		dir := repo(t)
		for _, name := range []string{"staged.txt", "unstaged.txt", "both.txt", "deleted.txt"} {
			write(t, dir, name, "original\n")
		}
		commitAll(t, dir, "base")

		write(t, dir, "staged.txt", "changed\n")
		run(t, dir, "add", "staged.txt")
		write(t, dir, "unstaged.txt", "changed\n")
		write(t, dir, "both.txt", "indexed\n")
		run(t, dir, "add", "both.txt")
		write(t, dir, "both.txt", "worktree\n")
		write(t, dir, "added.txt", "new\n")
		run(t, dir, "add", "added.txt")
		if err := os.Remove(filepath.Join(dir, "deleted.txt")); err != nil {
			t.Fatal(err)
		}
		write(t, dir, "loose.txt", "untracked\n")
		write(t, dir, "newdir/x.txt", "x\n")
		write(t, dir, "newdir/y.txt", "y\n")

		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "staged.txt", Index: "M"},
			dservice.GitChange{Path: "unstaged.txt", Worktree: "M"},
			dservice.GitChange{Path: "both.txt", Index: "M", Worktree: "M"},
			dservice.GitChange{Path: "added.txt", Index: "A"},
			dservice.GitChange{Path: "deleted.txt", Worktree: "D"},
			dservice.GitChange{Path: "loose.txt", Untracked: true},
			dservice.GitChange{Path: "newdir/x.txt", Untracked: true},
			dservice.GitChange{Path: "newdir/y.txt", Untracked: true},
		)
	})

	t.Run("rename without rename detection is a delete and an add", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "old.txt", "same content\n")
		commitAll(t, dir, "base")
		run(t, dir, "mv", "old.txt", "new.txt")
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "old.txt", Index: "D"},
			dservice.GitChange{Path: "new.txt", Index: "A"},
		)
	})

	t.Run("unmerged path is one conflict record", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "c.txt", "base\n")
		commitAll(t, dir, "base")
		run(t, dir, "switch", "--quiet", "-c", "other")
		write(t, dir, "c.txt", "theirs\n")
		commitAll(t, dir, "theirs")
		run(t, dir, "switch", "--quiet", "main")
		write(t, dir, "c.txt", "ours\n")
		commitAll(t, dir, "ours")
		if out, err := gitOutput(dir, "merge", "--no-edit", "other"); err == nil {
			t.Fatalf("merge did not conflict: %s", out)
		}
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "c.txt", Conflict: true})
	})

	t.Run("staged delete that is also untracked reads twice", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "f.txt", "f\n")
		commitAll(t, dir, "base")
		run(t, dir, "rm", "--cached", "--quiet", "f.txt")
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "f.txt", Index: "D"},
			dservice.GitChange{Path: "f.txt", Untracked: true},
		)
	})

	t.Run("reading is capped at 2000 changes and keeps its headers", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		for i := range 2001 {
			write(t, dir, fmt.Sprintf("f%04d.txt", i), "x\n")
		}
		st := readStatus(t, dir)
		if len(st.Changes) != 2000 || !st.Truncated || st.Branch != "main" {
			t.Fatalf("changes %d, truncated %v, branch %q", len(st.Changes), st.Truncated, st.Branch)
		}
	})

	// The real porcelain bytes are cut at every offset. A partial record must
	// never be reported as a change: the reader keeps whole records only.
	t.Run("a reading cut at any byte keeps only whole records", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		write(t, dir, "one.txt", "1\n")
		write(t, dir, "two.txt", "2\n")
		raw := []byte(run(t, dir, "status", "--porcelain=v2", "--branch", "--no-renames", "--untracked-files=all", "-z"))
		full := parseStatus(dir, raw, false)
		if len(full.Changes) != 2 {
			t.Fatalf("full reading has %d changes, want 2", len(full.Changes))
		}
		for n := range len(raw) {
			for _, change := range parseStatus(dir, raw[:n], true).Changes {
				if !slices.Contains(full.Changes, change) {
					t.Fatalf("cut at byte %d kept a partial record %+v", n, change)
				}
			}
		}
	})
}

func TestStageUnstageRestore(t *testing.T) {
	ctx := context.Background()
	local := Local{}

	t.Run("stage and unstage a modification", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "base")
		write(t, dir, "a.txt", "b\n")
		if err := local.Stage(ctx, dir, []string{"a.txt"}); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "a.txt", Index: "M"})
		if err := local.Unstage(ctx, dir, []string{"a.txt"}); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "a.txt", Worktree: "M"})
	})

	t.Run("stage a deleted tracked file", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "gone.txt", "g\n")
		commitAll(t, dir, "base")
		if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
			t.Fatal(err)
		}
		if err := local.Stage(ctx, dir, []string{"gone.txt"}); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "gone.txt", Index: "D"})
	})

	// A staged deletion is named by its index path, which is gone, so git
	// matches the name as a pattern. "g?" then also matches the staged sibling
	// "gx", and without --literal-pathspecs unstaging g? would unstage gx too.
	t.Run("a name with glob characters touches only that file", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("'?' is not allowed in Windows file names")
		}
		dir := repo(t)
		write(t, dir, "g?", "original\n")
		write(t, dir, "gx", "original\n")
		commitAll(t, dir, "base")
		run(t, dir, "rm", "--quiet", "--", "g?")
		write(t, dir, "gx", "changed\n")
		run(t, dir, "add", "gx")
		if err := local.Unstage(ctx, dir, []string{"g?"}); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "g?", Worktree: "D"},
			dservice.GitChange{Path: "gx", Index: "M"},
		)
	})

	t.Run("unstage in a repository without a commit keeps the file on disk", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "u.txt", "u\n")
		if err := local.Stage(ctx, dir, []string{"u.txt"}); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "u.txt", Index: "A"})
		if err := local.Unstage(ctx, dir, []string{"u.txt"}); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "u.txt", Untracked: true})
		if got := readFile(t, dir, "u.txt"); got != "u\n" {
			t.Fatalf("file content = %q", got)
		}
	})

	t.Run("restore discards a working-tree change", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "base")
		write(t, dir, "a.txt", "scribble\n")
		if err := local.Restore(ctx, dir, []string{"a.txt"}); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes)
		if got := readFile(t, dir, "a.txt"); got != "a\n" {
			t.Fatalf("file content = %q", got)
		}
	})

	t.Run("restore refuses an untracked path", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		write(t, dir, "loose.txt", "l\n")
		assertGitError(t, local.Restore(ctx, dir, []string{"loose.txt"}))
	})

	t.Run("stage one file in a new folder leaves siblings untracked", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		write(t, dir, "newdir/a.txt", "a\n")
		write(t, dir, "newdir/b.txt", "b\n")
		if err := local.Stage(ctx, dir, []string{"newdir/a.txt"}); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "newdir/a.txt", Index: "A"},
			dservice.GitChange{Path: "newdir/b.txt", Untracked: true},
		)
	})

	t.Run("StageAll stages every file in a new folder", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		write(t, dir, "newdir/a.txt", "a\n")
		write(t, dir, "newdir/b.txt", "b\n")
		if err := local.StageAll(ctx, dir); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "newdir/a.txt", Index: "A"},
			dservice.GitChange{Path: "newdir/b.txt", Index: "A"},
		)
	})

	t.Run("StageAll stages a modify, a delete, and an untracked file at once", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "mod.txt", "a\n")
		write(t, dir, "gone.txt", "g\n")
		commitAll(t, dir, "base")
		write(t, dir, "mod.txt", "b\n")
		if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
			t.Fatal(err)
		}
		write(t, dir, "new.txt", "n\n")
		if err := local.StageAll(ctx, dir); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "gone.txt", Index: "D"},
			dservice.GitChange{Path: "mod.txt", Index: "M"},
			dservice.GitChange{Path: "new.txt", Index: "A"},
		)
	})

	t.Run("StageAll honors .gitignore", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, ".gitignore", "ignored/\n")
		commitAll(t, dir, "base")
		write(t, dir, "ignored/scratch.txt", "x\n")
		write(t, dir, "kept.txt", "k\n")
		if err := local.StageAll(ctx, dir); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "kept.txt", Index: "A"})
	})

	t.Run("UnstageAll drops every index change and keeps the work tree", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		write(t, dir, "b.txt", "b\n")
		commitAll(t, dir, "base")
		write(t, dir, "a.txt", "a2\n")
		write(t, dir, "c.txt", "c\n")
		if err := local.StageAll(ctx, dir); err != nil {
			t.Fatal(err)
		}
		if err := local.UnstageAll(ctx, dir); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "a.txt", Worktree: "M"},
			dservice.GitChange{Path: "c.txt", Untracked: true},
		)
		if got := readFile(t, dir, "a.txt"); got != "a2\n" {
			t.Fatalf("work tree lost its change: %q", got)
		}
	})

	t.Run("UnstageAll on a repository without a commit empties the index", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "u.txt", "u\n")
		write(t, dir, "v.txt", "v\n")
		if err := local.StageAll(ctx, dir); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "u.txt", Index: "A"},
			dservice.GitChange{Path: "v.txt", Index: "A"},
		)
		if err := local.UnstageAll(ctx, dir); err != nil {
			t.Fatal(err)
		}
		assertChanges(t, readStatus(t, dir).Changes,
			dservice.GitChange{Path: "u.txt", Untracked: true},
			dservice.GitChange{Path: "v.txt", Untracked: true},
		)
		if got := readFile(t, dir, "u.txt"); got != "u\n" {
			t.Fatalf("file content = %q", got)
		}
		// Nothing left in the index: a second UnstageAll is a no-op, not
		// git's "pathspec did not match" refusal.
		if err := local.UnstageAll(ctx, dir); err != nil {
			t.Fatalf("UnstageAll on an empty index: %v", err)
		}
	})
}

func TestDelete(t *testing.T) {
	ctx := context.Background()
	local := Local{}

	t.Run("refuses an untracked folder and removes nothing", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "keep.txt", "k\n")
		commitAll(t, dir, "base")
		write(t, dir, "newdir/x.txt", "x\n")
		write(t, dir, "newdir/sub/y.txt", "y\n")
		assertRefusal(t, local.Delete(ctx, dir, []string{"newdir/"}), "is a folder")
		mustExist(t, filepath.Join(dir, "newdir", "x.txt"))
		mustExist(t, filepath.Join(dir, "newdir", "sub", "y.txt"))
	})

	t.Run("refuses a folder when a valid untracked file is in the same batch", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "keep.txt", "k\n")
		commitAll(t, dir, "base")
		write(t, dir, "loose.txt", "l\n")
		mkdir(t, filepath.Join(dir, "newdir"))
		assertRefusal(t, local.Delete(ctx, dir, []string{"loose.txt", "newdir/"}), "is a folder")
		mustExist(t, filepath.Join(dir, "loose.txt"))
	})

	t.Run("removes one untracked file in a new folder", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "keep.txt", "k\n")
		commitAll(t, dir, "base")
		write(t, dir, "newdir/x.txt", "x\n")
		write(t, dir, "newdir/y.txt", "y\n")
		if err := local.Delete(ctx, dir, []string{"newdir/x.txt"}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "newdir", "x.txt")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("x.txt survived: %v", err)
		}
		mustExist(t, filepath.Join(dir, "newdir", "y.txt"))
		assertChanges(t, readStatus(t, dir).Changes, dservice.GitChange{Path: "newdir/y.txt", Untracked: true})
	})

	t.Run("refuses a tracked file and leaves it on disk", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "tracked.txt", "t\n")
		commitAll(t, dir, "base")
		assertRefusal(t, local.Delete(ctx, dir, []string{"tracked.txt"}), "tracked by git")
		if got := readFile(t, dir, "tracked.txt"); got != "t\n" {
			t.Fatalf("tracked file changed: %q", got)
		}
	})

	t.Run("refuses a folder that holds a tracked file", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "sub/tracked.txt", "t\n")
		commitAll(t, dir, "base")
		write(t, dir, "sub/loose.txt", "l\n")
		assertRefusal(t, local.Delete(ctx, dir, []string{"sub"}), "tracked by git")
		mustExist(t, filepath.Join(dir, "sub", "tracked.txt"))
		mustExist(t, filepath.Join(dir, "sub", "loose.txt"))
	})

	t.Run("a refusal in a batch removes nothing", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "tracked.txt", "t\n")
		commitAll(t, dir, "base")
		write(t, dir, "untracked.txt", "u\n")
		assertRefusal(t, local.Delete(ctx, dir, []string{"untracked.txt", "tracked.txt"}), "tracked by git")
		mustExist(t, filepath.Join(dir, "untracked.txt"))
	})

	// The victim is a real file outside the repository. Paths are refused before
	// anything is removed, so a regression here cannot touch anything real.
	t.Run("refuses paths that leave the root", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		victim := filepath.Join(t.TempDir(), "victim.txt")
		if err := os.WriteFile(victim, []byte("v\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(dir, victim)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{filepath.ToSlash(rel), victim, "sub/../" + filepath.ToSlash(rel)} {
			assertRefusal(t, local.Delete(ctx, dir, []string{p}), "outside the repository")
			mustExist(t, victim)
		}
	})

	t.Run("refuses git's own metadata", func(t *testing.T) {
		dir := repo(t)
		assertRefusal(t, local.Delete(ctx, dir, []string{".git"}), "git's own metadata")
		assertRefusal(t, local.Delete(ctx, dir, []string{".git/config"}), "git's own metadata")
		mustExist(t, filepath.Join(dir, ".git", "config"))
	})

	// Without the link check, RemoveAll would follow link into outside and
	// delete victim, so victim's survival is the property under test.
	t.Run("refuses a path through a symbolic link", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symbolic links need privileges on Windows")
		}
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		outside := t.TempDir()
		victim := filepath.Join(outside, "victim.txt")
		if err := os.WriteFile(victim, []byte("v\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		assertRefusal(t, local.Delete(ctx, dir, []string{"link/victim.txt"}), "symbolic link")
		mustExist(t, victim)
	})

	t.Run("removes a symbolic link itself, not its target", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symbolic links need privileges on Windows")
		}
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		outside := t.TempDir()
		victim := filepath.Join(outside, "victim.txt")
		if err := os.WriteFile(victim, []byte("v\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		if err := local.Delete(ctx, dir, []string{"link"}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "link")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("link survived: %v", err)
		}
		mustExist(t, victim)
	})
}

func TestContent(t *testing.T) {
	t.Run("index, HEAD, and worktree hold their own text", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "f.txt", "one\n")
		commitAll(t, dir, "base")
		write(t, dir, "f.txt", "two\n")
		run(t, dir, "add", "f.txt")
		write(t, dir, "f.txt", "three\n")
		expectText(t, dir, "f.txt", dservice.GitHead, "one\n")
		expectText(t, dir, "f.txt", dservice.GitIndex, "two\n")
		expectText(t, dir, "f.txt", dservice.GitWorktree, "three\n")
	})

	t.Run("untracked path is missing at the index and at HEAD", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		write(t, dir, "loose.txt", "l\n")
		for _, rev := range []dservice.GitRevision{dservice.GitIndex, dservice.GitHead} {
			if f := readContent(t, dir, "loose.txt", rev, 1000); !f.Missing {
				t.Fatalf("%s: %+v, want Missing", rev, f)
			}
		}
	})

	t.Run("worktree-deleted path is missing in the worktree but present at HEAD", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "kept.txt", "k\n")
		commitAll(t, dir, "base")
		if err := os.Remove(filepath.Join(dir, "kept.txt")); err != nil {
			t.Fatal(err)
		}
		expectText(t, dir, "kept.txt", dservice.GitHead, "k\n")
		if f := readContent(t, dir, "kept.txt", dservice.GitWorktree, 1000); !f.Missing {
			t.Fatalf("worktree: %+v, want Missing", f)
		}
	})

	t.Run("binary content reads without text", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "blob.bin", "head\x00tail")
		commitAll(t, dir, "base")
		for _, rev := range []dservice.GitRevision{dservice.GitHead, dservice.GitWorktree} {
			if f := readContent(t, dir, "blob.bin", rev, 1000); !f.Binary || f.Text != "" || string(f.Bytes) != "head\x00tail" || f.MediaType != "application/octet-stream" {
				t.Fatalf("%s: %+v, want Binary without text", rev, f)
			}
		}
	})

	t.Run("media content keeps its bytes and detected type", func(t *testing.T) {
		dir := repo(t)
		png := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 16))
		writeBytes(t, dir, "picture.png", png)
		commitAll(t, dir, "base")
		f := readContent(t, dir, "picture.png", dservice.GitHead, 1000)
		if !f.Binary || f.Text != "" || string(f.Bytes) != string(png) || f.MediaType != "image/png" {
			t.Fatalf("media content = %+v, want binary image/png with original bytes", f)
		}
	})

	t.Run("an SVG is text that previews as an image", func(t *testing.T) {
		dir := repo(t)
		svg := `<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"><rect width="8" height="8" fill="#dc3344"/></svg>`
		write(t, dir, "icon.svg", svg)
		commitAll(t, dir, "base")
		f := readContent(t, dir, "icon.svg", dservice.GitHead, 1000)
		if f.Binary || f.Text != svg || f.MediaType != "image/svg+xml" {
			t.Fatalf("svg content = %+v, want text image/svg+xml with the source", f)
		}
	})

	t.Run("a .svg that is really a PNG keeps the type its bytes report", func(t *testing.T) {
		dir := repo(t)
		png := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 16))
		writeBytes(t, dir, "mislabelled.svg", png)
		commitAll(t, dir, "base")
		f := readContent(t, dir, "mislabelled.svg", dservice.GitHead, 1000)
		if !f.Binary || f.MediaType != "image/png" {
			t.Fatalf("mislabelled svg = %+v, want binary image/png", f)
		}
	})

	t.Run("content over the limit is cut to exactly the limit", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "long.txt", strings.Repeat("x", 100))
		commitAll(t, dir, "base")
		for _, rev := range []dservice.GitRevision{dservice.GitHead, dservice.GitWorktree} {
			f := readContent(t, dir, "long.txt", rev, 10)
			if !f.Truncated || f.Text != strings.Repeat("x", 10) {
				t.Fatalf("%s: truncated %v, text %q", rev, f.Truncated, f.Text)
			}
		}
	})

	t.Run("content exactly at the limit is not truncated", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "exact.txt", strings.Repeat("x", 100))
		commitAll(t, dir, "base")
		for _, rev := range []dservice.GitRevision{dservice.GitHead, dservice.GitWorktree} {
			f := readContent(t, dir, "exact.txt", rev, 100)
			if f.Truncated || len(f.Text) != 100 {
				t.Fatalf("%s: truncated %v, length %d", rev, f.Truncated, len(f.Text))
			}
		}
	})

	t.Run("a symbolic link reads as its target", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symbolic links need privileges on Windows")
		}
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		if err := os.Symlink("target.txt", filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		if f := readContent(t, dir, "link", dservice.GitWorktree, 100); f.Text != "target.txt" {
			t.Fatalf("link reads %+v, want its target text", f)
		}
	})

	t.Run("a worktree read through a symbolic link is refused", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symbolic links need privileges on Windows")
		}
		dir := repo(t)
		write(t, dir, "seed.txt", "s\n")
		commitAll(t, dir, "base")
		outside := t.TempDir()
		write(t, outside, "secret.txt", "s3cret\n")
		if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		_, err := Local{}.Content(context.Background(), dir, "link/secret.txt", dservice.GitWorktree, 100)
		assertRefusal(t, err, "symbolic link")
	})

	t.Run("a folder is not content", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "sub/x.txt", "x\n")
		commitAll(t, dir, "base")
		assertRefusal(t, errOf((Local{}).Content(context.Background(), dir, "sub", dservice.GitWorktree, 100)), "is a folder")
	})
}

func TestStaged(t *testing.T) {
	ctx := context.Background()
	local := Local{}

	t.Run("staged modification reads as a unified diff", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "f.txt", "one\n")
		commitAll(t, dir, "base")
		write(t, dir, "f.txt", "one\ntwo\n")
		run(t, dir, "add", "f.txt")
		diff, _, err := local.Staged(ctx, dir, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"diff --git a/f.txt b/f.txt", "+two"} {
			if !strings.Contains(diff, want) {
				t.Fatalf("diff lacks %q:\n%s", want, diff)
			}
		}
	})

	t.Run("repository without a commit reads the whole index as additions", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "first.txt", "first\n")
		run(t, dir, "add", "first.txt")
		diff, _, err := local.Staged(ctx, dir, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"new file mode", "+first"} {
			if !strings.Contains(diff, want) {
				t.Fatalf("diff lacks %q:\n%s", want, diff)
			}
		}
	})

	t.Run("limit cuts a large diff", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "big.txt", strings.Repeat("line\n", 1000))
		commitAll(t, dir, "base")
		write(t, dir, "big.txt", strings.Repeat("changed\n", 1000))
		run(t, dir, "add", "big.txt")
		diff, cut, err := local.Staged(ctx, dir, 200)
		if err != nil {
			t.Fatal(err)
		}
		if len(diff) != 200 || !cut {
			t.Fatalf("diff is %d bytes (cut %v), want the 200-byte limit marked cut", len(diff), cut)
		}
	})
}

func TestStagedStat(t *testing.T) {
	ctx := context.Background()
	local := Local{}

	t.Run("counts added and deleted lines per staged file", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "one\ntwo\nthree\n")
		commitAll(t, dir, "base")
		write(t, dir, "a.txt", "one\nTWO\nthree\nfour\n")
		write(t, dir, "dir with space/b.txt", "new\nfile\n")
		write(t, dir, "img.bin", "a\x00b\n")
		run(t, dir, "add", "--all")
		stats, err := local.StagedStat(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		byPath := map[string]dservice.GitStat{}
		for _, st := range stats {
			byPath[st.Path] = st
		}
		if st := byPath["a.txt"]; st.Added != 2 || st.Deleted != 1 || st.Binary {
			t.Fatalf("a.txt stat = %+v, want +2 -1 text", st)
		}
		if st := byPath["dir with space/b.txt"]; st.Added != 2 || st.Deleted != 0 || st.Binary {
			t.Fatalf("spaced path stat = %+v, want +2 -0 text", st)
		}
		if st := byPath["img.bin"]; !st.Binary {
			t.Fatalf("img.bin stat = %+v, want binary", st)
		}
	})
}

func TestRecentCommits(t *testing.T) {
	ctx := context.Background()
	local := Local{}

	t.Run("unborn head answers empty without error", func(t *testing.T) {
		dir := repo(t)
		got, err := local.RecentCommits(ctx, dir, 8)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("unborn head gave %d commits", len(got))
		}
	})

	t.Run("the root commit is excluded, newest first, bodies kept", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "root commit")
		write(t, dir, "b.txt", "b\n")
		run(t, dir, "add", "b.txt")
		run(t, dir, "commit", "--quiet", "-m", "second", "-m", "second body\nsecond line")
		write(t, dir, "c.txt", "c\n")
		run(t, dir, "add", "c.txt")
		run(t, dir, "commit", "--quiet", "-m", "third")
		got, err := local.RecentCommits(ctx, dir, 8)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d commits, want 2 (root excluded): %+v", len(got), got)
		}
		if got[0].Subject != "third" {
			t.Fatalf("first commit = %q, want newest \"third\"", got[0].Subject)
		}
		if got[1].Subject != "second" || !strings.Contains(got[1].Body, "second body") || !strings.Contains(got[1].Body, "second line") {
			t.Fatalf("second commit = %+v, want subject and multi-line body", got[1])
		}
	})

	t.Run("a repository with only the root commit answers empty", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "only commit")
		got, err := local.RecentCommits(ctx, dir, 8)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("root-only repo gave %d commits", len(got))
		}
	})
}

func TestCommit(t *testing.T) {
	ctx := context.Background()
	local := Local{}

	t.Run("commit returns its hash and subject and leaves the tree clean", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		run(t, dir, "add", "a.txt")
		got, err := local.Commit(ctx, dir, "Add the thing\n\nWith a body.")
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.TrimSpace(run(t, dir, "rev-parse", "--short", "HEAD")); got.Hash != want {
			t.Fatalf("hash %q, want %q", got.Hash, want)
		}
		if got.Subject != "Add the thing" {
			t.Fatalf("subject %q", got.Subject)
		}
		assertChanges(t, readStatus(t, dir).Changes)
	})

	t.Run("empty message is git's refusal and makes no commit", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "base")
		write(t, dir, "b.txt", "b\n")
		run(t, dir, "add", "b.txt")
		before := commitCount(t, dir)
		refusal := assertGitError(t, errOf(local.Commit(ctx, dir, "")))
		if !strings.Contains(refusal.Message, "empty commit message") {
			t.Fatalf("message %q", refusal.Message)
		}
		if after := commitCount(t, dir); after != before {
			t.Fatalf("commit count %s, want %s", after, before)
		}
	})

	// git prints the status to stdout even with --quiet, and its verdict comes
	// last. The status here is longer than the message bound, so the message
	// must keep the end of the output, where the verdict is.
	t.Run("nothing staged keeps git's verdict from a long status", func(t *testing.T) {
		dir := repo(t)
		var names []string
		for i := range 150 {
			names = append(names, fmt.Sprintf("a-rather-long-file-name-for-the-status-listing-%03d.txt", i))
		}
		for _, name := range names {
			write(t, dir, name, "before\n")
		}
		commitAll(t, dir, "base")
		for _, name := range names {
			write(t, dir, name, "after\n")
		}
		refusal := assertGitError(t, errOf(local.Commit(ctx, dir, "Nothing staged")))
		if !strings.Contains(refusal.Message, "no changes added to commit") {
			t.Fatalf("message lacks git's verdict: %.200q...", refusal.Message)
		}
		if len(refusal.Message) > 4000 {
			t.Fatalf("message is %d bytes, want at most 4000", len(refusal.Message))
		}
	})

	t.Run("refusing pre-commit hook reports its output", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		run(t, dir, "add", "a.txt")
		hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
		mkdir(t, filepath.Dir(hook))
		if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'lint failed: fix a.txt' >&2\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		refusal := assertGitError(t, errOf(local.Commit(ctx, dir, "Blocked")))
		if !strings.Contains(refusal.Message, "lint failed: fix a.txt") {
			t.Fatalf("message %q", refusal.Message)
		}
	})
}

func TestPushAndPull(t *testing.T) {
	ctx := context.Background()
	local := Local{}

	t.Run("push without an upstream is refused", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "a.txt", "a\n")
		commitAll(t, dir, "base")
		bare := t.TempDir()
		run(t, bare, "init", "--quiet", "--bare")
		run(t, dir, "remote", "add", "origin", bare)
		refusal := assertGitError(t, errOf(local.Push(ctx, dir)))
		if !strings.Contains(refusal.Message, "no upstream branch") {
			t.Fatalf("message %q", refusal.Message)
		}
	})

	t.Run("push sends the branch to its upstream", func(t *testing.T) {
		work, bare := remote(t)
		write(t, work, "b.txt", "b\n")
		commitAll(t, work, "second")
		if _, err := local.Push(ctx, work); err != nil {
			t.Fatal(err)
		}
		if got, want := remoteHead(t, bare), head(t, work); got != want {
			t.Fatalf("remote main is %s, want local HEAD %s", got, want)
		}
	})

	t.Run("pull fast-forwards from upstream", func(t *testing.T) {
		work, bare := remote(t)
		other := clone(t, bare)
		write(t, other, "c.txt", "c\n")
		commitAll(t, other, "from elsewhere")
		run(t, other, "push", "--quiet")
		if _, err := local.Pull(ctx, work); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, work, "c.txt"); got != "c\n" {
			t.Fatalf("c.txt = %q after pull", got)
		}
		if got, want := head(t, work), remoteHead(t, bare); got != want {
			t.Fatalf("HEAD %s, want remote main %s", got, want)
		}
	})

	t.Run("diverged pull is refused and leaves HEAD alone", func(t *testing.T) {
		work, bare := remote(t)
		other := clone(t, bare)
		write(t, other, "remote.txt", "r\n")
		commitAll(t, other, "remote side")
		run(t, other, "push", "--quiet")
		write(t, work, "local.txt", "l\n")
		commitAll(t, work, "local side")
		before := head(t, work)
		refusal := assertGitError(t, errOf(local.Pull(ctx, work)))
		if !strings.Contains(refusal.Message, "Not possible to fast-forward") {
			t.Fatalf("message %q", refusal.Message)
		}
		if after := head(t, work); after != before {
			t.Fatalf("HEAD moved from %s to %s", before, after)
		}
	})
}

// A deadline already past ends the call with the context's own error. It is
// not git's refusal, so it carries no *GitError.
func TestCancelledContext(t *testing.T) {
	dir := repo(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := Local{}.Status(ctx, dir)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if _, ok := errors.AsType[*dservice.GitError](err); ok {
		t.Fatal("a cancelled read reported git's refusal")
	}
}

// hermetic points git at a config of the test's own, so the owner's global
// config cannot change what these tests observe. It sets only the identity
// that commits need and the default branch the tests name. The ceiling keeps
// discovery inside the test's temp root, so no enclosing checkout answers for
// a plain folder.
func hermetic(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	config := filepath.Join(home, "gitconfig")
	body := "[user]\n\tname = NusaShell Test\n\temail = test@example.invalid\n" +
		"[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"
	if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(home))
}

// repo makes an empty repository in a fresh temp folder and returns its path.
func repo(t *testing.T) string {
	t.Helper()
	hermetic(t)
	dir := t.TempDir()
	run(t, dir, "init", "--quiet")
	return dir
}

// remote makes a work repository with one commit pushed to a bare remote as
// its upstream, and returns both paths.
func remote(t *testing.T) (work, bare string) {
	t.Helper()
	work = repo(t)
	write(t, work, "a.txt", "a\n")
	commitAll(t, work, "base")
	bare = t.TempDir()
	run(t, bare, "init", "--quiet", "--bare")
	run(t, work, "remote", "add", "origin", bare)
	run(t, work, "push", "--quiet", "-u", "origin", "main")
	return work, bare
}

// clone makes a second working copy of bare.
func clone(t *testing.T, bare string) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "clone", "--quiet", bare, ".")
	return dir
}

// run executes git in dir, fails the test when git refuses, and returns stdout.
func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOutput(dir, args...)
	if err != nil {
		stderr := ""
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			stderr = string(exit.Stderr)
		}
		t.Fatalf("git %s (in %s): %v\n%s", strings.Join(args, " "), dir, err, stderr)
	}
	return out
}

// gitOutput runs git in dir and returns stdout with git's exit error.
func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}

// errOf discards a successful value so a call can be passed to assertGitError.
func errOf[T any](_ T, err error) error { return err }

// write creates or replaces rel under dir, making its parent folders.
func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	mkdir(t, filepath.Dir(full))
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeBytes(t *testing.T, dir, rel string, content []byte) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	mkdir(t, filepath.Dir(full))
	if err := os.WriteFile(full, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

// commitAll stages every change under dir and commits it.
func commitAll(t *testing.T, dir, message string) {
	t.Helper()
	run(t, dir, "add", "--all")
	run(t, dir, "commit", "--quiet", "-m", message)
}

func readStatus(t *testing.T, dir string) dservice.GitStatus {
	t.Helper()
	st, err := Local{}.Status(context.Background(), dir)
	if err != nil {
		t.Fatalf("Status(%s): %v", dir, err)
	}
	return st
}

func readContent(t *testing.T, dir, rel string, rev dservice.GitRevision, limit int) dservice.GitFile {
	t.Helper()
	f, err := Local{}.Content(context.Background(), dir, rel, rev, limit)
	if err != nil {
		t.Fatalf("Content(%s, %s): %v", rel, rev, err)
	}
	return f
}

// expectText fails unless rel reads at rev as exactly want, within a generous bound.
func expectText(t *testing.T, dir, rel string, rev dservice.GitRevision, want string) {
	t.Helper()
	if f := readContent(t, dir, rel, rev, 1000); f.Missing || f.Binary || f.Truncated || f.Text != want {
		t.Fatalf("%s at %s: %+v, want text %q", rel, rev, f, want)
	}
}

func readFile(t *testing.T, dir, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("%s should exist: %v", path, err)
	}
}

func head(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(run(t, dir, "rev-parse", "HEAD"))
}

func remoteHead(t *testing.T, bare string) string {
	t.Helper()
	return strings.TrimSpace(run(t, bare, "rev-parse", "refs/heads/main"))
}

func commitCount(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(run(t, dir, "rev-list", "--count", "HEAD"))
}

// assertChanges compares the changes a reading holds with want, ignoring order.
// A path that appears twice (a staged delete beside an untracked copy) must
// appear twice in want as well.
func assertChanges(t *testing.T, got []dservice.GitChange, want ...dservice.GitChange) {
	t.Helper()
	g, w := sortedChanges(got), sortedChanges(want)
	if !slices.Equal(g, w) {
		t.Fatalf("changes\n got: %+v\nwant: %+v", g, w)
	}
}

func sortedChanges(changes []dservice.GitChange) []dservice.GitChange {
	out := slices.Clone(changes)
	key := func(c dservice.GitChange) string { return fmt.Sprintf("%+v", c) }
	slices.SortFunc(out, func(a, b dservice.GitChange) int {
		return strings.Compare(key(a), key(b))
	})
	return out
}

// assertUnavailable fails unless err is the port's unavailable error with reason.
func assertUnavailable(t *testing.T, err error, reason string) {
	t.Helper()
	u, ok := errors.AsType[*dservice.GitUnavailable](err)
	if !ok || u.Reason != reason {
		t.Fatalf("want GitUnavailable(%s), got %v", reason, err)
	}
}

// assertGitError fails unless err is git's refusal, and returns it.
func assertGitError(t *testing.T, err error) *dservice.GitError {
	t.Helper()
	refusal, ok := errors.AsType[*dservice.GitError](err)
	if !ok {
		t.Fatalf("want *GitError, got %v", err)
	}
	return refusal
}

// assertRefusal fails unless err is git's refusal whose message carries
// phrase, so the test knows which of the adapter's checks refused the path.
func assertRefusal(t *testing.T, err error, phrase string) {
	t.Helper()
	refusal := assertGitError(t, err)
	if !strings.Contains(refusal.Message, phrase) {
		t.Fatalf("refusal %q lacks %q", refusal.Message, phrase)
	}
}

// assertSameDir compares two folder paths after resolving links, since git
// reports the real path of a root.
func assertSameDir(t *testing.T, got, want string) {
	t.Helper()
	g, errG := filepath.EvalSymlinks(got)
	w, errW := filepath.EvalSymlinks(want)
	if errG != nil || errW != nil || g != w {
		t.Fatalf("root %q (%v), want %q (%v)", got, errG, want, errW)
	}
}
