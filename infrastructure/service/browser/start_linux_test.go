//go:build linux

package browser

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeScript(t *testing.T, dir, name, script string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStartableAnswersFromTheVersionRun(t *testing.T) {
	dir := t.TempDir()
	ok := writeScript(t, dir, "ok", "#!/bin/sh\necho 'Chromium 149.0.1'\nexit 0\n")
	if reason, good := startable(ok); !good || reason != "" {
		t.Fatalf("ok script: reason %q ok %v", reason, good)
	}
	failing := writeScript(t, dir, "bad", "#!/bin/sh\necho 'first line' >&2\necho 'Running as root without --no-sandbox is not supported.' >&2\nexit 1\n")
	reason, good := startable(failing)
	if good {
		t.Fatal("a non-zero exit must not count as startable")
	}
	if reason != "Running as root without --no-sandbox is not supported." {
		t.Fatalf("reason = %q, want the last stderr line", reason)
	}
	// The same path with different content is checked again (size changes).
	rewritten := writeScript(t, dir, "bad", "#!/bin/sh\nexit 0\n")
	if reason, good := startable(rewritten); !good || reason != "" {
		t.Fatalf("rewritten script: reason %q ok %v", reason, good)
	}
}

// The start check caches a pass only: installing what a browser was
// missing changes neither its mtime nor its size, so a failure must be
// asked again — "Check again" has to see the fix.
func TestStartableAsksAgainAfterAFailure(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	script := writeScript(t, dir, "browser", "#!/bin/sh\n[ -f '"+ready+"' ] || { echo 'missing system libraries: libfoo.so' >&2; exit 127; }\necho 'chrome 149'\n")
	reason, ok := startable(script)
	if ok || reason != "missing system libraries: libfoo.so" {
		t.Fatalf("before the fix: reason %q ok %v, want the failure", reason, ok)
	}
	// The browser itself is untouched: only a sibling appeared.
	if err := os.WriteFile(ready, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if reason, ok := startable(script); !ok || reason != "" {
		t.Fatalf("after the fix: reason %q ok %v, want it startable", reason, ok)
	}
}

func TestStartableTreatsATimeoutAsStartable(t *testing.T) {
	old := startCheckTimeout
	startCheckTimeout = 300 * time.Millisecond
	t.Cleanup(func() { startCheckTimeout = old })
	slow := writeScript(t, t.TempDir(), "slow", "#!/bin/sh\nsleep 5\nexit 0\n")
	if reason, good := startable(slow); !good || reason != "" {
		t.Fatalf("slow start: reason %q ok %v; a timeout proves nothing and stays startable", reason, good)
	}
}

// A glibc binary on a host without its loader never starts: the kernel
// answers ENOENT. The reason names glibc, which is what the host lacks.
func TestStartableNamesAMissingGlibcLoader(t *testing.T) {
	trueBin, err := os.ReadFile("/bin/true")
	if err != nil {
		t.Skip("no /bin/true to patch")
	}
	old := []byte("/lib64/ld-linux-x86-64.so.2")
	if !bytes.Contains(trueBin, old) {
		t.Skip("/bin/true does not ask for the glibc loader here")
	}
	patched := bytes.Replace(trueBin, old, []byte("/nope0/ld-linux-x86-64.so.2"), 1)
	p := filepath.Join(t.TempDir(), "glibc-chrome")
	if err := os.WriteFile(p, patched, 0o755); err != nil {
		t.Fatal(err)
	}
	reason, good := startable(p)
	if good {
		t.Fatal("a binary whose loader is missing cannot start")
	}
	if reason != "needs glibc, which this system does not have" {
		t.Fatalf("reason = %q, want the glibc sentence", reason)
	}
}

// The loader names the first missing library; ldd lists every one, and the
// reason is the package-less list an administrator installs by capability.
func TestStartableListsEveryMissingLibraryFromLdd(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeScript(t, bin, "ldd", "#!/bin/sh\nprintf '\\tlinux-vdso.so.1 (0x00007ffd)\\n\\tlibnss3.so => not found\\n\\tlibnspr4.so => not found\\n\\tlibc.so.6 => /lib64/libc.so.6 (0x00007f)\\n'\n")
	chrome := writeScript(t, dir, "chrome", "#!/bin/sh\necho '/chrome: error while loading shared libraries: libnss3.so: cannot open shared object file: No such file or directory' >&2\nexit 127\n")
	t.Setenv("PATH", bin)
	reason, good := startable(chrome)
	if good {
		t.Fatal("a binary whose libraries are missing cannot start")
	}
	if reason != "missing system libraries: libnss3.so, libnspr4.so" {
		t.Fatalf("reason = %q", reason)
	}
}

// Without ldd the loader's own line still names the library.
func TestStartableFallsBackToTheLoaderLineWithoutLdd(t *testing.T) {
	dir := t.TempDir()
	chrome := writeScript(t, dir, "chrome", "#!/bin/sh\necho '/chrome: error while loading shared libraries: libatk-1.0.so.0: cannot open shared object file: No such file or directory' >&2\nexit 127\n")
	t.Setenv("PATH", dir)
	reason, good := startable(chrome)
	if good {
		t.Fatal("a binary whose libraries are missing cannot start")
	}
	if reason != "missing system libraries: libatk-1.0.so.0" {
		t.Fatalf("reason = %q, want the soname from the loader's line", reason)
	}
}

// A host whose package manager cannot install by capability gets the
// names: Debian's apt chromium carries its libraries, so there the apt
// method is the way; Ubuntu's chromium is a snap stub, so its apt-get is not.
func TestCapabilityErrorNamesTheLibraries(t *testing.T) {
	release := filepath.Join(t.TempDir(), "os-release")
	if err := os.WriteFile(release, []byte("ID=debian\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldLook, oldRelease := lookPath, osReleasePath
	lookPath = func(name string) (string, error) {
		if name == "apt-get" {
			return "/usr/bin/apt-get", nil
		}
		return "", os.ErrNotExist
	}
	osReleasePath = release
	t.Cleanup(func() { lookPath, osReleasePath = oldLook, oldRelease })
	err := capabilityError([]string{"libnss3.so", "libnspr4.so"})
	if err == nil || !strings.Contains(err.Error(), "libnss3.so, libnspr4.so") || !strings.Contains(err.Error(), "apt-get") {
		t.Fatalf("error = %v, want the libraries named and the apt method suggested", err)
	}
	if err := os.WriteFile(release, []byte("ID=ubuntu\nID_LIKE=debian\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = capabilityError([]string{"libnss3.so", "libnspr4.so"})
	if err == nil || !strings.Contains(err.Error(), "libnss3.so, libnspr4.so") || strings.Contains(err.Error(), "apt-get") {
		t.Fatalf("error = %v, want the libraries named without suggesting Ubuntu's snap stub", err)
	}
	lookPath = func(string) (string, error) { return "", os.ErrNotExist }
	if err := capabilityError([]string{"libnss3.so"}); err == nil || !strings.Contains(err.Error(), "libnss3.so") {
		t.Fatalf("error = %v, want the library named", err)
	}
}

func TestReadDebDepsTakesOnlyExpressions(t *testing.T) {
	dir := t.TempDir()
	write := "libasound2 (>= 1.0.17)\n# a comment\n\nlibnss3 (>= 2:3.35)\n-o something\n  libxext6  \n"
	if err := os.WriteFile(filepath.Join(dir, "deb.deps"), []byte(write), 0o644); err != nil {
		t.Fatal(err)
	}
	got := readDebDeps(dir)
	want := []string{"libasound2 (>= 1.0.17)", "libnss3 (>= 2:3.35)", "libxext6"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("readDebDeps = %q, want %q", got, want)
	}
	if got := readDebDeps(t.TempDir()); got != nil {
		t.Fatalf("no deb.deps must answer nothing, got %q", got)
	}
}

func TestAptSatisfyStepsAndCommand(t *testing.T) {
	exprs := []string{"libasound2 (>= 1.0.17)", "libcurl3-gnutls | libcurl4"}
	steps := aptSatisfySteps(exprs)
	if len(steps) != 2 || strings.Join(steps[0], " ") != "update" {
		t.Fatalf("steps = %v, want update then satisfy", steps)
	}
	want := []string{"satisfy", "-y", "--no-install-recommends", exprs[0], exprs[1]}
	if strings.Join(steps[1], "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("satisfy step = %q, want %q", steps[1], want)
	}
	if got := satisfyCommand("apt-get", exprs); got != `apt-get satisfy -y --no-install-recommends 'libasound2 (>= 1.0.17)' 'libcurl3-gnutls | libcurl4'` {
		t.Fatalf("command = %q", got)
	}
}

func TestCapabilityNamesAndCommand(t *testing.T) {
	caps := capabilityNames([]string{"libnss3.so", "libnspr4.so"})
	if want := []string{"libnss3.so()(64bit)", "libnspr4.so()(64bit)"}; strings.Join(caps, " ") != strings.Join(want, " ") {
		t.Fatalf("capabilities = %v, want %v", caps, want)
	}
	if got := capabilityCommand("dnf", caps); got != "dnf install -y 'libnss3.so()(64bit)' 'libnspr4.so()(64bit)'" {
		t.Fatalf("command = %q", got)
	}
}
