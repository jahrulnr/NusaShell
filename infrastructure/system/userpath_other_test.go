//go:build !windows

package system

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The startup files distributions ship, reduced to the lines that matter.
const (
	debianProfile = `if [ -n "$BASH_VERSION" ]; then
    if [ -f "$HOME/.bashrc" ]; then
	. "$HOME/.bashrc"
    fi
fi
if [ -d "$HOME/.local/bin" ] ; then
    PATH="$HOME/.local/bin:$PATH"
fi
`
	debianBashrc = `case $- in
    *i*) ;;
      *) return;;
esac
HISTSIZE=1000
`
	fedoraBashProfile = `if [ -f ~/.bashrc ]; then
    . ~/.bashrc
fi
`
	fedoraBashrc = `if ! [[ "$PATH" =~ "$HOME/.local/bin:$HOME/bin:" ]]; then
    PATH="$HOME/.local/bin:$HOME/bin:$PATH"
fi
export PATH
`
)

// userPathHome is an isolated home with the given startup files and the
// installed program in ~/.local/bin.
func userPathHome(t *testing.T, shell string, files map[string]string) (home, dir string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", shell)
	t.Setenv("ZDOTDIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	dir = filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nusashell"), []byte("#!/bin/sh\necho found-nusashell\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, dir
}

// homeFiles reads every file under home but the program itself.
func homeFiles(t *testing.T, home string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "nusashell" {
			return err
		}
		raw, err := os.ReadFile(path)
		rel, _ := filepath.Rel(home, path)
		out[rel] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for name, text := range a {
		if other, ok := b[name]; !ok || other != text {
			return false
		}
	}
	return true
}

func TestUserPathRoundTrip(t *testing.T) {
	debian := map[string]string{".profile": debianProfile, ".bashrc": debianBashrc}
	for name, tc := range map[string]struct {
		shell string
		files map[string]string
		want  []string
		// terminals are the ways this user opens a shell; each must find the
		// program after the edit.
		terminals [][]string
	}{
		"debian bash": {"/bin/bash", debian, []string{".bashrc"}, [][]string{{"bash", "-i"}, {"bash", "-l"}, {"bash", "-l", "-i"}}},
		"fedora bash needs nothing": {
			"/bin/bash", map[string]string{".bash_profile": fedoraBashProfile, ".bashrc": fedoraBashrc},
			nil, [][]string{{"bash", "-i"}, {"bash", "-l"}},
		},
		"bash with no startup files": {"/bin/bash", nil, []string{".bashrc", ".profile"}, [][]string{{"bash", "-i"}, {"bash", "-l"}}},
		"bash login file of its own": {
			"/bin/bash", map[string]string{".bash_profile": "export EDITOR=vi\n", ".profile": "export LANG=C\n"},
			[]string{".bashrc", ".bash_profile"}, [][]string{{"bash", "-i"}, {"bash", "-l"}},
		},
		"zsh with no startup files": {"/bin/zsh", nil, []string{".zshrc"}, [][]string{{"zsh", "-i"}, {"zsh", "-l", "-i"}}},
		"zsh beside debian bash files": {
			"/usr/bin/zsh", map[string]string{".profile": debianProfile, ".bashrc": debianBashrc, ".zshrc": "setopt autocd"},
			[]string{".bashrc", ".zshrc"}, [][]string{{"zsh", "-i"}, {"bash", "-i"}},
		},
		"fish": {
			"/usr/bin/fish", map[string]string{".config/fish/config.fish": "set -g x 1\n"},
			[]string{".config/fish/conf.d/nusashell.fish"}, [][]string{{"fish", "-i"}, {"fish", "-l"}},
		},
		"ash":      {"/bin/ash", nil, []string{".profile"}, [][]string{{"dash", "-l"}}},
		"no shell": {"", map[string]string{".bash_profile": fedoraBashProfile, ".bashrc": "HISTSIZE=1\n"}, []string{".bashrc"}, [][]string{{"bash", "-l", "-i"}}},
		"a comment and an alias do not count": {
			"/bin/bash", map[string]string{".bashrc": "# PATH=$HOME/.local/bin:$PATH\nalias path='ls ~/.local/bin/tool'\n", ".profile": debianProfile},
			[]string{".bashrc"}, [][]string{{"bash", "-i"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, dir := userPathHome(t, tc.shell, tc.files)
			before := homeFiles(t, home)
			changed, err := AddUserPath(dir)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, file := range changed {
				rel, _ := filepath.Rel(home, file)
				got = append(got, rel)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("changed %q, want %q", got, tc.want)
			}
			after := homeFiles(t, home)
			for file, text := range before {
				if !strings.HasPrefix(after[file], text) {
					t.Errorf("%s lost some of its own text:\n%s", file, after[file])
				}
			}
			for _, argv := range tc.terminals {
				checkTerminal(t, home, argv)
			}
			// Shells may leave files of their own; the rest is about ours.
			after = homeFiles(t, home)
			if again, err := AddUserPath(dir); err != nil || len(again) != 0 {
				t.Fatalf("a second install changed %q (%v)", again, err)
			}
			if !sameFiles(after, homeFiles(t, home)) {
				t.Fatal("a second install rewrote a startup file")
			}
			if _, err := RemoveUserPath(dir); err != nil {
				t.Fatal(err)
			}
			left := homeFiles(t, home)
			for file, text := range before {
				if left[file] != text {
					t.Errorf("%s is not what it was: %q, want %q", file, left[file], text)
				}
			}
			for _, file := range tc.want {
				if _, had := before[file]; !had {
					if _, still := left[file]; still {
						t.Errorf("%s was created by the install and is still there", file)
					}
				}
			}
		})
	}
}

// A shell started inside another one inherits a PATH that has the directory.
func TestUserPathBlockAddsNothingTwice(t *testing.T) {
	home, dir := userPathHome(t, "/bin/bash", nil)
	if _, err := AddUserPath(dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/usr/bin:" + dir + ":/bin", dir, ""} {
		cmd := exec.Command("/bin/sh", "-c", `. "$HOME/.profile"; echo "$PATH"`)
		cmd.Env = []string{"HOME=" + home, "PATH=" + path}
		out, err := cmd.Output()
		want := path
		if path == "" {
			want = dir
		}
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("PATH %q became %q (%v), want %q", path, got, err, want)
		}
	}
}

// checkTerminal starts a real shell the way a terminal does, with a PATH that
// lacks ~/.local/bin, and types the command. A shell this machine lacks is
// skipped.
func checkTerminal(t *testing.T, home string, argv []string) {
	t.Helper()
	shell, err := exec.LookPath(argv[0])
	if err != nil {
		t.Logf("%s is not installed here; not tried", argv[0])
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, append(slices.Clone(argv[1:]), "-c", "nusashell; echo PATH=$PATH")...)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TERM=dumb", "SHELL=" + shell}
	out, err := cmd.Output()
	if err != nil || !strings.Contains(string(out), "found-nusashell") {
		t.Errorf("%q does not find the program (%v):\n%s", argv, err, out)
	}
}

func TestAddUserPathKeepsSymlinkAndMode(t *testing.T) {
	home, dir := userPathHome(t, "/bin/zsh", map[string]string{"dotfiles/zshrc": "export A=1\n"})
	link, target := filepath.Join(home, ".zshrc"), filepath.Join(home, "dotfiles", "zshrc")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := AddUserPath(dir); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(target); !strings.Contains(string(raw), userPathBegin) {
		t.Fatalf("the linked file has no block: %q", raw)
	}
	if _, err := RemoveUserPath(dir); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(target); string(raw) != "export A=1\n" {
		t.Fatalf("linked file = %q after removal", raw)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced: %v, %v", info, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the mode changed: %v, %v", info, err)
	}
}

