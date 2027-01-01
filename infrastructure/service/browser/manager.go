// Package browser drives a local Chrome or Chromium over the DevTools
// protocol (chromedp): one headless browser with a persistent profile, and
// one tab per thread. It implements service.Browser.
package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// Default viewport of a new tab.
const (
	defaultWidth  = 1280
	defaultHeight = 800
	// launchWait bounds a cold launch. It matches the 4-minute tool-call
	// ceiling, so a slow start is not cut off before the tool's own
	// deadline.
	launchWait = 4 * time.Minute
	// openWait bounds the tab-opening calls after the browser is up —
	// target creation, protocol setup, and the device update. A cold
	// launch is bounded by launchWait inside launch; a warm open pays
	// only this, at the same 4-minute ceiling.
	openWait = 4 * time.Minute
)

// Options configures the browser.
type Options struct {
	// ExecPath is the browser binary; empty finds Chrome or Chromium.
	ExecPath string
	// InstallDir is where the Chrome for Testing download unpacks; ""
	// offers no download.
	InstallDir string
	// ProfileDir holds one folder per profile, each keeping its cookies,
	// storage, and history across restarts.
	ProfileDir string
	// Idle closes a session no tool or viewer used for this long; 0 keeps
	// sessions until their thread or the server ends.
	Idle time.Duration
	// Settings holds each profile's settings; nil gives every profile zero
	// settings.
	Settings drepo.BrowserProfiles
	// Chats makes this the browser contacts' chats drive; nil is the
	// owner's browser.
	Chats *ChatOptions
	Log   *slog.Logger
}

// ChatOptions confines a browser to contacts' chats. The session key is the
// chat's profile name, so every chat runs in its own persistent profile and
// its own browser process, and no chat can move to another profile.
type ChatOptions struct {
	// Proxy carries every request, loopback included. Without one no
	// browser starts.
	Proxy string
	// MaxBrowsers bounds the browser processes running at once.
	MaxBrowsers int
}

// Manager owns the browser process and the sessions.
type Manager struct {
	opts Options
	log  *slog.Logger

	launchMu sync.Mutex // one launch or tab opening at a time
	mu       sync.Mutex
	browsers map[string]*proc   // by profile, launched on first use
	sessions map[string]*tabSet // by thread
	// tabSeq is each thread's last handed-out tab number. It lives on
	// the manager, not the tab set, so the last tab closing cannot
	// reset it — a reused id would resurrect an ended capability.
	tabSeq  map[string]int
	onLogin func(dservice.BrowserLoginCapture)
	onLoad  func(dservice.BrowserLoaded)
	closed  bool
	quit    chan struct{}
}

// proc is one browser process, serving one profile. userAgent is the
// browser's own user agent with "HeadlessChrome" replaced by "Chrome".
type proc struct {
	ctx       context.Context
	stop      func()
	userAgent string
	// used is the last launch or warm return, read under m.mu; the chats
	// browser's idle-process rules age it.
	used time.Time
}

// DefaultProfile is the profile a new session opens in.
const DefaultProfile = "default"

// gracefulWait bounds how long a browser has to close on Browser.close before
// its process is cut off.
const gracefulWait = 10 * time.Second

var (
	_ dservice.Browser          = (*Manager)(nil)
	_ dservice.BrowserInstaller = (*Manager)(nil)
)

// New returns a manager; the browser starts on the first Open.
func New(opts Options) *Manager {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	m := &Manager{opts: opts, log: opts.Log.With("component", "browser"), browsers: map[string]*proc{}, sessions: map[string]*tabSet{}, tabSeq: map[string]int{}, quit: make(chan struct{})}
	if opts.Idle > 0 {
		go m.reap()
	}
	return m
}

