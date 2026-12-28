package browser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
)

// The main frame's started/stopped events are the viewer's loading state:
// one flip while a slow navigation waits, then one flip back when it loads.
func TestSessionLoadingStateFlipsWithMainFrame(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			<-release
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Slow</title>`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c-loading")
	if err != nil {
		t.Fatal(err)
	}
	frames := s.Watch(ctx)
	nav := make(chan error, 1)
	go func() { nav <- s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/slow", Wait: true}) }()
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return st.Page.Loading }, "loading to start")
	close(release)
	if err := <-nav; err != nil {
		t.Fatal(err)
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return !st.Page.Loading && st.Page.URL == srv.URL+"/slow" }, "loading to finish")
}

// A navigation Chromium rejects at once still ends the viewer's loading
// state; the error page must not leave the progress bar lit forever.
func TestSessionNavigationErrorClearsLoading(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c-navigation-error")
	if err != nil {
		t.Fatal(err)
	}
	frames := s.Watch(ctx)
	first := "http://" + addr + "/first?x=1"
	refused := func(url string) dservice.BrowserLoadError {
		return dservice.BrowserLoadError{URL: url, Code: "ERR_CONNECTION_REFUSED"}
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: first, Wait: true}); err != nil {
		t.Fatalf("a refused page is state, not a failed call: %v", err)
	}
	if e := s.Page().Error; e == nil || *e != refused(first) {
		t.Fatalf("page error when Navigate returned = %+v", e)
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return st.Page.Error != nil && *st.Page.Error == refused(first) }, "the failed address to reach viewers")
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return !st.Page.Loading }, "loading to clear after the navigation error")
	if s.Page().Loading {
		t.Fatal("the session kept loading after the navigation error")
	}

	// A second failure on the same host still pushes its own address: URL
	// and title alone would look unchanged to refresh().
	second := "http://" + addr + "/second"
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: second, Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return st.Page.Error != nil && *st.Page.Error == refused(second) }, "the second failed address to reach viewers")

	// A page that loads clears the error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Back</title>`))
	}))
	defer srv.Close()
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/ok", Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool {
		return st.Page.URL == srv.URL+"/ok" && st.Page.Error == nil
	}, "the loaded page to clear the failed address")
	if p := s.Page(); p.Error != nil || p.URL != srv.URL+"/ok" {
		t.Fatalf("page after recovery = %+v", p)
	}
}

// Stop is itself the end of loading: it does not depend on Chromium pairing
// the stop with a FrameStoppedLoading event.
func TestSessionStopLoadingClearsLoading(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := m.Open(ctx, "c-stop-loading")
	if err != nil {
		t.Fatal(err)
	}
	frames := s.Watch(ctx)
	nav := make(chan error, 1)
	go func() { nav <- s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}) }()
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return st.Page.Loading }, "loading to start")
	if err := s.StopLoading(ctx); err != nil {
		t.Fatal(err)
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return !st.Page.Loading }, "loading to clear on stop")
	if s.Page().Loading {
		t.Fatal("the session kept loading after StopLoading")
	}
}

