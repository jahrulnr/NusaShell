package system

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// StartCheck proves that a program starts on this host: it runs the program
// with Args, which must make it answer and exit 0 without doing any work.
// A path that resolves proves only that a file is there; a missing loader,
// library or DLL, a build for another machine, and a broken virtual
// environment all show up when the program runs.
//
// A pass is remembered, so a status read or a per-call lookup does not start
// a process every time. It holds while the file and its folder are unchanged
// (a library deleted beside the program changes the folder) and for
// passLifetime at most, because what a program needs from the rest of the
// system can go away without touching either. A failure is asked again each
// time, since the fix is usually outside the file, except a program that
// hung: it is left alone for hangLifetime.
type StartCheck struct {
	Args    []string
	Timeout time.Duration

	mu   sync.Mutex
	seen map[string]startResult
}

const (
	passLifetime = 10 * time.Minute
	hangLifetime = time.Minute
)

type startResult struct {
	file, dir startStamp
	reason    string
	until     time.Time
}

type startStamp struct{ mtime, size int64 }

func stampOf(path string) (startStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		return startStamp{}, err
	}
	return startStamp{mtime: info.ModTime().UnixNano(), size: info.Size()}, nil
}

// Reason answers "" when the program at path starts here, else one plain
// clause saying why it does not. It takes the login environment, the one the
// real run gets.
func (c *StartCheck) Reason(path string) string {
	file, err := stampOf(path)
	if err != nil {
		return StartFailure(path, err, "")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	dir, _ := stampOf(filepath.Dir(real))

	// Held while the program runs: callers that ask about the same program
	// together get one process and one answer.
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.seen[path]; ok && r.file == file && r.dir == dir && time.Now().Before(r.until) {
		return r.reason
	}
	delete(c.seen, path)

	ctx, cancel := context.WithTimeout(context.Background(), c.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, c.Args...)
	cmd.Env = LoginEnviron(os.Environ())
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	// A child may hold the output pipe past the kill; the wait delay keeps
	// the timeout a timeout.
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	if c.seen == nil {
		c.seen = map[string]startResult{}
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		reason := fmt.Sprintf("it did not answer within %s", c.Timeout)
		c.seen[path] = startResult{file: file, dir: dir, reason: reason, until: time.Now().Add(hangLifetime)}
		return reason
	case err != nil:
		return StartFailure(path, err, out.String())
	}
	c.seen[path] = startResult{file: file, dir: dir, until: time.Now().Add(passLifetime)}
	return ""
}

// Forget drops what is remembered about path. A caller whose real run failed
// uses it, so the next check looks again instead of repeating an old pass.
func (c *StartCheck) Forget(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.seen, path)
}

// StartFailure explains a program that did not start as one plain clause:
// what this host lacks when the failure says so, else the program's own last
// line, else the cause. err is what running it returned and output what it
// printed.
func StartFailure(path string, err error, output string) string {
	exit, ran := errors.AsType[*exec.ExitError](err)
	if !ran {
		// It never ran: the kernel or exec refused it. A missing ELF
		// interpreter is a glibc build on a musl host, or the other way
		// round; a missing script interpreter is a virtual environment
		// whose Python is gone. Either reads as "no such file" although
		// the program itself is there.
		if errors.Is(err, fs.ErrNotExist) {
			if interp := elfInterpreter(path); interp != "" && !fileExists(interp) {
				return "needs " + libcName(interp) + ", which this system does not have"
			}
			if interp := scriptInterpreter(path); interp != "" && !fileExists(interp) {
				return "needs " + interp + ", which is no longer there"
			}
		}
		if line := LastLine(output); line != "" {
			return line
		}
		return startCause(err)
	}
	// It ran and failed. On Linux the loader names one missing library and
	// ldd has all of them; macOS's loader names it on a line of its own, and
	// Windows answers with a status code and no text.
	if missing := MissingLibraries(path); len(missing) > 0 {
		return "missing system libraries: " + strings.Join(missing, ", ")
	}
	if name, ok := loaderMissingName(output); ok {
		return "missing system libraries: " + name
	}
	if _, after, ok := strings.Cut(output, "Library not loaded: "); ok {
		name, _, _ := strings.Cut(after, "\n")
		return "a library it needs did not load: " + OneLine(name)
	}
	if runtime.GOOS == "windows" {
		if reason := windowsStartStatus(uint32(exit.ExitCode())); reason != "" {
			return reason
		}
	}
	if line := LastLine(output); line != "" {
		return line
	}
	return startCause(err)
}