func (m *Manager) SwitchProfile(ctx context.Context, conversationID, profile string) (dservice.BrowserSession, error) {
	if m.opts.Chats != nil {
		return nil, apperror.New(403, "a chat's browser keeps its one profile", nil)
	}
	if profile == "" {
		profile = DefaultProfile
	}
	if !valueobject.ValidBrowserProfileName(profile) {
		return nil, apperror.New(400, "a profile name is 1-32 lowercase letters, digits, - or _", nil)
	}
	url, device := "", defaultDevice()
	m.mu.Lock()
	old := activeLocked(m.sessions[conversationID])
	m.mu.Unlock()
	if old != nil {
		if old.Profile() == profile {
			return old, nil
		}
		url, device = old.Page().Address(), old.Device()
	}
	s, err := m.startTab(ctx, conversationID, profile, old, device)
	if err != nil {
		return nil, err
	}
	// The new tab takes over the thread: the other tabs close, and it carries
	// the old active tab's routes and scripts.
	active, err := m.publishTab(conversationID, s, publishReplace, true)
	if err != nil {
		return nil, err
	}
	if url != "" && url != "about:blank" {
		_ = active.Navigate(ctx, dservice.BrowserLoad{URL: url, Wait: true})
	}
	return active, nil
}

// OnLogin sets what receives submitted logins.
func (m *Manager) OnLogin(fn func(dservice.BrowserLoginCapture)) {
	m.mu.Lock()
	m.onLogin = fn
	m.mu.Unlock()
}

func (m *Manager) loginHandler() func(dservice.BrowserLoginCapture) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onLogin
}

// OnLoad sets what hears of the pages tabs finish loading.
func (m *Manager) OnLoad(fn func(dservice.BrowserLoaded)) {
	m.mu.Lock()
	m.onLoad = fn
	m.mu.Unlock()
}

func (m *Manager) loadHandler() func(dservice.BrowserLoaded) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onLoad
}

