package appbrowser

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The desktop-native browser: while a live registration lease exists,
// every room's browser calls route to the Electron shell's own windows
// through the private MCP bridge, never to a chromedp session. Core
// remembers each room's tabs, device, and input lock itself; Status
// reads the current tab's page live through a bounded State call, and
// every bridge failure maps to one fixed problem whose text never
// carries bridge-supplied detail.

// nativeCloseWait bounds the best-effort tab sweep Close runs on a
// native-bound room.
const nativeCloseWait = 30 * time.Second

// nativeLeaseTTL is how long a registration stays the Core's browser
// backend without a refresh: the desktop shell renews well inside it.
const nativeLeaseTTL = 15 * time.Second

var (
	// errNativeUnsupported refuses an operation the desktop preview has
	// no equivalent for.
	errNativeUnsupported = apperror.NewCoded(http.StatusNotImplemented, "not_implemented",
		"the desktop browser preview does not support this operation", nil)
	// errNativeNoTab answers a tab-scoped call on a room whose native
	// browser has no open tab.
	errNativeNoTab = apperror.New(http.StatusNotFound,
		"the desktop browser preview has no open tab", nil)
	// errNativeBadURL refuses a navigation target outside the bridge's
	// rule: http or https, no credentials, nothing else.
	errNativeBadURL = apperror.New(http.StatusBadRequest,
		"the desktop browser address must be an http or https address without credentials", nil)
)

// nativeRoom is what Core remembers about one room's native tabs: the
// tabs the bridge last listed, which one the room acts on, the device
// the room's tabs emulate (per room, as the status reports one), and
// the agent's input lock.
type nativeRoom struct {
	tabs    []dservice.NativeBrowserTab
	current dservice.NativeBrowserTab
	// tabGen moves whenever the current tab changes or a tab goes away. A
	// list read that began before a move is stale, and is read again.
	tabGen      int
	device      dservice.BrowserDevice
	agentLock   bool
	initScripts []nativeInitScript
	// The network log mirrors the chromedp session's: pending requests
	// awaiting their outcome, the bounded entry list, the entry sequence,
	// and each tab's drained bridge cursor. wsRoutes is the room's
	// WebSocket rewrite list; wsShim maps tab to its installed shim
	// identifier.
	netPending map[string]*dservice.BrowserNetEntry
	netLog     []dservice.BrowserNetEntry
	netSeq     int64
	netDrained map[string]int64
	wsRoutes   []nativeWSRoute
	wsShim     map[string]string
	// annotateArmed is the room's annotate mode under a.mu — the
	// in-page picker listens on the current tab while it holds. The
	// picker itself dies with its document (navigation, tab close);
	// the status read re-installs it while the room stays armed.
	// annotating is the mark-in-flight guard, mirroring
	// Session.annotating — held across bridge calls, so it is an
	// atomic, not a.mu state.
	annotateArmed bool
	// annotateTheme is the theme the armed picker was installed with —
	// the status read's re-arm rebuilds the same program from it.
	annotateTheme string
	annotating    atomic.Bool
	// routes is the room's Fetch interception rule list — Core state
	// like wsRoutes, the chromedp session's routeRules counterpart.
	// routeCtx backs every tab pump and routeCancel stops them all;
	// routeSem is the room-wide disposition pool, routePending the
	// accepted-but-unanswered count, routeResp the response-stage ops
	// held per CDP request id, and routeTabs each tab's arm state and
	// pump cancel. All of it is a.mu state.
	routes       []*dservice.RouteEntry
	routeCtx     context.Context
	routeCancel  context.CancelFunc
	routeSem     chan struct{}
	routePending int
	routeResp    map[string][]valueobject.BrowserHeaderOp
	routeTabs    map[string]*nativeRouteTab
	// login is the room's login-capture drain loop — installed with the
	// tap at arm, cancelled with the room's other native state.
	login *nativeLogin
	// nav is the room's navigation drain loop — the loaded events'
	// source for profile history, same lifecycle as login.
	nav *nativeNav
	// profile is the thread's current profile — the name the next open
	// lands in; tabProfiles maps each remembered tab to its own.
	// profileRules is the current profile's compiled header rules, fed
	// to the Fetch pump's NeedsFetch/DecideRoute like the chromedp
	// session's identity.headers.
	profile      string
	tabProfiles  map[string]string
	navDrained   map[string]int64
	profileRules []dservice.RouteHeaderRule
}

// nativeWSRoute is one stored WebSocket rewrite plus the compiled
// regexp source the page shim evaluates.
type nativeWSRoute struct {
	State dservice.BrowserWSRouteState
	Re    string
}

// nativeInitScript is one room init script as the chromedp session keeps
// it, plus the bridge identifier each live tab answered when the script
// was installed there.
type nativeInitScript struct {
	ID             string
	Source         string
	RunImmediately bool
	Tabs           map[string]string
}

// The init script bounds mirror the chromedp session's
// (service/browser init_scripts.go); the port exposes no constants.
const (
	nativeInitScriptCap      = 256 << 10
	nativeInitScriptCountCap = 32
)

var nativeInitScriptIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// nativeDefaultDevice is the device a native room starts with — the same
// responsive 1280x800 @1x the chromedp manager gives a new session
// (service/browser defaultDevice; the value is duplicated here because
// the port exposes no default).
var nativeDefaultDevice = dservice.BrowserDevice{Preset: "responsive", Width: 1280, Height: 800, DPR: 1}

// nativeLease is the Core-wide native browser registration: the bridge
// connection, its shutdown, the coordinates it was registered with, and
// the expiry the lease lives by. conn and shutdown never change once
// installed; only expires moves, on a same-credentials refresh.
type nativeLease struct {
	conn     dservice.NativeBrowser
	shutdown func()
	token    string
	endpoint string
	expires  time.Time
}

// UseNativeConnector sets how RegisterNative turns a bridge's
// coordinates into a connection and its shutdown. Set once at
// composition; nil leaves registration unavailable.
func (a *App) UseNativeConnector(connect func(ctx context.Context, endpoint, token string) (dservice.NativeBrowser, func(), error)) {
	a.mu.Lock()
	a.nativeConnector = connect
	a.mu.Unlock()
}

// UseKeyEvents sets the DOM key name → native key_event encoder the
// composed key paths share with the chromedp session. Set once at
// composition; nil refuses native key presses and Enter submits.
func (a *App) UseKeyEvents(encode func(name string, modifiers int) ([]dservice.NativeKeyEvent, error)) {
	a.mu.Lock()
	a.keyEvents = encode
	a.mu.Unlock()
}

// UsePageScripts sets the page JavaScript programs and result decoders
// the composed native operations evaluate through the bridge. Set once
// at composition; an unwired set refuses those operations.
func (a *App) UsePageScripts(s PageScripts) {
	a.mu.Lock()
	a.pageScripts = s
	a.mu.Unlock()
}

// WaitPollInterval and WaitTextBound are the native wait_for text
// poll's cadence and cap — the same values the chromedp session uses;
// the package test pins them equal.
const (
	WaitPollInterval = 250 * time.Millisecond
	WaitTextBound    = 10 * time.Second
)

// scripts returns the injected page programs, or the composition error
// when they were never wired — a server bug, never a page failure.
func (a *App) scripts() (PageScripts, error) {
	s := a.pageScripts
	if s.Snapshot == "" || s.ActionPoint == nil || s.Focus == nil || s.Fill == nil ||
		s.Select == nil || s.WaitText == nil || s.Find == nil || s.SnapshotText == nil ||
		s.ActionPointDecode == nil || s.FocusDecode == nil || s.SelectDecode == nil ||
		s.FillDecode == nil || s.WaitTextDecode == nil {
		return PageScripts{}, errors.New("the native page scripts are not wired")
	}
	return s, nil
}

