package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
)

// tabServer serves a page that opens a popup by a button and by a target=_blank
// link, the popup itself (it can close its window), and an echo of the request
// headers the tests check.
func tabServer(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/popup", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Popup</title><button onclick="window.close()">Close</button>`))
	})
	mux.HandleFunc("/other", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Other</title><p>other page</p>`))
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"xAgent": r.Header.Get("X-Agent")})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Home</title>
<button onclick="window.open('/popup')">Open</button>
<a href="/popup" target="_blank">Blank</a>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// newTabManager is a manager with a profile store, on a real Chrome.
func newTabManager(t *testing.T) *Manager {
	t.Helper()
	integrationExec(t)
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	t.Cleanup(m.Shutdown)
	return m
}

// clickRole clicks the element a snapshot names by its role and name.
func clickRole(t *testing.T, ctx context.Context, s dservice.BrowserSession, pattern string) {
	t.Helper()
	tree, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(pattern + `.*\[ref=(e\d+)\]`).FindStringSubmatch(tree)
	if m == nil {
		t.Fatalf("no %s in snapshot:\n%s", pattern, tree)
	}
	x, y, err := s.Point(ctx, m[1])
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Click(ctx, x, y, "", 1); err != nil {
		t.Fatal(err)
	}
}

// waitUntil polls cond for up to d.
func waitUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", d, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// activeID is the thread's active tab id, "" when none runs.
func activeID(m *Manager, conv string) string {
	s, ok := m.Session(conv)
	if !ok {
		return ""
	}
	return s.(*Session).tabID
}

func tabCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// TestTabLifecycle: ids count up, the active tab follows selection, closing the
// active tab activates the most recently active one, and closing the last ends
// the thread's browser.
func TestTabLifecycle(t *testing.T) {
	m := newTabManager(t)
	srv := tabServer(t)
	ctx := tabCtx(t)

	s1, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	s2, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{URL: srv.URL + "/other", Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	s3, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Tabs("c1"); len(got) != 3 || got[0].ID != "t1" || got[2].ID != "t3" || !got[2].Active || got[0].Active {
		t.Fatalf("tabs after two NewTab = %+v", got)
	}
	if cur, _ := m.Session("c1"); cur != s3 {
		t.Fatal("the new tab must be active")
	}
	if got := s2.(*Session).Page().URL; got != srv.URL+"/other" {
		t.Fatalf("NewTab url loaded %q", got)
	}

	if _, err := m.SelectTab("c1", "t1"); err != nil {
		t.Fatal(err)
	}
	if cur, _ := m.Session("c1"); cur != s1 {
		t.Fatal("SelectTab must make the tab active")
	}
	if _, err := m.SelectTab("c1", "t9"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("select of an unknown tab: %v", err)
	}
	// t1 was activated last, so closing it activates t3 (activated before it).
	if err := m.CloseTab("c1", "t1"); err != nil {
		t.Fatal(err)
	}
	if got := activeID(m, "c1"); got != "t3" {
		t.Fatalf("after closing the active t1, active = %s, want t3 (the most recently active)", got)
	}
	if err := m.CloseTab("c1", "t3"); err != nil {
		t.Fatal(err)
	}
	if got := activeID(m, "c1"); got != "t2" {
		t.Fatalf("after closing t3, active = %s, want t2", got)
	}
	if err := m.CloseTab("c1", "t2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Session("c1"); ok || m.Tabs("c1") != nil {
		t.Fatal("closing the last tab must end the thread's browser")
	}
	select {
	case <-s1.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("a closed tab did not end")
	}
}

// A viewer shows a tab opened with an address at once, though Chrome never
// answers the screenshot taken while that tab leaves its blank page.
func TestViewerFollowsATabOpenedWithAnAddress(t *testing.T) {
	m := newTabManager(t)
	srv := tabServer(t)
	ctx := tabCtx(t)
	s1, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	watchCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	first := s1.Watch(watchCtx)
	opened := make(chan error, 1)
	go func() {
		_, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{URL: srv.URL + "/other", Wait: true})
		opened <- err
	}()
	// The first tab's stream ends as the new tab becomes active, before that
	// tab has left its blank page: the viewer moves on to it right then.
	for range first {
	}
	s2, _ := m.Session("c1")
	awaitBrowserState(t, s2.Watch(watchCtx), func(st *dservice.BrowserState) bool {
		return st.Page.URL == srv.URL+"/other" && len(st.Tabs) == 2
	}, "the new tab's page")
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
}

// TestTabCap: a thread holds at most maxTabsPerThread tabs; the one past it is
// refused with 409.
func TestTabCap(t *testing.T) {
	m := newTabManager(t)
	ctx := tabCtx(t)
	if _, err := m.Open(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < maxTabsPerThread; i++ {
		if _, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{}); err != nil {
			t.Fatalf("tab %d: %v", i+1, err)
		}
	}
	if got := len(m.Tabs("c1")); got != maxTabsPerThread {
		t.Fatalf("tabs = %d, want %d", got, maxTabsPerThread)
	}
	if _, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("tab past the cap: err = %v, want 409", err)
	}
}

// TestPopupBecomesTab: a window the page opens is a tab that becomes active. It
// carries the opener's routes, and it leaves the thread when it closes itself.
func TestPopupBecomesTab(t *testing.T) {
	m := newTabManager(t)
	srv := tabServer(t)
	ctx := tabCtx(t)
	s1, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.AddRoute(dservice.BrowserRouteRule{Pattern: srv.URL + "/**", Action: "continue",
		HeaderOps: []valueobject.BrowserHeaderOp{{Op: "set", Name: "X-Agent", Value: "1"}}}); err != nil {
		t.Fatal(err)
	}
	clickRole(t, ctx, s1, `button "Open"`)

	waitUntil(t, 10*time.Second, "the popup tab", func() bool {
		tabs := m.Tabs("c1")
		return len(tabs) == 2 && tabs[1].Active && strings.HasSuffix(tabs[1].URL, "/popup")
	})
	pop, _ := m.Session("c1")
	popup := pop.(*Session)
	if popup.tabID != "t2" {
		t.Fatalf("popup tab id = %s, want t2", popup.tabID)
	}
	if len(popup.Routes()) != 1 {
		t.Fatalf("popup routes = %d, want the opener's 1", len(popup.Routes()))
	}
	raw, err := popup.Eval(ctx, "fetch('/echo').then(r => r.json())")
	if err != nil {
		t.Fatal(err)
	}
	var echoed map[string]string
	if err := json.Unmarshal(raw, &echoed); err != nil || echoed["xAgent"] != "1" {
		t.Fatalf("popup request headers = %s (%v), want X-Agent 1 from the route", raw, err)
	}

	// The popup closes its own window: the thread is back to t1, active.
	_, _ = popup.Eval(ctx, "setTimeout(() => window.close(), 0)")
	waitUntil(t, 10*time.Second, "the popup to leave", func() bool {
		return len(m.Tabs("c1")) == 1 && activeID(m, "c1") == "t1"
	})
}

// TestTargetBlankBecomesTab: a link that opens a new window makes a new active tab.
func TestTargetBlankBecomesTab(t *testing.T) {
	m := newTabManager(t)
	srv := tabServer(t)
	ctx := tabCtx(t)
	s1, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	clickRole(t, ctx, s1, `link "Blank"`)
	waitUntil(t, 10*time.Second, "the target=_blank tab", func() bool {
		tabs := m.Tabs("c1")
		return len(tabs) == 2 && tabs[1].Active && strings.HasSuffix(tabs[1].URL, "/popup")
	})
}

// TestTabStateFollowsTitles: the active tab's state lists every tab with the
// active flag, and a title change on a background tab shows up there.
func TestTabStateFollowsTitles(t *testing.T) {
	m := newTabManager(t)
	srv := tabServer(t)
	ctx := tabCtx(t)
	s1, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	s2, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{URL: srv.URL + "/other", Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	st := s2.State()
	if len(st.Tabs) != 2 || st.Tabs[0].ID != "t1" || st.Tabs[0].Active || st.Tabs[1].ID != "t2" || !st.Tabs[1].Active {
		t.Fatalf("active tab's tabs = %+v", st.Tabs)
	}
	if st1 := s1.State(); len(st1.Tabs) != 0 {
		t.Fatalf("a background tab must not carry the list: %+v", st1.Tabs)
	}
	if _, err := s1.Eval(ctx, "document.title = 'Renamed'"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "the background title in the active state", func() bool {
		for _, tab := range s2.State().Tabs {
			if tab.ID == "t1" && tab.Title == "Renamed" {
				return true
			}
		}
		return false
	})
}

// TestSwitchProfileTakesTheNewIdentity: a tab that switches profile presents the
// new profile's identity, not the old profile's, and keeps the routes.
func TestSwitchProfileTakesTheNewIdentity(t *testing.T) {
	integrationExec(t)
	srv := tabServer(t)
	dir := t.TempDir()
	repo := repobrowserprofile.New(dir)
	if err := repo.Put("work", valueobject.BrowserProfileSettings{UserAgent: "NusaSwitch/1.0", Locale: "id-ID"}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{ProfileDir: dir, Settings: repo})
	t.Cleanup(m.Shutdown)
	ctx := tabCtx(t)
	s1, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.AddRoute(dservice.BrowserRouteRule{Pattern: srv.URL + "/**", Action: "continue",
		HeaderOps: []valueobject.BrowserHeaderOp{{Op: "set", Name: "X-Agent", Value: "1"}}}); err != nil {
		t.Fatal(err)
	}
	moved, err := m.SwitchProfile(ctx, "c1", "work")
	if err != nil {
		t.Fatal(err)
	}
	if err := moved.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/echo", Wait: true}); err != nil {
		t.Fatal(err)
	}
	raw, err := moved.Eval(ctx, `JSON.stringify({ua: navigator.userAgent, lang: navigator.language})`)
	if err != nil {
		t.Fatal(err)
	}
	var id struct{ UA, Lang string }
	if err := json.Unmarshal([]byte(unquote(t, raw)), &id); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	if id.UA != "NusaSwitch/1.0" || id.Lang != "id-ID" {
		t.Fatalf("after the switch: ua %q, lang %q; want the work profile's identity", id.UA, id.Lang)
	}
	if len(moved.Routes()) != 1 {
		t.Fatalf("the switched tab routes = %d, want the old tab's 1", len(moved.Routes()))
	}
}

// unquote returns the JSON string an Eval of a string expression produced.
func unquote(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("not a string result: %s", raw)
	}
	return s
}

// TestSwitchProfileKeepsOneTab: a profile switch closes every tab of the thread
// and opens one in the new profile, at the active tab's address.
func TestSwitchProfileKeepsOneTab(t *testing.T) {
	m := newTabManager(t)
	srv := tabServer(t)
	ctx := tabCtx(t)
	if _, err := m.Open(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{}); err != nil {
		t.Fatal(err)
	}
	active, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{URL: srv.URL + "/other", Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := m.SwitchProfile(ctx, "c1", "work")
	if err != nil {
		t.Fatal(err)
	}
	tabs := m.Tabs("c1")
	if len(tabs) != 1 || moved.Profile() != "work" || tabs[0].URL != srv.URL+"/other" || !tabs[0].Active {
		t.Fatalf("after the switch: tabs = %+v, profile %s", tabs, moved.Profile())
	}
	select {
	case <-active.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the switched-away tab did not end")
	}
}

// TestPopupInProfileWithHeaderRules: a popup of a profile that has header rules,
// including a response rule, becomes a tab (the opener's identity attaches to it).
func TestPopupInProfileWithHeaderRules(t *testing.T) {
	integrationExec(t)
	srv := tabServer(t)
	dir := t.TempDir()
	repo := repobrowserprofile.New(dir)
	if err := repo.Put("work", valueobject.BrowserProfileSettings{UserAgent: "NusaPopup/1.0", Locale: "id-ID", Timezone: "Asia/Jakarta", Headers: []valueobject.BrowserHeaderRule{
		{BrowserHeaderOp: headerOp("set", "X-Nusa", "one", false)},
		{BrowserHeaderOp: headerOp("set", "X-Resp", "yes", true)},
	}}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{ProfileDir: dir, Settings: repo})
	t.Cleanup(m.Shutdown)
	ctx := tabCtx(t)
	s1, err := m.SwitchProfile(ctx, "c1", "work")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	clickRole(t, ctx, s1, `button "Open"`)
	waitUntil(t, 15*time.Second, "the popup tab", func() bool {
		tabs := m.Tabs("c1")
		return len(tabs) == 2 && tabs[1].Active && strings.HasSuffix(tabs[1].URL, "/popup")
	})
}

// TestTabsShareALocaleProfile: a second tab in a profile with a locale and a time
// zone opens, and presents the same language and time zone as the first.
func TestTabsShareALocaleProfile(t *testing.T) {
	integrationExec(t)
	srv := tabServer(t)
	dir := t.TempDir()
	repo := repobrowserprofile.New(dir)
	if err := repo.Put("work", valueobject.BrowserProfileSettings{Locale: "id-ID", Timezone: "Asia/Jakarta"}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{ProfileDir: dir, Settings: repo})
	t.Cleanup(m.Shutdown)
	ctx := tabCtx(t)
	s1, err := m.SwitchProfile(ctx, "c1", "work")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	s2, err := m.NewTab(ctx, "c1", dservice.BrowserLoad{URL: srv.URL + "/other", Wait: true})
	if err != nil {
		t.Fatalf("a second tab in a locale profile: %v", err)
	}
	raw, err := s2.Eval(ctx, `JSON.stringify({lang: navigator.language, tz: Intl.DateTimeFormat().resolvedOptions().timeZone})`)
	if err != nil {
		t.Fatal(err)
	}
	var id struct{ Lang, TZ string }
	if err := json.Unmarshal([]byte(unquote(t, raw)), &id); err != nil || id.Lang != "id-ID" || id.TZ != "Asia/Jakarta" {
		t.Fatalf("second tab identity = %s (%v), want id-ID and Asia/Jakarta", raw, err)
	}
}

// A tab number is never handed out twice in one process: the counter
// lives on the manager, so closing the last tab cannot let the next
// open reuse an id an ended capability could answer for.
func TestTabIDsNeverReused(t *testing.T) {
	m := &Manager{sessions: map[string]*tabSet{}, tabSeq: map[string]int{}}
	mk := func() *Session {
		ctx, cancel := context.WithCancel(context.Background())
		return &Session{
			ctx: ctx, cancel: cancel,
			page:       dservice.BrowserPage{URL: "about:blank"},
			detach:     make(chan struct{}),
			promptWake: make(chan struct{}),
			watchers:   map[chan dservice.BrowserFrame]struct{}{},
			shotTurn:   make(chan struct{}, 1),
		}
	}

	s1, err := m.publishTab("c1", mk(), publishOpen, true)
	if err != nil {
		t.Fatal(err)
	}
	if s1.tabID != "t1" {
		t.Fatalf("first tab id = %s, want t1", s1.tabID)
	}
	s1.close()
	m.dropTab("c1", s1)

	s2, err := m.publishTab("c1", mk(), publishOpen, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.close()
	if s2.tabID == s1.tabID {
		t.Fatalf("tab id %s was reused after the last tab closed", s2.tabID)
	}
	if s2.tabID != "t2" {
		t.Fatalf("second tab id = %s, want t2", s2.tabID)
	}
}