// Profiles lists the profiles a browser has run in or that have settings —
// the folders the profile store names — always with the default one first.
// Stored settings are read before the lock; under it only the process and
// session tables are read.
func (m *Manager) Profiles() []dservice.BrowserProfile {
	names := []string{DefaultProfile}
	if m.opts.Settings != nil {
		found, err := m.opts.Settings.Names()
		if err != nil {
			m.log.Warn("browser profiles could not be listed", "err", err)
		}
		names = append(names, found...)
	}
	settings := make([]valueobject.BrowserProfileSettings, len(names))
	for i, name := range names {
		settings[i] = m.settings(name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]dservice.BrowserProfile, 0, len(names))
	for i, name := range names {
		p := dservice.BrowserProfile{Name: name, Settings: settings[i], NotApplied: []string{}}
		if b := m.browsers[name]; b != nil && b.ctx.Err() == nil {
			p.Running = true
		}
		for _, set := range m.sessions {
			for _, t := range liveLocked(set) {
				if t.profile == name {
					p.Tabs++
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// profileEntry is the listed profile with the name.
func (m *Manager) profileEntry(name string) dservice.BrowserProfile {
	for _, p := range m.Profiles() {
		if p.Name == name {
			return p
		}
	}
	return dservice.BrowserProfile{Name: name, NotApplied: []string{}}
}

// settings returns a profile's stored settings; a profile without any has
// zero settings. A file that cannot be read or decoded is logged and counts
// as zero settings for listing; launching refuses it instead.
func (m *Manager) settings(name string) valueobject.BrowserProfileSettings {
	s, err := m.loadSettings(name)
	if err != nil {
		m.log.Warn("browser profile settings unreadable", "profile", name, "err", err)
	}
	return s
}

func (m *Manager) loadSettings(name string) (valueobject.BrowserProfileSettings, error) {
	if m.opts.Settings == nil {
		return valueobject.BrowserProfileSettings{}, nil
	}
	s, _, err := m.opts.Settings.Get(name)
	return s, err
}

// newTarget creates a page target in the browser and returns its id. The
// caller attaches it with attachTab. The call borrows a bounded child of the
// browser context, so a dead caller cancels it.
func (m *Manager) newTarget(ctx context.Context, browserCtx context.Context) (target.ID, error) {
	callCtx, callCancel := context.WithTimeout(browserCtx, openWait)
	stop := context.AfterFunc(ctx, callCancel)
	defer stop()
	defer callCancel()
	created, err := chromedp.CallBrowser(callCtx, target.CreateTarget, target.CreateTargetParams{URL: "about:blank", NewWindow: new(true)})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			err = &dservice.ToolTimeout{What: "the browser", Wait: openWait, Err: err}
		}
		return "", apperror.New(503, "the browser could not open a tab", err)
	}
	return created.TargetID, nil
}

// startTab creates a tab in profile and attaches it, unpublished. opener is the
// tab it is opened from, nil for a thread's first tab. A tab in the opener's
// profile takes the opener's identity; a tab in another profile (a profile
// switch) takes that profile's settings. Either way it inherits the opener's
// routes, init scripts, and WebSocket routes.
func (m *Manager) startTab(ctx context.Context, conversationID, profile string, opener *Session, device dservice.BrowserDevice) (*Session, error) {
	settings, err := m.loadSettings(profile)
	if err != nil {
		return nil, apperror.New(503, "the profile "+profile+" settings could not be read", err)
	}
	rules, err := dservice.CompileRouteHeaderRules(settings.Headers)
	if err != nil {
		return nil, apperror.New(400, "profile "+profile+": "+err.Error(), err)
	}
	p, err := m.launch(ctx, profile, settings)
	if err != nil {
		return nil, err
	}
	targetID, err := m.newTarget(ctx, p.ctx)
	if err != nil {
		return nil, err
	}
	// The identity: the profile's user agent, or the browser's own with the
	// headless marker removed.
	id := tabIdentity{headers: rules, baseUA: settings.UserAgent, locale: settings.Locale, timezone: settings.Timezone}
	if id.baseUA == "" {
		id.baseUA = p.userAgent
	}
	if opener != nil && opener.profile == profile {
		id = opener.identity
	}
	s, err := m.attachTab(ctx, p.ctx, targetID, conversationID, profile, id, device)
	if err != nil {
		return nil, err
	}
	if opener != nil {
		s.inherit(opener)
	}
	return s, nil
}

// overrideHeld reports the error Chrome gives an emulation override another tab
// of the browser already holds.
func overrideHeld(err error) bool {
	return strings.Contains(err.Error(), "already in effect")
}

// discardTarget ends a tab that did not come up: its context closes the
// target when it was attached, and CloseTarget covers the case it was not.
func discardTarget(browserCtx context.Context, cancel context.CancelFunc, id target.ID) {
	cancel()
	c, done := context.WithTimeout(browserCtx, openWait)
	defer done()
	_, _ = chromedp.CallBrowser(c, target.CloseTarget, target.CloseTargetParams{TargetID: id})
}

// attachTab attaches a session to the page target and sets it up: the DevTools
// domains, the browser hooks, the tab's identity and header rules, and the
// device. Every tab takes this path — a new target, a popup's target, and a
// profile switch's. A failure closes the target, so nothing is left running.
func (m *Manager) attachTab(ctx context.Context, browserCtx context.Context, targetID target.ID, conversationID, profile string, id tabIdentity, device dservice.BrowserDevice) (*Session, error) {
	// The first call on a target context attaches it — and the event
	// pump that call starts borrows the CALL's context. Attach on the
	// long-lived tabCtx and bound only the wait: a bounded attach ctx
	// would kill the tab's pump when it expired.
	tabCtx, tabCancel := chromedp.NewContext(browserCtx, chromedp.WithTargetID(targetID))
	attachDone := make(chan error, 1)
	go func() {
		_, err := chromedp.Call(tabCtx, page.Enable, page.EnableParams{})
		attachDone <- err
	}()
	timer := time.NewTimer(openWait)
	select {
	case err := <-attachDone:
		timer.Stop()
		if err != nil {
			discardTarget(browserCtx, tabCancel, targetID)
			return nil, apperror.New(503, "the browser tab did not start", err)
		}
	case <-ctx.Done():
		timer.Stop()
		discardTarget(browserCtx, tabCancel, targetID)
		return nil, apperror.New(503, "the browser tab did not start", ctx.Err())
	case <-timer.C:
		discardTarget(browserCtx, tabCancel, targetID)
		return nil, apperror.New(503, "the browser tab did not start", errors.New("timed out"))
	}
	// A tab that goes away on its own — window.close(), a crashed page — ends
	// its context here; chromedp does not do that by itself.
	if gone, err := chromedp.Detached(tabCtx); err == nil {
		go func() {
			select {
			case <-gone:
				tabCancel()
			case <-tabCtx.Done():
			}
		}()
	}
	// The target is attached now, so the setup and device calls can run
	// under a bounded child honoring the caller's deadline.
	setupCtx, setupCancel := context.WithTimeout(tabCtx, openWait)
	stopSetup := context.AfterFunc(ctx, setupCancel)
	defer stopSetup()
	defer setupCancel()
	hooks := ConsoleTapJS + ";\n" + selectShimJS + ";\n" + LoginTapJS + ";\n" + titleTapJS
	setup := func() error {
		if _, err := chromedp.Call(setupCtx, network.Enable, network.EnableParams{}); err != nil {
			return err
		}
		for _, name := range []string{loginBinding, titleBinding} {
			if _, err := chromedp.Call(setupCtx, cdpruntime.AddBinding, cdpruntime.AddBindingParams{Name: name}); err != nil {
				return err
			}
		}
		if _, err := chromedp.Call(setupCtx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: hooks}); err != nil {
			return err
		}
		// The identity is applied once per tab: user agent and language always,
		// locale and time zone when the profile sets them.
		if _, err := chromedp.Call(setupCtx, emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{UserAgent: id.baseUA, AcceptLanguage: id.locale}); err != nil {
			return err
		}
		// Chrome keeps one locale and one time zone override per browser. Every
		// tab of a profile carries the same ones, so when another tab already
		// holds the override, the value is in effect and the error is not one.
		if id.locale != "" {
			if _, err := chromedp.Call(setupCtx, emulation.SetLocaleOverride, emulation.SetLocaleOverrideParams{Locale: strings.ReplaceAll(id.locale, "-", "_")}); err != nil && !overrideHeld(err) {
				return err
			}
		}
		if id.timezone != "" {
			if _, err := chromedp.Call(setupCtx, emulation.SetTimezoneOverride, emulation.SetTimezoneOverrideParams{TimezoneID: id.timezone}); err != nil && !overrideHeld(err) {
				return err
			}
		}
		_, err := chromedp.Call(setupCtx, cdpruntime.Evaluate, cdpruntime.EvaluateParams{Expression: hooks})
		return err
	}
	if err := setup(); err != nil {
		discardTarget(browserCtx, tabCancel, targetID)
		return nil, apperror.New(503, "the browser tab did not start", err)
	}
	var mainFrame cdp.FrameID
	if tree, err := chromedp.Call(setupCtx, page.GetFrameTree, cdp.Empty{}); err == nil && tree.FrameTree != nil && tree.FrameTree.Frame != nil {
		mainFrame = tree.FrameTree.Frame.ID
	}
	s := newSession(conversationID, profile, tabCtx, tabCancel, mainFrame, m.log, m.loadHandler, func() { m.refreshTabs(conversationID) })
	s.identity, s.targetID = id, targetID
	go s.watchLogins(m.loginHandler)
	go s.watchTitles()
	s.refresh() // the page may have loaded before the tap listened
	if err := s.armRoutes(); err != nil {
		discardTarget(browserCtx, tabCancel, targetID)
		return nil, apperror.New(503, "the browser tab did not start", err)
	}
	if err := s.UpdateDevice(setupCtx, func(dservice.BrowserDevice) (dservice.BrowserDevice, error) { return device, nil }); err != nil {
		discardTarget(browserCtx, tabCancel, targetID)
		return nil, apperror.New(503, "the browser tab did not start", err)
	}
	return s, nil
}

func (m *Manager) Close(conversationID string) {
	m.mu.Lock()
	set := m.sessions[conversationID]
	delete(m.sessions, conversationID)
	m.mu.Unlock()
	if set != nil {
		for _, s := range set.tabs {
			s.close()
		}
	}
}

func (m *Manager) Shutdown() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.quit)
	sets := m.sessions
	m.sessions = map[string]*tabSet{}
	browsers := m.browsers
	m.browsers = map[string]*proc{}
	m.mu.Unlock()
	for _, set := range sets {
		for _, s := range set.tabs {
			s.close()
		}
	}
	// Each stop may wait out a graceful close; the browsers close together.
	var wg sync.WaitGroup
	for _, p := range browsers {
		wg.Add(1)
		go func(p *proc) {
			defer wg.Done()
			p.stop()
		}(p)
	}
	wg.Wait()
}