// RegisterNative installs the desktop bridge as the Core's browser
// backend. A live lease on the same endpoint and token only extends its
// expiry; anything else connects through the configured connector —
// outside the lock, so a slow handshake never stalls room calls — and
// the last registration installed wins, shutting the previous
// connection down. Remembered native tabs are cleared with every swap:
// the previous bridge's tabs are gone.
func (a *App) RegisterNative(ctx context.Context, endpoint, token string) error {
	a.mu.Lock()
	connector := a.nativeConnector
	if connector == nil {
		a.mu.Unlock()
		return dservice.ErrUnavailable
	}
	if l := a.nativeLease; l != nil && l.endpoint == endpoint && l.token == token && a.now().Before(l.expires) {
		l.expires = a.now().Add(nativeLeaseTTL)
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()

	conn, shutdown, err := connector(ctx, endpoint, token)
	if err != nil {
		return err
	}

	a.mu.Lock()
	prev := a.nativeLease
	a.nativeLease = &nativeLease{
		conn:     conn,
		shutdown: shutdown,
		token:    token,
		endpoint: endpoint,
		expires:  a.now().Add(nativeLeaseTTL),
	}
	for _, r := range a.nativeRooms {
		cancelNativeRoutesLocked(r)
		cancelNativeLoginLocked(r)
		cancelNativeNavLocked(r)
	}
	a.nativeRooms = nil
	a.mu.Unlock()
	if prev != nil && prev.shutdown != nil {
		prev.shutdown()
	}
	return nil
}

// ReleaseNative drops the lease when token is its credential — the
// desktop shell's quit path. A wrong or absent token is a no-op.
func (a *App) ReleaseNative(token string) {
	a.mu.Lock()
	l := a.nativeLease
	if l == nil || subtle.ConstantTimeCompare([]byte(token), []byte(l.token)) != 1 {
		a.mu.Unlock()
		return
	}
	shutdown := a.releaseNativeLocked()
	a.mu.Unlock()
	if shutdown != nil {
		shutdown()
	}
}

// StopNative releases any lease — serve shutdown. Idempotent.
func (a *App) StopNative() {
	a.mu.Lock()
	shutdown := a.releaseNativeLocked()
	a.mu.Unlock()
	if shutdown != nil {
		shutdown()
	}
}

// releaseNativeLocked drops the lease and every room's remembered native
// tabs, returning the connection's shutdown to run after the lock is
// released. Callers hold a.mu.
func (a *App) releaseNativeLocked() func() {
	l := a.nativeLease
	if l == nil {
		return nil
	}
	a.nativeLease = nil
	for _, r := range a.nativeRooms {
		cancelNativeRoutesLocked(r)
		cancelNativeLoginLocked(r)
		cancelNativeNavLocked(r)
	}
	a.nativeRooms = nil
	return l.shutdown
}

// ForgetNative drops a room's remembered native tabs — the room was
// deleted. The lease itself is untouched.
func (a *App) ForgetNative(convID string) {
	a.mu.Lock()
	cancelNativeRoutesLocked(a.nativeRooms[convID])
	cancelNativeLoginLocked(a.nativeRooms[convID])
	cancelNativeNavLocked(a.nativeRooms[convID])
	delete(a.nativeRooms, convID)
	a.mu.Unlock()
}

// nativeLive is the one routing switch every room-scoped call shares: a
// lease live at call time means the call is the desktop-native
// browser's, and it answers the lease's connection. An expired lease is
// released here — shutdown and remembered tabs cleared — before the
// room falls back to chromedp; there is no timer.
func (a *App) nativeLive() (dservice.NativeBrowser, bool) {
	a.mu.Lock()
	l := a.nativeLease
	if l != nil && a.now().Before(l.expires) {
		a.mu.Unlock()
		return l.conn, true
	}
	shutdown := a.releaseNativeLocked()
	a.mu.Unlock()
	if shutdown != nil {
		shutdown()
	}
	return nil, false
}

// nativeRoomLocked returns the room's remembered state, creating it —
// callers hold a.mu.
func (a *App) nativeRoomLocked(convID string) *nativeRoom {
	if a.nativeRooms == nil {
		a.nativeRooms = map[string]*nativeRoom{}
	}
	r := a.nativeRooms[convID]
	if r == nil {
		r = &nativeRoom{device: nativeDefaultDevice, routeSem: make(chan struct{}, dservice.RouteConcurrency)}
		a.nativeRooms[convID] = r
	}
	return r
}

// nativeErr maps a bridge failure to the room's fixed problem; the
// caller's own cancellation passes through untouched. A page script that
// throws maps to the same 422 the chromedp eval path reports.
func nativeErr(err error) error {
	var jse *dservice.JSException
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.As(err, &jse):
		return apperror.New(422, "javascript error: "+jse.Detail, nil)
	case errors.Is(err, dservice.ErrTabNotFound):
		return apperror.New(http.StatusNotFound, "the desktop browser tab is not open", err)
	case errors.Is(err, dservice.ErrTabBusy):
		return apperror.New(http.StatusConflict,
			"the desktop browser tab is busy; wait and try again", err)
	case errors.Is(err, dservice.ErrTabHidden):
		return apperror.New(http.StatusConflict,
			"the desktop browser tab is not shown in the Browser panel", err)
	case errors.Is(err, dservice.ErrTabLimit):
		return apperror.New(http.StatusConflict,
			"the desktop browser has too many tabs open; close one and try again", err)
	case errors.Is(err, dservice.ErrPageTimeout):
		return apperror.New(http.StatusGatewayTimeout,
			"the desktop browser operation timed out", err)
	case errors.Is(err, dservice.ErrNavigationFailed):
		return apperror.New(http.StatusBadGateway,
			"the desktop browser could not load the page", err)
	case errors.Is(err, dservice.ErrCertificateUntrusted):
		return apperror.New(http.StatusConflict,
			"The desktop browser certificate is not trusted. Trust it in the Browser panel, then try again.", err)
	case errors.Is(err, dservice.ErrUnavailable):
		return apperror.New(http.StatusServiceUnavailable,
			"the desktop browser preview is unavailable", err)
	default:
		return apperror.New(http.StatusBadGateway,
			"the desktop browser preview could not complete the operation", err)
	}
}

// nativeDo reports a failed bridge call on tabID: a tab the bridge says
// is gone leaves the remembered set, and every failure maps to the
// room's fixed problem.
func (a *App) nativeDo(convID, tabID string, err error) error {
	if errors.Is(err, dservice.ErrTabNotFound) && tabID != "" {
		a.forgetNativeTab(convID, tabID)
	}
	return nativeErr(err)
}

// forgetNativeTab drops one tab from the room's memory — the current
// pointer when it named that tab — after the bridge reported it gone or
// a close removed it.
func (a *App) forgetNativeTab(convID, tabID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.nativeRoomLocked(convID)
	r.tabGen++
	if r.current.ID == tabID {
		r.current = dservice.NativeBrowserTab{ID: r.current.OpenerID}
	}
	for i := range r.initScripts {
		delete(r.initScripts[i].Tabs, tabID)
	}
	delete(r.wsShim, tabID)
	delete(r.tabProfiles, tabID)
	delete(r.navDrained, tabID)
	if st := r.routeTabs[tabID]; st != nil {
		if st.cancel != nil {
			st.cancel()
		}
		delete(r.routeTabs, tabID)
	}
	for i, t := range r.tabs {
		if t.ID == tabID {
			r.tabs = append(r.tabs[:i], r.tabs[i+1:]...)
			return
		}
	}
}

// noteNativeTab remembers the page a tab the bridge just answered shows. It
// never moves the current pointer: by the time a slow answer arrives, the
// owner or a popup may have made another tab current. Only the list names a
// tab's opener, so an answer without one keeps the remembered opener.
func (a *App) noteNativeTab(convID string, tab dservice.NativeBrowserTab) {
	a.mu.Lock()
	defer a.mu.Unlock()
	nativeNoteTabLocked(a.nativeRoomLocked(convID), tab)
}

// selectNativeTab remembers tab and makes it the room's current one: a tab
// Core opened, or one the owner or the agent switched to.
func (a *App) selectNativeTab(convID string, tab dservice.NativeBrowserTab) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.nativeRoomLocked(convID)
	r.current = nativeNoteTabLocked(r, tab)
	r.tabGen++
}

// nativeNoteTabLocked stores tab in the remembered set, and in the current
// pointer when that names it, and returns what it stored; callers hold a.mu.
func nativeNoteTabLocked(r *nativeRoom, tab dservice.NativeBrowserTab) dservice.NativeBrowserTab {
	i := slices.IndexFunc(r.tabs, func(t dservice.NativeBrowserTab) bool { return t.ID == tab.ID })
	if i < 0 {
		r.tabs = append(r.tabs, tab)
	} else {
		if tab.OpenerID == "" {
			tab.OpenerID = r.tabs[i].OpenerID
		}
		r.tabs[i] = tab
	}
	if r.current.ID == tab.ID {
		r.current = tab
	}
	return tab
}

