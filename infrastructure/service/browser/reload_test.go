package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
)

// A waited reload reports the page once it loads; hard bypasses the
// cache so a changed asset comes back new, cookies stay, and a page
// that cannot load carries its error, not a silent success.
func TestSessionReloadWaitHardAndFailure(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	var builds atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/app.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			_, _ = fmt.Fprintf(w, "window.build = %d;", builds.Add(1))
		case "/cookie":
			http.SetCookie(w, &http.Cookie{Name: "nusa", Value: "1"})
			_, _ = w.Write([]byte(`<title>Cookie</title><script src="/app.js"></script>`))
		default:
			_, _ = w.Write([]byte(`<title>Home</title><script src="/app.js"></script>`))
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c-reload")
	if err != nil {
		t.Fatal(err)
	}
	build := func() int64 {
		t.Helper()
		raw, err := s.Eval(ctx, "window.build")
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		if err := json.Unmarshal(raw, &n); err != nil {
			t.Fatalf("window.build = %s: %v", raw, err)
		}
		return n
	}

	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	first := build()

	// A plain waited reload serves the cached script: same build.
	if err := s.Reload(ctx, dservice.BrowserReload{Wait: true}); err != nil {
		t.Fatal(err)
	}
	if got := build(); got != first {
		t.Fatalf("plain reload build = %d, want cached %d", got, first)
	}

	// A hard reload refetches it.
	if err := s.Reload(ctx, dservice.BrowserReload{Hard: true, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if got := build(); got <= first {
		t.Fatalf("hard reload build = %d, want > %d", got, first)
	}

	// Cookies are not cache: the page's cookie survives the hard reload.
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/cookie", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reload(ctx, dservice.BrowserReload{Hard: true, Wait: true}); err != nil {
		t.Fatal(err)
	}
	raw, err := s.Eval(ctx, "document.cookie")
	if err != nil {
		t.Fatal(err)
	}
	var cookie string
	if err := json.Unmarshal(raw, &cookie); err != nil || !strings.Contains(cookie, "nusa=1") {
		t.Fatalf("cookie after hard reload = %s, err %v", raw, err)
	}

	// A page that cannot load carries the failure when the call returns,
	// instead of hanging — every time: the commit's verdict, not the
	// replaced document's load.
	srv.Close()
	for i := 0; i < 10; i++ {
		rctx, rcancel := context.WithTimeout(ctx, 15*time.Second)
		err = s.Reload(rctx, dservice.BrowserReload{Wait: true})
		rcancel()
		if e := s.Page().Error; err != nil || e == nil || e.Code != "ERR_CONNECTION_REFUSED" {
			t.Fatalf("reload %d of a dead server = %v, page error %+v", i, err, e)
		}
	}
}

// armedAuthServer serves /arm once (arming the challenge), /favicon.ico
// bare, and 401s everything else once armed — until the request carries
// user:pass. Later hits on /arm challenge like any other path, so a
// reload or a fresh navigate meets the sign-in prompt.
func armedAuthServer(t *testing.T) *httptest.Server {
	t.Helper()
	var armed atomic.Bool
	good := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:pass"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/arm" && armed.CompareAndSwap(false, true) {
			_, _ = w.Write([]byte(`<title>armed</title>`))
			return
		}
		// The favicon must never see the challenge: a challenge it
		// cannot show would be declined and poison the origin's auth
		// cache before the reload's own challenge.
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if armed.Load() && r.Header.Get("Authorization") != good {
			w.Header().Set("WWW-Authenticate", `Basic realm="probe"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<title>denied</title>`))
			return
		}
		_, _ = w.Write([]byte(`<title>ok</title>`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A waited reload parked on a sign-in challenge answers the way
// Navigate does: the prompt is in state and the call does not wait out
// the load — Chrome may hold the reload reply while the challenge
// parks, so the call runs beside the wait.
func TestSessionReloadWaitAuthPrompt(t *testing.T) {
	srv := armedAuthServer(t)
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-reload-auth")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/arm", Wait: true}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := s.Reload(ctx, dservice.BrowserReload{Wait: true}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("reload took %v waiting on the sign-in prompt", took)
	}
	p := awaitAuthPrompt(t, s)
	if p.Origin != srv.URL {
		t.Fatalf("prompt origin = %q, want %q", p.Origin, srv.URL)
	}
	if err := s.AnswerAuth(ctx, p.ID, true, "", ""); err != nil {
		t.Fatal(err)
	}
}

// A waited reload replaces a page whose subresource is still in flight:
// the server holds the document's image until the second document
// request arrives, then releases it — the reload must answer with the
// new document, not the replaced one's load.
func TestSessionReloadWaitReplacesPendingLoad(t *testing.T) {
	var docHits, heldHits atomic.Int64
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/held" {
			heldHits.Add(1)
			<-release
			w.Header().Set("Content-Type", "image/gif")
			_, _ = w.Write([]byte("GIF89a"))
			return
		}
		n := docHits.Add(1)
		if n == 2 {
			close(release)
		}
		_, _ = fmt.Fprintf(w, `<title>doc %d</title><script>window.doc = %d</script><img src="/held">`, n, n)
	}))
	t.Cleanup(srv.Close)
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-reload-pending")
	if err != nil {
		t.Fatal(err)
	}
	// Navigate's own load wait parks on the held image; it answers when
	// the reload's document finishes loading instead.
	go func() { _ = s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}) }()
	waitUntil(t, 10*time.Second, "the held image request", func() bool {
		return heldHits.Load() == 1
	})
	if err := s.Reload(ctx, dservice.BrowserReload{Wait: true}); err != nil {
		t.Fatal(err)
	}
	raw, err := s.Eval(ctx, "window.doc")
	if err != nil {
		t.Fatal(err)
	}
	var doc int64
	if err := json.Unmarshal(raw, &doc); err != nil || doc != 2 {
		t.Fatalf("window.doc = %s, want the second document", raw)
	}
}