// launch returns the profile's running browser, starting it when it is
// not up. The settings are checked first: a file edited by hand into an
// invalid state is refused, not launched. The warm path never touches
// launchMu — only an actual launch is serialized, and it bounds itself by
// the caller's deadline capped at launchWait. Before exec, the profile's
// leftover Chrome from a previous run is reaped so the singleton lock can't
// stall the fresh launch.
func (m *Manager) launch(ctx context.Context, profile string, settings valueobject.BrowserProfileSettings) (*proc, error) {
	if m.opts.Chats != nil && m.opts.Chats.Proxy == "" {
		return nil, apperror.New(503, "chat browsers have no proxy", nil)
	}
	if err := settings.Validate(); err != nil {
		return nil, apperror.New(400, "profile "+profile+": "+err.Error(), err)
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, apperror.New(503, "the server is shutting down", nil)
	}
	if p := m.browsers[profile]; p != nil && p.ctx.Err() == nil {
		p.used = time.Now()
		m.mu.Unlock()
		return p, nil
	}
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	m.launchMu.Lock()
	defer m.launchMu.Unlock()
	// Recheck under the launch lock — a parallel open may have finished
	// the launch while this one waited on it.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, apperror.New(503, "the server is shutting down", nil)
	}
	if p := m.browsers[profile]; p != nil && p.ctx.Err() == nil {
		p.used = time.Now()
		m.mu.Unlock()
		return p, nil
	}
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.opts.Chats != nil {
		if err := m.makeRoom(); err != nil {
			return nil, err
		}
	}

	configured, source := m.opts.ExecPath, "browser.exec"
	if settings.Exec != "" {
		configured, source = settings.Exec, "profile "+profile+" exec"
	}
	path, _, err := resolveExec(configured, source, m.opts.InstallDir)
	if err != nil {
		return nil, err
	}
	opts := []chromedp.ExecAllocatorOption{
		chromedp.ExecPath(path),
		chromedp.NoInheritEnv,
		chromedp.Env(system.LoginEnviron(os.Environ())...),
		chromedp.WindowSize(defaultWidth, defaultHeight),
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		// The one tab a viewer watches must not be throttled as a
		// background tab.
		chromedp.Flag("disable-background-timer-throttling", true),
		chromedp.Flag("disable-renderer-backgrounding", true),
		chromedp.Flag("disable-backgrounding-occluded-windows", true),
		chromedp.Flag("disable-dev-shm-usage", true),
	}
	if settings.Window {
		if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return nil, apperror.New(503, "this profile shows a window, but there is no display (DISPLAY/WAYLAND_DISPLAY unset)", nil)
		}
	} else {
		opts = append(opts, chromedp.Headless, chromedp.DisableGPU)
	}
	if m.opts.Chats != nil {
		// Every request — loopback included — goes through the public-only
		// proxy: without the bypass-list entry Chrome would send local
		// addresses around it, and without the WebRTC policies UDP would
		// leak outside it entirely.
		opts = append(opts,
			chromedp.ProxyServer(m.opts.Chats.Proxy),
			chromedp.Flag("proxy-bypass-list", "<-loopback>"),
			chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
			chromedp.Flag("webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		)
	} else if settings.Proxy != "" {
		opts = append(opts, chromedp.ProxyServer(settings.Proxy))
	}
	if settings.Locale != "" {
		opts = append(opts, chromedp.Flag("lang", settings.Locale))
	}
	if len(settings.Extensions) > 0 {
		list := strings.Join(settings.Extensions, ",")
		opts = append(opts, chromedp.Flag("load-extension", list), chromedp.Flag("disable-extensions-except", list))
	}
	for _, arg := range settings.Args {
		name, value, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if hasValue {
			opts = append(opts, chromedp.Flag(name, value))
		} else {
			opts = append(opts, chromedp.Flag(name, true))
		}
	}
	// Chrome refuses to sandbox as root, and cannot build its sandbox
	// under proot.
	if runtime.GOOS == "linux" && (os.Geteuid() == 0 || prootLike()) {
		opts = append(opts, chromedp.NoSandbox)
	}
	if m.opts.ProfileDir != "" {
		dir := filepath.Join(m.opts.ProfileDir, profile)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, apperror.New(503, "the browser profile folder could not be created", err)
		}
		// Chrome refuses its own profile while a stale or orphaned
		// instance's lock file stands — clear ours before the exec.
		m.reapOrphan(dir, profile)
		opts = append(opts, chromedp.UserDataDir(dir))
	}
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	// Browser.close first, so Chrome flushes its profile (cookies in
	// particular) before the process is cut off.
	stop := func() {
		gctx, gcancel := context.WithTimeout(browserCtx, gracefulWait)
		_ = chromedp.Cancel(gctx)
		gcancel()
		browserCancel()
		allocCancel()
	}
	// The first call starts the process and binds it to browserCtx; the
	// deadline abandons only the wait — the caller's too, when it ends
	// first. A failed start kills the process it left half-up. The same
	// call reads the browser's user agent, for the identity of its tabs.
	start := time.Now()
	var userAgent string
	errc := make(chan error, 1)
	go func() {
		ver, err := chromedp.CallBrowser(browserCtx, browser.GetVersion, cdp.Empty{})
		if err == nil {
			userAgent = strings.Replace(ver.UserAgent, "HeadlessChrome", "Chrome", 1)
		}
		errc <- err
	}()
	launchCtx, launchCancel := context.WithTimeout(ctx, launchWait)
	defer launchCancel()
	select {
	case err = <-errc:
	case <-launchCtx.Done():
		err = launchCtx.Err()
	}
	if err != nil {
		stop()
		m.log.Warn("browser launch failed", "exec", path, "profile", profile,
			"took", time.Since(start).Round(time.Millisecond), "err", err)
		msg := fmt.Sprintf("the browser %s did not start: %v", path, err)
		// The owner named this executable; when the start check has a plain
		// reason, say that instead of only the launch error. The check
		// never blocks a configured browser — the launch already failed.
		// Where a lookup cannot ask a browser, this is also how the next one
		// learns to move past it; there the check is a launch of its own, so
		// it does not follow one that ran out of time.
		ask := configured != ""
		if !versionCheckSafe {
			ask = launchCtx.Err() == nil
		}
		if ask {
			if reason, ok := proveStart(launchCtx, path); !ok {
				msg = fmt.Sprintf("the browser at %s cannot start: %s", path, strings.TrimRight(reason, "."))
				err = fmt.Errorf("%s: %w", reason, err)
			}
		}
		if hint := profileDirHint(m.opts.ProfileDir); hint != "" {
			msg += "; " + hint
		}
		return nil, apperror.New(503, msg, err)
	}
	if key, err := startKeyOf(path); err == nil {
		recordStart(key, "")
	}
	m.log.Info("browser started", "exec", path, "profile", profile,
		"took", time.Since(start).Round(time.Millisecond))
	if m.opts.Chats != nil {
		// Downloads are denied for the whole browser — tabs and popups
		// opened later included — so a chat's files never land on this
		// computer.
		if _, err := chromedp.CallBrowser(browserCtx, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{Behavior: browser.SetDownloadBehaviorBehaviorDeny}); err != nil {
			stop()
			return nil, apperror.New(503, "the browser could not be confined", err)
		}
	}
	// Popups: a page another tab opened (window.open, a target=_blank link)
	// is a tab of that tab's thread. chromedp turns target discovery on for
	// the browser at its first attach; asking again makes it certain.
	if _, err := chromedp.CallBrowser(browserCtx, target.SetDiscoverTargets, target.SetDiscoverTargetsParams{Discover: true}); err != nil {
		stop()
		return nil, apperror.New(503, "the browser did not report its tabs", err)
	}
	if err := chromedp.ListenBrowser(browserCtx, func(ev any) {
		switch ev := ev.(type) {
		case *target.EventTargetCreated:
			if ev.TargetInfo == nil || ev.TargetInfo.Type != "page" || ev.TargetInfo.OpenerID == "" {
				return
			}
			// The listener runs on chromedp's event loop; adoption attaches a
			// tab, which calls back into it.
			go m.adoptPopup(profile, ev.TargetInfo.TargetID, ev.TargetInfo.OpenerID)
		}
	}); err != nil {
		stop()
		return nil, apperror.New(503, "the browser did not report its tabs", err)
	}
	p := &proc{ctx: browserCtx, stop: stop, userAgent: userAgent, used: time.Now()}
	m.mu.Lock()
	m.browsers[profile] = p
	m.mu.Unlock()
	return p, nil
}