// A load that fails without a Navigate — a link, a reload, a history step —
// names the same code, and a failing image names none. The history flags
// follow the page's own entries, and a step back over one returns.
func TestSessionLoadErrorsAndHistoryOutsideNavigate(t *testing.T) {
	if _, _, err := resolveExec("", "browser.exec", ""); err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	dead := "http://" + addr + "/dead"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>` + r.URL.Path + `</title><a id="dead" href="` + dead + `">dead</a><img src="` + dead + `.png">`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	m := New(Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var mu sync.Mutex
	var visited []string
	m.OnLoad(func(l dservice.BrowserLoaded) {
		mu.Lock()
		visited = append(visited, l.URL)
		mu.Unlock()
	})
	opened, err := m.Open(ctx, "c-load-errors")
	if err != nil {
		t.Fatal(err)
	}
	s := opened.(*Session)
	is := func(what, path string, back, forward bool, code string) {
		t.Helper()
		var p dservice.BrowserPage
		deadline := time.Now().Add(8 * time.Second)
		for {
			p = s.Page()
			got := ""
			if p.Error != nil {
				got = p.Error.Code
			}
			if p.Address() == path && p.CanGoBack == back && p.CanGoForward == forward && got == code {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: page = %+v error = %+v, want %s back=%v forward=%v code=%q", what, p, p.Error, path, back, forward, code)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	do := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	do("one", s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/one", Wait: true}))
	is("first page, a failed image", srv.URL+"/one", false, false, "")
	if tabs := m.Tabs("c-load-errors"); len(tabs) != 1 || !tabs[0].Active {
		t.Fatalf("tabs = %+v, want the one active tab", tabs)
	}
	if st := s.State(); len(st.Tabs) != 1 {
		t.Fatalf("state tabs = %+v, want the single tab listed", st.Tabs)
	}
	_, err = s.Eval(ctx, `document.getElementById('dead').click()`)
	do("click", err)
	is("a dead link", dead, true, false, "ERR_CONNECTION_REFUSED")
	if tabs := m.Tabs("c-load-errors"); tabs[0].URL != dead {
		t.Fatalf("a failed tab is listed as %q", tabs[0].URL)
	}
	do("reload", s.Reload(ctx, dservice.BrowserReload{Wait: true}))
	is("reload of a dead page", dead, true, false, "ERR_CONNECTION_REFUSED")
	do("back", s.History(ctx, -1))
	is("back to a live page", srv.URL+"/one", false, true, "")
	do("forward", s.History(ctx, 1))
	is("forward to a dead page", dead, true, false, "ERR_CONNECTION_REFUSED")
	do("back again", s.History(ctx, -1))
	_, err = s.Eval(ctx, `history.pushState({}, '', '/pushed')`)
	do("push", err)
	is("an entry the page pushed", srv.URL+"/pushed", true, false, "")
	do("back in page", s.History(ctx, -1))
	is("back within the document", srv.URL+"/one", false, true, "")
	do("past the end", s.History(ctx, -1))
	is("a step past the end", srv.URL+"/one", false, true, "")
	do("empty", s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/empty", Wait: true}))
	is("an empty 500", srv.URL+"/empty", true, false, "ERR_HTTP_RESPONSE_CODE_FAILURE")
	do("empty reload", s.Reload(ctx, dservice.BrowserReload{Wait: true}))
	is("reload of an empty 500", srv.URL+"/empty", true, false, "ERR_HTTP_RESPONSE_CODE_FAILURE")
	mu.Lock()
	defer mu.Unlock()
	for _, u := range visited {
		if !strings.HasPrefix(u, srv.URL) || strings.HasSuffix(u, "/empty") {
			t.Fatalf("a failed page was reported as loaded: %q", u)
		}
	}
}

func awaitBrowserState(t *testing.T, frames <-chan dservice.BrowserFrame, match func(*dservice.BrowserState) bool, what string) {
	t.Helper()
	deadline := time.After(8 * time.Second)
	for {
		select {
		case f := <-frames:
			if f.State != nil && match(f.State) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// The files a paste writes for a file input are private to the tab and go
// away with it.
func TestPasteFilesTempDirClosesWithSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{ctx: ctx, cancel: cancel}
	paths, err := s.writePasteFiles([]dservice.PastedFile{{Name: "shot.png", Mime: "image/png", Data: []byte{1, 2, 3}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 {
		t.Fatalf("paths = %v", paths)
	}
	dir := s.pasteDir
	if dir == "" {
		t.Fatal("no paste directory was kept")
	}
	if _, err := os.Stat(paths[0]); err != nil {
		t.Fatal(err)
	}
	s.close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("paste directory after close: stat err = %v", err)
	}
}
