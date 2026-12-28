// Package reporuntime stores private runtime installations and launchers.
package reporuntime

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
)

type Local struct{ root string }

func NewLocal(root string) *Local { return &Local{root: root} }

var (
	_ drepo.PythonRuntime  = (*Local)(nil)
	_ drepo.ProgramRuntime = (*Local)(nil)
)

func (s *Local) Cached() (string, error) {
	raw, err := os.ReadFile(filepath.Join(s.root, "python-path"))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	path := strings.TrimSpace(string(raw))
	if path == "" {
		return "", nil
	}
	return filepath.Join(s.root, path), nil
}

// The skills environment's pointer holds the key it was built for and its
// interpreter, so one built for another lock or CPython is never served.
const environmentPointer = "skills-python"

func (s *Local) CachedEnvironment(key string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(s.root, environmentPointer))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	built, path, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	if built != key || path == "" {
		return "", nil
	}
	path = filepath.Join(s.root, path)
	// Stat follows the link to the CPython it was made from, so an
	// environment whose base is gone is rebuilt.
	if _, err := os.Stat(path); err != nil {
		return "", nil
	}
	return path, nil
}

type environment struct {
	root, dir, key string
	committed      bool
}

func (s *Local) StageEnvironment(key string, lock []byte) (drepo.PythonEnvironment, error) {
	if err := os.MkdirAll(s.root, 0755); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(s.root, "skills-env-")
	if err != nil {
		return nil, err
	}
	staged := &environment{root: s.root, dir: dir, key: key}
	if err := os.WriteFile(staged.Lock(), lock, 0644); err != nil {
		_ = staged.Close()
		return nil, err
	}
	return staged, nil
}

func (e *environment) Root() string { return e.dir }
func (e *environment) Lock() string { return filepath.Join(e.dir, "requirements.lock") }
func (e *environment) Executable() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(e.dir, "Scripts", "python.exe")
	}
	return filepath.Join(e.dir, "bin", "python3")
}
func (e *environment) Close() error {
	if e.committed {
		return nil
	}
	return os.RemoveAll(e.dir)
}
func (e *environment) Commit() error {
	relative, err := filepath.Rel(e.root, e.Executable())
	if err != nil {
		return err
	}
	if err := repoconfig.NewLocal().WriteAtomic(filepath.Join(e.root, environmentPointer), []byte(e.key+"\n"+relative)); err != nil {
		return err
	}
	e.committed = true
	return nil
}

// Prune spares every CPython installation: an MCP server the owner registered
// may name one by its absolute path, and nothing here records that.
func (s *Local) Prune() error {
	raw, err := os.ReadFile(filepath.Join(s.root, environmentPointer))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	_, path, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	current, _, _ := strings.Cut(filepath.ToSlash(path), "/")
	entries, err := os.ReadDir(s.root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var failed error
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == current || (!strings.HasPrefix(entry.Name(), "skills-env-") && !strings.HasPrefix(entry.Name(), "program-")) {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < 24*time.Hour {
			continue
		}
		failed = errors.Join(failed, os.RemoveAll(filepath.Join(s.root, entry.Name())))
	}
	return failed
}

func pythonExecutable(dir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "python", "python.exe")
	}
	return filepath.Join(dir, "python", "bin", "python3")
}

type installation struct {
	root, dir string
	committed bool
}

func (i *installation) Executable() string { return pythonExecutable(i.dir) }
func (i *installation) Close() error {
	if i.committed {
		return nil
	}
	return os.RemoveAll(i.dir)
}
func (i *installation) Commit() error {
	relative, err := filepath.Rel(i.root, i.Executable())
	if err != nil {
		return err
	}
	// Installations keep immutable paths. Parallel bootstraps may publish
	// either validated interpreter without moving/deleting one in use.
	if err := repoconfig.NewLocal().WriteAtomic(filepath.Join(i.root, "python-path"), []byte(relative)); err != nil {
		return err
	}
	i.committed = true
	return nil
}

