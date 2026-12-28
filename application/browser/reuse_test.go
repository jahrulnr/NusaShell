package appbrowser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
	servicebrowser "github.com/jahrulnr/nusashell/infrastructure/service/browser"
)

// reuseFixture is a real chromedp Manager on a test server: /old
// redirects to /new, /repo pushStates to /repo/issues, and /other is a
// plain page.
func reuseFixture(t *testing.T) (*App, *servicebrowser.Manager, *httptest.Server, context.Context) {
	t.Helper()
	dir := t.TempDir()
	m := servicebrowser.New(servicebrowser.Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	t.Cleanup(m.Shutdown)
	page := func(title, body string) string {
		return `<title>` + title + `</title><p>` + body + `</p>`
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/new", http.StatusFound)
	})
	mux.HandleFunc("/new", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page("New", "new")))
	})
	mux.HandleFunc("/repo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Repo</title><p>repo</p><script>history.pushState({}, '', '/repo/issues')</script>`))
	})
	mux.HandleFunc("/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page("Issues", "issues")))
	})
	mux.HandleFunc("/other", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page("Other", "other")))
	})
	mux.HandleFunc("/same", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page("Same", "same")))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	app := New(m, nil, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	return app, m, srv, ctx
}

// awaitPage polls the status until match holds on the active page.
func awaitPage(t *testing.T, app *App, convID string, match func(dservice.BrowserPage) bool, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, ok, err := app.Status(context.Background(), convID)
		if err == nil && ok && match(st.Page) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s within 10s (last page %+v)", what, st.Page)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// activeURL is the URL of the thread's active tab.
func activeURL(t *testing.T, app *App, convID string) string {
	t.Helper()
	tabs, err := app.Tabs(context.Background(), convID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tab := range tabs {
		if tab.Active {
			return tab.URL
		}
	}
	return ""
}

// Case b: a tab redirected from /old to /new holds both addresses — a link
// to either activates it instead of opening a tab.
func TestOpenTabReuseFindsRedirectedTab(t *testing.T) {
	app, _, srv, ctx := reuseFixture(t)

	opened, err := app.OpenTab(ctx, "c1", srv.URL+"/old", false)
	if err != nil || !opened {
		t.Fatalf("OpenTab /old = %v, %v", opened, err)
	}
	awaitPage(t, app, "c1", func(p dservice.BrowserPage) bool {
		return p.RequestedURL == srv.URL+"/old" && p.URL == srv.URL+"/new"
	}, "redirected page naming /old")

	for _, address := range []string{"/old", "/new"} {
		opened, err = app.OpenTab(ctx, "c1", srv.URL+address, true)
		if err != nil || opened {
			t.Fatalf("reuse %s = opened %v, err %v; want the held tab activated", address, opened, err)
		}
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil || len(tabs) != 1 {
		t.Fatalf("tabs after reuse = %+v, %v; want the one tab", tabs, err)
	}
}

// Case c: once the tab follows a link to /other, /old opens a new tab and
// /other finds it again.
func TestOpenTabReuseDropsTheAddressThePageMovedOnFrom(t *testing.T) {
	app, _, srv, ctx := reuseFixture(t)

	if _, err := app.OpenTab(ctx, "c1", srv.URL+"/old", false); err != nil {
		t.Fatal(err)
	}
	awaitPage(t, app, "c1", func(p dservice.BrowserPage) bool { return p.URL == srv.URL+"/new" }, "the redirect to land")
	if _, err := app.Navigate(ctx, "c1", srv.URL+"/other"); err != nil {
		t.Fatal(err)
	}
	awaitPage(t, app, "c1", func(p dservice.BrowserPage) bool {
		return p.URL == srv.URL+"/other" && p.RequestedURL == srv.URL+"/other"
	}, "the page to move to /other")

	opened, err := app.OpenTab(ctx, "c1", srv.URL+"/old", true)
	if err != nil || !opened {
		t.Fatalf("reuse /old after the move = opened %v, err %v; want a new tab", opened, err)
	}
	opened, err = app.OpenTab(ctx, "c1", srv.URL+"/other", true)
	if err != nil || opened {
		t.Fatalf("reuse /other = opened %v, err %v; want the moved tab activated", opened, err)
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil || len(tabs) != 2 {
		t.Fatalf("tabs = %+v, %v; want two", tabs, err)
	}
	if got := activeURL(t, app, "c1"); got != srv.URL+"/other" {
		t.Fatalf("active tab = %s, want /other", got)
	}
}

// Case d: a pushState move away from the asked-for page leaves the tab
// findable only by where it is — /repo opens a new tab, /repo/issues
// finds it.
func TestOpenTabReuseMissesAPushStateMove(t *testing.T) {
	app, _, srv, ctx := reuseFixture(t)

	if _, err := app.OpenTab(ctx, "c1", srv.URL+"/repo", false); err != nil {
		t.Fatal(err)
	}
	awaitPage(t, app, "c1", func(p dservice.BrowserPage) bool {
		return p.URL == srv.URL+"/repo/issues" && p.RequestedURL == ""
	}, "the pushState move to settle")

	opened, err := app.OpenTab(ctx, "c1", srv.URL+"/repo", true)
	if err != nil || !opened {
		t.Fatalf("reuse /repo = opened %v, err %v; want a new tab", opened, err)
	}
	opened, err = app.OpenTab(ctx, "c1", srv.URL+"/repo/issues", true)
	if err != nil || opened {
		t.Fatalf("reuse /repo/issues = opened %v, err %v; want the held tab activated", opened, err)
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil || len(tabs) != 2 {
		t.Fatalf("tabs = %+v, %v; want two", tabs, err)
	}
}

// Case f: two tabs on one address — the last of them becomes active,
// unless one of them already is.
func TestOpenTabReusePicksTheLastHolder(t *testing.T) {
	app, _, srv, ctx := reuseFixture(t)

	if _, err := app.OpenTab(ctx, "c1", srv.URL+"/same", false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NewTab(ctx, "c1", srv.URL+"/same"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.OpenTab(ctx, "c1", srv.URL+"/other", false); err != nil {
		t.Fatal(err)
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil || len(tabs) != 3 {
		t.Fatalf("tabs = %+v, %v; want three", tabs, err)
	}

	opened, err := app.OpenTab(ctx, "c1", srv.URL+"/same", true)
	if err != nil || opened {
		t.Fatalf("reuse /same = opened %v, err %v", opened, err)
	}
	// The last of the two /same tabs — t2 — is active now.
	if got := activeURL(t, app, "c1"); got != srv.URL+"/same" {
		t.Fatalf("active = %s, want /same", got)
	}
	tabs, _ = app.Tabs(ctx, "c1")
	var activeID string
	for _, tab := range tabs {
		if tab.Active {
			activeID = tab.ID
		}
	}
	if activeID != "t2" {
		t.Fatalf("active tab = %s, want t2 (the last holder)", activeID)
	}

	// With one of the two already active it stays: select t1, reuse, t1.
	if _, err := app.SelectTab(ctx, "c1", "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.OpenTab(ctx, "c1", srv.URL+"/same", true); err != nil {
		t.Fatal(err)
	}
	tabs, _ = app.Tabs(ctx, "c1")
	for _, tab := range tabs {
		if tab.Active && tab.ID != "t1" {
			t.Fatalf("active tab = %s, want t1 to stay active", tab.ID)
		}
	}
}

// Case e on a real browser: a tab whose load failed still holds its
// address — the link activates it and asks it to load again, without a
// new tab.
func TestOpenTabReuseReloadsAFailedTab(t *testing.T) {
	app, _, _, ctx := reuseFixture(t)

	// A port nothing listens on: the load fails onto the error page.
	dead := "http://127.0.0.1:1/"
	if _, err := app.OpenTab(ctx, "c1", dead, false); err != nil {
		t.Fatal(err)
	}
	awaitPage(t, app, "c1", func(p dservice.BrowserPage) bool { return p.Error != nil }, "the failed load")

	opened, err := app.OpenTab(ctx, "c1", dead, true)
	if err != nil || opened {
		t.Fatalf("reuse of the failed tab = opened %v, err %v", opened, err)
	}
	if n := len(mustTabs(t, app, ctx)); n != 1 {
		t.Fatalf("tabs = %d, want the one failed tab", n)
	}
}

func mustTabs(t *testing.T, app *App, ctx context.Context) []dservice.BrowserTab {
	t.Helper()
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	return tabs
}

// The native path searches the bridge's tab list in the application
// layer: a held address activates its tab — Show, no Open — and reloads
// it only when its load failed or sits stopped on its blank page.
func TestNativeOpenTabReuse(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	ctx := context.Background()
	nb := conn.live(t)

	if _, err := app.NewTab(ctx, "c1", "https://a.test/new"); err != nil {
		t.Fatal(err)
	}
	setPage := func(patch func(*dservice.BrowserPage)) {
		nb.mu.Lock()
		defer nb.mu.Unlock()
		patch(&nb.tabs["c1"][0].Page)
	}

	// A redirected page holds both addresses; a clean one is not reloaded.
	setPage(func(p *dservice.BrowserPage) { p.RequestedURL = "https://a.test/old" })
	nb.reset()
	opened, err := app.OpenTab(ctx, "c1", "https://a.test/old", true)
	if err != nil || opened {
		t.Fatalf("reuse /old = opened %v, err %v; want the held tab", opened, err)
	}
	if !nb.called("Show") || nb.count("Open") != 0 || nb.count("Reload") != 0 {
		t.Fatalf("clean reuse calls = show:%v open:%d reload:%d", nb.called("Show"), nb.count("Open"), nb.count("Reload"))
	}

	// A page that moved on drops the asked-for address: /old opens a tab.
	setPage(func(p *dservice.BrowserPage) { p.RequestedURL = "https://a.test/other" })
	nb.reset()
	opened, err = app.OpenTab(ctx, "c1", "https://a.test/old", true)
	if err != nil || !opened {
		t.Fatalf("reuse after the move = opened %v, err %v; want a new tab", opened, err)
	}
	if nb.count("Open") != 1 {
		t.Fatalf("Open calls = %d, want the new tab", nb.count("Open"))
	}

	// The reload matrix on the held tab: a failed load and a stopped
	// blank page reload unawaited; a still-loading one does not.
	for _, tc := range []struct {
		name    string
		page    dservice.BrowserPage
		address string
		reloads int
	}{
		{"failed", dservice.BrowserPage{
			URL: "chrome-error://chromewebdata/",
			Error: &dservice.BrowserLoadError{
				URL: "https://a.test/down", Code: "ERR_FAILED",
			},
		}, "https://a.test/down", 1},
		{"stopped blank", dservice.BrowserPage{
			URL: "about:blank", PendingURL: "https://a.test/stall",
		}, "https://a.test/stall", 1},
		{"still loading", dservice.BrowserPage{
			URL: "about:blank", PendingURL: "https://a.test/stall", Loading: true,
		}, "https://a.test/stall", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nb.mu.Lock()
			nb.tabs["c1"] = []dservice.NativeBrowserTab{{
				ID: "tab-9", Page: tc.page,
			}}
			nb.mu.Unlock()
			nb.reset()
			opened, err := app.OpenTab(ctx, "c1", tc.address, true)
			if err != nil || opened {
				t.Fatalf("reuse = opened %v, err %v", opened, err)
			}
			if got := nb.count("Reload"); got != tc.reloads {
				t.Fatalf("Reload calls = %d, want %d", got, tc.reloads)
			}
			for _, call := range nb.callsOf("Reload") {
				if r, ok := call.args.(dservice.BrowserReload); !ok || r.Wait {
					t.Fatalf("reload args = %+v, want Wait off", call.args)
				}
			}
		})
	}
}

// reuseSession is the chromedp-path BrowserSession the reuse tests hand
// out: a fixed page, a recorded reload, and the tab id SelectTab takes.
type reuseSession struct {
	dservice.BrowserSession
	page    dservice.BrowserPage
	tabID   string
	reloads []dservice.BrowserReload
}

func (s *reuseSession) Page() dservice.BrowserPage { return s.page }
func (s *reuseSession) Reload(_ context.Context, r dservice.BrowserReload) error {
	s.reloads = append(s.reloads, r)
	return nil
}

// reuseBrowser is the chromedp-path Browser with a scripted TabHolding
// answer; NewTab is counted to prove reuse never reaches it — the tab
// limit lives inside it, so a held address answers even on a full strip.
type reuseBrowser struct {
	dservice.Browser
	held      *reuseSession
	heldOK    bool
	selected  []string
	newTabLen int
}

func (b *reuseBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}
func (b *reuseBrowser) TabHolding(string, string) (string, bool) {
	if !b.heldOK {
		return "", false
	}
	return b.held.tabID, true
}
func (b *reuseBrowser) SelectTab(_ string, id string) (dservice.BrowserSession, error) {
	b.selected = append(b.selected, id)
	return b.held, nil
}
func (b *reuseBrowser) NewTab(_ context.Context, _ string, _ dservice.BrowserLoad) (dservice.BrowserSession, error) {
	b.newTabLen++
	return &reuseSession{tabID: "t-new"}, nil
}

func TestOpenTabReuseChromedpMatrix(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		page    dservice.BrowserPage
		reloads int
	}{
		{"failed reloads", dservice.BrowserPage{
			URL: "chrome-error://chromewebdata/",
			Error: &dservice.BrowserLoadError{
				URL: "https://a.test/down", Code: "ERR_FAILED",
			},
		}, 1},
		{"stopped blank reloads", dservice.BrowserPage{
			URL: "about:blank", PendingURL: "https://a.test/stall",
		}, 1},
		{"still loading does not", dservice.BrowserPage{
			URL: "about:blank", PendingURL: "https://a.test/stall", Loading: true,
		}, 0},
		{"clean page does not", dservice.BrowserPage{
			URL: "https://a.test/ok",
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held := &reuseSession{page: tc.page, tabID: "t7"}
			b := &reuseBrowser{held: held, heldOK: true}
			app := New(b, nil, nil, nil)

			opened, err := app.OpenTab(ctx, "c1", tc.page.Address(), true)
			if err != nil || opened {
				t.Fatalf("reuse = opened %v, err %v", opened, err)
			}
			if b.newTabLen != 0 {
				t.Fatalf("NewTab called %d times on a reuse", b.newTabLen)
			}
			if len(b.selected) != 1 || b.selected[0] != "t7" {
				t.Fatalf("SelectTab = %v, want t7", b.selected)
			}
			if len(held.reloads) != tc.reloads {
				t.Fatalf("reloads = %+v, want %d", held.reloads, tc.reloads)
			}
			for _, r := range held.reloads {
				if r.Wait {
					t.Fatalf("reload waited: %+v", r)
				}
			}
		})
	}
}

// With nothing holding the address, reuse opens a new tab as before —
// and a blank address never reuses at all.
func TestOpenTabReuseFallsThroughToNewTab(t *testing.T) {
	ctx := context.Background()
	b := &reuseBrowser{}
	app := New(b, nil, nil, nil)

	opened, err := app.OpenTab(ctx, "c1", "https://a.test/x", true)
	if err != nil || !opened || b.newTabLen != 1 {
		t.Fatalf("reuse with no holder = opened %v, newTabs %d, err %v", opened, b.newTabLen, err)
	}
	opened, err = app.OpenTab(ctx, "c1", "", true)
	if err != nil || !opened || b.newTabLen != 2 {
		t.Fatalf("blank reuse = opened %v, newTabs %d, err %v", opened, b.newTabLen, err)
	}
}
