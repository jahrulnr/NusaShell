package repoterminalhistory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenReadiesHistoryAndIntegration(t *testing.T) {
	root := t.TempDir()
	s := New(root)

	h, err := s.Open("p_A")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if h.Key != "p_A" || h.Dir != filepath.Join(root, "history", "p_A") || h.Integration != filepath.Join(root, "shell") {
		t.Fatalf("history = %+v", h)
	}
	for _, dir := range []string{h.Dir, filepath.Join(root, "history"), h.Integration} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("%s mode = %o, want 700", dir, info.Mode().Perm())
		}
	}
	for _, name := range []string{"bashrc", ".zshenv"} {
		info, err := os.Stat(filepath.Join(h.Integration, name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", name, info.Mode().Perm())
		}
	}

	// A second Open leaves the integration files untouched.
	bashrc := filepath.Join(h.Integration, "bashrc")
	before, err := os.Stat(bashrc)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err := s.Open("p_A"); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	after, err := os.Stat(bashrc)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("second Open rewrote bashrc")
	}

	// An integration file with other content is restored.
	if err := os.WriteFile(bashrc, []byte("owner edit"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open("p_B"); err != nil {
		t.Fatalf("open p_B: %v", err)
	}
	data, err := os.ReadFile(bashrc)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "owner edit" {
		t.Fatal("Open kept the foreign bashrc")
	}
	if len(data) == 0 {
		t.Fatal("bashrc is empty")
	}
}

func TestOpenRefusesUnsafeKeys(t *testing.T) {
	s := New(t.TempDir())
	for _, key := range []string{"", "../x", "a/b", "a.b"} {
		if _, err := s.Open(key); err == nil {
			t.Fatalf("Open(%q) succeeded", key)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(s.root, "history")); err == nil && len(entries) != 0 {
		t.Fatalf("refused keys left entries: %v", entries)
	}
}

func TestPruneProjectsKeepsLiveAndFolderHistories(t *testing.T) {
	root := t.TempDir()
	s := New(root)
	for _, key := range []string{"p_A", "p_B", "w_1"} {
		if _, err := s.Open(key); err != nil {
			t.Fatalf("open %s: %v", key, err)
		}
	}
	if err := s.PruneProjects(map[string]bool{"p_A": true}); err != nil {
		t.Fatalf("prune: %v", err)
	}
	for _, key := range []string{"p_A", "w_1"} {
		if _, err := os.Stat(filepath.Join(root, "history", key)); err != nil {
			t.Fatalf("%s was pruned: %v", key, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "history", "p_B")); !os.IsNotExist(err) {
		t.Fatalf("p_B still present: %v", err)
	}

	// A missing history folder is not an error.
	if err := New(t.TempDir()).PruneProjects(nil); err != nil {
		t.Fatalf("prune on empty store: %v", err)
	}
}

// The shell starts in another folder than the server, so a relative
// storage folder must still give absolute paths.
func TestOpenResolvesARelativeRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	h, err := New("data/terminal").Open("p_A")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(h.Dir) || !filepath.IsAbs(h.Integration) {
		t.Fatalf("relative paths: %+v", h)
	}
}