func (m *Manager) RestartProfile(name string) {
	m.launchMu.Lock()
	defer m.launchMu.Unlock()
	m.mu.Lock()
	var tabs []*Session
	for conv, set := range m.sessions {
		if len(set.tabs) > 0 && set.tabs[0].profile == name {
			tabs = append(tabs, set.tabs...)
			delete(m.sessions, conv)
		}
	}
	p := m.browsers[name]
	delete(m.browsers, name)
	m.mu.Unlock()
	for _, s := range tabs {
		s.close()
	}
	if p != nil {
		p.stop()
	}
}

// DeleteProfile removes a profile's folder — its cookies, storage, and
// settings — after restarting its browser. The default profile cannot be
// deleted.
func (m *Manager) DeleteProfile(name string) error {
	if m.opts.Settings == nil {
		return apperror.New(503, "browser profiles are not stored", nil)
	}
	if name == DefaultProfile || !valueobject.ValidBrowserProfileName(name) {
		return apperror.New(400, "a profile name is 1-32 lowercase letters, digits, - or _, and default cannot be deleted", nil)
	}
	m.RestartProfile(name)
	return m.opts.Settings.Delete(name)
}

func (m *Manager) reap() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.quit:
			return
		case <-t.C:
		}
		m.reapIdle(m.opts.Idle)
		if m.opts.Chats != nil {
			m.stopTabless()
		}
	}
}

