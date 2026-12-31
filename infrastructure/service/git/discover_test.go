package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func initRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init %s: %v: %s", dir, err, out)
	}
	return dir
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverFindsNestedReposAndHonorsIgnore(t *testing.T) {
	root := t.TempDir()
	outside := initRepo(t, t.TempDir())
	want := []string{}
	for _, name := range []string{"repo1", "repo2", "repo3", "repo4", "repo5"} {
		want = append(want, initRepo(t, filepath.Join(root, name)))
	}
	a := initRepo(t, filepath.Join(root, "a"))
	writeFile(t, filepath.Join(a, ".gitignore"), "B/\nnode_modules/\n")
	initRepo(t, filepath.Join(a, "B"))
	initRepo(t, filepath.Join(a, "node_modules", "pkg"))
	want = append(want, a, initRepo(t, filepath.Join(a, "src", "child")))
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "plain", "note.txt"), "no repo here")

	got, err := Local{}.Discover(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	gotSorted := slices.Clone(got.Repos)
	slices.Sort(gotSorted)
	if !slices.Equal(gotSorted, want) {
		t.Fatalf("repos = %v\nwant    %v", gotSorted, want)
	}
}

func TestDiscoverFromInsideRepoKeepsItsIgnoreRules(t *testing.T) {
	repo := initRepo(t, t.TempDir())
	writeFile(t, filepath.Join(repo, ".gitignore"), "vendor/\n")
	initRepo(t, filepath.Join(repo, "vendor", "dep"))
	initRepo(t, filepath.Join(repo, "tools", "kit"))

	got, err := Local{}.Discover(context.Background(), filepath.Join(repo, "tools"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Repos, []string{filepath.Join(repo, "tools", "kit")}) {
		t.Fatalf("repos under tools = %v", got.Repos)
	}
}

func TestDiscoverKeepsScanningPastAnUnreadableRepository(t *testing.T) {
	root := t.TempDir()
	broken := filepath.Join(root, "broken")
	writeFile(t, filepath.Join(broken, ".git"), "gitdir: /nonexistent/elsewhere\n")
	ok := initRepo(t, filepath.Join(root, "ok"))

	got, err := Local{}.Discover(context.Background(), root)
	if err != nil {
		t.Fatalf("one unreadable repository failed the whole scan: %v", err)
	}
	slices.Sort(got.Repos)
	if !slices.Equal(got.Repos, []string{broken, ok}) {
		t.Fatalf("repos = %v", got.Repos)
	}
}

func TestDiscoverSkipsDependencyDirsButKeepsHiddenOnes(t *testing.T) {
	root := t.TempDir()
	initRepo(t, filepath.Join(root, "node_modules", "pkg"))
	initRepo(t, filepath.Join(root, ".venv", "lib"))
	hidden := initRepo(t, filepath.Join(root, ".dotfiles", "repo"))

	got, err := Local{}.Discover(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Repos, []string{hidden}) {
		t.Fatalf("repos = %v, want only the hidden-directory repository %s", got.Repos, hidden)
	}
}

func TestDiscoverTimeBudgetAnswersTruncated(t *testing.T) {
	old := discoverBudget
	discoverBudget = time.Nanosecond
	t.Cleanup(func() { discoverBudget = old })

	root := t.TempDir()
	initRepo(t, filepath.Join(root, "repo"))

	start := time.Now()
	got, err := Local{}.Discover(context.Background(), root)
	if err != nil {
		t.Fatalf("a spent budget is an answer, not an error: %v", err)
	}
	if !got.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("scan took %v, want under a second", elapsed)
	}
}

func TestDiscoverMissingRootIsUnavailable(t *testing.T) {
	_, err := Local{}.Discover(context.Background(), filepath.Join(t.TempDir(), "gone"))
	unavailable, ok := err.(*dservice.GitUnavailable)
	if !ok || unavailable.Reason != dservice.GitMissingDir {
		t.Fatalf("err = %v, want missing dir", err)
	}
}
