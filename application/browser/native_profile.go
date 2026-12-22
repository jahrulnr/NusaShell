package appbrowser

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// nativeDefaultProfile mirrors servicebrowser.DefaultProfile — the port
// exposes no constant and application does not import the chromedp
// adapter.
const nativeDefaultProfile = "default"

// nativeNotAppliedStatic lists the settings fields no Electron runtime
// can honor: they are process-level in chromedp too, but there they are
// applied — under a lease they are the standing notApplied entries.
var nativeNotAppliedStatic = []string{"exec", "window", "args"}

// errNativeImport refuses profile import while the desktop browser is
// attached: a native partition is not a chromedp profile folder, so
// there is nothing to clone.
var errNativeImport = apperror.NewCoded(http.StatusNotImplemented, "not_implemented",
	"importing a browser profile is not available while the desktop browser is attached", nil)

// nativeRoomProfile is the profile the room's next open uses — the
// thread's current one, default when never switched.
func nativeRoomProfile(r *nativeRoom) string {
	if r != nil && r.profile != "" {
		return r.profile
	}
	return nativeDefaultProfile
}

// nativeTabProfile is the profile one remembered tab runs in.
func nativeTabProfile(r *nativeRoom, tabID string) string {
	if r != nil {
		if p := r.tabProfiles[tabID]; p != "" {
			return p
		}
	}
	return nativeRoomProfile(r)
}

// nativeProfileOf is the profile one tab runs in — "default" when the
// room never recorded one.
func (a *App) nativeProfileOf(convID, tabID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return nativeTabProfile(a.nativeRooms[convID], tabID)
}

// nativeApplyProfile pushes the profile's stored settings onto the tab
// Core just opened: proxy and extensions onto the partition, the
// identity onto the page, and the header rules into the room's Fetch
// pump state — in the order the chromedp session applies them at
// attach. A failed step is logged and the open still succeeds; only the
// open itself may fail the call.
func (a *App) nativeApplyProfile(ctx context.Context, convID, tabID, profile string, nb dservice.NativeBrowser) {
	settings := valueobject.BrowserProfileSettings{}
	if a.profiles != nil {
		s, _, err := a.profiles.Get(profile)
		if err != nil {
			slog.Warn("browser profile settings could not be read", "profile", profile, "err", err)
		} else {
			settings = s
		}
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	r.profile = profile
	if r.tabProfiles == nil {
		r.tabProfiles = map[string]string{}
	}
	r.tabProfiles[tabID] = profile
	device := r.device
	a.mu.Unlock()

	applied, err := nb.ProfileApply(ctx, convID, tabID, settings.Proxy, settings.Extensions)
	if err != nil {
		slog.Warn("native profile apply failed", "profile", profile, "err", nativeErr(err))
	} else {
		a.mu.Lock()
		if a.nativeProfileApply == nil {
			a.nativeProfileApply = map[string]dservice.NativeProfileApply{}
		}
		a.nativeProfileApply[profile] = applied
		a.mu.Unlock()
	}

	// The device wins the user agent like the chromedp session's
	// attach-then-patch order: a non-empty device UA overrides the
	// profile's, an empty one leaves the profile's in place.
	ua := settings.UserAgent
	if device.UserAgent != "" {
		ua = device.UserAgent
	}
	if _, err := nb.Identity(ctx, convID, tabID, dservice.NativeIdentity{
		UserAgent: ua, Locale: settings.Locale, Timezone: settings.Timezone,
	}); err != nil {
		slog.Warn("native profile identity failed", "profile", profile, "err", nativeErr(err))
	}

	// A fresh tab starts on the responsive default; a room that set a
	// device passes it down like chromedp's new tabs inheriting the
	// session's. The default device needs no call — it is what open
	// already gives the tab.
	if device != nativeDefaultDevice {
		if _, err := nb.Device(ctx, convID, tabID, dservice.NativeDevice{
			Width: device.Width, Height: device.Height, DPR: device.DPR,
			Mobile: device.Mobile, Touch: device.Touch, UserAgent: device.UserAgent,
			Responsive: device.Preset == "responsive",
		}); err != nil {
			slog.Warn("native profile device failed", "profile", profile, "err", nativeErr(err))
		}
	}

	rules, err := dservice.CompileRouteHeaderRules(settings.Headers)
	if err != nil {
		slog.Warn("native profile header rules could not compile", "profile", profile, "err", err)
		rules = nil
	}
	a.mu.Lock()
	r = a.nativeRoomLocked(convID)
	r.profileRules = rules
	a.mu.Unlock()
}

// nativeNav is the room's navigation drain loop — the loaded events'
// source for profile history. It mirrors nativeLogin's lifecycle: armed
// with the room's first tab, cancelled with the room's other native
// state.
type nativeNav struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// cancelNativeNavLocked stops the room's drain loop; callers hold a.mu.
func cancelNativeNavLocked(r *nativeRoom) {
	if r == nil || r.nav == nil {
		return
	}
	r.nav.cancel()
	r.nav = nil
}

// nativeArmNav starts the room's drain loop once — called from
// nativeArmTab with the login loop.
func (a *App) nativeArmNav(convID string, nb dservice.NativeBrowser) {
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	// No history sink, no drain — the loop exists only to feed
	// recordVisit.
	if r.nav != nil || a.history == nil {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &nativeNav{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	r.nav = n
	a.mu.Unlock()
	go a.nativeNavLoop(convID, nb, n)
}

// nativeNavLoop drains every live tab's navigation ring on the tick.
func (a *App) nativeNavLoop(convID string, nb dservice.NativeBrowser, n *nativeNav) {
	defer close(n.done)
	tick := a.navTick
	if tick <= 0 {
		tick = nativeLoginPoll
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-ticker.C:
			a.nativeNavSweep(n.ctx, convID, nb)
		}
	}
}

// nativeNavSweep is one drain pass over the room's tabs: each tab's
// ring continues from its own cursor, and every loaded event records
// the page into the tab's profile history — the same http/https rule
// recordVisit already applies to chromedp's OnLoad.
func (a *App) nativeNavSweep(ctx context.Context, convID string, nb dservice.NativeBrowser) {
	tabs, err := nb.List(ctx, convID)
	if err != nil {
		return
	}
	for _, tab := range tabs {
		a.mu.Lock()
		r := a.nativeRoomLocked(convID)
		if r.navDrained == nil {
			r.navDrained = map[string]int64{}
		}
		after := r.navDrained[tab.ID]
		profile := nativeTabProfile(r, tab.ID)
		a.mu.Unlock()
		d, err := nb.NavDrain(ctx, convID, tab.ID, after, 500)
		if err != nil {
			if errors.Is(err, dservice.ErrTabNotFound) {
				a.forgetNativeTab(convID, tab.ID)
			}
			continue
		}
		a.mu.Lock()
		r = a.nativeRoomLocked(convID)
		r.navDrained[tab.ID] = d.Last
		a.mu.Unlock()
		for _, ev := range d.Events {
			if ev.Kind != "loaded" {
				continue
			}
			a.recordVisit(dservice.BrowserLoaded{
				ConversationID: convID, Profile: profile, URL: ev.URL, Title: ev.Title,
			})
		}
	}
}

// nativeSwitchProfile is the lease-live Profile: chromedp's
// SwitchProfile carries the old tab's URL and device into the new
// profile and publishReplace closes the thread's other tabs — the
// native mirror sweeps every tab of the room and reopens one at the
// carried URL in the target profile. A room with no carryable URL only
// records the profile; the next open lands there.
func (a *App) nativeSwitchProfile(ctx context.Context, convID, profile string, nb dservice.NativeBrowser) (Result, error) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		profile = nativeDefaultProfile
	}
	// The stored profile rule is authoritative under a lease too — the
	// bridge's own check is broader, but a name chromedp would refuse
	// must fail here with the same text.
	if !valueobject.ValidBrowserProfileName(profile) {
		return Result{}, apperror.New(http.StatusBadRequest,
			"a profile name is 1-32 lowercase letters, digits, - or _", nil)
	}
	tabs, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	roomProfile := nativeRoomProfile(r)
	a.mu.Unlock()
	if roomProfile == profile {
		return Result{Page: cur.Page, Text: "profile: " + profile}, nil
	}
	for _, t := range tabs {
		_ = nb.Close(ctx, convID, t.ID)
		a.forgetNativeTab(convID, t.ID)
	}
	target := ""
	if cur.ID != "" {
		if u, err := nativeTarget(cur.Page.URL); err == nil {
			target = u
		}
	}
	if target == "" {
		// chromedp still opens a blank tab; the bridge's open needs an
		// http(s) address, so the profile is only recorded.
		a.mu.Lock()
		r = a.nativeRoomLocked(convID)
		r.profile = profile
		a.mu.Unlock()
		return Result{Page: cur.Page, Text: "profile: " + profile}, nil
	}
	tab, err := nb.Open(ctx, convID, target, profile)
	if err != nil {
		return Result{}, a.nativeDo(convID, "", err)
	}
	a.noteNativeTab(convID, tab)
	a.nativeApplyProfile(ctx, convID, tab.ID, profile, nb)
	if err := a.nativeArmTab(ctx, convID, tab.ID, nb); err != nil {
		return Result{}, err
	}
	return Result{Page: tab.Page, Text: "profile: " + profile}, nil
}

