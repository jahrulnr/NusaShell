// Package toolchain finds the language runtimes a sandboxed command can
// run, without trusting the server's PATH alone (ADR-0019 §7).
package toolchain

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
)

// Runtime is one language runtime found on this host.
type Runtime struct {
	Name    string // "python" or "node"
	Command string // the name to call it by: Exe's base name without ".exe"
	Exe     string // the executable, symlinks resolved
	Bin     string // Exe's directory, put ahead of PATH
	Root    string // the install directory a sandbox must read: Bin, or its parent when Bin is named "bin"
}

// Host is what a scan reads, injected so tests can stand in for a machine.
type Host struct {
	Home     string              // the owner's home directory
	Deny     []string            // directories a Root must neither equal nor contain, besides Home
	Getenv   func(string) string // environment lookup; nil reads nothing
	LookPath func(string) (string, error)
	CanRead  func(path string) bool // sandbox.CanRead in production
}

// LocalHost is this process's Host: os.UserHomeDir, os.Getenv,
// exec.LookPath, and sandbox.CanRead, with deny as given.
func LocalHost(deny ...string) Host {
	home, _ := os.UserHomeDir()
	return Host{
		Home:     home,
		Deny:     deny,
		Getenv:   os.Getenv,
		LookPath: exec.LookPath,
		CanRead:  sandbox.CanRead,
	}
}

// candidate is one place a runtime's executable may live: either a direct
// path (exe) or a directory pattern holding at most one '*' whose matches,
// newest version first, each yield exe = <match>/<suf>.
type candidate struct {
	exe string
	dir string
	suf string
}

// Scan returns at most one runtime per language, python before node.
func Scan(h Host) []Runtime {
	var out []Runtime
	for _, name := range []string{"python", "node"} {
		if rt, ok := find(h, name); ok {
			out = append(out, rt)
		}
	}
	return out
}

// find returns the first candidate for name that passes every rule of
// ADR-0019 §7: the server's PATH first, then the platform's version
// managers and installers, newest version first.
func find(h Host, name string) (Runtime, bool) {
	lookNames := []string{name}
	if name == "python" {
		lookNames = []string{"python3", "python"}
	}
	for _, look := range lookNames {
		if h.LookPath == nil {
			break
		}
		if p, err := h.LookPath(look); err == nil {
			if rt, ok := accept(h, name, p); ok {
				return rt, true
			}
		}
	}
	for _, c := range platformCandidates(h, name) {
		for _, exe := range c.expand() {
			if rt, ok := accept(h, name, exe); ok {
				return rt, true
			}
		}
	}
	return Runtime{}, false
}

// expand yields the executable paths a candidate names: itself when it is
// a direct path, or <match>/<suf> for every directory the pattern matches,
// newest version first.
func (c candidate) expand() []string {
	if c.exe != "" {
		return []string{c.exe}
	}
	matches, err := filepath.Glob(c.dir)
	if err != nil {
		return nil
	}
	sort.Slice(matches, func(i, j int) bool {
		return compareVersions(matches[i], matches[j]) > 0
	})
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, filepath.Join(m, c.suf))
	}
	return out
}

// accept applies the §7 rules to one executable path and returns the
// Runtime it describes when every rule holds.
func accept(h Host, name, raw string) (Runtime, bool) {
	exe, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return Runtime{}, false
	}
	info, err := os.Stat(exe)
	if err != nil || !info.Mode().IsRegular() {
		return Runtime{}, false
	}
	if isShim(h, raw) || isShim(h, exe) {
		return Runtime{}, false
	}
	bin := filepath.Dir(exe)
	root := bin
	if strings.EqualFold(filepath.Base(bin), "bin") {
		root = filepath.Dir(bin)
	}
	if filepath.Dir(root) == root {
		return Runtime{}, false
	}
	for _, deny := range append([]string{h.Home}, h.Deny...) {
		if deny == "" {
			continue
		}
		if pathContains(root, deny) {
			return Runtime{}, false
		}
	}
	if h.Home != "" && pathContains(h.Home, root) && !insideManager(h, root) {
		return Runtime{}, false
	}
	if h.CanRead == nil || !h.CanRead(root) || !h.CanRead(exe) {
		return Runtime{}, false
	}
	return Runtime{
		Name:    name,
		Command: commandName(exe),
		Exe:     exe,
		Bin:     bin,
		Root:    root,
	}, true
}

// commandName is Exe's base name without a trailing ".exe".
func commandName(exe string) string {
	base := filepath.Base(exe)
	if len(base) > 4 && strings.EqualFold(base[len(base)-4:], ".exe") {
		base = base[:len(base)-4]
	}
	return base
}

// isShim reports whether path is a shim rather than a real runtime: a
// "shims" segment (pyenv), anything under Microsoft\WindowsApps (the
// Store aliases), or Volta's own bin (ADR-0019 §7).
func isShim(h Host, path string) bool {
	for _, p := range []string{path, filepath.ToSlash(path)} {
		for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
			if strings.EqualFold(seg, "shims") {
				return true
			}
		}
	}
	slashed := strings.ToLower(filepath.ToSlash(path))
	if strings.Contains(slashed, "/microsoft/windowsapps/") {
		return true
	}
	if h.Home != "" {
		voltaBin := filepath.ToSlash(filepath.Join(h.Home, ".volta", "bin"))
		if strings.HasPrefix(slashed, strings.ToLower(voltaBin)+"/") {
			return true
		}
	}
	return false
}

// pathContains reports whether inner equals outer or lies beneath it, on
// path-segment boundaries and case-insensitively on Windows.
func pathContains(outer, inner string) bool {
	o, i := foldPath(outer), foldPath(inner)
	if o == i {
		return true
	}
	sep := string(os.PathSeparator)
	if !strings.HasSuffix(o, sep) {
		o += sep
	}
	return strings.HasPrefix(i, o)
}

// foldPath cleans a path and folds case on Windows, where the filesystem
// is case-insensitive.
func foldPath(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

// insideManager reports whether root — already known to lie inside Home —
// sits inside one of the version manager or installer directories that may
// grant a Root there (ADR-0019 §7). The env-backed entries use the
// variable's value when it points inside Home.
func insideManager(h Host, root string) bool {
	for _, dir := range managerDirs(h) {
		if pathContains(dir, root) {
			return true
		}
	}
	return false
}

// compareVersions orders two paths by the digit runs of their base names
// as integer lists, descending: v20.11.1 beats v9.0.0, Python312 beats
// Python39 (ADR-0019 §7).
func compareVersions(a, b string) int {
	return compareDigits(digitRuns(filepath.Base(a)), digitRuns(filepath.Base(b)))
}

func compareDigits(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

// digitRuns extracts the consecutive digit sequences of s as integers.
func digitRuns(s string) []int {
	var out []int
	for i := 0; i < len(s); {
		if s[i] < '0' || s[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		n := 0
		for _, d := range s[i:j] {
			n = n*10 + int(d-'0')
		}
		out = append(out, n)
		i = j
	}
	return out
}
