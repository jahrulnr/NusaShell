package browser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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
	go func() { nav <- s.Navigate(ctx, srv.URL+"/slow") }()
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
	if err := s.Navigate(ctx, "http://"+addr+"/"); err == nil {
		t.Fatal("a connection-refused navigation must report its error")
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return !st.Page.Loading }, "loading to clear after the navigation error")
	if s.Page().Loading {
		t.Fatal("the session kept loading after the navigation error")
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
	go func() { nav <- s.Navigate(ctx, srv.URL) }()
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return st.Page.Loading }, "loading to start")
	if err := s.StopLoading(ctx); err != nil {
		t.Fatal(err)
	}
	awaitBrowserState(t, frames, func(st *dservice.BrowserState) bool { return !st.Page.Loading }, "loading to clear on stop")
	if s.Page().Loading {
		t.Fatal("the session kept loading after StopLoading")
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
