package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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

	if err := s.Navigate(ctx, srv.URL+"/"); err != nil {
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
	if err := s.Navigate(ctx, srv.URL+"/cookie"); err != nil {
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
	if err := s.Navigate(ctx, srv.URL+"/arm"); err != nil {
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
	go func() { _ = s.Navigate(ctx, srv.URL+"/") }()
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
