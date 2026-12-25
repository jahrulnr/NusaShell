//go:build !windows

package toolchain

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// testBed is a fake machine: a temp root holding the owner's home, with
// CanRead honoring only paths under that root so the host's real
// /usr/bin/python3 can never leak into a scan.
type testBed struct {
	root string
	home string
	host Host
}

func newTestBed(t *testing.T) *testBed {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0755); err != nil {
		t.Fatal(err)
	}
	b := &testBed{root: root, home: home}
	b.host = Host{
		Home:   home,
		Getenv: func(string) string { return "" },
		LookPath: func(string) (string, error) {
			return "", errors.New("not found")
		},
		CanRead: func(p string) bool { return pathContains(root, p) },
	}
	return b
}

// mkexe creates path as a regular file, parents included.
func (b *testBed) mkexe(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
}

// lookPath programs the host's PATH lookup.
func (b *testBed) lookPath(t *testing.T, name, path string) {
	t.Helper()
	prev := b.host.LookPath
	b.host.LookPath = func(n string) (string, error) {
		if n == name {
			return path, nil
		}
		return prev(n)
	}
}

func findRuntime(t *testing.T, rt []Runtime, name string) (Runtime, bool) {
	t.Helper()
	for _, r := range rt {
		if r.Name == name {
			return r, true
		}
	}
	return Runtime{}, false
}

func TestScanPathLookupWins(t *testing.T) {
	b := newTestBed(t)
	exe := filepath.Join(b.home, ".nvm", "versions", "node", "v20.1.0", "bin", "node")
	b.mkexe(t, exe)
	b.lookPath(t, "node", exe)

	rt, ok := findRuntime(t, Scan(b.host), "node")
	if !ok {
		t.Fatal("node not found")
	}
	if rt.Command != "node" {
		t.Errorf("Command = %q, want node", rt.Command)
	}
	if rt.Bin != filepath.Join(b.home, ".nvm", "versions", "node", "v20.1.0", "bin") {
		t.Errorf("Bin = %q", rt.Bin)
	}
	if rt.Root != filepath.Join(b.home, ".nvm", "versions", "node", "v20.1.0") {
		t.Errorf("Root = %q", rt.Root)
	}
}

func TestScanRejectsPathOutsideManagerDirs(t *testing.T) {
	b := newTestBed(t)
	b.mkexe(t, filepath.Join(b.home, ".local", "bin", "python3"))
	b.lookPath(t, "python3", filepath.Join(b.home, ".local", "bin", "python3"))
	pyenvExe := filepath.Join(b.home, ".pyenv", "versions", "3.12.1", "bin", "python3")
	b.mkexe(t, pyenvExe)

	rt, ok := findRuntime(t, Scan(b.host), "python")
	if !ok {
		t.Fatal("python not found")
	}
	if rt.Exe != pyenvExe {
		t.Fatalf("Exe = %q, want the pyenv runtime %q", rt.Exe, pyenvExe)
	}
	if rt.Root != filepath.Join(b.home, ".pyenv", "versions", "3.12.1") {
		t.Errorf("Root = %q", rt.Root)
	}
}

func TestScanFollowsSymlinks(t *testing.T) {
	b := newTestBed(t)
	target := filepath.Join(b.home, ".local", "share", "uv", "python", "cpython-3.12.1-linux-x86_64-gnu", "bin", "python3.12")
	b.mkexe(t, target)
	link := filepath.Join(b.home, ".local", "bin", "python3")
	if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	b.lookPath(t, "python3", link)

	rt, ok := findRuntime(t, Scan(b.host), "python")
	if !ok {
		t.Fatal("python not found")
	}
	if rt.Exe != target {
		t.Fatalf("Exe = %q, want resolved %q", rt.Exe, target)
	}
	if rt.Command != "python3.12" {
		t.Errorf("Command = %q, want python3.12", rt.Command)
	}
	if rt.Root != filepath.Join(b.home, ".local", "share", "uv", "python", "cpython-3.12.1-linux-x86_64-gnu") {
		t.Errorf("Root = %q", rt.Root)
	}
}

func TestScanPicksNewestVersion(t *testing.T) {
	b := newTestBed(t)
	for _, v := range []string{"v9.0.0", "v18.2.0", "v20.11.1"} {
		b.mkexe(t, filepath.Join(b.home, ".nvm", "versions", "node", v, "bin", "node"))
	}
	for _, v := range []string{"3.9.18", "3.12.1"} {
		b.mkexe(t, filepath.Join(b.home, ".pyenv", "versions", v, "bin", "python3"))
	}

	node, ok := findRuntime(t, Scan(b.host), "node")
	if !ok {
		t.Fatal("node not found")
	}
	if want := filepath.Join(b.home, ".nvm", "versions", "node", "v20.11.1", "bin", "node"); node.Exe != want {
		t.Fatalf("node Exe = %q, want %q", node.Exe, want)
	}
	py, ok := findRuntime(t, Scan(b.host), "python")
	if !ok {
		t.Fatal("python not found")
	}
	if want := filepath.Join(b.home, ".pyenv", "versions", "3.12.1", "bin", "python3"); py.Exe != want {
		t.Fatalf("python Exe = %q, want %q", py.Exe, want)
	}
}

