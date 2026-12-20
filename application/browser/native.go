package appbrowser

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The desktop-native browser: while a live registration lease exists,
// every room's browser calls route to the Electron shell's own windows
// through the private MCP bridge, never to a chromedp session. Core
// remembers each room's tabs itself — Status answers from that memory
// with no bridge call — and every bridge failure maps to one fixed
// problem whose text never carries bridge-supplied detail.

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
// tabs the bridge last listed, and which one the room acts on.
type nativeRoom struct {
	tabs    []dservice.NativeBrowserTab
	current dservice.NativeBrowserTab
}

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
	a.nativeRooms = nil
	return l.shutdown
}

// ForgetNative drops a room's remembered native tabs — the room was
// deleted. The lease itself is untouched.
func (a *App) ForgetNative(convID string) {
	a.mu.Lock()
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
		r = &nativeRoom{}
		a.nativeRooms[convID] = r
	}
	return r
}

// nativeErr maps a bridge failure to the room's fixed problem; the
// caller's own cancellation passes through untouched.
func nativeErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, dservice.ErrTabNotFound):
		return apperror.New(http.StatusNotFound, "the desktop browser tab is not open", err)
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
	if r.current.TabID == tabID {
		r.current = dservice.NativeBrowserTab{}
	}
	for i, t := range r.tabs {
		if t.TabID == tabID {
			r.tabs = append(r.tabs[:i], r.tabs[i+1:]...)
			return
		}
	}
}

// noteNativeTab records a tab the bridge just answered as the room's
// current one, refreshing the remembered set.
func (a *App) noteNativeTab(convID string, tab dservice.NativeBrowserTab) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.nativeRoomLocked(convID)
	r.current = tab
	for i, t := range r.tabs {
		if t.TabID == tab.TabID {
			r.tabs[i] = tab
			return
		}
	}
	r.tabs = append(r.tabs, tab)
}