// nativeTabs lists the room's tabs through the bridge, adopts pages opened
// by known tabs, and resolves the tab the room acts on: the remembered one
// while listed, else its opener, else the last listed tab.
func (a *App) nativeTabs(ctx context.Context, convID string, nb dservice.NativeBrowser) ([]dservice.NativeBrowserTab, dservice.NativeBrowserTab, error) {
	var tabs []dservice.NativeBrowserTab
	for {
		a.mu.Lock()
		gen := a.nativeRoomLocked(convID).tabGen
		a.mu.Unlock()
		var err error
		if tabs, err = nb.List(ctx, convID); err != nil {
			return nil, dservice.NativeBrowserTab{}, nativeErr(err)
		}
		a.mu.Lock()
		if a.nativeRoomLocked(convID).tabGen == gen {
			break // still holding a.mu
		}
		a.mu.Unlock()
	}
	var adopted []string
	r := a.nativeRoomLocked(convID)
	// A tab a page opened itself is new here: the shell already gave it the
	// opener's scripts, under the same identifiers, and its identity. It
	// becomes current, as a popup does in the headless browser.
	for _, tab := range tabs {
		if tab.OpenerID == "" || r.tabProfiles[tab.ID] != "" || r.tabProfiles[tab.OpenerID] == "" {
			continue
		}
		r.tabProfiles[tab.ID] = r.tabProfiles[tab.OpenerID]
		for i := range r.initScripts {
			if identifier := r.initScripts[i].Tabs[tab.OpenerID]; identifier != "" {
				r.initScripts[i].Tabs[tab.ID] = identifier
			}
		}
		if identifier := r.wsShim[tab.OpenerID]; identifier != "" {
			r.wsShim[tab.ID] = identifier
		}
		r.current = tab
		r.tabGen++
		adopted = append(adopted, tab.ID)
	}
	r.tabs = tabs
	cur := dservice.NativeBrowserTab{}
	if n := len(tabs); n > 0 {
		cur = tabs[n-1]
	}
	for _, id := range []string{r.current.ID, r.current.OpenerID} {
		if i := slices.IndexFunc(tabs, func(t dservice.NativeBrowserTab) bool { return t.ID == id }); i >= 0 {
			cur = tabs[i]
			break
		}
	}
	r.current = cur
	a.mu.Unlock()
	for _, tabID := range adopted {
		if err := a.nativeSyncTabFetch(ctx, convID, tabID, nb); err != nil {
			slog.Warn("native adopted tab fetch sync failed", "tab", tabID, "err", nativeErr(err))
		}
	}
	a.reviveNativeDocuments(ctx, convID, tabs, nb)
	return tabs, cur, nil
}

// nativeTarget is the desktop-native address rule: normalizeURL's — a
// bare host gets its scheme — minus the two shapes the bridge refuses,
// about:blank and an address with credentials.
func nativeTarget(raw string) (string, error) {
	target, err := normalizeURL(raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" || u.User != nil {
		return "", errNativeBadURL
	}
	return target, nil
}

// nativeGo opens target in the room's current tab, or a new tab when
// none is open, and remembers the answer. wait is the load's Wait.
func (a *App) nativeGo(ctx context.Context, convID, target string, wait bool, nb dservice.NativeBrowser) (dservice.NativeBrowserTab, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	// A dirty document tab is never navigated in place: the address
	// opens a new tab so the owner's unsaved edits survive.
	if cur.ID == "" || a.pageDirtyDoc(cur.Page) {
		a.mu.Lock()
		profile := nativeRoomProfile(a.nativeRoomLocked(convID))
		a.mu.Unlock()
		return a.nativeOpen(ctx, convID, target, profile, wait, nb)
	}
	page, err := nb.Navigate(ctx, convID, cur.ID, dservice.BrowserLoad{URL: target, Wait: wait})
	if err != nil {
		return dservice.NativeBrowserTab{}, a.nativeDo(convID, cur.ID, err)
	}
	tab := dservice.NativeBrowserTab{ID: cur.ID, Page: page}
	a.noteNativeTab(convID, tab)
	return tab, nil
}

// nativeOpen opens a tab in profile and loads target when non-empty, waiting
// on the load only when wait says so. The profile's settings and the room's
// scripts go in while the tab is still blank: a first page that waits on a
// sign-in prompt answers no script install. A tab whose first load fails
// stays open, like any other tab.
func (a *App) nativeOpen(ctx context.Context, convID, target, profile string, wait bool, nb dservice.NativeBrowser) (dservice.NativeBrowserTab, error) {
	tab, err := nb.Open(ctx, convID, profile)
	if err != nil {
		return dservice.NativeBrowserTab{}, a.nativeDo(convID, "", err)
	}
	a.selectNativeTab(convID, tab)
	// The profile's settings land before the arm: header rules feed
	// the Fetch sync nativeArmTab ends with.
	a.nativeApplyProfile(ctx, convID, tab.ID, profile, nb)
	// A fresh tab gets the room's scripts while its document is still
	// blank — a first page parked on a sign-in prompt answers no
	// script install. The console tap goes first with runImmediately
	// so the buffer exists in the blank document, then every agent
	// script at document start — the same rule the chromedp session
	// applies at attach.
	if err := a.nativeArmTab(ctx, convID, tab.ID, nb); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	if target == "" {
		return tab, nil
	}
	page, err := nb.Navigate(ctx, convID, tab.ID, dservice.BrowserLoad{URL: target, Wait: wait})
	if err != nil {
		return dservice.NativeBrowserTab{}, a.nativeDo(convID, tab.ID, err)
	}
	tab.Page = page
	a.noteNativeTab(convID, tab)
	return tab, nil
}