func (s *Local) Stage(ctx context.Context, archive io.Reader) (result drepo.RuntimeInstallation, retErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.root, 0755); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(s.root, "python-")
	if err != nil {
		return nil, err
	}
	staged := &installation{root: s.root, dir: dir}
	defer func() {
		if retErr != nil {
			_ = staged.Close()
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	// Extraction runs before the caller verifies the archive checksum, so a
	// corrupt payload must stay bounded instead of filling the disk. The cap
	// is one byte over the limit so N==0 after the loop means the stream
	// truly exceeded maxExtracted rather than ending on the boundary.
	const maxExtracted = 1 << 30
	limited := &io.LimitedReader{R: gz, N: maxExtracted + 1}
	reader := tar.NewReader(limited)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := filepath.FromSlash(header.Name)
		if err := root.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return nil, err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, header.FileInfo().Mode().Perm()); err != nil {
				return nil, err
			}
		case tar.TypeReg, tar.TypeRegA:
			file, err := root.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, header.FileInfo().Mode().Perm())
			if err != nil {
				return nil, err
			}
			_, copyErr := io.Copy(file, reader)
			closeErr := file.Close()
			if copyErr != nil {
				return nil, copyErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
		case tar.TypeSymlink:
			if err := root.Symlink(filepath.FromSlash(header.Linkname), name); err != nil {
				return nil, err
			}
		case tar.TypeLink:
			if err := root.Link(filepath.FromSlash(header.Linkname), name); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unsupported Python archive entry %q (type %d)", header.Name, header.Typeflag)
		}
	}
	if limited.N <= 0 {
		return nil, fmt.Errorf("python archive exceeds %d bytes decompressed", maxExtracted)
	}
	return staged, nil
}

// Launchers names each program in <root>/bin and the subcommand it runs.
var Launchers = map[string]string{
	"python":           "python",
	"python3":          "python",
	"nusashell-python": "skill-python",
	"office2pdf":       "office2pdf",
}

func launcherPath(root, name string) string {
	return filepath.Join(root, "bin", name+executableSuffix())
}

// SkillLauncher is the path skills are given for their Python. It stays the
// same while the environment behind it is replaced by an update, because a
// thread's history keeps naming it.
func SkillLauncher(root string) string { return launcherPath(root, "nusashell-python") }

// PrepareLaunchers makes python/python3 resolve lazily through the same binary.
// Runtime selection happens only on invocation, so shell/Node tools stay usable
// without Python or network access. Agents also run these from a shell of their
// own, so each one leads to its root by itself.
//
// Windows gets the binary itself under the launcher's name, and main reads the
// command and the root from there. A .cmd script cannot do it: cmd.exe parses
// the arguments again, so a file called A&B.docx would run B.docx.
func PrepareLaunchers(root, executable string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	quote := func(text string) string { return "'" + strings.ReplaceAll(text, "'", "'\\''") + "'" }
	for name, command := range Launchers {
		path := launcherPath(root, name)
		if runtime.GOOS == "windows" {
			if err := linkProgram(executable, path); err != nil {
				return err
			}
			continue
		}
		text := "#!/bin/sh\nexport NUSASHELL_RUNTIME_DIR=" + quote(root) + "\nexec " + quote(executable) + " " + command + " \"$@\"\n"
		if err := repoconfig.NewLocal().WriteAtomic(path, []byte(text)); err != nil {
			return err
		}
		if err := os.Chmod(path, 0755); err != nil {
			return err
		}
	}
	return nil
}

// linkProgram makes target the same program as source: a hard link, or a copy
// when they are on different volumes. A target that is running cannot be
// overwritten on Windows but can be renamed, so the old one steps aside first.
func linkProgram(source, target string) error {
	want, err := os.Stat(source)
	if err != nil {
		return err
	}
	if have, err := os.Stat(target); err == nil {
		if have.Size() == want.Size() && have.ModTime().Equal(want.ModTime()) {
			return nil
		}
		if err := os.Rename(target, fmt.Sprintf("%s.old-%d", target, time.Now().UnixNano())); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	if err := os.Link(source, target); err != nil {
		if err := copyProgram(source, target, want.ModTime()); err != nil {
			return err
		}
	}
	old, err := filepath.Glob(filepath.Join(filepath.Dir(target), "*.old-*"))
	if err != nil {
		return err
	}
	for _, path := range old {
		// One still running stays until a later start.
		_ = os.Remove(path)
	}
	return nil
}

func copyProgram(source, target string, modified time.Time) error {
	from, err := os.Open(source)
	if err != nil {
		return err
	}
	defer from.Close()
	stage, err := os.CreateTemp(filepath.Dir(target), "launcher-")
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	_, copyErr := io.Copy(stage, from)
	if err := errors.Join(copyErr, stage.Chmod(0755), stage.Close()); err != nil {
		return err
	}
	if err := os.Chtimes(stage.Name(), modified, modified); err != nil {
		return err
	}
	return os.Rename(stage.Name(), target)
}