// pathHits counts a test server's requests per path.
type pathHits struct {
	mu sync.Mutex
	m  map[string]int64
}

func (h *pathHits) add(path string) {
	h.mu.Lock()
	h.m[path]++
	h.mu.Unlock()
}

func (h *pathHits) get(path string) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.m[path]
}

// challengedServer answers every path but the favicon with a Basic
// challenge (realm "probe") until the request carries user:pass, then
// <title>ok</title>; hits counts each challenged path.
func challengedServer(t *testing.T, hits *pathHits) *httptest.Server {
	t.Helper()
	good := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:pass"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		hits.add(r.URL.Path)
		if r.Header.Get("Authorization") != good {
			w.Header().Set("WWW-Authenticate", `Basic realm="probe"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<title>denied</title>`))
			return
		}
		_, _ = w.Write([]byte(`<title>ok</title>`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// awaitNavReturn fails the test when a navigation goroutine does not answer
// within d of StopLoading.
func awaitNavReturn(t *testing.T, nav <-chan error, d time.Duration) {
	t.Helper()
	select {
	case <-nav:
	case <-time.After(d):
		t.Fatal("the stopped navigation did not return")
	}
}

// A tab whose first page was stopped before it opened has nothing to
// reload: Reload loads the address the tab was asked for instead, so the
// site sees a new request and its sign-in prompt returns — for a plain, a
// hard, and a waited reload. The unwaited ones run on a context the test
// cancels as soon as Reload returns, proving the load outlives its caller.
func TestSessionReloadAfterStopOnUnopenedTab(t *testing.T) {
	for _, r := range []dservice.BrowserReload{{}, {Hard: true}, {Wait: true}} {
		t.Run(fmt.Sprintf("hard=%t wait=%t", r.Hard, r.Wait), func(t *testing.T) {
			hits := &pathHits{m: map[string]int64{}}
			srv := challengedServer(t, hits)
			m := newTabManager(t)
			ctx := tabCtx(t)
			s, err := m.Open(ctx, "c-reload-unopened")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
				t.Fatal(err)
			}
			awaitAuthPrompt(t, s)
			if err := s.StopLoading(ctx); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, 10*time.Second, "the stopped tab on its blank page", func() bool {
				return s.State().AuthPrompt == nil && s.Page().URL == "about:blank"
			})
			before := hits.get("/")
			rctx := ctx
			var cancel context.CancelFunc
			if !r.Wait {
				rctx, cancel = context.WithCancel(ctx)
			}
			start := time.Now()
			err = s.Reload(rctx, r)
			if cancel != nil {
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			if took := time.Since(start); took > 10*time.Second {
				t.Fatalf("reload took %v", took)
			}
			waitUntil(t, 10*time.Second, "the reloaded address's request", func() bool {
				return hits.get("/") > before
			})
			p := awaitAuthPrompt(t, s)
			if p.Origin != srv.URL {
				t.Fatalf("prompt origin = %q, want %q", p.Origin, srv.URL)
			}
			if err := s.AnswerAuth(ctx, p.ID, false, "user", "pass"); err != nil {
				t.Fatal(err)
			}
			awaitTitle(t, ctx, s, "ok")
		})
	}
}

// The stopped first load may still be parked on the server: the reload's
// own request is a new one, and a waited reload answers with the page it
// loads — two document requests in all.
func TestSessionReloadAfterStopSlowFirstPage(t *testing.T) {
	var docHits atomic.Int64
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if docHits.Add(1) == 1 {
			<-release
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>loaded</title>`))
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-reload-slow-first")
	if err != nil {
		t.Fatal(err)
	}
	nav := make(chan error, 1)
	go func() { nav <- s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}) }()
	waitUntil(t, 10*time.Second, "the held document request", func() bool {
		return docHits.Load() == 1
	})
	if err := s.StopLoading(ctx); err != nil {
		t.Fatal(err)
	}
	awaitNavReturn(t, nav, 10*time.Second)
	if err := s.Reload(ctx, dservice.BrowserReload{Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "loaded")
	if got := docHits.Load(); got != 2 {
		t.Fatalf("document requests = %d, want 2", got)
	}
}

// A tab that already shows a page reloads that page: the stopped
// navigation never committed, so /one is asked again and /held only once.
func TestSessionReloadAfterStopKeepsShownPage(t *testing.T) {
	hits := &pathHits{m: map[string]int64{}}
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		hits.add(r.URL.Path)
		if r.URL.Path == "/held" {
			<-release
			_, _ = w.Write([]byte(`<title>held</title>`))
			return
		}
		_, _ = fmt.Fprintf(w, `<title>%s</title>`, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-reload-shown-page")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/one", Wait: true}); err != nil {
		t.Fatal(err)
	}
	nav := make(chan error, 1)
	go func() { nav <- s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/held", Wait: true}) }()
	waitUntil(t, 10*time.Second, "the held page's request", func() bool {
		return hits.get("/held") == 1
	})
	if err := s.StopLoading(ctx); err != nil {
		t.Fatal(err)
	}
	awaitNavReturn(t, nav, 10*time.Second)
	if err := s.Reload(ctx, dservice.BrowserReload{Wait: true}); err != nil {
		t.Fatal(err)
	}
	if got := hits.get("/one"); got != 2 {
		t.Fatalf("/one requests = %d, want the reload's second", got)
	}
	if got := hits.get("/held"); got != 1 {
		t.Fatalf("/held requests = %d, want only the stopped one", got)
	}
	if got := s.Page().URL; got != srv.URL+"/one" {
		t.Fatalf("page url = %q, want %q", got, srv.URL+"/one")
	}
}

// A reload while the first page's sign-in prompt is still open stops the
// parked load and asks the site again: the fresh challenge opens a new
// prompt with a new id, and its answer loads the page — for every reload
// kind. The unwaited ones run on a context the test cancels as soon as
// Reload returns.
func TestSessionReloadWithOpenAuthPrompt(t *testing.T) {
	for _, r := range []dservice.BrowserReload{{}, {Hard: true}, {Wait: true}} {
		t.Run(fmt.Sprintf("hard=%t wait=%t", r.Hard, r.Wait), func(t *testing.T) {
			hits := &pathHits{m: map[string]int64{}}
			srv := challengedServer(t, hits)
			m := newTabManager(t)
			ctx := tabCtx(t)
			s, err := m.Open(ctx, "c-reload-open-prompt")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
				t.Fatal(err)
			}
			first := awaitAuthPrompt(t, s)
			rctx := ctx
			var cancel context.CancelFunc
			if !r.Wait {
				rctx, cancel = context.WithCancel(ctx)
			}
			err = s.Reload(rctx, r)
			if cancel != nil {
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			var next *dservice.BrowserAuthPrompt
			waitUntil(t, 10*time.Second, "a fresh sign-in prompt", func() bool {
				next = s.State().AuthPrompt
				return next != nil && next.ID != first.ID
			})
			if err := s.AnswerAuth(ctx, next.ID, false, "user", "pass"); err != nil {
				t.Fatal(err)
			}
			awaitTitle(t, ctx, s, "ok")
		})
	}
}

// Navigating to the same challenged address while its prompt is open must
// stop the parked load before asking the server again.
// Opening the same address again while its first page waits on a sign-in
// asks the site anew: a fresh request, a fresh prompt, no aborted load.
func TestSessionNavigateSameAddressWithOpenAuthPrompt(t *testing.T) {
	hits := &pathHits{m: map[string]int64{}}
	srv := challengedServer(t, hits)
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-navigate-same-auth")
	if err != nil {
		t.Fatal(err)
	}
	address := srv.URL + "/same"
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: address, Wait: true}); err != nil {
		t.Fatal(err)
	}
	first := awaitAuthPrompt(t, s)
	before := hits.get("/same")
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: address, Wait: true}); err != nil {
		t.Fatalf("second Navigate: %v", err)
	}
	if got := hits.get("/same"); got <= before {
		t.Fatalf("/same requests = %d, want a fresh request after %d", got, before)
	}
	var next *dservice.BrowserAuthPrompt
	waitUntil(t, 10*time.Second, "a fresh sign-in prompt", func() bool {
		next = s.State().AuthPrompt
		return next != nil && next.ID != first.ID
	})
	if err := s.AnswerAuth(ctx, next.ID, false, "user", "pass"); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "ok")
}

// nonChallengedAuthServer challenges /challenge and serves ordinary pages on
// every other path, letting tests replace a parked navigation with a page.
func nonChallengedAuthServer(t *testing.T, hits *pathHits) *httptest.Server {
	t.Helper()
	good := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:pass"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		hits.add(r.URL.Path)
		if r.URL.Path == "/challenge" && r.Header.Get("Authorization") != good {
			w.Header().Set("WWW-Authenticate", `Basic realm="probe"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<title>denied</title>`))
			return
		}
		_, _ = fmt.Fprintf(w, `<title>%s</title>`, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The same holds for another address that asks for a sign-in.
func TestSessionNavigateAnotherPathWithOpenAuthPrompt(t *testing.T) {
	for _, path := range []string{"/one", "/two"} {
		t.Run(path, func(t *testing.T) {
			hits := &pathHits{m: map[string]int64{}}
			srv := challengedServer(t, hits)
			m := newTabManager(t)
			ctx := tabCtx(t)
			s, err := m.Open(ctx, "c-navigate-other-auth")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/first", Wait: true}); err != nil {
				t.Fatal(err)
			}
			first := awaitAuthPrompt(t, s)
			before := hits.get(path)
			if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + path, Wait: true}); err != nil {
				t.Fatalf("Navigate %s: %v", path, err)
			}
			if hits.get(path) <= before {
				t.Fatalf("%s did not receive a fresh request", path)
			}
			var next *dservice.BrowserAuthPrompt
			waitUntil(t, 10*time.Second, "a fresh sign-in prompt", func() bool {
				next = s.State().AuthPrompt
				return next != nil && next.ID != first.ID
			})
			if err := s.AnswerAuth(ctx, next.ID, false, "user", "pass"); err != nil {
				t.Fatal(err)
			}
			awaitTitle(t, ctx, s, "ok")
		})
	}
}

// A new tab parked on a sign-in prompt can open a page that needs none.
func TestSessionNavigateWithoutAuthReplacesParkedPrompt(t *testing.T) {
	hits := &pathHits{m: map[string]int64{}}
	srv := nonChallengedAuthServer(t, hits)
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-navigate-plain-auth")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/challenge", Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitAuthPrompt(t, s)
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/plain", Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "plain")
	if s.State().AuthPrompt != nil {
		t.Fatal("auth prompt remains after navigating to an unchallenged page")
	}
}

// So can a tab that already shows a page.
func TestSessionNavigateFromShownPageWithPrompt(t *testing.T) {
	hits := &pathHits{m: map[string]int64{}}
	srv := nonChallengedAuthServer(t, hits)
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-navigate-shown-auth")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/one", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/challenge", Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitAuthPrompt(t, s)
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/two", Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "two")
	if s.State().AuthPrompt != nil {
		t.Fatal("auth prompt remains after navigating to /two")
	}
}

// Back, with a prompt open, leaves from the page the tab still shows.
func TestSessionHistoryWithOpenAuthPrompt(t *testing.T) {
	hits := &pathHits{m: map[string]int64{}}
	srv := nonChallengedAuthServer(t, hits)
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-history-auth")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/one", "/two", "/challenge"} {
		if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + path, Wait: true}); err != nil {
			t.Fatal(err)
		}
		if path == "/challenge" {
			awaitAuthPrompt(t, s)
		}
	}
	if err := s.History(ctx, -1); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "one")
	if s.State().AuthPrompt != nil {
		t.Fatal("auth prompt remains after history navigation")
	}
}

// Reload, with another page's prompt open, reloads the page the tab shows.
func TestSessionReloadShownPageWithOpenAuthPrompt(t *testing.T) {
	hits := &pathHits{m: map[string]int64{}}
	srv := nonChallengedAuthServer(t, hits)
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-reload-shown-auth")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/one", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/challenge", Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitAuthPrompt(t, s)
	before := hits.get("/one")
	if err := s.Reload(ctx, dservice.BrowserReload{Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "one")
	if got := hits.get("/one"); got != before+1 {
		t.Fatalf("/one hits = %d, want %d", got, before+1)
	}
	if s.State().AuthPrompt != nil {
		t.Fatal("auth prompt remains after reload")
	}
}

// A reload while the first page is still loading stops that load and asks
// the address again: the server holds the first document request and
// answers the reload's with the page — a waited reload reports it loaded.
func TestSessionReloadWhileFirstPageLoads(t *testing.T) {
	var docHits atomic.Int64
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if docHits.Add(1) == 1 {
			<-release
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>loaded</title>`))
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c-reload-loading")
	if err != nil {
		t.Fatal(err)
	}
	nav := make(chan error, 1)
	go func() { nav <- s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}) }()
	waitUntil(t, 10*time.Second, "the held document request", func() bool {
		return docHits.Load() == 1
	})
	if err := s.Reload(ctx, dservice.BrowserReload{Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "loaded")
	awaitNavReturn(t, nav, 10*time.Second)
	if got := docHits.Load(); got != 2 {
		t.Fatalf("document requests = %d, want 2", got)
	}
}