// nativeArmTab installs the harness console and login taps and replays
// the room's init scripts on a tab the bridge just opened.
func (a *App) nativeArmTab(ctx context.Context, convID, tabID string, nb dservice.NativeBrowser) error {
	if s, err := a.scripts(); err == nil {
		if s.ConsoleTap != "" {
			if _, err := nb.AddInitScript(ctx, convID, tabID, s.ConsoleTap, true); err != nil {
				return a.nativeDo(convID, tabID, err)
			}
		}
		// The login tap is the same document-start hook the chromedp
		// session bundles: runImmediately so the buffer exists in the
		// document the tab already loaded, and future documents get it
		// at document start.
		if s.LoginTap != "" {
			if _, err := nb.AddInitScript(ctx, convID, tabID, s.LoginTap, true); err != nil {
				return a.nativeDo(convID, tabID, err)
			}
		}
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	wsSrc := a.nativeWSShimLocked(r)
	scripts := make([]nativeInitScript, len(r.initScripts))
	copy(scripts, r.initScripts)
	a.mu.Unlock()
	// The WebSocket shim is one collective document-start script per
	// tab — installed before the agent scripts like the chromedp
	// session's applyDocumentScripts does.
	if wsSrc != "" {
		identifier, err := nb.AddInitScript(ctx, convID, tabID, wsSrc, false)
		if err != nil {
			return a.nativeDo(convID, tabID, err)
		}
		a.mu.Lock()
		if r := a.nativeRoomLocked(convID); r != nil {
			if r.wsShim == nil {
				r.wsShim = map[string]string{}
			}
			r.wsShim[tabID] = identifier
		}
		a.mu.Unlock()
	}
	for _, script := range scripts {
		identifier, err := nb.AddInitScript(ctx, convID, tabID, script.Source, false)
		if err != nil {
			return a.nativeDo(convID, tabID, err)
		}
		a.mu.Lock()
		if r := a.nativeRoomLocked(convID); r != nil {
			for i := range r.initScripts {
				if r.initScripts[i].ID == script.ID {
					if r.initScripts[i].Tabs == nil {
						r.initScripts[i].Tabs = map[string]string{}
					}
					r.initScripts[i].Tabs[tabID] = identifier
				}
			}
		}
		a.mu.Unlock()
	}
	// The login capture loop starts with the room's first armed tab.
	a.nativeArmLogin(convID, nb)
	// The navigation drain feeding profile history starts the same way.
	a.nativeArmNav(convID, nb)
	// Fetch interception arms with the tab when the room has rules;
	// with none this is a no-op.
	return a.nativeSyncTabFetch(ctx, convID, tabID, nb)
}

// nativeShot captures the tab's frame as the result's JPEG — the same
// format and quality the chromedp screenshot takes.
func (a *App) nativeShot(ctx context.Context, convID, tabID string, page dservice.BrowserPage, nb dservice.NativeBrowser) (Result, error) {
	img, mime, err := nb.Screenshot(ctx, convID, tabID, "jpeg")
	if err != nil {
		return Result{}, a.nativeDo(convID, tabID, err)
	}
	return Result{
		Page:      page,
		Image:     img,
		ImageType: mime,
	}, nil
}

// nativeNavigate is Navigate on the native bridge.
func (a *App) nativeNavigate(ctx context.Context, convID, raw string, nb dservice.NativeBrowser) (Result, error) {
	target, err := nativeTarget(raw)
	if err != nil {
		return Result{}, err
	}
	tab, err := a.nativeGo(ctx, convID, target, true, nb)
	if err != nil {
		return Result{}, err
	}
	return a.nativePageResult(ctx, convID, tab.ID, tab.Page, nb)
}

// nativePageResult is the waited-load answer Navigate and ReloadPage
// share on the native bridge: a fresh state read for the sign-in prompt,
// the screenshot, and the prompt's line on the result text. A failed
// state read leaves the result unchanged; a page that failed to load is an
// error.
func (a *App) nativePageResult(ctx context.Context, convID, tabID string, page dservice.BrowserPage, nb dservice.NativeBrowser) (Result, error) {
	if _, err := Reached(Result{Page: page}, nil); err != nil {
		return Result{}, err
	}
	sctx, cancel := context.WithTimeout(ctx, nativeStateWait)
	state, stateErr := nb.State(sctx, convID, tabID)
	cancel()
	res, err := a.nativeShot(ctx, convID, tabID, page, nb)
	if err != nil {
		return Result{}, err
	}
	if stateErr == nil && state.AuthPrompt != nil {
		if res.Text != "" {
			res.Text += "\n"
		}
		res.Text += authPromptText(state.AuthPrompt)
	}
	return res, nil
}

// nativeReloadPage is ReloadPage on the native bridge.
func (a *App) nativeReloadPage(ctx context.Context, convID string, hard bool, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	if a.pageDirtyDoc(cur.Page) {
		return Result{}, ErrUnsavedEdits
	}
	page, err := nb.Reload(ctx, convID, cur.ID, dservice.BrowserReload{Hard: hard, Wait: true})
	if err != nil {
		return Result{}, a.nativeDo(convID, cur.ID, err)
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: cur.ID, Page: page})
	return a.nativePageResult(ctx, convID, cur.ID, page, nb)
}

// nativeStart is Start on the native bridge: like Navigate but with
// no screenshot; an empty address shows the current tab or opens a blank
// tab in the room's profile when none exists. target arrives resolved by
// addressTarget and still answers the bridge's rule — no about:blank, no
// credentials — before it loads; a search URL is an ordinary https one.
func (a *App) nativeStart(ctx context.Context, convID, target string, nb dservice.NativeBrowser) error {
	if target == "" {
		_, cur, err := a.nativeTabs(ctx, convID, nb)
		if err != nil {
			return err
		}
		if cur.ID == "" {
			a.mu.Lock()
			profile := nativeRoomProfile(a.nativeRoomLocked(convID))
			a.mu.Unlock()
			_, err := a.nativeOpen(ctx, convID, "", profile, false, nb)
			return err
		}
		page, err := nb.Show(ctx, convID, cur.ID)
		if err != nil {
			return a.nativeDo(convID, cur.ID, err)
		}
		a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: cur.ID, Page: page})
		return nil
	}
	target, err := nativeTarget(target)
	if err != nil {
		return err
	}
	_, err = a.nativeGo(ctx, convID, target, false, nb)
	return err
}

// nativeLock is Lock on the native bridge: the agent's input lock is
// Core's own room state — no bridge call.
func (a *App) nativeLock(ctx context.Context, convID string, on bool, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	a.mu.Lock()
	if r := a.nativeRoomLocked(convID); r != nil {
		r.agentLock = on
	}
	a.mu.Unlock()
	state := "released: viewers can take over"
	if on {
		state = "locked: viewers cannot drive until one takes over"
	}
	return Result{Page: cur.Page, Text: "input " + state}, nil
}

// nativeEval runs one page program through the bridge's evaluate and
// maps a bridge failure to the room's problem; the raw JSON answer is the
// caller's to decode. Every caller passes live=false — the program may
// write or wait on the tab's load state.
func (a *App) nativeEval(ctx context.Context, convID, tabID, expr string, nb dservice.NativeBrowser) (json.RawMessage, error) {
	return a.nativeEvalMode(ctx, convID, tabID, expr, false, nb)
}

// nativeEvalLive is nativeEval for read-only programs that must answer
// while the tab loads — the bridge's live gate skips the busy check.
func (a *App) nativeEvalLive(ctx context.Context, convID, tabID, expr string, nb dservice.NativeBrowser) (json.RawMessage, error) {
	return a.nativeEvalMode(ctx, convID, tabID, expr, true, nb)
}

func (a *App) nativeEvalMode(ctx context.Context, convID, tabID, expr string, live bool, nb dservice.NativeBrowser) (json.RawMessage, error) {
	raw, err := nb.Evaluate(ctx, convID, tabID, expr, true, live)
	if err != nil {
		return nil, a.nativeDo(convID, tabID, err)
	}
	return raw, nil
}

// nativeRefresh reads the tab's page live and remembers it — the page
// answer for an operation whose last bridge call returns none.
func (a *App) nativeRefresh(ctx context.Context, convID, tabID string, nb dservice.NativeBrowser) (dservice.BrowserPage, error) {
	state, err := nb.State(ctx, convID, tabID)
	if err != nil {
		return dservice.BrowserPage{}, a.nativeDo(convID, tabID, err)
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: tabID, Page: state.Page})
	return state.Page, nil
}

// nativeEvaluate mirrors Session.Eval on the bridge: the expression is
// awaited and its JSON value returned; a page exception maps to the same
// 422 through nativeErr. It answers the current tab's page with the raw
// value for the caller to shape.
func (a *App) nativeEvaluate(ctx context.Context, convID, expr string, nb dservice.NativeBrowser) (dservice.BrowserPage, json.RawMessage, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return dservice.BrowserPage{}, nil, err
	}
	if cur.ID == "" {
		return dservice.BrowserPage{}, nil, errNativeNoTab
	}
	raw, err := a.nativeEval(ctx, convID, cur.ID, expr, nb)
	if err != nil {
		return dservice.BrowserPage{}, nil, err
	}
	return cur.Page, raw, nil
}

// nativeConsoleRead evaluates the console buffer expression — the same
// text Session.Console reads — through the bridge's evaluate.
func (a *App) nativeConsoleRead(ctx context.Context, convID string, nb dservice.NativeBrowser) (dservice.BrowserPage, json.RawMessage, error) {
	s, err := a.scripts()
	if err != nil {
		return dservice.BrowserPage{}, nil, err
	}
	if s.ConsoleRead == "" {
		return dservice.BrowserPage{}, nil, errors.New("the native console tap is not wired")
	}
	return a.nativeEvaluate(ctx, convID, s.ConsoleRead, nb)
}