// nativeProfileTabs lists the (room, tab) pairs running in profile —
// restart and delete sweep them.
func (a *App) nativeProfileTabs(profile string) [][2]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out [][2]string
	for convID, r := range a.nativeRooms {
		for _, t := range r.tabs {
			if nativeTabProfile(r, t.ID) == profile {
				out = append(out, [2]string{convID, t.ID})
			}
		}
	}
	return out
}

// nativeRestartProfile closes every native tab of the profile across
// rooms — chromedp's RestartProfile stops the profile's browser; a
// partition has no process, so closing its tabs is the whole act. The
// next open applies the settings again.
func (a *App) nativeRestartProfile(name string, nb dservice.NativeBrowser) {
	ctx, cancel := context.WithTimeout(context.Background(), nativeCloseWait)
	defer cancel()
	for _, t := range a.nativeProfileTabs(name) {
		_ = nb.Close(ctx, t[0], t[1])
		a.forgetNativeTab(t[0], t[1])
	}
}

// nativeDeleteProfile closes the profile's tabs and clears its
// partition storage ahead of the folder removal the chromedp path
// performs. The bridge's clear is profile-scoped — clearing the shared
// partition once is enough, open tab or not — so it runs after the tabs
// are gone and needs no tab of its own.
func (a *App) nativeDeleteProfile(ctx context.Context, name string, nb dservice.NativeBrowser) {
	targets := a.nativeProfileTabs(name)
	clearCtx, cancel := context.WithTimeout(ctx, nativeCloseWait)
	defer cancel()
	for _, t := range targets {
		_ = nb.Close(clearCtx, t[0], t[1])
		a.forgetNativeTab(t[0], t[1])
	}
	if err := nb.ProfileClear(clearCtx, name); err != nil {
		slog.Warn("native profile clear failed", "profile", name, "err", nativeErr(err))
	}
}
