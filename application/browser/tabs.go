package appbrowser

import (
	"context"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Tabs lists the thread's tabs in open order; nil when no browser runs.
func (a *App) Tabs(convID string) []dservice.BrowserTab { return a.browser.Tabs(convID) }

// NewTab opens a tab in the thread's profile, carrying the active tab's device,
// routes, and scripts. It becomes active, and loads raw when given. A live
// recording stays on the tab it started on.
func (a *App) NewTab(ctx context.Context, convID, raw string) (Result, error) {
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

// SelectTab makes a tab active and reports its page. A live recording stays on
// the tab it started on: switching tabs does not move it.
func (a *App) SelectTab(ctx context.Context, convID, id string) (Result, error) {
	s, err := a.browser.SelectTab(convID, id)
	if err != nil {
		return Result{}, err
	}
	return withShot(ctx, s)
}

// CloseTab closes one tab. Closing the tab a recording runs on ends that
// recording's events: stop the recording before closing its tab.
func (a *App) CloseTab(convID, id string) error { return a.browser.CloseTab(convID, id) }