// unusableBrowser is a candidate the search found that cannot start on this
// host, with one plain line saying why.
type unusableBrowser struct {
	Path   string
	Reason string
}

// resolveExec is the configured browser, else the first Chrome or Chromium
// on PATH, in a standard install location, or downloaded into installDir.
// source names where configured came from ("browser.exec", or a profile's
// exec), for the error that says it was not found. searched names where it
// looked, for an offer to show.
func resolveExec(configured, source, installDir string) (path, searched string, err error) {
	path, searched, _, err = searchExec(configured, source, installDir)
	return path, searched, err
}

// searchExec is resolveExec plus the candidates it skipped because they
// cannot start on this host. A configured browser is never
// skipped — it is the owner's pick, and the offer reports it unusable —
// while the automatic search moves on to the next candidate, so a working
// browser later in the order still wins over a broken one earlier.
func searchExec(configured, source, installDir string) (path, searched string, unusable []unusableBrowser, err error) {
	startableOr := func(p string) bool {
		reason, ok := startable(p)
		if !ok {
			unusable = append(unusable, unusableBrowser{Path: p, Reason: reason})
		}
		return ok
	}
	if configured != "" {
		if p, err := lookPath(configured); err == nil {
			return p, "", nil, nil
		}
		return "", source + " " + configured, nil, apperror.New(503, source+" "+configured+" was not found", nil)
	}
	names := []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "microsoft-edge", "msedge"}
	for _, name := range names {
		if p, err := lookPath(name); err == nil {
			if startableOr(p) {
				return p, "", unusable, nil
			}
		}
	}
	searched = "PATH (" + strings.Join(names, ", ") + ")"
	var known []string
	switch runtime.GOOS {
	case "darwin":
		known = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if base := os.Getenv(env); base != "" {
				known = append(known,
					filepath.Join(base, `Google\Chrome\Application\chrome.exe`),
					filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`))
			}
		}
	}
	if len(known) > 0 {
		searched += ", standard install locations"
	}
	for _, p := range known {
		if isExecutableFile(p) {
			if startableOr(p) {
				return p, "", unusable, nil
			}
		}
	}
	if installDir != "" {
		searched += ", " + installDir
		matches, _ := filepath.Glob(filepath.Join(installDir, "chrome-headless-shell-*", "chrome-headless-shell*"))
		for _, p := range matches {
			if isExecutableFile(p) {
				if startableOr(p) {
					return p, "", unusable, nil
				}
			}
		}
	}
	// A browser the search found and could not start is named with its
	// reason: "not found" would send the owner looking when the fix is
	// "this one is broken".
	if len(unusable) > 0 {
		u := unusable[0]
		return "", searched, unusable, apperror.New(503,
			"the browser at "+u.Path+" cannot start: "+strings.TrimRight(u.Reason, ".")+". Install a working one from Settings → Tools → Browser or with `nusashell browser install`, or set browser.exec", nil)
	}
	return "", searched, unusable, apperror.New(503, "no Chrome or Chromium found: install one from Settings → Tools → Browser or with `nusashell browser install`, or set browser.exec", nil)
}

// profileDirHint explains a launch failure the profile folder caused.
//
// Chrome keeps its process-singleton lock as a symlink, and a filesystem
// that refuses symlinks (an NTFS mount without the `symlinks` option, for
// one) makes Chrome abort with "Failed to create …/SingletonLock: No such
// file or directory" — which reads like a missing folder even though the
// folder is right there. Probing tells the two apart, and the fix is a
// setting rather than a mystery.
func profileDirHint(profileDir string) string {
	if profileDir == "" || canHoldSymlink(profileDir) {
		return ""
	}
	return fmt.Sprintf("the profile folder %s cannot hold a symlink, which this browser needs for its lock file; "+
		"point browser.dir at a folder on a filesystem that supports them", profileDir)
}

// canHoldSymlink reports whether the existing folder dir accepts the
// symlink Chrome's process-singleton lock is made of.
func canHoldSymlink(dir string) bool {
	probe := filepath.Join(dir, ".symlink-probe")
	_ = os.Remove(probe)
	if err := os.Symlink("target", probe); err != nil {
		return false
	}
	_ = os.Remove(probe)
	return true
}

// ProfileRoot is where profile folders should live when the owner chose no
// place: preferred, unless its filesystem refuses the symlink Chrome's lock
// needs (a data folder on an NTFS mount without the `symlinks` option, for
// one), when it is a folder in the user's config directory that accepts it.
// moved says the answer is not preferred. Where no such folder exists the
// answer stays preferred, and a launch fails with profileDirHint's advice.
// Windows has no symlink lock, so it always keeps preferred.
func ProfileRoot(preferred string) (dir string, moved bool) {
	if runtime.GOOS == "windows" {
		return preferred, false
	}
	if os.MkdirAll(preferred, 0o700) == nil && canHoldSymlink(preferred) {
		return preferred, false
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return preferred, false
	}
	alt := filepath.Join(config, "nusashell", "browser")
	if os.MkdirAll(alt, 0o700) != nil || !canHoldSymlink(alt) {
		return preferred, false
	}
	return alt, true
}
