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

// TestWatchFollowsActiveTab: a viewer that watches t1 moves to t2 when t2
// becomes active — its first frame is t2's state — and input it sends after
// the move acts on t2, not t1.
func TestWatchFollowsActiveTab(t *testing.T) {
	dir := t.TempDir()
	m := servicebrowser.New(servicebrowser.Options{ProfileDir: dir, Settings: repobrowserprofile.New(dir)})
	t.Cleanup(m.Shutdown)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Root</title><p>root</p>`))
	})
	mux.HandleFunc("/other", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Other</title><p>other</p>`))
	})
	mux.HandleFunc("/next", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<title>Next</title><p>next</p>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	app := New(m, nil, nil, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if _, err := app.Navigate(ctx, "c1", srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.NewTab(ctx, "c1", srv.URL+"/other"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SelectTab(ctx, "c1", "t1"); err != nil {
		t.Fatal(err)
	}

	wctx, wcancel := context.WithCancel(ctx)
	defer wcancel()
	frames, drive, err := app.Watch(wctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	awaitState(t, frames, func(st *dservice.BrowserState) bool { return st.Page.URL == srv.URL+"/" }, "t1's state")

	if _, err := app.SelectTab(ctx, "c1", "t2"); err != nil {
		t.Fatal(err)
	}
	awaitState(t, frames, func(st *dservice.BrowserState) bool { return st.Page.URL == srv.URL+"/other" }, "t2's state after the switch")

	if _, err := drive(wctx, "viewer", Input{Type: "takeover"}); err != nil {
		t.Fatal(err)
	}
	if _, err := drive(wctx, "viewer", Input{Type: "navigate", URL: srv.URL + "/next"}); err != nil {
		t.Fatal(err)
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	var t1URL, t2URL string
	for _, tab := range tabs {
		if tab.ID == "t1" {
			t1URL = tab.URL
		} else {
			t2URL = tab.URL
		}
	}
	if t2URL != srv.URL+"/next" || t1URL != srv.URL+"/" {
		t.Fatalf("input after the switch: t1 %s, t2 %s; want t1 at / and t2 at /next", t1URL, t2URL)
	}
}

// awaitState reads frames until one carries a state that matches, within 5 s.
func awaitState(t *testing.T, frames <-chan dservice.BrowserFrame, match func(*dservice.BrowserState) bool, what string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-frames:
			if !ok {
				t.Fatalf("the stream closed before %s", what)
			}
			if f.State != nil && match(f.State) {
				return
			}
		case <-deadline:
			t.Fatalf("no %s within 5s", what)
		}
	}
}
