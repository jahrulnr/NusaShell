//go:build linux

package browser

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
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// startCheckTimeout bounds `<path> --version`. A browser that has not
// answered in ten seconds proves nothing either way, so the timeout counts
// the program as startable rather than failing a slow cold start.
var startCheckTimeout = 10 * time.Second

// startCheckTimeout is also the deadline for ldd, which answers at once when
// it answers at all.
const libraryCheckTimeout = 10 * time.Second

// glibcLoaderPath is the ELF interpreter the Chrome for Testing Linux build
// asks the kernel for. A host without it (Alpine and its musl loader, for
// one) can never run that archive: the exec fails with ENOENT before any
// library is even looked for.
var glibcLoaderPath = "/lib64/ld-linux-x86-64.so.2"

// hasGlibcLoader reports whether this host has the glibc loader the Chrome
// for Testing build needs.
func hasGlibcLoader() bool {
	_, err := os.Stat(glibcLoaderPath)
	return err == nil
}

// downloadRunnable reports whether Chrome for Testing could run here: on
// Linux only where its loader exists, everywhere else always (the archive
// is built for the host's own libc).
func downloadRunnable() bool {
	return hasGlibcLoader()
}

type startKey struct {
	path  string
	mtime int64
	size  int64
}

// startChecks caches only a pass, keyed by path, mtime and size: the
// offer, the install and a launch attempt all ask about the same file. A
// failure is never cached — what makes a browser fail (system libraries
// installed a moment ago, a sibling file that appeared) changes neither
// the binary's mtime nor its size, so "Check again" must ask again.
var startChecks = struct {
	mu   sync.Mutex
	seen map[startKey]bool
}{seen: map[startKey]bool{}}

// startable reports whether path starts on this Linux host: `<path>
// --version` runs and exits 0. A definite failure — the program could not
// start at all (a missing loader, a binary built for another machine), or
// it exited non-zero — answers ok=false with one plain line saying why; a
// timeout answers ok=true.
func startable(path string) (string, bool) {
	st, err := os.Stat(path)
	if err != nil {
		return "it cannot be read: " + oneLine(err.Error()), false
	}
	key := startKey{path: path, mtime: st.ModTime().UnixNano(), size: st.Size()}
	startChecks.mu.Lock()
	if startChecks.seen[key] {
		startChecks.mu.Unlock()
		return "", true
	}
	startChecks.mu.Unlock()
	reason, ok := checkStart(path)
	if ok {
		startChecks.mu.Lock()
		startChecks.seen[key] = true
		startChecks.mu.Unlock()
	}
	return reason, ok
}

// checkStart runs the start check once.
func checkStart(path string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), startCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	// A child of the browser may hold the output pipe past the kill; the
	// wait delay keeps the timeout a timeout.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", true
	}
	if err == nil {
		return "", true
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		// It never ran: the kernel or exec refused it. A missing ELF
		// interpreter is the glibc archive on a musl host; exec format
		// error is a binary built for another machine.
		if isMissingInterpreter(err, path) {
			return "needs " + libcName(elfInterpreter(path)) + ", which this system does not have", false
		}
		if line := lastLine(out.String()); line != "" {
			return line, false
		}
		return startCause(err), false
	}
	// It ran and exited non-zero. The loader names missing libraries, the
	// ldd list has all of them; anything else the program said on its way
	// out is the reason.
	if missing := missingLibraries(path); len(missing) > 0 {
		return "missing system libraries: " + strings.Join(missing, ", "), false
	}
	if name, ok := loaderMissingName(out.String()); ok {
		return "missing system libraries: " + name, false
	}
	if line := lastLine(out.String()); line != "" {
		return line, false
	}
	return startCause(err), false
}

// isMissingInterpreter reports an exec that failed because the ELF
// interpreter the binary names is not on this machine.
func isMissingInterpreter(err error, path string) bool {
	if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	interp := elfInterpreter(path)
	if interp == "" {
		return false
	}
	_, serr := os.Stat(interp)
	return errors.Is(serr, fs.ErrNotExist)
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
	const marker = "error while loading shared libraries: "
	at := strings.Index(out, marker)
	if at < 0 {
		return "", false
	}
	rest := out[at+len(marker):]
	name, _, _ := strings.Cut(rest, ":")
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, " \t\n") {
		return "", false
	}
	return name, true
}

// missingLibraries asks the dynamic loader which shared libraries a
// binary still needs: every soname ldd reports as not found, in the order
// it lists them. A host without ldd (or a binary ldd cannot read) answers
// nothing — the start check's own output then speaks.
func missingLibraries(path string) []string {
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

// capabilityNames turns sonames into the package-capability names dnf and
// zypper resolve: libnss3.so → libnss3.so()(64bit). Only amd64 is ever
// offered the download, so the suffix is fixed.
func capabilityNames(sonames []string) []string {
	out := make([]string, 0, len(sonames))
	for _, s := range sonames {
		out = append(out, s+"()(64bit)")
	}
	return out
}

// lastLine is the last non-empty line of s, as one plain line.
func lastLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := oneLine(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

// startCause turns an exec error into a plain reason clause: the cause
// under the fork/exec wrapper, on one line.
func startCause(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) && pathErr.Err != nil {
		return oneLine(pathErr.Err.Error())
	}
	return oneLine(err.Error())
}

// oneLine collapses s to a single trimmed line of at most 200 characters.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:199]) + "…"
	}
	return s
}

