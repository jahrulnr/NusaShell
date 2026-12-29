package appbrowser

import (
	"context"
	"log/slog"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Tabs lists the thread's tabs in open order; nil when no browser runs.
// A document tab's address and title read as the file it shows.
func (a *App) Tabs(ctx context.Context, convID string) ([]dservice.BrowserTab, error) {
	if nb, ok := a.nativeLive(); ok {
		tabs, cur, err := a.nativeTabs(ctx, convID, nb)
		if err != nil {
			return nil, err
		}
		return a.presentTabs(nativeTabList(tabs, cur.ID)), nil
	}
	return a.presentTabs(a.browser.Tabs(convID)), nil
}

// nativeTabList turns the bridge's tab list into BrowserTabs — the one
// builder the status read and the tabs route share, so both answer the
// same entries.
func nativeTabList(tabs []dservice.NativeBrowserTab, currentID string) []dservice.BrowserTab {
	out := make([]dservice.BrowserTab, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, dservice.BrowserTab{
			ID: t.ID, URL: t.Page.Address(), Title: t.Page.Title,
			Active: t.ID == currentID, Loading: t.Page.Loading, Icon: t.Icon,
		})
	}
	return out
}

// TabIcon returns the icon a tab's Icon names; a tab that shows another one by
// now is not found, so an icon's address always answers the same image.
func (a *App) TabIcon(ctx context.Context, convID, tab, icon string) (dservice.BrowserIcon, error) {
	var got dservice.BrowserIcon
	var ok bool
	if nb, live := a.nativeLive(); live {
		var err error
		if got, ok, err = nb.Icon(ctx, convID, tab); err != nil {
			return dservice.BrowserIcon{}, a.nativeDo(convID, "", err)
		}
	} else {
		got, ok = a.browser.TabIcon(convID, tab)
	}
	if !ok || got.ID != icon {
		return dservice.BrowserIcon{}, apperror.NewNotFoundError("browser tab icon", nil)
	}
	return got, nil
}

// NewTab opens a tab in the thread's profile, carrying the active tab's device,
// routes, and scripts. It becomes active, and loads raw when given; blank input
// opens an about:blank tab on the native browser too. The agent's call waits
// for the load.
func (a *App) NewTab(ctx context.Context, convID, raw string) (Result, error) {
	return a.openTab(ctx, convID, raw, true, true)
}

// OpenTab is NewTab for the owner: the load starts and the call returns, so
// a slow page never holds the answer — and no screenshot follows a load
// still in flight. With reuse, a tab already holding raw's address becomes
// active instead of a new tab opening — opened reports which happened.
func (a *App) OpenTab(ctx context.Context, convID, raw string, reuse bool) (bool, error) {
	target := ""
	if strings.TrimSpace(raw) != "" {
		var err error
		if _, native := a.nativeLive(); native {
			target, err = nativeTarget(raw)
		} else {
			target, err = normalizeURL(raw)
		}
		if err != nil {
			return false, err
		}
	}
	if reuse && target != "" && target != "about:blank" {
		reused, err := a.reuseTab(ctx, convID, target)
		if err != nil {
			return false, err
		}
		if reused {
			return false, nil
		}
	}
	if _, err := a.openTab(ctx, convID, raw, false, false); err != nil {
		return false, err
	}
	return true, nil
}

// reuseTab activates the thread's tab already holding target; no new tab
// opens. A tab whose load failed, or sits stopped on its blank page with
// an address still owed, loads it again, unawaited; a tab still loading
// is simply shown.
func (a *App) reuseTab(ctx context.Context, convID, target string) (bool, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.reuseNativeTab(ctx, convID, target, nb)
	}
	id, ok := a.browser.TabHolding(convID, target)
	if !ok {
		return false, nil
	}
	s, err := a.browser.SelectTab(convID, id)
	if err != nil {
		return false, err
	}
	if p := s.Page(); p.Error != nil || (p.PendingURL != "" && !p.Loading) {
		if err := s.Reload(ctx, dservice.BrowserReload{Wait: false}); err != nil {
			slog.Warn("reused browser tab reload failed", "conversation", convID, "err", err)
		}
	}
	return true, nil
}