// nativeTabs lists the room's tabs through the bridge, refreshes the
// remembered set, and resolves the tab the room acts on: the remembered
// one while the bridge still lists it, else the last listed.
func (a *App) nativeTabs(ctx context.Context, convID string, nb dservice.NativeBrowser) ([]dservice.NativeBrowserTab, dservice.NativeBrowserTab, error) {
	tabs, err := nb.List(ctx, convID)
	if err != nil {
		return nil, dservice.NativeBrowserTab{}, nativeErr(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.nativeRoomLocked(convID)
	r.tabs = tabs
	cur := dservice.NativeBrowserTab{}
	if n := len(tabs); n > 0 {
		cur = tabs[n-1]
		if id := r.current.TabID; id != "" {
			for _, t := range tabs {
				if t.TabID == id {
					cur = t
					break
				}
			}
		}
	}
	r.current = cur
	return tabs, cur, nil
}

// nativeTarget is the desktop-native address rule: http or https without
// credentials — about:blank and every other shape are refused before
// the bridge sees them.
func nativeTarget(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", apperror.New(http.StatusBadRequest, "url is required", nil)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", errNativeBadURL
	}
	return u.String(), nil
}

// nativeGo opens target in the room's current tab, or a new tab when
// none is open, and remembers the answer.
func (a *App) nativeGo(ctx context.Context, convID, target string, nb dservice.NativeBrowser) (dservice.NativeBrowserTab, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	var tab dservice.NativeBrowserTab
	if cur.TabID == "" {
		tab, err = nb.Open(ctx, convID, target)
	} else {
		tab, err = nb.Navigate(ctx, convID, cur.TabID, target)
	}
	if err != nil {
		return dservice.NativeBrowserTab{}, a.nativeDo(convID, cur.TabID, err)
	}
	a.noteNativeTab(convID, tab)
	return tab, nil
}

// nativeShot captures the tab's frame as the result's PNG.
func (a *App) nativeShot(ctx context.Context, convID string, tab dservice.NativeBrowserTab, nb dservice.NativeBrowser) (Result, error) {
	png, err := nb.Screenshot(ctx, convID, tab.TabID)
	if err != nil {
		return Result{}, a.nativeDo(convID, tab.TabID, err)
	}
	return Result{
		Page:      dservice.BrowserPage{URL: tab.URL, Title: tab.Title},
		Image:     png,
		ImageType: "image/png",
	}, nil
}

// nativeNavigate is Navigate on the native bridge.
func (a *App) nativeNavigate(ctx context.Context, convID, raw string, nb dservice.NativeBrowser) (Result, error) {
	target, err := nativeTarget(raw)
	if err != nil {
		return Result{}, err
	}
	tab, err := a.nativeGo(ctx, convID, target, nb)
	if err != nil {
		return Result{}, err
	}
	return a.nativeShot(ctx, convID, tab, nb)
}

// nativeStart is Start on the native bridge: like Navigate but with
// no screenshot, and an empty address shows the current tab instead.
func (a *App) nativeStart(ctx context.Context, convID, raw string, nb dservice.NativeBrowser) error {
	if strings.TrimSpace(raw) == "" {
		_, cur, err := a.nativeTabs(ctx, convID, nb)
		if err != nil {
			return err
		}
		if cur.TabID == "" {
			return apperror.New(http.StatusBadRequest, "url is required", nil)
		}
		tab, err := nb.Show(ctx, convID, cur.TabID)
		if err != nil {
			return a.nativeDo(convID, cur.TabID, err)
		}
		a.noteNativeTab(convID, tab)
		return nil
	}
	target, err := nativeTarget(raw)
	if err != nil {
		return err
	}
	_, err = a.nativeGo(ctx, convID, target, nb)
	return err
}

// nativeSnapshot is Snapshot on the native bridge.
func (a *App) nativeSnapshot(ctx context.Context, convID string, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.TabID == "" {
		return Result{}, errNativeNoTab
	}
	snap, err := nb.Snapshot(ctx, convID, cur.TabID)
	if err != nil {
		return Result{}, a.nativeDo(convID, cur.TabID, err)
	}
	a.noteNativeTab(convID, snap.NativeBrowserTab)
	text := snap.Text
	if snap.Truncated {
		text += "\n[truncated]"
	}
	return Result{
		Page: dservice.BrowserPage{URL: snap.URL, Title: snap.Title},
		Text: text,
	}, nil
}

// nativeScreenshot is Screenshot on the native bridge.
func (a *App) nativeScreenshot(ctx context.Context, convID string, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.TabID == "" {
		return Result{}, errNativeNoTab
	}
	return a.nativeShot(ctx, convID, cur, nb)
}

// nativeClose sweeps the room's tabs through the bridge — best-effort
// under a bounded context — and forgets the remembered set; the lease
// stays.
func (a *App) nativeClose(convID string, nb dservice.NativeBrowser) {
	ctx, cancel := context.WithTimeout(context.Background(), nativeCloseWait)
	defer cancel()
	if tabs, err := nb.List(ctx, convID); err == nil {
		for _, t := range tabs {
			_ = nb.Close(ctx, convID, t.TabID)
		}
	}
	a.mu.Lock()
	if r := a.nativeRoomLocked(convID); r != nil {
		r.current = dservice.NativeBrowserTab{}
		r.tabs = nil
	}
	a.mu.Unlock()
}

// nativeStatus answers from memory alone — a native room's status never
// calls the bridge. The current tab resolves the way nativeTabs does:
// the remembered one while it is still listed, else the last listed.
func (a *App) nativeStatus(convID string) (dservice.BrowserState, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.nativeRoomLocked(convID)
	cur := dservice.NativeBrowserTab{}
	if n := len(r.tabs); n > 0 {
		cur = r.tabs[n-1]
		if id := r.current.TabID; id != "" {
			for _, t := range r.tabs {
				if t.TabID == id {
					cur = t
					break
				}
			}
		}
	}
	if cur.TabID == "" {
		return dservice.BrowserState{}, false
	}
	st := dservice.BrowserState{Page: dservice.BrowserPage{URL: cur.URL, Title: cur.Title}, Native: true}
	if len(r.tabs) >= 1 {
		st.Tabs = make([]dservice.BrowserTab, 0, len(r.tabs))
		for _, t := range r.tabs {
			st.Tabs = append(st.Tabs, dservice.BrowserTab{
				ID: t.TabID, URL: t.URL, Title: t.Title, Active: t.TabID == cur.TabID,
			})
		}
	}
	return st, true
}