func TestScanRejectsShim(t *testing.T) {
	b := newTestBed(t)
	shim := filepath.Join(b.home, ".pyenv", "shims", "python3")
	b.mkexe(t, shim)
	b.lookPath(t, "python3", shim)
	pyenvExe := filepath.Join(b.home, ".pyenv", "versions", "3.12.1", "bin", "python3")
	b.mkexe(t, pyenvExe)

	rt, ok := findRuntime(t, Scan(b.host), "python")
	if !ok {
		t.Fatal("python not found")
	}
	if rt.Exe != pyenvExe {
		t.Fatalf("Exe = %q, want the pyenv runtime %q", rt.Exe, pyenvExe)
	}
}

func TestScanDenyRejects(t *testing.T) {
	b := newTestBed(t)
	tool := filepath.Join(b.root, "tool")
	exe := filepath.Join(tool, "bin", "node")
	b.mkexe(t, exe)
	b.host.Deny = []string{filepath.Join(tool, "data")}
	b.lookPath(t, "node", exe)

	if _, ok := findRuntime(t, Scan(b.host), "node"); ok {
		t.Fatal("node found under a denied tree")
	}
}

func TestScanRejectsHomeRoot(t *testing.T) {
	b := newTestBed(t)
	exe := filepath.Join(b.home, "bin", "node")
	b.mkexe(t, exe)
	b.lookPath(t, "node", exe)

	if _, ok := findRuntime(t, Scan(b.host), "node"); ok {
		t.Fatal("node found with Root equal to Home")
	}
}

func TestScanSkipsUnreadableExe(t *testing.T) {
	b := newTestBed(t)
	blocked := filepath.Join(b.home, ".nvm", "versions", "node", "v20.0.0", "bin", "node")
	b.mkexe(t, blocked)
	b.mkexe(t, filepath.Join(b.home, ".nvm", "versions", "node", "v19.0.0", "bin", "node"))
	b.lookPath(t, "node", blocked)

	canRead := b.host.CanRead
	b.host.CanRead = func(p string) bool {
		if p == blocked {
			return false
		}
		return canRead(p)
	}

	rt, ok := findRuntime(t, Scan(b.host), "node")
	if !ok {
		t.Fatal("node not found")
	}
	if want := filepath.Join(b.home, ".nvm", "versions", "node", "v19.0.0", "bin", "node"); rt.Exe != want {
		t.Fatalf("Exe = %q, want %q", rt.Exe, want)
	}
}

func TestScanRejectsDirectory(t *testing.T) {
	b := newTestBed(t)
	if err := os.MkdirAll(filepath.Join(b.home, ".nvm", "versions", "node", "v20.0.0", "bin", "node"), 0755); err != nil {
		t.Fatal(err)
	}

	if _, ok := findRuntime(t, Scan(b.host), "node"); ok {
		t.Fatal("a directory named node was accepted")
	}
}

func TestScanFindsNothing(t *testing.T) {
	b := newTestBed(t)
	if got := Scan(b.host); len(got) != 0 {
		t.Fatalf("Scan = %+v, want empty", got)
	}
}

func TestScanOrder(t *testing.T) {
	b := newTestBed(t)
	b.mkexe(t, filepath.Join(b.home, ".pyenv", "versions", "3.12.1", "bin", "python3"))
	b.mkexe(t, filepath.Join(b.home, ".nvm", "versions", "node", "v20.1.0", "bin", "node"))

	got := Scan(b.host)
	if len(got) != 2 || got[0].Name != "python" || got[1].Name != "node" {
		t.Fatalf("Scan = %+v, want [python node]", got)
	}
}

func TestScanDenySegmentBoundary(t *testing.T) {
	b := newTestBed(t)
	tool := filepath.Join(b.root, "tool")
	exe := filepath.Join(tool, "bin", "node")
	b.mkexe(t, exe)
	// <root>/to must not deny <root>/tool: "to" is not a path segment of "tool".
	b.host.Deny = []string{filepath.Join(b.root, "to")}
	b.lookPath(t, "node", exe)

	rt, ok := findRuntime(t, Scan(b.host), "node")
	if !ok {
		t.Fatal("node rejected by a deny entry that only shares a name prefix")
	}
	if rt.Root != tool {
		t.Errorf("Root = %q, want %q", rt.Root, tool)
	}
}