// reuseNativeTab is reuseTab on the Desktop bridge: the room's tab list is
// searched here, the active tab winning over the last holder in tab
// order, and a reload answers no screenshot — the pane already shows it.
func (a *App) reuseNativeTab(ctx context.Context, convID, target string, nb dservice.NativeBrowser) (bool, error) {
	tabs, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return false, err
	}
	var held *dservice.NativeBrowserTab
	for i := range tabs {
		if !tabs[i].Page.Holds(target) {
			continue
		}
		held = &tabs[i]
		if tabs[i].ID == cur.ID {
			break
		}
	}
	if held == nil {
		return false, nil
	}
	page, err := nb.Show(ctx, convID, held.ID)
	if err != nil {
		return false, a.nativeDo(convID, held.ID, err)
	}
	a.selectNativeTab(convID, dservice.NativeBrowserTab{ID: held.ID, Page: page})
	if held.Page.Error != nil || (held.Page.PendingURL != "" && !held.Page.Loading) {
		if reloaded, err := nb.Reload(ctx, convID, held.ID, dservice.BrowserReload{Wait: false}); err != nil {
			slog.Warn("reused native tab reload failed", "conversation", convID, "tab", held.ID, "err", nativeErr(err))
		} else {
			a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: held.ID, Page: reloaded})
		}
	}
	return true, nil
}

// openTab is the tab open NewTab and OpenTab share: the address check, the
// native open, and the chromedp NewTab, with wait saying whether the load
// is waited on and shot whether a screenshot follows it.
func (a *App) openTab(ctx context.Context, convID, raw string, wait, shot bool) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		target := ""
		var err error
		if strings.TrimSpace(raw) != "" {
			if target, err = nativeTarget(raw); err != nil {
				return Result{}, err
			}
		}
		a.mu.Lock()
		profile := nativeRoomProfile(a.nativeRoomLocked(convID))
		a.mu.Unlock()
		tab, err := a.nativeOpen(ctx, convID, target, profile, wait, nb)
		if err != nil {
			return Result{}, err
		}
		// No image: the Desktop pane already shows the tab, and a
		// screenshot of a view the pane has not placed yet fails.
		return Result{Page: tab.Page}, nil
	}
	target := ""
	if strings.TrimSpace(raw) != "" {
		var err error
		if target, err = normalizeURL(raw); err != nil {
			return Result{}, err
		}
	}
	s, err := a.browser.NewTab(ctx, convID, dservice.BrowserLoad{URL: target, Wait: wait})
	if err != nil {
		return Result{}, err
	}
	if !shot {
		return Result{Page: s.Page()}, nil
	}
	return withShot(ctx, s)
}

// SelectTab makes a tab active and reports its page.
func (a *App) SelectTab(ctx context.Context, convID, id string) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		tab, err := nb.Show(ctx, convID, id)
		if err != nil {
			return Result{}, a.nativeDo(convID, id, err)
		}
		t := dservice.NativeBrowserTab{ID: id, Page: tab}
		a.selectNativeTab(convID, t)
		// No image, same rule as NewTab: the pane shows the tab.
		return Result{Page: t.Page}, nil
	}
	s, err := a.browser.SelectTab(convID, id)
	if err != nil {
		return Result{}, err
	}
	return withShot(ctx, s)
}

// CloseTab closes one tab.
func (a *App) CloseTab(ctx context.Context, convID, id string) error {
	if nb, ok := a.nativeLive(); ok {
		if err := nb.Close(ctx, convID, id); err != nil {
			return a.nativeDo(convID, id, err)
		}
		a.forgetNativeTab(convID, id)
		return nil
	}
	return a.browser.CloseTab(convID, id)
}
