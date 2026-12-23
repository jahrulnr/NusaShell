package appbrowser

import (
	"context"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Tabs lists the thread's tabs in open order; nil when no browser runs.
func (a *App) Tabs(ctx context.Context, convID string) ([]dservice.BrowserTab, error) {
	if nb, ok := a.nativeLive(); ok {
		tabs, cur, err := a.nativeTabs(ctx, convID, nb)
		if err != nil {
			return nil, err
		}
		out := make([]dservice.BrowserTab, 0, len(tabs))
		for _, t := range tabs {
			out = append(out, dservice.BrowserTab{
				ID: t.ID, URL: t.Page.Address(), Title: t.Page.Title, Active: t.ID == cur.ID, Icon: t.Icon,
			})
		}
		return out, nil
	}
	return a.browser.Tabs(convID), nil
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
// routes, and scripts. It becomes active, and loads raw when given.
func (a *App) NewTab(ctx context.Context, convID, raw string) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		target, err := nativeTarget(raw)
		if err != nil {
			return Result{}, err
		}
		a.mu.Lock()
		profile := nativeRoomProfile(a.nativeRoomLocked(convID))
		a.mu.Unlock()
		tab, err := nb.Open(ctx, convID, target, profile)
		if err != nil {
			return Result{}, a.nativeDo(convID, "", err)
		}
		a.noteNativeTab(convID, tab)
		a.nativeApplyProfile(ctx, convID, tab.ID, profile, nb)
		if err := a.nativeArmTab(ctx, convID, tab.ID, nb); err != nil {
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
	s, err := a.browser.NewTab(ctx, convID, target)
	if err != nil {
		return Result{}, err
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
		a.noteNativeTab(convID, t)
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
