package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// askByLaunchOnly is macOS and Windows: a lookup may not ask a browser for
// its version.
func askByLaunchOnly(t *testing.T) {
	t.Helper()
	old := versionCheckSafe
	versionCheckSafe = false
	t.Cleanup(func() { versionCheckSafe = old })
}

// onPath makes the host's lookup answer only these browsers.
func onPath(t *testing.T, found map[string]string) {
	t.Helper()
	old := lookPath
	lookPath = func(name string) (string, error) {
		if p := found[name]; p != "" {
			return p, nil
		}
		return "", exec.ErrNotFound
	}
	t.Cleanup(func() { lookPath = old })
}

// scriptedLaunch replaces the headless launch and records what it was asked.
func scriptedLaunch(t *testing.T, answer func(path string) (string, bool)) *[]string {
	t.Helper()
	var asked []string
	old := launchCheck
	launchCheck = func(_ context.Context, path string) (string, bool) {
		asked = append(asked, path)
		return answer(path)
	}
	t.Cleanup(func() { launchCheck = old })
	return &asked
}

// Where a lookup cannot ask, a browser that is only there is offered as
// unverified and nothing is launched for it. A launch settles it either way:
// a broken one is named and passed over for the next, and is asked again once
// the owner looks.
func TestFoundBrowserIsUnverifiedUntilALaunch(t *testing.T) {
	askByLaunchOnly(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "version-was-asked")
	script := "#!/bin/sh\ntouch '" + marker + "'\n"
	chrome := fakeExecutable(t, dir, "chrome.exe", script)
	edge := fakeExecutable(t, dir, "msedge.exe", script)
	onPath(t, map[string]string{"google-chrome": chrome, "msedge": edge})
	chromeReason := "a DLL it needs is missing"
	asked := scriptedLaunch(t, func(path string) (string, bool) {
		if path == chrome {
			return chromeReason, true
		}
		return "", true
	})
	m := New(Options{InstallDir: filepath.Join(dir, "none")})
	defer m.Shutdown()

	if offer := m.InstallOffer(); offer.Missing || offer.ExecPath != chrome || offer.Verified || len(*asked) != 0 {
		t.Fatalf("found only: %+v after %d launches", offer, len(*asked))
	}
	if offer := m.VerifyStart(t.Context()); offer.Missing || offer.ExecPath != edge || !offer.Verified {
		t.Fatalf("after the launches: %+v; want the working second browser, verified", offer)
	}
	if p, _, unusable, err := searchExec("", "browser.exec", ""); err != nil || p != edge || len(unusable) != 1 || unusable[0].Reason != chromeReason {
		t.Fatalf("a thread would run %q, %v, unusable %+v", p, err, unusable)
	}
	// The owner installs the missing runtime and checks again.
	chromeReason = ""
	if offer := m.InstallOffer(); offer.ExecPath != chrome || !offer.Verified {
		t.Fatalf("after the fix: %+v", offer)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a browser was asked for its version where that can open a window")
	}
}

// An owner's own pick that does not start is reported, not replaced, and a
// browser that only ran out of time is never called broken.
func TestConfiguredBrowserProvedBroken(t *testing.T) {
	askByLaunchOnly(t)
	dir := t.TempDir()
	mine := fakeExecutable(t, dir, "mine", "x")
	other := fakeExecutable(t, dir, "other", "x")
	onPath(t, map[string]string{"mine": mine, "chromium": other})
	definite := false
	scriptedLaunch(t, func(string) (string, bool) { return "it did not answer", definite })
	m := New(Options{ExecPath: "mine"})
	defer m.Shutdown()
	if offer := m.VerifyStart(t.Context()); offer.Missing || offer.ExecPath != mine || offer.Verified {
		t.Fatalf("no definite answer: %+v", offer)
	}
	definite = true
	if offer := m.VerifyStart(t.Context()); !offer.Missing || len(offer.Unusable) != 1 || offer.Unusable[0].Path != mine {
		t.Fatalf("proved broken: %+v", offer)
	}
}

// An install on macOS or Windows succeeds only when the launch did, and then
// the offer is verified.
func TestInstallProvesTheLaunch(t *testing.T) {
	plat := cftPlatforms[runtime.GOOS+"/"+runtime.GOARCH]
	if plat == "" || runtime.GOOS == "windows" {
		t.Skip("no scripted download here")
	}
	askByLaunchOnly(t)
	onPath(t, nil)
	dir := filepath.Join(t.TempDir(), "chrome")
	serveShellDownload(t, plat)
	reason := "a DLL it needs is missing"
	asked := scriptedLaunch(t, func(string) (string, bool) { return reason, true })
	m := New(Options{InstallDir: dir})
	defer m.Shutdown()
	if p, err := m.Install(t.Context(), "download", io.Discard); err == nil || p != "" || !strings.Contains(err.Error(), "cannot start: a DLL it needs is missing") {
		t.Fatalf("install = %q, %v", p, err)
	}
	reason = ""
	p, err := m.Install(t.Context(), "download", io.Discard)
	if err != nil || len(*asked) != 2 {
		t.Fatalf("install = %q, %v after %d launches", p, err, len(*asked))
	}
	if offer := m.InstallOffer(); offer.ExecPath != p || !offer.Verified {
		t.Fatalf("offer = %+v", offer)
	}
}

