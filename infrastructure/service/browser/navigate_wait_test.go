package browser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
)

// A Wait:false navigate returns as soon as the load starts — Page.Loading
// is already true — while the page keeps loading. A second navigate works
// while the first still runs, and a refused port ends on Page as its
// error with loading cleared, not as a failed call.
func TestSessionNavigateWaitFalseStartsAndReturns(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	hold := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/hold" {
			<-hold
			return
		}
		page := `<title>` + r.URL.Path + `</title>`
		if r.URL.Path == "/slow" {
			page += `<img src="/hold">`
		}
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()
	defer close(hold)
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c-nav-nowait")
	if err != nil {
		t.Fatal(err)
	}
	frames := s.Watch(ctx)

	start := time.Now()
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/slow"}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("Wait:false navigate took %v", took)
	}
	if !s.Page().Loading {
		t.Fatal("Page.Loading is false right after a Wait:false navigate")
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool {
		return st.Page.Loading && st.Page.URL == srv.URL+"/slow"
	}, "the slow page to start loading")

	// The first page is still loading its held image; a second navigate
	// starts anyway and finishes.
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/ok"}); err != nil {
		t.Fatal(err)
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool {
		return !st.Page.Loading && st.Page.URL == srv.URL+"/ok"
	}, "the second page to finish loading")
	if s.Page().Loading {
		t.Fatal("the session kept loading after the second page finished")
	}

	// A refused port is the page's error once the load fails — the call
	// itself answered at once.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: "http://" + addr + "/"}); err != nil {
		t.Fatalf("Wait:false navigate of a refused port = %v, want nil", err)
	}
	waitUntil(t, 10*time.Second, "the refused page's error", func() bool {
		p := s.Page()
		return p.Error != nil && p.Error.Code == "ERR_CONNECTION_REFUSED" && !p.Loading
	})
}

// A tab still on its blank page names the address it was asked to load:
// PendingURL feeds Address() while page.url is about:blank, survives a
// stop so a reload loads it, and is gone once a page commits.
func TestSessionPendingURLOnBlankTab(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	hold := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stall" {
			<-hold
			return
		}
		_, _ = w.Write([]byte(`<title>ok</title>`))
	}))
	defer srv.Close()
	defer close(hold)
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c-pending")
	if err != nil {
		t.Fatal(err)
	}

	stall := srv.URL + "/stall"
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: stall}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, "the pending address", func() bool {
		p := s.Page()
		return p.PendingURL == stall && p.Loading
	})
	p := s.Page()
	if p.URL != "about:blank" || p.Address() != stall {
		t.Fatalf("blank pending page = %+v, Address = %q", p, p.Address())
	}

	// A stop keeps the pending address; a reload loads it again.
	if err := s.StopLoading(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.Page().PendingURL; got != stall {
		t.Fatalf("PendingURL after stop = %q, want %q", got, stall)
	}
	if err := s.Reload(ctx, dservice.BrowserReload{}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, "the reloaded pending address", func() bool {
		return s.Page().PendingURL == stall && s.Page().Loading
	})

	// A commit ends it: the page's own URL shows and PendingURL is gone.
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/ok"}); err != nil {
		t.Fatal(err)
	}
	awaitBrowserState(t, s.Watch(ctx), func(st *dservice.BrowserState) bool {
		return !st.Page.Loading && st.Page.URL == srv.URL+"/ok"
	}, "the ok page to commit")
	if got := s.Page().PendingURL; got != "" {
		t.Fatalf("PendingURL after a commit = %q, want empty", got)
	}
}

// A same-document navigation commits no loader and fires no load events:
// Navigate's own return clears Loading for it. A download and a 204
// answer end the same way — no page load to wait on.
func TestSessionNavigateClearsLoadingWithoutLoader(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download":
			w.Header().Set("Content-Disposition", `attachment; filename="a.bin"`)
			_, _ = w.Write([]byte("bin"))
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(`<title>` + r.URL.Path + `</title><a href="/ok#part">part</a>`))
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c-noloader")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/ok", Wait: true}); err != nil {
		t.Fatal(err)
	}

	// Same document: /ok → /ok#part. Loading must not stick.
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/ok#part"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, "the same-document navigation to settle", func() bool {
		return !s.Page().Loading
	})
	if s.Page().URL != srv.URL+"/ok#part" {
		t.Fatalf("page url = %q, want the fragment address", s.Page().URL)
	}

	// A download is not a page load: Loading clears and no error lands.
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/download"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, "the download navigation to settle", func() bool {
		return !s.Page().Loading
	})
	if s.Page().Error != nil {
		t.Fatalf("download left an error: %+v", s.Page().Error)
	}

	// A 204 commits nothing: Loading clears and the page stays.
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/empty"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, "the 204 navigation to settle", func() bool {
		return !s.Page().Loading
	})
	if s.Page().Error != nil {
		t.Fatalf("204 left an error: %+v", s.Page().Error)
	}
}

// Two Wait:false navigates on one tab can be asked back to back — the
// address bar does exactly that now that the answer comes at once. The
// one still setting up when a newer one lands must not reach the wire:
// the last address asked wins, every time.
func TestSessionNavigateWaitFalseLastAddressWins(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<title>` + r.URL.Path + `</title>`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c-navorder")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		first := srv.URL + "/first-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		last := srv.URL + "/last-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		if err := s.Navigate(ctx, dservice.BrowserLoad{URL: first}); err != nil {
			t.Fatal(err)
		}
		if err := s.Navigate(ctx, dservice.BrowserLoad{URL: last}); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 10*time.Second, "the last address to win", func() bool {
			p := s.Page()
			return !p.Loading && p.URL == last
		})
		if got := s.Page().URL; got != last {
			t.Fatalf("rep %d: page url = %q, want %q", i, got, last)
		}
	}
}
