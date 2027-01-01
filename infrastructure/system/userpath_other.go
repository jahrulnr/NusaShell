//go:build !windows

package system

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The block AddUserPath puts in a shell startup file. The markers are what
// RemoveUserPath and a repeated AddUserPath look for.
const (
	userPathBegin = "# >>> nusashell >>>\n"
	userPathEnd   = "# <<< nusashell <<<\n"
	// userPathFishMark is the first line of the fish file NusaShell owns
	// whole, so a file somebody else wrote under that name is left alone.
	userPathFishMark = "# Added by `nusashell serve install`; `nusashell uninstall` removes this file.\n"
)

// AddUserPath makes new terminals of this user find the programs in dir, a
// directory under the home directory, and returns the files it changed. It
// edits the startup files of the shells the user has: a marked block at the
// end, which adds dir after the existing PATH and only when it is missing
// there. A file that already puts dir on PATH, or already has the block, stays
// as it is, so a second call changes nothing. A file that cannot be written
// does not stop the others; the error names it.
func AddUserPath(dir string) ([]string, error) {
	home, rel, err := underHome(dir)
	if err != nil {
		return nil, err
	}
	shell := os.Getenv("SHELL")
	shell = shell[strings.LastIndexByte(shell, '/')+1:]
	var changed []string
	var errs []error
	for _, file := range userPathFiles(home, shell) {
		did, err := addUserPathBlock(file, rel)
		if err != nil {
			errs = append(errs, err)
		} else if did {
			changed = append(changed, file)
		}
	}
	fishDir := filepath.Join(userConfigRoot(home), "fish")
	if shell == "fish" || isDir(fishDir) {
		file := filepath.Join(fishDir, "conf.d", "nusashell.fish")
		did, err := addUserPathFish(file, rel)
		if err != nil {
			errs = append(errs, err)
		} else if did {
			changed = append(changed, file)
		}
	}
	return changed, errors.Join(errs...)
}

// RemoveUserPath takes back what AddUserPath added and returns the files it
// changed: each startup file is again what it was before, and a file
// AddUserPath created is gone unless something was added to it since. It
// looks in every file AddUserPath may have used, whatever shell the user has
// now.
func RemoveUserPath(dir string) ([]string, error) {
	home, _, err := underHome(dir)
	if err != nil {
		return nil, err
	}
	var changed []string
	var errs []error
	for _, file := range []string{
		filepath.Join(home, ".bashrc"), filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".bash_login"), filepath.Join(home, ".profile"),
		filepath.Join(zshRoot(home), ".zshrc"),
	} {
		did, err := removeUserPathBlock(file)
		if err != nil {
			errs = append(errs, err)
		} else if did {
			changed = append(changed, file)
		}
	}
	fish := filepath.Join(userConfigRoot(home), "fish", "conf.d", "nusashell.fish")
	if raw, err := os.ReadFile(fish); err == nil && bytes.HasPrefix(raw, []byte(userPathFishMark)) {
		if err := os.Remove(fish); err != nil {
			errs = append(errs, err)
		} else {
			changed = append(changed, fish)
		}
	}
	return changed, errors.Join(errs...)
}

// underHome splits dir into the home directory and the path below it, which
// the startup files write as $HOME/… so they work on another machine too.
func underHome(dir string) (home, rel string, err error) {
	home, err = os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	rel, err = filepath.Rel(home, dir)
	if err != nil || !filepath.IsLocal(rel) || strings.ContainsAny(rel, "\"$`\\\n") {
		return "", "", fmt.Errorf("%s is not a plain directory under %s", dir, home)
	}
	return home, rel, nil
}

func userConfigRoot(home string) string {
	return cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
}

