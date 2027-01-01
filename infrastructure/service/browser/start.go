package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// versionCheckSafe says whether `<browser> --version` only prints. On Linux
// it does, so every lookup starts the browser. On macOS and Windows the same
// flag can open a window or hand over to the browser the owner is using, so
// a lookup there counts the file's presence and says it is unverified; the
// proof is a headless launch on an empty profile, made when an install ends,
// when a launch failed, and by `nusashell browser status`. A test replaces it.
var versionCheckSafe = runtime.GOOS == "linux"

// startCheckTimeout bounds `<path> --version`. A browser that has not
// answered in ten seconds proves nothing either way, so the timeout counts
// the program as startable rather than failing a slow cold start.
var startCheckTimeout = 10 * time.Second

// launchCheckTimeout bounds the headless launch. The first start of a fresh
// download is slow where a virus scanner reads all of it.
const launchCheckTimeout = 2 * time.Minute

type startKey struct {
	path  string
	mtime int64
	size  int64
}

func startKeyOf(path string) (startKey, error) {
	st, err := os.Stat(path)
	if err != nil {
		return startKey{}, err
	}
	return startKey{path: path, mtime: st.ModTime().UnixNano(), size: st.Size()}, nil
}

// startChecks remembers what starting a browser showed, keyed by path, mtime
// and size: the offer, the install and a launch attempt all ask about the
// same file.
//
// passed is kept. broken is used only where a lookup cannot ask by itself,
// so the search can move past a browser that a launch proved broken; the
// offer asks about each of those again, because what makes a browser fail (a
// library installed a moment ago, a sibling file that appeared) changes
// neither the binary's mtime nor its size.
var startChecks = struct {
	mu     sync.Mutex
	passed map[startKey]bool
	broken map[startKey]string
}{passed: map[startKey]bool{}, broken: map[startKey]string{}}

func recordStart(key startKey, reason string) {
	startChecks.mu.Lock()
	defer startChecks.mu.Unlock()
	if reason == "" {
		startChecks.passed[key] = true
		delete(startChecks.broken, key)
		return
	}
	delete(startChecks.passed, key)
	startChecks.broken[key] = reason
}

// startVerified reports whether this process saw the browser at path start.
func startVerified(path string) bool {
	key, err := startKeyOf(path)
	if err != nil {
		return false
	}
	startChecks.mu.Lock()
	defer startChecks.mu.Unlock()
	return startChecks.passed[key]
}

// startRefused reports whether a launch proved the browser at path broken.
func startRefused(path string) bool {
	key, err := startKeyOf(path)
	if err != nil {
		return true
	}
	startChecks.mu.Lock()
	defer startChecks.mu.Unlock()
	return startChecks.broken[key] != ""
}

// startable reports whether a lookup may pick the browser at path. Where the
// version check is safe, `<path> --version` runs and exits 0: a definite
// failure — the program could not start at all (a missing loader, a binary
// built for another machine), or it exited non-zero — answers ok=false with
// one plain line saying why, and a timeout answers ok=true. Elsewhere only a
// browser that a launch already proved broken is refused.
func startable(path string) (string, bool) {
	key, err := startKeyOf(path)
	if err != nil {
		return "it cannot be read: " + system.OneLine(err.Error()), false
	}
	startChecks.mu.Lock()
	passed, reason := startChecks.passed[key], startChecks.broken[key]
	startChecks.mu.Unlock()
	if passed {
		return "", true
	}
	if !versionCheckSafe {
		return reason, reason == ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), startCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	// A child of the browser may hold the output pipe past the kill; the
	// wait delay keeps the timeout a timeout.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return system.StartFailure(path, err, out.String()), false
	}
	recordStart(key, "")
	return "", true
}

// proveStart reports whether the browser at path really starts, and why not.
// Only a definite answer is remembered; a browser that did not answer in
// time may still be a slow one.
func proveStart(ctx context.Context, path string) (reason string, ok bool) {
	if versionCheckSafe {
		return startable(path)
	}
	key, err := startKeyOf(path)
	if err != nil {
		return "it cannot be read: " + system.OneLine(err.Error()), false
	}
	reason, definite := launchCheck(ctx, path)
	if reason == "" || definite {
		recordStart(key, reason)
	}
	return reason, reason == ""
}

// recheckBroken asks again about every browser a launch proved broken, so an
// offer after the owner's fix sees it.
func recheckBroken() {
	if versionCheckSafe {
		return
	}
	startChecks.mu.Lock()
	var paths []string
	for key := range startChecks.broken {
		paths = append(paths, key.path)
		delete(startChecks.broken, key)
	}
	startChecks.mu.Unlock()
	for _, path := range paths {
		proveStart(context.Background(), path)
	}
}

// launchCheck starts path the way a thread's browser starts, headless and
// driven over its debugging pipe, but on an empty profile of its own, and
// closes it once it answered. Nothing is shown and the owner's own browser is
// not touched. reason is "" when it started; definite is false when the wait
// ended first. A test replaces it.
var launchCheck = func(ctx context.Context, path string) (reason string, definite bool) {
	ctx, cancel := context.WithTimeout(ctx, launchCheckTimeout)
	defer cancel()
	var cmd *exec.Cmd
	var out bytes.Buffer
	allocCtx, allocCancel := chromedp.NewExecAllocator(ctx,
		chromedp.ExecPath(path),
		chromedp.NoInheritEnv,
		chromedp.Env(system.LoginEnviron(os.Environ())...),
		chromedp.Headless,
		chromedp.DisableGPU,
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.CombinedOutput(&out),
		chromedp.ModifyCmdFunc(func(c *exec.Cmd) { cmd = c }),
	)
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	_, err := chromedp.CallBrowser(browserCtx, browser.GetVersion, cdp.Empty{})
	timedOut := ctx.Err() != nil
	if err == nil {
		closing, closed := context.WithTimeout(browserCtx, gracefulWait)
		_ = chromedp.Cancel(closing)
		closed()
	}
	browserCancel()
	// This waits for the process, so its state and output are complete.
	allocCancel()
	switch {
	case err == nil:
		return "", true
	case timedOut:
		return fmt.Sprintf("it did not answer within %s", launchCheckTimeout), false
	case cmd != nil && cmd.ProcessState != nil && !cmd.ProcessState.Success():
		// It started and ended by itself: its exit says more than the
		// driver's "failed to start".
		return system.StartFailure(path, &exec.ExitError{ProcessState: cmd.ProcessState}, out.String()), true
	}
	return system.StartFailure(path, err, out.String()), true
}