// nativeAddInitScript mirrors Session.AddInitScript: the room keeps the
// script list, every live tab gets the bridge install (runImmediately
// included, so each tab's current page runs it too — the chromedp path
// evaluates once in the current page only), and the returned
// identifiers stay per tab for removal and replay.
func (a *App) nativeAddInitScript(ctx context.Context, convID, source, id string, runImmediately bool, nb dservice.NativeBrowser) (Result, error) {
	if len(source) > nativeInitScriptCap {
		return Result{}, apperror.New(400, fmt.Sprintf("invalid route: source is larger than %d bytes", nativeInitScriptCap), nil)
	}
	if source == "" {
		return Result{}, apperror.New(400, "invalid route: source is required", nil)
	}
	if id != "" && !nativeInitScriptIDPattern.MatchString(id) {
		return Result{}, apperror.New(400, "invalid route: id must match [A-Za-z0-9_-]{1,64}", nil)
	}
	if id == "" {
		id = fmt.Sprintf("is_%d", time.Now().UnixNano())
	}
	tabs, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	idx := -1
	var stale map[string]string
	for i := range r.initScripts {
		if r.initScripts[i].ID == id {
			idx = i
			stale = r.initScripts[i].Tabs
			break
		}
	}
	if idx >= 0 {
		r.initScripts[idx] = nativeInitScript{ID: id, Source: source, RunImmediately: runImmediately, Tabs: map[string]string{}}
	} else {
		if len(r.initScripts) >= nativeInitScriptCountCap {
			a.mu.Unlock()
			return Result{}, apperror.New(400, fmt.Sprintf("invalid route: at most %d init scripts", nativeInitScriptCountCap), nil)
		}
		r.initScripts = append(r.initScripts, nativeInitScript{ID: id, Source: source, RunImmediately: runImmediately, Tabs: map[string]string{}})
	}
	a.mu.Unlock()
	for _, tab := range tabs {
		if old := stale[tab.ID]; old != "" {
			// A replaced script's old identifier must not keep running
			// beside the new one on the next document.
			_, _ = nb.RemoveInitScript(ctx, convID, tab.ID, old)
		}
		// runImmediately evaluates once in the room's current page —
		// the chromedp session's rule (init_scripts.go evaluates the
		// source a single time after install) — so only the current
		// tab's bridge call carries the flag.
		identifier, err := nb.AddInitScript(ctx, convID, tab.ID, source, runImmediately && tab.ID == cur.ID)
		if err != nil {
			return Result{}, a.nativeDo(convID, tab.ID, err)
		}
		a.mu.Lock()
		if r := a.nativeRoomLocked(convID); r != nil {
			for i := range r.initScripts {
				if r.initScripts[i].ID == id {
					r.initScripts[i].Tabs[tab.ID] = identifier
					break
				}
			}
		}
		a.mu.Unlock()
	}
	return Result{Page: cur.Page, Text: jsonText(map[string]any{
		"script": map[string]any{"id": id, "bytes": len(source)},
	})}, nil
}

// nativeRemoveInitScript mirrors Session.RemoveInitScript: the script
// leaves the room list and each tab that held it gets the bridge remove —
// best-effort, like the chromedp identifier sweep. An unknown id answers
// removed:false without touching the bridge.
func (a *App) nativeRemoveInitScript(ctx context.Context, convID, id string, nb dservice.NativeBrowser) (Result, error) {
	if strings.TrimSpace(id) == "" {
		return Result{}, apperror.New(400, "id is required", nil)
	}
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	idx := -1
	var held map[string]string
	for i := range r.initScripts {
		if r.initScripts[i].ID == id {
			idx = i
			held = r.initScripts[i].Tabs
			break
		}
	}
	if idx >= 0 {
		r.initScripts = append(r.initScripts[:idx], r.initScripts[idx+1:]...)
	}
	count := len(r.initScripts)
	a.mu.Unlock()
	if idx < 0 {
		return Result{Page: cur.Page, Text: jsonText(map[string]any{"removed": false, "scripts": count})}, nil
	}
	for tabID, identifier := range held {
		_, _ = nb.RemoveInitScript(ctx, convID, tabID, identifier)
	}
	return Result{Page: cur.Page, Text: jsonText(map[string]any{"removed": true, "scripts": count})}, nil
}

// nativeNetEntries drains the current tab's bridge ring into the room's
// accumulated log — the chromedp watchNetLog mapping applied lazily —
// and answers the room's entries oldest first. The drain cursor is per
// tab so a tab switch never replays or skips another tab's sequence.
// A non-zero dropped needs no special record: chromedp's own cap drops
// old entries the same silent way, and the accumulated list simply has
// what it has.
func (a *App) nativeNetEntries(ctx context.Context, convID string, nb dservice.NativeBrowser) (dservice.BrowserPage, []dservice.BrowserNetEntry, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return dservice.BrowserPage{}, nil, err
	}
	if cur.ID == "" {
		return dservice.BrowserPage{}, nil, errNativeNoTab
	}
	for {
		a.mu.Lock()
		r := a.nativeRoomLocked(convID)
		if r.netDrained == nil {
			r.netDrained = map[string]int64{}
		}
		after := r.netDrained[cur.ID]
		a.mu.Unlock()
		events, last, _, err := nb.NetDrain(ctx, convID, cur.ID, after, 500)
		if err != nil {
			return dservice.BrowserPage{}, nil, a.nativeDo(convID, cur.ID, err)
		}
		a.mu.Lock()
		r = a.nativeRoomLocked(convID)
		if r.netPending == nil {
			r.netPending = map[string]*dservice.BrowserNetEntry{}
		}
		for i := range events {
			nativeFoldNet(r, events[i])
		}
		r.netDrained[cur.ID] = last
		out := make([]dservice.BrowserNetEntry, len(r.netLog))
		copy(out, r.netLog)
		a.mu.Unlock()
		if len(events) < 500 || last <= after {
			return cur.Page, out, nil
		}
	}
}

// nativeFoldNet applies one drained event to the room's pending map and
// log — the same transitions watchNetLog makes: a request waits for its
// outcome, a response or failure publishes the entry, a finished event
// publishes nothing, and a canceled failure is skipped.
func nativeFoldNet(r *nativeRoom, ev dservice.NativeNetEvent) {
	switch ev.Kind {
	case "request":
		if r.netPending == nil {
			r.netPending = map[string]*dservice.BrowserNetEntry{}
		}
		if len(r.netPending) >= 256 {
			for id := range r.netPending {
				delete(r.netPending, id)
				break
			}
		}
		r.netPending[ev.RequestID] = &dservice.BrowserNetEntry{
			TS: int64(ev.Time), Method: ev.Method, URL: ev.URL, Type: ev.ResourceType,
		}
	case "response":
		e := nativeTakePending(r, ev.RequestID, ev.Time)
		e.Status = ev.Status
		e.URL, e.Type = ev.URL, ev.ResourceType
		nativePushNet(r, e)
	case "failed":
		if ev.Canceled {
			return
		}
		e := nativeTakePending(r, ev.RequestID, ev.Time)
		e.Error = ev.ErrorText
		nativePushNet(r, e)
	}
}

func nativeTakePending(r *nativeRoom, requestID string, at float64) *dservice.BrowserNetEntry {
	if e := r.netPending[requestID]; e != nil {
		delete(r.netPending, requestID)
		return e
	}
	return &dservice.BrowserNetEntry{TS: int64(at)}
}

func nativePushNet(r *nativeRoom, e *dservice.BrowserNetEntry) {
	r.netSeq++
	e.Seq = r.netSeq
	r.netLog = append(r.netLog, *e)
	if len(r.netLog) > 300 {
		r.netLog = r.netLog[len(r.netLog)-300:]
	}
}