func TestAddUserPathReportsAFileItCannotWrite(t *testing.T) {
	home, dir := userPathHome(t, "/bin/bash", map[string]string{".profile": debianProfile})
	// A dotfile manager's dangling link: nothing to append to.
	if err := os.Symlink(filepath.Join(home, "gone", "zshrc"), filepath.Join(home, ".zshrc")); err != nil {
		t.Fatal(err)
	}
	changed, err := AddUserPath(dir)
	if err == nil || !strings.Contains(err.Error(), ".zshrc") {
		t.Fatalf("error = %v, want one naming .zshrc", err)
	}
	if want := []string{filepath.Join(home, ".bashrc")}; !slices.Equal(changed, want) {
		t.Fatalf("changed %q, want %q", changed, want)
	}
}

func TestRemoveUserPathKeepsWhatWasAddedAfterTheBlock(t *testing.T) {
	home, dir := userPathHome(t, "/bin/zsh", nil)
	if _, err := AddUserPath(dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, ".zshrc")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(raw, "export LATER=1\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveUserPath(dir); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(file); string(raw) != "export LATER=1\n" {
		t.Fatalf(".zshrc = %q", raw)
	}
	if err := os.WriteFile(file, []byte("a=1\n"+userPathBegin+"b=2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveUserPath(dir); err == nil {
		t.Fatal("a block without its end was accepted")
	}
	if raw, _ := os.ReadFile(file); string(raw) != "a=1\n"+userPathBegin+"b=2\n" {
		t.Fatalf("a block without its end was cut: %q", raw)
	}
}