// windowsStartStatus reads the NTSTATUS Windows ends a process with when its
// loader gave up; "" for an ordinary exit code.
func windowsStartStatus(code uint32) string {
	switch code {
	case 0xC0000135: // STATUS_DLL_NOT_FOUND
		return "a DLL it needs is missing; the Microsoft Visual C++ Redistributable usually provides it"
	case 0xC0000138, 0xC0000139: // STATUS_ORDINAL_NOT_FOUND, STATUS_ENTRYPOINT_NOT_FOUND
		return "a DLL it needs is an incompatible version"
	case 0xC000007B: // STATUS_INVALID_IMAGE_FORMAT
		return "it, or a DLL it needs, is damaged or built for another processor"
	case 0xC0000142: // STATUS_DLL_INIT_FAILED
		return "a DLL it needs failed to initialize"
	case 0xC000001D: // STATUS_ILLEGAL_INSTRUCTION
		return "it uses instructions this processor does not have"
	}
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// elfInterpreter reads the ELF interpreter (the dynamic loader) a binary
// asks the kernel for; "" when it names none or is not an ELF.
func elfInterpreter(path string) string {
	f, err := elf.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type != elf.PT_INTERP {
			continue
		}
		buf := make([]byte, p.Filesz)
		if _, err := io.ReadFull(p.Open(), buf); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return ""
		}
		return strings.TrimRight(string(buf), "\x00")
	}
	return ""
}

// scriptInterpreter reads the program a script's first line names; "" when
// the file is not a script.
func scriptInterpreter(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	rest, ok := strings.CutPrefix(line, "#!")
	if !ok {
		return ""
	}
	if fields := strings.Fields(rest); len(fields) > 0 {
		return fields[0]
	}
	return ""
}

// libcName names the C library an ELF interpreter belongs to.
func libcName(interp string) string {
	if strings.Contains(filepath.Base(interp), "musl") {
		return "musl libc"
	}
	return "glibc"
}

// loaderMissingName reads the one library the dynamic loader named in a
// failed start's output: "…: error while loading shared libraries:
// libnss3.so: cannot open shared object file: …".
func loaderMissingName(out string) (string, bool) {
	_, after, ok := strings.Cut(out, "error while loading shared libraries: ")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(after, ":")
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, " \t\n") {
		return "", false
	}
	return name, true
}

// libraryCheckTimeout bounds ldd, which answers at once when it answers at
// all.
const libraryCheckTimeout = 10 * time.Second

// MissingLibraries asks Linux's dynamic loader which shared libraries a
// binary still needs: every soname ldd reports as not found, in the order it
// lists them. A host without ldd, a binary ldd cannot read, and every other
// system answer nothing.
func MissingLibraries(path string) []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), libraryCheckTimeout)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "ldd", path).CombinedOutput()
	var names []string
	for line := range strings.SplitSeq(string(out), "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "=> not found") {
			continue
		}
		name, _, _ := strings.Cut(line, " => ")
		name = strings.TrimSpace(name)
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// LastLine is the last non-empty line of s, as one plain line.
func LastLine(s string) string {
	lines := strings.Split(s, "\n")
	for _, line := range slices.Backward(lines) {
		if line := OneLine(line); line != "" {
			return line
		}
	}
	return ""
}

// startCause turns an exec error into a plain reason clause: the cause
// under the fork/exec wrapper, on one line.
func startCause(err error) string {
	if pathErr, ok := errors.AsType[*os.PathError](err); ok && pathErr.Err != nil {
		return OneLine(pathErr.Err.Error())
	}
	return OneLine(err.Error())
}

// OneLine collapses s to a single trimmed line of at most 200 characters.
func OneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:199]) + "…"
	}
	return s
}
