//go:build !windows

package repofiletree

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// TestMain points HOME and XDG_DATA_HOME at a temp dir for the whole
// package: wastebasket resolves them once per process, so the trash
// tests can never land in the owner's real trash. Files under /tmp may
// still take the per-mount .Trash dirs — the tests clean exactly the
// entries they made.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "filetree-home-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", home)
	_ = os.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg"))
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

// trashDirs lists every place wastebasket could have put our test
// files — the fake home's Trash plus the per-mount .Trash dirs a /tmp
// file might land in.
func trashDirs(t *testing.T) []string {
	t.Helper()
	uid := strconv.Itoa(os.Getuid())
	return []string{
		filepath.Join(os.Getenv("XDG_DATA_HOME"), "Trash"),
		filepath.Join(os.Getenv("HOME"), ".local", "share", "Trash"),
		filepath.Join("/tmp", ".Trash", uid),
		filepath.Join("/tmp", ".Trash-"+uid),
		filepath.Join("/", ".Trash", uid),
		filepath.Join("/", ".Trash-"+uid),
	}
}

// trashedFileExists reports whether name sits in any candidate trash's
// files dir — the spec keeps the original base name, with a " (n)"
// suffix only when the name was already taken.
func trashedFileExists(t *testing.T, name string) bool {
	t.Helper()
	for _, d := range trashDirs(t) {
		entries, err := os.ReadDir(filepath.Join(d, "files"))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Name() == name || strings.HasPrefix(e.Name(), name+" (") {
				return true
			}
		}
	}
	return false
}

// cleanTrashed removes exactly the named entries a test trashed — the
// file and its .trashinfo — from every candidate trash dir, and nothing
// else.
func cleanTrashed(t *testing.T, names ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, d := range trashDirs(t) {
			filesDir := filepath.Join(d, "files")
			infoDir := filepath.Join(d, "info")
			entries, err := os.ReadDir(filesDir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				for _, n := range names {
					if e.Name() == n || strings.HasPrefix(e.Name(), n+" (") {
						_ = os.Remove(filepath.Join(filesDir, e.Name()))
						_ = os.Remove(filepath.Join(infoDir, e.Name()+".trashinfo"))
					}
				}
			}
		}
	})
}

func TestTrashMovesToTrash(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "doomed.txt")
	writeFile(t, victim, "bye")
	cleanTrashed(t, "doomed.txt")

	tree := NewLocal()
	if err := tree.Trash(victim); err != nil {
		t.Fatalf("Trash = %v", err)
	}
	if _, err := os.Lstat(victim); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("trashed path still exists")
	}

	// The file must actually be inside a trash — not silently deleted.
	if !trashedFileExists(t, "doomed.txt") {
		t.Fatal("trashed file not found in any trash dir")
	}

	// A missing path is a plain not-exist, not trash_unavailable.
	if err := tree.Trash(filepath.Join(dir, "missing")); errors.Is(err, drepo.ErrTrashUnavailable) {
		t.Fatal("missing path reported trash_unavailable")
	} else if err == nil {
		t.Fatal("missing path trash succeeded")
	}
}

// Trash must handle the names a shell finds awkward — spaces, quotes,
// a newline, a glob-looking "[a]*.txt" — and a dangling symlink, which
// trashes as the link itself. None of them may take a neighbour with
// them or come back trash_unavailable.
func TestTrashOddNames(t *testing.T) {
	dir := t.TempDir()
	tree := NewLocal()

	names := []string{
		"with space.txt",
		"with\"quote.txt",
		"new\nline.txt",
		"[a]*.txt",
	}
	var victims []string
	for _, n := range names {
		p := filepath.Join(dir, n)
		writeFile(t, p, "x")
		victims = append(victims, p)
	}
	// The glob-looking name must not take this neighbour with it.
	neighbour := filepath.Join(dir, "a.txt")
	writeFile(t, neighbour, "keep")

	dangling := filepath.Join(dir, "dangling link.bin")
	if err := os.Symlink(filepath.Join(dir, "missing-target"), dangling); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	victims = append(victims, dangling)

	cleanTrashed(t, append(append([]string{}, names...), "dangling link.bin")...)

	for _, p := range victims {
		if err := tree.Trash(p); err != nil {
			t.Fatalf("Trash(%q) = %v", filepath.Base(p), err)
		}
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%q still exists after trash", p)
		}
	}
	if _, err := os.Lstat(neighbour); err != nil {
		t.Fatal("glob-looking trash took a neighbour")
	}
	for _, n := range append(append([]string{}, names...), "dangling link.bin") {
		if !trashedFileExists(t, n) {
			t.Fatalf("%q not found in any trash dir", n)
		}
	}
}