// nativeRouteWS mirrors Session.AddWSRoute: the room keeps the rule
// list, every live tab gets the rebuilt shim at document start (the old
// shim identifier leaves first), and reload reloads each tab.
func (a *App) nativeRouteWS(ctx context.Context, convID string, rule dservice.BrowserWSRouteRule, reload bool, nb dservice.NativeBrowser) (Result, error) {
	pattern := strings.TrimSpace(rule.Pattern)
	if pattern == "" {
		return Result{}, apperror.New(400, "invalid route: pattern is required", nil)
	}
	if len(pattern) > 4096 {
		return Result{}, apperror.New(400, "invalid route: pattern is longer than 4096 bytes", nil)
	}
	re, err := valueobject.GlobURL(pattern, false)
	if err != nil {
		return Result{}, apperror.New(400, "invalid route: "+err.Error(), err)
	}
	target := strings.TrimSpace(rule.Target)
	parsed, err := url.Parse(target)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" {
		return Result{}, apperror.New(400, "invalid route: target must be an absolute ws:// or wss:// URL", nil)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "ws", "wss":
	default:
		return Result{}, apperror.New(400, "invalid route: target scheme must be ws or wss", nil)
	}
	tabs, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	if len(r.wsRoutes) >= 32 {
		a.mu.Unlock()
		return Result{}, apperror.New(400, "invalid route: at most 32 WebSocket rules", nil)
	}
	state := dservice.BrowserWSRouteState{ID: fmt.Sprintf("ws_%d", time.Now().UnixNano()), Pattern: pattern, Target: target}
	replaced := false
	for i, existing := range r.wsRoutes {
		if existing.State.Pattern == pattern {
			r.wsRoutes[i] = nativeWSRoute{State: state, Re: re.String()}
			replaced = true
			break
		}
	}
	if !replaced {
		r.wsRoutes = append(r.wsRoutes, nativeWSRoute{State: state, Re: re.String()})
	}
	shimSrc := a.nativeWSShimLocked(r)
	oldShim := map[string]string{}
	if r.wsShim != nil {
		for tabID, id := range r.wsShim {
			oldShim[tabID] = id
		}
	}
	a.mu.Unlock()
	for _, tab := range tabs {
		if old := oldShim[tab.ID]; old != "" {
			_, _ = nb.RemoveInitScript(ctx, convID, tab.ID, old)
		}
		if shimSrc == "" {
			continue
		}
		identifier, err := nb.AddInitScript(ctx, convID, tab.ID, shimSrc, false)
		if err != nil {
			return Result{}, a.nativeDo(convID, tab.ID, err)
		}
		a.mu.Lock()
		if r := a.nativeRoomLocked(convID); r != nil {
			if r.wsShim == nil {
				r.wsShim = map[string]string{}
			}
			r.wsShim[tab.ID] = identifier
		}
		a.mu.Unlock()
	}
	if reload {
		for _, tab := range tabs {
			if _, err := nb.Reload(ctx, convID, tab.ID, dservice.BrowserReload{}); err != nil {
				return Result{}, a.nativeDo(convID, tab.ID, err)
			}
		}
	}
	var states []dservice.BrowserWSRouteState
	a.mu.Lock()
	for _, route := range a.nativeRoomLocked(convID).wsRoutes {
		states = append(states, route.State)
	}
	a.mu.Unlock()
	return Result{Page: cur.Page, Text: jsonText(map[string]any{
		"route": state, "reload": reload, "webSocketRules": states,
	})}, nil
}

// nativeClearWSRoutes mirrors Session.ClearWSRoutes: the list empties,
// every tab's shim identifier leaves, and reload reloads each tab when
// rules were removed.
func (a *App) nativeClearWSRoutes(ctx context.Context, convID string, reload bool, nb dservice.NativeBrowser) (Result, error) {
	tabs, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	removed := len(r.wsRoutes)
	r.wsRoutes = nil
	shims := map[string]string{}
	for tabID, id := range r.wsShim {
		shims[tabID] = id
	}
	r.wsShim = map[string]string{}
	a.mu.Unlock()
	for tabID, id := range shims {
		_, _ = nb.RemoveInitScript(ctx, convID, tabID, id)
	}
	if reload && removed > 0 {
		for _, tab := range tabs {
			if _, err := nb.Reload(ctx, convID, tab.ID, dservice.BrowserReload{}); err != nil {
				return Result{}, a.nativeDo(convID, tab.ID, err)
			}
		}
	}
	return Result{Page: cur.Page, Text: jsonText(map[string]any{
		"cleared": removed, "reload": reload,
	})}, nil
}

// nativeWSShimLocked builds the shim source for the room's current rule
// list; the caller holds a.mu.
func (a *App) nativeWSShimLocked(r *nativeRoom) string {
	s, err := a.scripts()
	if err != nil || s.WSShim == nil || len(r.wsRoutes) == 0 {
		return ""
	}
	rules := make([]dservice.BrowserWSShimRule, 0, len(r.wsRoutes))
	for _, route := range r.wsRoutes {
		rules = append(rules, dservice.BrowserWSShimRule{Re: route.Re, Target: route.State.Target})
	}
	return s.WSShim(rules)
}

// nativePoint resolves a ref to its viewport point through the shared
// actionPoint program — the same decode Session.Point applies.
func (a *App) nativePoint(ctx context.Context, convID, tabID, ref string, nb dservice.NativeBrowser) (float64, float64, error) {
	s, err := a.scripts()
	if err != nil {
		return 0, 0, err
	}
	raw, err := a.nativeEval(ctx, convID, tabID, s.ActionPoint(ref), nb)
	if err != nil {
		return 0, 0, err
	}
	return s.ActionPointDecode(ref, raw)
}

// nativeFocus asks the page to focus a ref's element — the same
// focus program and decode Session.Focus applies.
func (a *App) nativeFocus(ctx context.Context, convID, tabID, ref string, nb dservice.NativeBrowser) (bool, error) {
	s, err := a.scripts()
	if err != nil {
		return false, err
	}
	raw, err := a.nativeEval(ctx, convID, tabID, s.Focus(ref), nb)
	if err != nil {
		return false, err
	}
	return s.FocusDecode(ref, raw)
}

// nativeMouseClick is the chromedp click sequence over the bridge: move,
// press, release at the point with the button and count given.
func (a *App) nativeMouseClick(ctx context.Context, convID, tabID string, x, y float64, button string, count int, nb dservice.NativeBrowser) (dservice.BrowserPage, error) {
	ix, iy := int(math.Round(x)), int(math.Round(y))
	var page dservice.BrowserPage
	for _, ev := range []dservice.NativeMouseEvent{
		{Type: "move", X: ix, Y: iy, Button: button, ClickCount: 1},
		{Type: "press", X: ix, Y: iy, Button: button, ClickCount: count},
		{Type: "release", X: ix, Y: iy, Button: button, ClickCount: count},
	} {
		var err error
		page, err = nb.Mouse(ctx, convID, tabID, ev)
		if err != nil {
			return dservice.BrowserPage{}, a.nativeDo(convID, tabID, err)
		}
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: tabID, Page: page})
	return page, nil
}

// nativeSnapshot is Snapshot on the native bridge: the snapshot program
// through evaluate, decoded by the same formatter the chromedp session
// uses.
func (a *App) nativeSnapshot(ctx context.Context, convID string, nb dservice.NativeBrowser) (Result, error) {
	s, err := a.scripts()
	if err != nil {
		return Result{}, err
	}
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	raw, err := a.nativeEval(ctx, convID, cur.ID, s.Snapshot, nb)
	if err != nil {
		return Result{}, err
	}
	text, err := s.SnapshotText(raw)
	if err != nil {
		return Result{}, err
	}
	page, err := a.nativeRefresh(ctx, convID, cur.ID, nb)
	if err != nil {
		return Result{}, err
	}
	return Result{Page: page, Text: text}, nil
}

// nativeType is Type on the native bridge for the non-secret target:
// focus the ref (clicking first when focus does not land), insert the
// text, and press Enter when asked — Session.Type's sequence.
func (a *App) nativeType(ctx context.Context, convID string, in TypeInput, nb dservice.NativeBrowser) (Result, error) {
	values, err := a.secretValues(ctx, convID, in.Text)
	if err != nil {
		return Result{}, err
	}
	text, bindings, err := resolveSecrets(in.Text, values)
	a.remember(convID, bindings)
	if err != nil {
		return Result{}, err
	}
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	var page dservice.BrowserPage
	noted := false
	if len(bindings) > 0 {
		// A secret goes through real text input into the element
		// itself — TypeSecret's sequence over the bridge.
		if err := a.nativeTypeSecret(ctx, convID, cur.ID, in.Ref, text, false, nb); err != nil {
			return Result{}, err
		}
		noted = true
	} else if in.Ref != "" {
		focused, err := a.nativeFocus(ctx, convID, cur.ID, in.Ref, nb)
		if err != nil {
			return Result{}, err
		}
		if !focused {
			x, y, err := a.nativePoint(ctx, convID, cur.ID, in.Ref, nb)
			if err != nil {
				return Result{}, err
			}
			page, err = a.nativeMouseClick(ctx, convID, cur.ID, x, y, "left", 1, nb)
			if err != nil {
				return Result{}, err
			}
			noted = true
		}
	}
	if in.Text != "" && len(bindings) == 0 {
		page, err = nb.InsertText(ctx, convID, cur.ID, text)
		if err != nil {
			return Result{}, a.nativeDo(convID, cur.ID, err)
		}
		noted = true
	}
	if in.Submit {
		if a.keyEvents == nil {
			return Result{}, errors.New("the native key encoder is not wired")
		}
		events, err := a.keyEvents("Enter", 0)
		if err != nil {
			return Result{}, err
		}
		for _, ev := range events {
			page, err = nb.KeyEvent(ctx, convID, cur.ID, ev)
			if err != nil {
				return Result{}, a.nativeDo(convID, cur.ID, err)
			}
		}
		noted = true
	}
	if !noted || page.URL == "" {
		// Nothing returned a page — the secret sequence and the
		// refresh-only case both land here.
		page, err = a.nativeRefresh(ctx, convID, cur.ID, nb)
		if err != nil {
			return Result{}, err
		}
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: cur.ID, Page: page})
	return Result{Page: page}, nil
}

