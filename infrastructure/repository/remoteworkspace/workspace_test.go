//go:build linux

package reporemoteworkspace_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	reporemoteworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/remoteworkspace"
	reposshkeys "github.com/jahrulnr/nusashell/infrastructure/repository/sshkeys"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh/sshtest"
)

// remote serves this machine's files through a loopback SSH host, so the
// local workspace answers what the remote one must.
func remote(t *testing.T) (*sshtest.Server, reporemoteworkspace.Remote) {
	t.Helper()
	s := sshtest.Start(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	keys := reposshkeys.New(filepath.Join(t.TempDir(), "known_hosts"))
	if err := keys.Accept("127.0.0.1:"+strconv.Itoa(s.Port), s.HostKey()); err != nil {
		t.Fatal(err)
	}
	pool := ssh.NewPool(keys, nil)
	t.Cleanup(pool.Close)
	target, err := aggregate.NewSSHTarget("ssh_box", aggregate.SSHTargetSpec{
		Name: "box", Host: "127.0.0.1", Port: s.Port, Username: "me", IdentityFile: s.IdentityFile,
	}, time.Now(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return s, reporemoteworkspace.Remote{Scheme: "ssh", Target: target.ID(), Connect: func(ctx context.Context) (reporemoteworkspace.Connection, error) {
		conn, err := pool.Conn(ctx, target)
		if err != nil {
			return nil, err
		}
		return reporemoteworkspace.OverSSH(conn), nil
	}}
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func entries(t *testing.T, ws drepo.Workspace, dir string, steer func(string, bool) error) []string {
	t.Helper()
	var out []string
	err := ws.Entries(t.Context(), dir, func(rel string, isDir bool) error {
		if isDir {
			out = append(out, rel+"/")
		} else {
			out = append(out, rel)
		}
		if steer != nil {
			return steer(rel, isDir)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var tree = map[string]string{
	"a.txt": "", "a/one.go": "", "a/two words.go": "", "a/b/deep.go": "", "a-b/x": "",
	"node_modules/m/index.js": "", "it's $(odd)/f\nnewline": "", ".hidden/f": "", "z.txt": "",
}

func TestEntriesMatchTheLocalWalk(t *testing.T) {
	_, r := remote(t)
	local := repoworkspace.NewLocal()
	plain := t.TempDir()
	write(t, plain, tree)
	if err := os.MkdirAll(filepath.Join(plain, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	write(t, repo, tree)
	write(t, repo, map[string]string{".gitignore": "*.log\nnode_modules/\n", "x.log": "", "tracked.txt": "", "gone.txt": "", "sub/.gitignore": "out/\n", "sub/out/x": "", "sub/keep": ""})
	for _, args := range [][]string{{"init", "-q"}, {"add", "tracked.txt", "gone.txt"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	skipA := func(rel string, isDir bool) error {
		if rel == "a" {
			return fs.SkipDir
		}
		return nil
	}
	stop := func(rel string, _ bool) error {
		if rel == "a.txt" {
			return fs.SkipAll
		}
		return nil
	}
	for name, dir := range map[string]string{"plain": plain, "git": repo, "folder in git": filepath.Join(repo, "sub")} {
		for steer, fn := range map[string]func(string, bool) error{"all": nil, "skip": skipA, "stop": stop} {
			got, want := entries(t, r, dir, fn), entries(t, local, dir, fn)
			if !slices.Equal(got, want) {
				t.Errorf("%s/%s:\n got %q\nwant %q", name, steer, got, want)
			}
		}
	}
	if err := r.Entries(t.Context(), "/nonexistent", nil); err == nil {
		t.Error("a missing folder listed as empty")
	}
}

func TestScanFindsWhatTheLocalReadFinds(t *testing.T) {
	_, r := remote(t)
	root := t.TempDir()
	files := map[string]string{"binary": "\x00needle", "big": strings.Repeat("needle\n", 100), "odd\nname": "needle"}
	for i := range 60 {
		files[fmt.Sprintf("f%02d", i)] = "nothing"
	}
	files["f07"], files["f31"] = "a needle", "NEEDLE's"
	write(t, root, files)
	names := []string{"missing", "."}
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	scan := func(ws drepo.Workspace, req drepo.TextScan) map[string]bool {
		t.Helper()
		req.Names, req.MaxBytes = names, 100
		at, held := 0, map[string]bool{}
		if err := ws.Scan(t.Context(), root, req, func(name string, data []byte) error {
			if name != names[at] {
				t.Fatalf("visit %d = %q, want %q", at, name, names[at])
			}
			at++
			if text := string(data); strings.Contains(text, "needle") || (req.FoldCase && strings.Contains(strings.ToLower(text), "needle")) {
				held[name] = true
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if at != len(names) {
			t.Fatalf("%d of %d files visited", at, len(names))
		}
		return held
	}
	local := repoworkspace.NewLocal()
	for name, req := range map[string]drepo.TextScan{
		"everything": {}, "literal": {Literals: []string{"needle"}},
		"folded": {Literals: []string{"NEEDLE's", "needle"}, FoldCase: true},
	} {
		if got, want := scan(r, req), scan(local, req); fmt.Sprint(got) != fmt.Sprint(want) || len(got) < 3 {
			t.Errorf("%s: got %v want %v", name, got, want)
		}
	}
	// The prefilter keeps files without the text at home.
	read := 0
	if err := r.Scan(t.Context(), root, drepo.TextScan{Names: names, MaxBytes: 100, Literals: []string{"needle"}}, func(_ string, data []byte) error {
		if data != nil {
			read++
		}
		return nil
	}); err != nil || read != 3 { // binary, f07, and the name grep cannot report
		t.Fatalf("%d files read, %v", read, err)
	}
	visits := 0
	if err := r.Scan(t.Context(), root, drepo.TextScan{Names: names, MaxBytes: 100}, func(string, []byte) error {
		visits++
		return fs.SkipAll
	}); err != nil || visits != 1 {
		t.Fatalf("SkipAll: %d visits, %v", visits, err)
	}
}

func TestFilesStayInsideTheFolder(t *testing.T) {
	_, r := remote(t)
	root, outside := t.TempDir(), t.TempDir()
	write(t, outside, map[string]string{"secret": "no"})
	write(t, root, map[string]string{"in/file": "yes"})
	for link, to := range map[string]string{"out": outside, "file-out": filepath.Join(outside, "secret"), "within": "in"} {
		if err := os.Symlink(to, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	s, err := r.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../x", "/etc/passwd", "out/secret", "file-out", "out/new"} {
		if _, err := s.ReadFile(name); err == nil {
			t.Errorf("read %s", name)
		}
		if err := s.WriteFile(name, []byte("x"), 0o600); err == nil {
			t.Errorf("wrote %s", name)
		}
	}
	if err := s.MkdirAll("out/dir", 0o700); err == nil {
		t.Error("made a folder outside")
	}
	if got, err := s.ReadFile("within/file"); err != nil || string(got) != "yes" {
		t.Errorf("a link inside the folder = %q, %v", got, err)
	}
	if left, _ := os.ReadDir(outside); len(left) != 1 {
		t.Errorf("the outside folder now holds %d entries", len(left))
	}
}

func TestReadAndWrite(t *testing.T) {
	_, r := remote(t)
	root := t.TempDir()
	s, err := r.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MkdirAll("a/b", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteFile("a/b/f", []byte("longer text"), 0o600); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(root, "a/b/f")
	for name, want := range map[string]fs.FileMode{full: 0o600, filepath.Dir(full): 0o700} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", name, info.Mode(), err, want)
		}
	}
	// An existing file keeps its mode and loses its old end.
	if err := os.Chmod(full, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteFile("a/b/f", []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(full); string(got) != "short" {
		t.Errorf("rewritten file = %q", got)
	}
	if info, _ := os.Stat(full); info.Mode().Perm() != 0o644 {
		t.Errorf("rewriting changed the mode to %v", info.Mode())
	}
	if _, err := s.Stat("missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file = %v", err)
	}
	if out, err := exec.Command("mkfifo", filepath.Join(root, "pipe")).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v %s", err, out)
	}
	if _, _, err := s.OpenRegular("pipe"); err == nil {
		t.Error("opened a FIFO")
	}
	write(t, root, map[string]string{"c": "x", "d/e": "y"})
	if err := os.Remove(filepath.Join(root, "pipe")); err != nil {
		t.Fatal(err)
	}
	if err := fstest.TestFS(s.FS(), "a/b/f", "c", "d/e"); err != nil {
		t.Error(err)
	}
}

func TestAnchorsAndPaths(t *testing.T) {
	srv, r := remote(t)
	write(t, srv.Home, map[string]string{"notes/a.md": "hi"})
	paths := r.Paths()
	for in, want := range map[string]string{
		"~": srv.Home, "~/notes": srv.Home + "/notes", "file:///tmp/a%20b": "/tmp/a b", "rel/x": "rel/x", "%HOME%": "%HOME%",
	} {
		if got, err := paths.Expand(t.Context(), in); err != nil || got != want {
			t.Errorf("Expand(%s) = %q %v, want %q", in, got, err, want)
		}
	}
	for _, tc := range []struct{ path, dir, rel string }{
		{srv.Home + "/notes", srv.Home + "/notes", "."},
		{srv.Home + "/notes/a.md", srv.Home + "/notes", "a.md"},
		{srv.Home + "/notes/new/deep/b.md", srv.Home + "/notes", "new/deep/b.md"},
		{srv.Home + "/notes/a.md/under", srv.Home + "/notes", "a.md/under"},
	} {
		s, rel, err := r.OpenAnchor(t.Context(), tc.path)
		if err != nil || rel != tc.rel {
			t.Errorf("OpenAnchor(%s) = %q %v, want %q", tc.path, rel, err, tc.rel)
			continue
		}
		if got := s.AttachmentURI("x"); got != "ssh://ssh_box"+tc.dir+"/x" {
			t.Errorf("OpenAnchor(%s) opened %s", tc.path, got)
		}
	}
	if s, err := r.Open(t.Context(), "~"); err != nil {
		t.Error(err)
	} else if got, err := s.ReadFile("notes/a.md"); err != nil || string(got) != "hi" {
		t.Errorf("home folder: %q %v", got, err)
	}
	f, info, err := r.OpenHost(t.Context(), srv.Home+"/notes/a.md")
	if err != nil || info.Size() != 2 {
		t.Fatalf("OpenHost: %v", err)
	}
	defer f.Close()
	if _, ok := f.(io.ReadSeeker); !ok {
		t.Error("a preview cannot seek in a remote file")
	}
}

// What the server hands a thread by path is read here; everything else is
// the target's, even when this machine has a file of that name.
func TestOwnerFiles(t *testing.T) {
	_, r := remote(t)
	owned, other := t.TempDir(), t.TempDir()
	write(t, owned, map[string]string{"up/pic": "mine"})
	write(t, other, map[string]string{"f": "x"})
	ws := reporemoteworkspace.WithOwnerFiles(r, repoworkspace.NewLocal(), owned)
	s, rel, err := ws.OpenAnchor(t.Context(), filepath.Join(owned, "up/pic"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.ReadFile(rel); err != nil || string(got) != "mine" {
		t.Fatalf("owner file = %q %v", got, err)
	}
	if err := s.WriteFile(rel, nil, 0o600); err == nil {
		t.Fatal("a remote thread wrote on the owner's machine")
	}
	if got := ws.HostURI(filepath.Join(owned, "up/pic")); !strings.HasPrefix(got, "file://") {
		t.Errorf("owner file URI = %s", got)
	}
	for _, name := range []string{filepath.Join(other, "f"), owned + "-sibling/f", filepath.Join(owned, "../f")} {
		if got := ws.HostURI(name); !strings.HasPrefix(got, "ssh://") {
			t.Errorf("%s is read from the owner's machine", name)
		}
	}
}