// On Linux the lookup starts the browser, so what it finds is verified.
func TestLinuxOfferIsVerified(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the version check is Linux-only")
	}
	onPath(t, map[string]string{"chromium": fakeExecutable(t, t.TempDir(), "chromium", goodBrowser)})
	m := New(Options{})
	defer m.Shutdown()
	if offer := m.InstallOffer(); offer.Missing || !offer.Verified {
		t.Fatalf("offer = %+v", offer)
	}
}

// fakeDevTools answers every command on Chrome's debugging pipe (read on file
// 3, write on file 4, each message ended by a NUL), as a browser that starts
// does.
func fakeDevTools() {
	in, out := os.NewFile(3, "in"), os.NewFile(4, "out")
	var pending []byte
	buf := make([]byte, 4096)
	for {
		n, err := in.Read(buf)
		pending = append(pending, buf[:n]...)
		for {
			msg, rest, ok := bytes.Cut(pending, []byte{0})
			if !ok {
				break
			}
			pending = rest
			var call struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(msg, &call)
			fmt.Fprintf(out, `{"id":%d,"result":{"product":"HeadlessChrome/149.0"}}`+"\x00", call.ID)
			if call.Method == "Browser.close" {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// TestFakeBrowserProcess is not a test: launched with the variable set, this
// test binary is a browser.
func TestFakeBrowserProcess(t *testing.T) {
	if os.Getenv("NUSASHELL_FAKE_BROWSER") == "" {
		t.Skip("only as a child process")
	}
	fakeDevTools()
	os.Exit(0)
}

func TestLaunchCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script browsers")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, args := t.TempDir(), filepath.Join(t.TempDir(), "args")
	works := fakeExecutable(t, dir, "works", "#!/bin/sh\necho \"$@\" > '"+args+"'\nNUSASHELL_FAKE_BROWSER=1 exec '"+self+"' -test.run='^TestFakeBrowserProcess$'\n")
	if reason, _ := launchCheck(t.Context(), works); reason != "" {
		t.Fatalf("a browser that answers = %q", reason)
	}
	raw, _ := os.ReadFile(args)
	// Without these two a window would open, or the owner's running browser
	// would take the call.
	for _, want := range []string{"--headless", "--user-data-dir="} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("launched without %s: %s", want, raw)
		}
	}
	for script, want := range map[string]string{
		"#!/bin/sh\nprintf 'dyld[9]: Library not loaded: /usr/lib/libX.dylib\\n  Referenced from: y\\n' >&2\nexit 1\n": "a library it needs did not load: /usr/lib/libX.dylib",
		"#!/bin/sh\necho 'profile error' >&2\nexit 3\n":                                                                "profile error",
		"\x7fELF another machine": "exec format error",
	} {
		reason, definite := launchCheck(t.Context(), fakeExecutable(t, dir, "broken", script))
		if reason != want || !definite {
			t.Errorf("%q = %q (definite %v), want %q", script, reason, definite, want)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if reason, definite := launchCheck(ctx, fakeExecutable(t, dir, "slow", "#!/bin/sh\nexec sleep 20\n")); reason == "" || definite {
		t.Errorf("a browser that hangs = %q (definite %v)", reason, definite)
	}
}

// The real thing, where this host has one: the proof macOS and Windows use.
func TestLaunchCheckWithARealBrowser(t *testing.T) {
	path, _, err := resolveExec("", "browser.exec", "")
	if err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	if reason, _ := launchCheck(t.Context(), path); reason != "" {
		t.Fatalf("%s: %s", path, reason)
	}
}

// A launch that fails where a lookup cannot ask teaches the next lookup, and
// names the cause instead of the driver's error.
func TestFailedLaunchMovesTheSearchOn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script browsers")
	}
	askByLaunchOnly(t)
	dir := t.TempDir()
	broken := fakeExecutable(t, dir, "google-chrome", "#!/bin/sh\necho 'library gone' >&2\nexit 1\n")
	onPath(t, map[string]string{"google-chrome": broken})
	m := New(Options{ProfileDir: t.TempDir()})
	defer m.Shutdown()
	_, err := m.Open(t.Context(), "c1")
	if err == nil || !strings.Contains(err.Error(), broken+" cannot start: library gone") {
		t.Fatalf("err = %v", err)
	}
	if _, _, unusable, err := searchExec("", "browser.exec", ""); err == nil || len(unusable) != 1 {
		t.Fatalf("the next lookup = %v, %+v", err, unusable)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("the launch waited")
	}
}