// nativeKey is Key on the native bridge: the shared DOM-name encoder's
// event sequence, dispatched in order.
func (a *App) nativeKey(ctx context.Context, convID, key string, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	if a.keyEvents == nil {
		return Result{}, errors.New("the native key encoder is not wired")
	}
	events, err := a.keyEvents(key, 0)
	if err != nil {
		return Result{}, err
	}
	var page dservice.BrowserPage
	for _, ev := range events {
		page, err = nb.KeyEvent(ctx, convID, cur.ID, ev)
		if err != nil {
			return Result{}, a.nativeDo(convID, cur.ID, err)
		}
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: cur.ID, Page: page})
	return Result{Page: page}, nil
}

// nativeScroll is Scroll on the native bridge: the same point resolution
// (viewport center by default, fractions or pixels) as the chromedp path,
// sent as one wheel event.
func (a *App) nativeScroll(ctx context.Context, convID string, in ScrollInput, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	half := 0.5
	p := Point{X: in.X, Y: in.Y}
	if p.X == nil {
		p.X = &half
	}
	if p.Y == nil {
		p.Y = &half
	}
	x, y, err := nativeXY(p, cur.Page)
	if err != nil {
		return Result{}, err
	}
	page, err := nb.Wheel(ctx, convID, cur.ID, int(math.Round(x)), int(math.Round(y)), int(in.DeltaX), int(in.DeltaY))
	if err != nil {
		return Result{}, a.nativeDo(convID, cur.ID, err)
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: cur.ID, Page: page})
	return Result{Page: page}, nil
}

// nativeSelect is Select on the native bridge: the select program
// through evaluate, decoded like Session.Select, detail as the result
// text.
func (a *App) nativeSelect(ctx context.Context, convID, ref string, values []string, nb dservice.NativeBrowser) (Result, error) {
	s, err := a.scripts()
	if err != nil {
		return Result{}, err
	}
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	raw, err := a.nativeEval(ctx, convID, cur.ID, s.Select(ref, values), nb)
	if err != nil {
		return Result{}, err
	}
	detail, err := s.SelectDecode(raw)
	if err != nil {
		return Result{}, err
	}
	page, err := a.nativeRefresh(ctx, convID, cur.ID, nb)
	if err != nil {
		return Result{}, err
	}
	return Result{Page: page, Text: detail}, nil
}

// nativeFill is Fill on the native bridge: plain runs through the
// shared Fill program, secret fields through the secret-type sequence —
// fillSecrets' order over the bridge's primitives.
func (a *App) nativeFill(ctx context.Context, convID string, fields []dservice.BrowserField, nb dservice.NativeBrowser) (Result, error) {
	texts := make([]string, len(fields))
	for i, f := range fields {
		texts[i] = f.Value
	}
	values, err := a.secretValues(ctx, convID, texts...)
	if err != nil {
		return Result{}, err
	}
	resolved, secret, err := a.resolveFillFields(convID, fields, values)
	if err != nil {
		return Result{}, err
	}
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	detail, err := a.nativeFillSecrets(ctx, convID, cur.ID, resolved, secret, nb)
	if err != nil {
		return Result{}, err
	}
	page, err := a.nativeRefresh(ctx, convID, cur.ID, nb)
	if err != nil {
		return Result{}, err
	}
	return Result{Page: page, Text: detail}, nil
}

// nativeWait is WaitFor on the native bridge: the same bounded pause for
// time, the same 250 ms/10 s text poll for text and textGone.
func (a *App) nativeWait(ctx context.Context, convID string, in WaitInput, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	switch {
	case in.Time > 0:
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(min(time.Duration(in.Time*float64(time.Second)), maxPause)):
		}
	case in.Text != "" || in.TextGone != "":
		s, err := a.scripts()
		if err != nil {
			return Result{}, err
		}
		text, gone := in.Text, false
		if in.TextGone != "" {
			text, gone = in.TextGone, true
		}
		expr := s.WaitText(text, gone)
		err = s.WaitTextDecode(ctx, func(c context.Context) (json.RawMessage, error) {
			return nb.Evaluate(c, convID, cur.ID, expr, true, false)
		}, text, gone, func(err error) error {
			// The session-death analog: a gone tab or dead bridge ends
			// the wait now, mapped like any other bridge failure;
			// transient eval errors keep polling, as Session.WaitText.
			if errors.Is(err, dservice.ErrTabNotFound) || errors.Is(err, dservice.ErrUnavailable) {
				return a.nativeDo(convID, cur.ID, err)
			}
			return nil
		}, WaitPollInterval, WaitTextBound)
		if err != nil {
			return Result{}, err
		}
	}
	page, err := a.nativeRefresh(ctx, convID, cur.ID, nb)
	if err != nil {
		return Result{}, err
	}
	return Result{Page: page}, nil
}

// nativeScreenshot is Screenshot on the native bridge.
func (a *App) nativeScreenshot(ctx context.Context, convID string, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	return a.nativeShot(ctx, convID, cur.ID, cur.Page, nb)
}

// nativeClose sweeps the room's tabs through the bridge — best-effort
// under a bounded context — and forgets the remembered set; the lease
// stays.
func (a *App) nativeClose(convID string, nb dservice.NativeBrowser) {
	ctx, cancel := context.WithTimeout(context.Background(), nativeCloseWait)
	defer cancel()
	if tabs, err := nb.List(ctx, convID); err == nil {
		for _, t := range tabs {
			_ = nb.Close(ctx, convID, t.ID)
		}
	}
	a.mu.Lock()
	if r := a.nativeRoomLocked(convID); r != nil {
		r.current = dservice.NativeBrowserTab{}
		r.tabs = nil
		r.tabGen++
		r.annotateArmed = false
		r.annotateTheme = ""
		cancelNativeRoutesLocked(r)
		cancelNativeLoginLocked(r)
		cancelNativeNavLocked(r)
	}
	a.mu.Unlock()
}

// nativeStateWait bounds the live page read Status makes.
const nativeStateWait = 2 * time.Second

