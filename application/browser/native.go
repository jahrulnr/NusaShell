package appbrowser

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The desktop-native browser: a room a desktop client's turn admitted
// routes its browser calls to the Electron shell's own windows through
// the private MCP bridge, never to a chromedp session. Core remembers
// each bound room's tabs itself — Status answers from that memory with
// no bridge call — and every bridge failure maps to one fixed problem
// whose text never carries bridge-supplied detail.

// nativeCloseWait bounds the best-effort tab sweep Close runs on a
// native-bound room.
const nativeCloseWait = 30 * time.Second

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

// nativeRoom is what Core remembers about one bound room: the tabs the
// bridge last listed, and which one the room acts on.
type nativeRoom struct {
	tabs    []dservice.NativeBrowserTab
	current dservice.NativeBrowserTab
}

// UseNative sets the bridge room-scoped browser calls route to; nil
// leaves every room on the chromedp sessions.
func (a *App) UseNative(nb dservice.NativeBrowser) {
	a.mu.Lock()
	a.native = nb
	a.mu.Unlock()
}

// BindNative marks a room's browser as the desktop-native one. The hub
// calls it once per turn a desktop client admits; it is idempotent.
func (a *App) BindNative(convID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nativeRoomLocked(convID)
}

// ForgetNative drops a room's binding and remembered tabs — the room was
// deleted.
func (a *App) ForgetNative(convID string) {
	a.mu.Lock()
	delete(a.nativeRooms, convID)
	a.mu.Unlock()
}

// nativeBound reports whether convID's browser is the desktop-native
// one: a bridge is wired and the room was bound to it.
func (a *App) nativeBound(convID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.native != nil && a.nativeRooms[convID] != nil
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
func (a *App) nativeTabs(ctx context.Context, convID string) ([]dservice.NativeBrowserTab, dservice.NativeBrowserTab, error) {
	tabs, err := a.native.List(ctx, convID)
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
func (a *App) nativeGo(ctx context.Context, convID, target string) (dservice.NativeBrowserTab, error) {
	_, cur, err := a.nativeTabs(ctx, convID)
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	var tab dservice.NativeBrowserTab
	if cur.TabID == "" {
		tab, err = a.native.Open(ctx, convID, target)
	} else {
		tab, err = a.native.Navigate(ctx, convID, cur.TabID, target)
	}
	if err != nil {
		return dservice.NativeBrowserTab{}, a.nativeDo(convID, cur.TabID, err)
	}
	a.noteNativeTab(convID, tab)
	return tab, nil
}

// nativeShot captures the tab's frame as the result's PNG.
func (a *App) nativeShot(ctx context.Context, convID string, tab dservice.NativeBrowserTab) (Result, error) {
	png, err := a.native.Screenshot(ctx, convID, tab.TabID)
	if err != nil {
		return Result{}, a.nativeDo(convID, tab.TabID, err)
	}
	return Result{
		Page:      dservice.BrowserPage{URL: tab.URL, Title: tab.Title},
		Image:     png,
		ImageType: "image/png",
	}, nil
}

// nativeNavigate is Navigate on a native-bound room.
func (a *App) nativeNavigate(ctx context.Context, convID, raw string) (Result, error) {
	target, err := nativeTarget(raw)
	if err != nil {
		return Result{}, err
	}
	tab, err := a.nativeGo(ctx, convID, target)
	if err != nil {
		return Result{}, err
	}
	return a.nativeShot(ctx, convID, tab)
}

// nativeStart is Start on a native-bound room: like Navigate but with
// no screenshot, and an empty address shows the current tab instead.
func (a *App) nativeStart(ctx context.Context, convID, raw string) error {
	if strings.TrimSpace(raw) == "" {
		_, cur, err := a.nativeTabs(ctx, convID)
		if err != nil {
			return err
		}
		if cur.TabID == "" {
			return apperror.New(http.StatusBadRequest, "url is required", nil)
		}
		tab, err := a.native.Show(ctx, convID, cur.TabID)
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
	_, err = a.nativeGo(ctx, convID, target)
	return err
}

// nativeSnapshot is Snapshot on a native-bound room.
func (a *App) nativeSnapshot(ctx context.Context, convID string) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	if cur.TabID == "" {
		return Result{}, errNativeNoTab
	}
	snap, err := a.native.Snapshot(ctx, convID, cur.TabID)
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

// nativeScreenshot is Screenshot on a native-bound room.
func (a *App) nativeScreenshot(ctx context.Context, convID string) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	if cur.TabID == "" {
		return Result{}, errNativeNoTab
	}
	return a.nativeShot(ctx, convID, cur)
}

// nativeClose sweeps the room's tabs through the bridge — best-effort
// under a bounded context — and forgets the remembered set; the binding
// stays.
func (a *App) nativeClose(convID string) {
	ctx, cancel := context.WithTimeout(context.Background(), nativeCloseWait)
	defer cancel()
	if tabs, err := a.native.List(ctx, convID); err == nil {
		for _, t := range tabs {
			_ = a.native.Close(ctx, convID, t.TabID)
		}
	}
	a.mu.Lock()
	if r := a.nativeRoomLocked(convID); r != nil {
		r.current = dservice.NativeBrowserTab{}
		r.tabs = nil
	}
	a.mu.Unlock()
}

// nativeStatus answers from memory alone — a bound room's status never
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
	st := dservice.BrowserState{Page: dservice.BrowserPage{URL: cur.URL, Title: cur.Title}}
	if len(r.tabs) > 1 {
		st.Tabs = make([]dservice.BrowserTab, 0, len(r.tabs))
		for _, t := range r.tabs {
			st.Tabs = append(st.Tabs, dservice.BrowserTab{
				ID: t.TabID, URL: t.URL, Title: t.Title, Active: t.TabID == cur.TabID,
			})
		}
	}
	return st, true
}