// ensureSharedLibraries installs the system libraries the downloaded
// Chrome still needs, by the capability names dnf and zypper resolve
// (libnss3.so()(64bit)), so no package list is kept here. It repeats while
// ldd reports libraries it has not installed yet and stops when a round
// makes no progress. A host whose package manager cannot install by
// capability — apt installs chromium with all its libraries — or that does
// not let NusaShell run the install is told the exact command instead.
func ensureSharedLibraries(ctx context.Context, path string, log io.Writer) error {
	tried := map[string]bool{}
	elevated := hostElevated(lookPath)
	for range 8 {
		missing := missingLibraries(path)
		if len(missing) == 0 {
			return nil
		}
		if manager, bin := capabilityManager(); manager != "" {
			caps := capabilityNames(missing)
			var fresh []string
			for _, cap := range caps {
				if !tried[cap] {
					fresh = append(fresh, cap)
				}
			}
			if len(fresh) == 0 {
				return fmt.Errorf("the browser still needs system libraries after installing them: %s", strings.Join(missing, ", "))
			}
			steps, _ := elevated.Plan(bin, manager, [][]string{append([]string{"install", "-y"}, fresh...)})
			if len(steps) == 0 {
				return &dservice.BrowserInstallManual{Commands: []string{elevated.Display(capabilityCommand(manager, caps))}}
			}
			for _, cap := range fresh {
				tried[cap] = true
			}
			if err := runSteps(ctx, steps, log); err != nil {
				return fmt.Errorf("installing the missing system libraries: %w", err)
			}
			continue
		}
		// apt installs no library by soname: the Chrome for Testing archive
		// carries its own dependency list for it (deb.deps beside the
		// binary), which apt-get satisfy answers in one call.
		aptBin, err := lookPath("apt-get")
		if err != nil {
			return capabilityError(missing)
		}
		if tried["apt"] {
			return fmt.Errorf("the browser still needs system libraries after installing its deb.deps: %s", strings.Join(missing, ", "))
		}
		exprs := readDebDeps(filepath.Dir(path))
		if len(exprs) == 0 {
			return capabilityError(missing)
		}
		steps, _ := elevated.Plan(aptBin, "apt-get", aptSatisfySteps(exprs))
		if len(steps) == 0 {
			return &dservice.BrowserInstallManual{Commands: []string{
				elevated.Display("apt-get", "update"),
				elevated.Display(satisfyCommand("apt-get", exprs)),
			}}
		}
		tried["apt"] = true
		if err := runSteps(ctx, steps, log); err != nil {
			return fmt.Errorf("installing the missing system libraries: %w", err)
		}
	}
	if missing := missingLibraries(path); len(missing) > 0 {
		return fmt.Errorf("the browser still needs system libraries after installing them: %s", strings.Join(missing, ", "))
	}
	return nil
}

// debDepsName is the dependency list a Chrome for Testing archive ships
// for Debian's apt, beside the binary.
const debDepsName = "deb.deps"

// readDebDeps reads the archive's deb.deps: one apt dependency expression
// per line. Only a line that begins with a letter or digit is an
// expression apt is asked to satisfy — a blank, a comment, or anything
// else is not handed to apt.
func readDebDeps(dir string) []string {
	raw, err := os.ReadFile(filepath.Join(dir, debDepsName))
	if err != nil {
		return nil
	}
	var out []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if r := rune(line[0]); !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			continue
		}
		out = append(out, line)
	}
	return out
}

// aptSatisfySteps is apt-get's answer to the deb.deps expressions: refresh
// the index, then satisfy every expression in one call — each expression
// is one argument, as apt expects a dependency string.
func aptSatisfySteps(exprs []string) [][]string {
	return [][]string{
		{"update"},
		append([]string{"satisfy", "-y", "--no-install-recommends"}, exprs...),
	}
}

// satisfyCommand renders the satisfy step as a person pastes it: the
// expressions carry spaces and parentheses, so each is single-quoted.
func satisfyCommand(name string, exprs []string) string {
	quoted := make([]string, len(exprs))
	for i, e := range exprs {
		quoted[i] = "'" + strings.ReplaceAll(e, "'", `'\''`) + "'"
	}
	return name + " satisfy -y --no-install-recommends " + strings.Join(quoted, " ")
}

// capabilityManager answers the package manager that installs a library by
// its soname capability: dnf or zypper, whichever is on PATH.
func capabilityManager() (name, bin string) {
	for _, name := range []string{"dnf", "zypper"} {
		if p, err := lookPath(name); err == nil {
			return name, p
		}
	}
	return "", ""
}

// capabilityCommand is the command an administrator types to install the
// capability names: the names carry parentheses, so they are quoted.
func capabilityCommand(manager string, caps []string) string {
	quoted := make([]string, len(caps))
	for i, c := range caps {
		quoted[i] = "'" + c + "'"
	}
	return manager + " install -y " + strings.Join(quoted, " ")
}

// capabilityError explains the libraries this host's package manager
// cannot install by capability: apt installs chromium with its libraries,
// so the apt method is the way out; another manager leaves the names.
func capabilityError(missing []string) error {
	names := strings.Join(missing, ", ")
	// On Debian the apt method installs chromium with its libraries; on
	// Ubuntu that method is not offered (apt's chromium is a snap stub),
	// so the names are all there is to say.
	if _, err := lookPath("apt-get"); err == nil && !readOSRelease().ubuntuFamily() {
		return fmt.Errorf("the downloaded Chrome needs system libraries this host lacks: %s; install chromium with apt-get instead (Settings → Tools → Browser, the apt method)", names)
	}
	return fmt.Errorf("the downloaded Chrome needs system libraries this host lacks: %s; install them as an administrator and install again", names)
}