func zshRoot(home string) string { return cmp.Or(os.Getenv("ZDOTDIR"), home) }

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// userPathFiles lists the POSIX-style startup files that together cover the
// terminals of a user whose login shell is shell, "" when unknown. Bash reads ~/.bashrc in a
// plain interactive shell but only the first of its three login files in a
// login shell (ssh, a macOS terminal), so it needs both unless the login file
// reads ~/.bashrc itself, as it does on most distributions. Zsh reads .zshrc
// in both. Any other shell gets ~/.profile, the login file of sh, dash,
// ash and ksh. A file is created only for the login shell; a second shell
// counts once it has a startup file.
func userPathFiles(home, shell string) []string {
	exists := func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil
	}
	bashrc := filepath.Join(home, ".bashrc")
	zshrc := filepath.Join(zshRoot(home), ".zshrc")
	login := ""
	for _, name := range []string{".bash_profile", ".bash_login", ".profile"} {
		if file := filepath.Join(home, name); exists(file) {
			login = file
			break
		}
	}
	profile := filepath.Join(home, ".profile")
	var files []string
	if shell == "bash" || exists(bashrc) {
		files = append(files, bashrc)
	}
	switch {
	case shell == "zsh" || shell == "fish" || login != "" && (shell == "bash" || shell == ""):
		if raw, err := os.ReadFile(login); err == nil && !readsBashrc.Match(raw) {
			files = append(files, login)
		}
	default:
		files = append(files, profile)
	}
	if shell == "zsh" || exists(zshrc) {
		files = append(files, zshrc)
	}
	return files
}

// addUserPathBlock appends the block to file. The newline in front separates
// it from what is there; a file created here starts with the block itself,
// which is how removeUserPathBlock knows it may delete the file.
func addUserPathBlock(file, rel string) (bool, error) {
	raw, err := os.ReadFile(file)
	created := errors.Is(err, fs.ErrNotExist)
	if err != nil && !created {
		return false, err
	}
	if bytes.Contains(raw, []byte(userPathBegin)) || putsOnPath(string(raw), rel) {
		return false, nil
	}
	block := userPathBegin +
		"# Added by `nusashell serve install`; `nusashell uninstall` removes it.\n" +
		"case \":$PATH:\" in\n" +
		"  *:\"$HOME/" + rel + "\":*) ;;\n" +
		"  *) export PATH=\"${PATH:+$PATH:}$HOME/" + rel + "\" ;;\n" +
		"esac\n" +
		userPathEnd
	if !created {
		block = "\n" + block
	} else if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return false, err
	}
	// Appending in place keeps a symlinked file, its owner and its mode.
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(block)
	return err == nil, errors.Join(err, f.Close())
}

// removeUserPathBlock cuts the block out of file again, in place.
func removeUserPathBlock(file string) (bool, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	start := bytes.Index(raw, []byte(userPathBegin))
	if start < 0 {
		return false, nil
	}
	size := bytes.Index(raw[start:], []byte(userPathEnd))
	if size < 0 {
		return false, fmt.Errorf("%s has the line %q without its end; remove that block by hand", file, strings.TrimSpace(userPathBegin))
	}
	end := start + size + len(userPathEnd)
	if start == 0 && end == len(raw) {
		return true, os.Remove(file)
	}
	if start > 0 && raw[start-1] == '\n' {
		start--
	}
	// The result is shorter than the file, so moving the tail down and
	// cutting the end needs no disk space and never empties the file first.
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		return false, err
	}
	_, err = f.WriteAt(raw[end:], int64(start))
	if err == nil {
		err = f.Truncate(int64(start + len(raw) - end))
	}
	return err == nil, errors.Join(err, f.Close())
}

func addUserPathFish(file, rel string) (bool, error) {
	if _, err := os.Lstat(file); err == nil {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return false, err
	}
	body := userPathFishMark +
		"if not contains -- \"$HOME/" + rel + "\" $PATH\n" +
		"    set -gx PATH $PATH \"$HOME/" + rel + "\"\n" +
		"end\n"
	err := os.WriteFile(file, []byte(body), 0o644)
	return err == nil, err
}

// readsBashrc matches a login file's own ". ~/.bashrc" line.
var readsBashrc = regexp.MustCompile(`(?m)^[^#\n]*(^|[\s;&])(\.|source)\s+\S*\.bashrc\b`)

var pathWord = regexp.MustCompile(`(^|[^A-Za-z0-9_])(PATH|path|pathmunge)\b`)

// putsOnPath reports whether a startup file already puts rel, a directory
// under the home directory, on PATH: an uncommented line that names both, as
// Debian's ~/.profile and Fedora's ~/.bashrc do. A line it does not recognise
// costs nothing, because the block checks PATH again when the shell starts.
func putsOnPath(text, rel string) bool {
	dir := regexp.MustCompile(`/` + regexp.QuoteMeta(rel) + `/?(["':;)\s]|$)`)
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "#") && pathWord.MatchString(line) && dir.MatchString(line) {
			return true
		}
	}
	return false
}