// nativeStatus answers the room's state live: the tab list refreshes
// through the bridge, the current tab's page comes from a bounded State
// call — a failure is the fixed problem, never remembered data — and the
// device and lock come from Core's per-room memory.
func (a *App) nativeStatus(ctx context.Context, convID string, nb dservice.NativeBrowser) (dservice.BrowserState, bool, error) {
	tabs, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return dservice.BrowserState{}, false, err
	}
	if cur.ID == "" {
		return dservice.BrowserState{}, false, nil
	}
	sctx, cancel := context.WithTimeout(ctx, nativeStateWait)
	state, err := nb.State(sctx, convID, cur.ID)
	cancel()
	if err != nil {
		return dservice.BrowserState{}, false, a.nativeDo(convID, cur.ID, err)
	}
	page := state.Page
	a.mu.Lock()
	r := a.nativeRooms[convID]
	device, agentLock := nativeDefaultDevice, false
	annotateArmed := false
	annotateTheme := ""
	var offer *dservice.BrowserLoginOffer
	if p := a.pending[convID]; p != nil {
		offer = &p.offer
	}
	if r != nil {
		device, agentLock = r.device, r.agentLock
		annotateArmed = r.annotateArmed
		annotateTheme = r.annotateTheme
	}
	a.mu.Unlock()
	st := dservice.BrowserState{
		Page:        page,
		Device:      device,
		Lease:       dservice.BrowserLease{AgentLock: agentLock},
		Profile:     a.nativeProfileOf(convID, cur.ID),
		LoginOffer:  offer,
		Certificate: state.Certificate,
		AuthPrompt:  state.AuthPrompt,
		Native:      true,
		Annotation:  &dservice.BrowserAnnotation{Armed: annotateArmed},
	}
	st.Tabs = nativeTabList(tabs, cur.ID)
	// While the room's annotate mode is armed the status read doubles
	// as the picker's poll: the recorded pick rides along, and a null
	// read means the picker died with its document (navigation, a tab
	// switch) — the install expression is idempotent, so re-arming here
	// costs one extra evaluate only while armed and unpicked. A failed
	// read degrades to armed-without-pick rather than failing status.
	if annotateArmed {
		if s, serr := a.scripts(); serr == nil && s.Annotate.PickerRead != "" && s.Annotate.Picker != nil {
			pctx, pcancel := context.WithTimeout(ctx, nativeStateWait)
			// Read-only poll: the live gate lets it answer mid-load.
			raw, rerr := a.nativeEvalLive(pctx, convID, cur.ID, s.Annotate.PickerRead, nb)
			pcancel()
			if rerr == nil {
				if nullJSON(raw) {
					rctx, rcancel := context.WithTimeout(ctx, nativeStateWait)
					_, _ = a.nativeEval(rctx, convID, cur.ID, s.Annotate.Picker(annotateTheme), nb)
					rcancel()
				} else {
					var pick dservice.BrowserAnnotationPick
					if json.Unmarshal(raw, &pick) == nil && pick.Epoch != "" && pick.Seq > 0 {
						st.Annotation.Pick = &pick
					}
					// The comment card's answer rides the same poll: the
					// page writes it once per pick and the clear consumes
					// it with the pick. Only "add"/"cancel" count, and only
					// the standing pick's own (epoch, seq) — a result a
					// re-armed picker left behind is ignored. The read
					// runs only while a pick stands: the card's lifetime
					// is the pick's.
					if st.Annotation.Pick != nil && s.Annotate.PickerResultRead != "" {
						qctx, qcancel := context.WithTimeout(ctx, nativeStateWait)
						rraw, rerr := a.nativeEvalLive(qctx, convID, cur.ID, s.Annotate.PickerResultRead, nb)
						qcancel()
						if rerr == nil {
							var res dservice.BrowserAnnotationResult
							if json.Unmarshal(rraw, &res) == nil &&
								res.Epoch == pick.Epoch && res.Seq == pick.Seq &&
								(res.Action == "add" || res.Action == "cancel") {
								st.Annotation.Result = &res
							}
						}
					}
				}
			}
		}
	}
	return st, true, nil
}

// nativeHistory is History on the native bridge: back (-1) or forward
// (1). A missing entry is not an error — the chromedp path reports the
// unchanged page, and so does this one.
func (a *App) nativeHistory(ctx context.Context, convID string, step int, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	if a.pageDirtyDoc(cur.Page) {
		return Result{}, ErrUnsavedEdits
	}
	page, err := nb.History(ctx, convID, cur.ID, step)
	if errors.Is(err, dservice.ErrNoHistoryEntry) {
		return Result{Page: cur.Page}, nil
	}
	if err != nil {
		return Result{}, a.nativeDo(convID, cur.ID, err)
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: cur.ID, Page: page})
	return Result{Page: page}, nil
}

// nativePageCall runs a current-tab port call that answers the page —
// reload and stop share the tab lookup, the no-tab refusal, and the
// error mapping; only the port method differs. refuseDirty applies the
// unsaved-edits rule: a dirty document tab refuses reload but not stop.
func (a *App) nativePageCall(ctx context.Context, convID string, nb dservice.NativeBrowser, refuseDirty bool, call func(tabID string) (dservice.BrowserPage, error)) error {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return err
	}
	if cur.ID == "" {
		return errNativeNoTab
	}
	if refuseDirty && a.pageDirtyDoc(cur.Page) {
		return ErrUnsavedEdits
	}
	page, err := call(cur.ID)
	if err != nil {
		return a.nativeDo(convID, cur.ID, err)
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: cur.ID, Page: page})
	return nil
}

// nativeXY resolves the xy-only point the native input ops share:
// fractions of the page's viewport become CSS pixels, as Point.resolve
// does for a chromedp session.
func nativeXY(p Point, page dservice.BrowserPage) (float64, float64, error) {
	if p.X == nil || p.Y == nil {
		return 0, 0, apperror.New(400, "x and y are required", nil)
	}
	x, y := *p.X, *p.Y
	if x >= 0 && x <= 1 && y >= 0 && y <= 1 {
		x, y = x*float64(page.Width), y*float64(page.Height)
	}
	return x, y, nil
}

// nativeClick is Click on the native bridge: a ref resolves through
// actionPointExpr, xy through nativeXY; both end in the move, press,
// release sequence Session.Click runs.
func (a *App) nativeClick(ctx context.Context, convID string, in ClickInput, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	var x, y float64
	if in.Ref != "" {
		x, y, err = a.nativePoint(ctx, convID, cur.ID, in.Ref, nb)
	} else {
		x, y, err = nativeXY(in.Point, cur.Page)
	}
	if err != nil {
		return Result{}, err
	}
	button := in.Button
	if button == "" {
		button = "left"
	}
	count := 1
	if in.DoubleClick {
		count = 2
	}
	page, err := a.nativeMouseClick(ctx, convID, cur.ID, x, y, button, count, nb)
	if err != nil {
		return Result{}, err
	}
	return Result{Page: page}, nil
}

// nativeHover is Hover on the native bridge: the same point resolution,
// then the one mouse move Session.Move issues.
func (a *App) nativeHover(ctx context.Context, convID string, p Point, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	var x, y float64
	if p.Ref != "" {
		x, y, err = a.nativePoint(ctx, convID, cur.ID, p.Ref, nb)
	} else {
		x, y, err = nativeXY(p, cur.Page)
	}
	if err != nil {
		return Result{}, err
	}
	page, err := nb.Mouse(ctx, convID, cur.ID, dservice.NativeMouseEvent{
		Type: "move", X: int(math.Round(x)), Y: int(math.Round(y)),
		Button: "left", ClickCount: 1,
	})
	if err != nil {
		return Result{}, a.nativeDo(convID, cur.ID, err)
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: cur.ID, Page: page})
	return Result{Page: page}, nil
}

// nativeDevice applies d to the room's current tab and remembers it as
// the room's device — the same value Session.UpdateDevice would store,
// clamps included. It answers the tab so the caller can shoot it.
func (a *App) nativeDevice(ctx context.Context, convID string, d dservice.BrowserDevice, nb dservice.NativeBrowser) (dservice.NativeBrowserTab, error) {
	d.Width = min(max(d.Width, 200), 4096)
	d.Height = min(max(d.Height, 200), 4096)
	if d.DPR <= 0 {
		d.DPR = 1
	}
	d.DPR = min(d.DPR, 5)
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	if cur.ID == "" {
		return dservice.NativeBrowserTab{}, errNativeNoTab
	}
	page := cur.Page
	if d != a.nativeRoomDevice(convID) {
		page, err = nb.Device(ctx, convID, cur.ID, dservice.NativeDeviceOf(d))
		if err != nil {
			return dservice.NativeBrowserTab{}, a.nativeDo(convID, cur.ID, err)
		}
		a.mu.Lock()
		if r := a.nativeRooms[convID]; r != nil {
			r.device = d
		}
		a.mu.Unlock()
	}
	tab := dservice.NativeBrowserTab{ID: cur.ID, Page: page}
	a.noteNativeTab(convID, tab)
	return tab, nil
}

// nativeRoomDevice is the room's remembered device under the lock.
func (a *App) nativeRoomDevice(convID string) dservice.BrowserDevice {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.nativeRooms[convID]; r != nil {
		return r.device
	}
	return nativeDefaultDevice
}

// NotifyDesktop shows n through the Desktop shell holding the native
// lease. It reports false, with no error, when no lease is live — the
// caller keeps its own notifier for that case.
func (a *App) NotifyDesktop(ctx context.Context, n dservice.Notification) (bool, error) {
	conn, ok := a.nativeLive()
	if !ok {
		return false, nil
	}
	if err := conn.Notify(ctx, n.Title, n.Body); err != nil {
		return false, err
	}
	return true, nil
}
