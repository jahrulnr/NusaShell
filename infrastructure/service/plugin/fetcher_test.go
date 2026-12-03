package serviceplugin

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func makeGitPluginRepo(t *testing.T) (url, head, first string) {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(filepath.Join(work, "plug"), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, "", "init", work)
	git(t, work, "config", "user.email", "qa@example.test")
	git(t, work, "config", "user.name", "QA")
	if err := os.WriteFile(filepath.Join(work, "plug", "plugin.json"), []byte(`{"name":"git-demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "root.txt"), []byte("root"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", ".")
	git(t, work, "commit", "-m", "initial")
	first = git(t, work, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(work, "root.txt"), []byte("main"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", ".")
	git(t, work, "commit", "-m", "main")
	head = git(t, work, "rev-parse", "HEAD")
	git(t, work, "branch", "feature", first)
	bare := filepath.Join(base, "repo.git")
	git(t, "", "clone", "--bare", work, bare)
	return "file://" + bare, head, first
}

func TestFetchGitDefaultRefSHAAndSubdir(t *testing.T) {
	url, head, first := makeGitPluginRepo(t)
	f := NewFetcher()
	dir, revision, cleanup, err := f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url})
	if err != nil {
		t.Fatal(err)
	}
	if revision != head {
		t.Fatalf("revision = %q want %q", revision, head)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "root.txt")); err != nil || string(body) != "main" {
		t.Fatalf("root body %q err %v", body, err)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("cleanup left dir or err = %v", err)
	}

	dir, revision, cleanup, err = f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url, Ref: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if revision != first {
		t.Fatalf("ref revision = %q want %q", revision, first)
	}
	if body, _ := os.ReadFile(filepath.Join(dir, "root.txt")); string(body) != "root" {
		t.Fatalf("ref root = %q", body)
	}

	dir, revision, cleanup, err = f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url, SHA: first})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if revision != first {
		t.Fatalf("sha revision = %q want %q", revision, first)
	}
	if body, _ := os.ReadFile(filepath.Join(dir, "root.txt")); string(body) != "root" {
		t.Fatalf("sha root = %q", body)
	}

	dir, revision, cleanup, err = f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url, Subdir: "plug"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if filepath.Base(dir) != "plug" || revision == "" {
		t.Fatalf("subdir dir/revision = %q/%q", dir, revision)
	}
	if _, err := os.Stat(filepath.Join(dir, "plugin.json")); err != nil {
		t.Fatal(err)
	}
}

func TestFetchPathReturnsInPlace(t *testing.T) {
	dir := t.TempDir()
	got, revision, cleanup, err := NewFetcher().Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got != dir || revision != "" {
		t.Fatalf("got/revision = %q/%q", got, revision)
	}
	cleanup()
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("path cleanup removed source: %v", err)
	}
}
