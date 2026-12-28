package appbrowser

import (
	"context"
	"errors"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

var failedPage = dservice.BrowserPage{
	URL:   "chrome-error://chromewebdata/",
	Error: &dservice.BrowserLoadError{URL: "https://down.test/x", Code: "ERR_NAME_NOT_RESOLVED"},
}

// failedLoad fails the test unless err is what an agent gets for a page
// that did not load: 502, naming Chromium's code.
func failedLoad(t *testing.T, what string, err error) {
	t.Helper()
	var ae *apperror.AppError
	if !errors.As(err, &ae) || ae.StatusCode() != 502 || err.Error() != "navigation failed: ERR_NAME_NOT_RESOLVED" {
		t.Errorf("%s = %v, want a 502 naming the code", what, err)
	}
}

// failedSession is a chromedp session every load of which ends on the
// error page.
type failedSession struct{ authSession }

func (s *failedSession) Reload(context.Context, dservice.BrowserReload) error { return nil }
func (s *failedSession) History(context.Context, int) error                   { return nil }

type failedBrowser struct {
	authBrowser
	session *failedSession
}

func (b *failedBrowser) Open(context.Context, string) (dservice.BrowserSession, error) {
	return b.session, nil
}
func (b *failedBrowser) Session(string) (dservice.BrowserSession, bool) { return b.session, true }
func (b *failedBrowser) NewTab(context.Context, string, dservice.BrowserLoad) (dservice.BrowserSession, error) {
	return b.session, nil
}

// A page that failed to load is an error for the agent's calls and state
// for the owner's, on both engines.
func TestLoadFailureIsTheAgentsErrorAndTheOwnersState(t *testing.T) {
	ctx := context.Background()
	native, conn, _, _ := nativeFixture(t)
	nb := conn.live(t)
	if err := native.Start(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.mu.Lock()
	nb.failed = failedPage.Error
	nb.mu.Unlock()
	session := &failedSession{authSession{state: dservice.BrowserState{Page: failedPage}}}
	chrome := New(&failedBrowser{session: session}, nil, newLoginRepoFake(), nil)
	for name, app := range map[string]*App{"chromedp": chrome, "native": native} {
		if err := app.Start(ctx, "c1", "https://down.test/x"); err != nil {
			t.Errorf("%s: the owner's Start = %v", name, err)
		}
		if err := app.Reload(ctx, "c1", false); err != nil {
			t.Errorf("%s: the owner's Reload = %v", name, err)
		}
		_, err := app.Navigate(ctx, "c1", "https://down.test/x")
		failedLoad(t, name+": Navigate", err)
		_, err = app.ReloadPage(ctx, "c1", false)
		failedLoad(t, name+": ReloadPage", err)
		for what, load := range map[string]func() (Result, error){
			"History": func() (Result, error) { return app.History(ctx, "c1", -1) },
			"NewTab":  func() (Result, error) { return app.NewTab(ctx, "c1", "https://down.test/x") },
		} {
			res, err := load()
			if err != nil || res.Page.Error == nil {
				t.Errorf("%s: the owner's %s = %+v, %v", name, what, res.Page, err)
			}
			_, err = Reached(res, err)
			failedLoad(t, name+": the agent's "+what, err)
		}
	}
	tabs, err := native.Tabs(ctx, "c1")
	if err != nil || len(tabs) != 2 || tabs[0].URL != "https://down.test/x" {
		t.Errorf("tabs = %+v, %v; want the failed address listed", tabs, err)
	}
}

// iconBrowser is a chromedp browser whose tab t1 shows icon.
type iconBrowser struct {
	authBrowser
	icon dservice.BrowserIcon
}

func (b *iconBrowser) TabIcon(_, id string) (dservice.BrowserIcon, bool) { return b.icon, id == "t1" }

// An icon's address answers that icon or nothing, on both engines, so a
// viewer may keep the image for good.
func TestTabIconAnswersOnlyTheIconNamed(t *testing.T) {
	ctx := context.Background()
	icon, _ := dservice.NewBrowserIcon([]byte("<svg/>"))
	native, conn, _, _ := nativeFixture(t)
	nb := conn.live(t)
	nb.mu.Lock()
	nb.icon = icon
	nb.mu.Unlock()
	if err := native.Start(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	for name, app := range map[string]*App{"chromedp": New(&iconBrowser{icon: icon}, nil, nil, nil), "native": native} {
		if got, err := app.TabIcon(ctx, "c1", "t1", icon.ID); err != nil || got.ID != icon.ID {
			t.Errorf("%s: TabIcon = %+v, %v", name, got, err)
		}
		_, err := app.TabIcon(ctx, "c1", "t1", "another")
		if apperror.As(err).StatusCode() != 404 {
			t.Errorf("%s: another icon = %v, want 404", name, err)
		}
	}
}
