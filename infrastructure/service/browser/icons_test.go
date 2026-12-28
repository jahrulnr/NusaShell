package browser

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// TestTabIcons: a tab lists the icon its page names, else the site's
// /favicon.ico; it follows a change the page makes on its own, and goes when
// the tab leaves the site or its page fails to load.
func TestTabIcons(t *testing.T) {
	m := newTabManager(t)
	png := "\x89PNG\r\n\x1a\n"
	var cookie atomic.Value
	mux := http.NewServeMux()
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(png + "site")) })
	mux.HandleFunc("/big.png", func(w http.ResponseWriter, r *http.Request) {
		cookie.Store(r.Header.Get("Cookie"))
		_, _ = w.Write([]byte(png + "big"))
	})
	mux.HandleFunc("/bad.png", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>login</html>")) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "seen", Value: "1"})
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(map[string]string{
			"/plain": `<title>Plain</title>`,
			"/links": `<title>Links</title><link rel="icon" sizes="16x16" href="/bad.png"><link rel="shortcut icon" sizes="48x48" href="/big.png">`,
			"/bad":   `<title>Bad</title><link rel="icon" href="/bad.png">`,
			"/data":  `<title>Data</title><link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'/%3E">`,
		}[r.URL.Path]))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	bare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(bare.Close)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	shows := func(what, want string) {
		t.Helper()
		waitUntil(t, 10*time.Second, what, func() bool {
			tab := m.Tabs("c1")[0]
			icon, ok := m.TabIcon("c1", tab.ID)
			return tab.Icon == icon.ID && ok == (want != "") && strings.HasSuffix(string(icon.Data), want)
		})
	}
	visit := func(url string) {
		t.Helper()
		if err := s.Navigate(ctx, dservice.BrowserLoad{URL: url, Wait: true}); err != nil {
			t.Fatal(err)
		}
	}
	visit(srv.URL + "/plain")
	shows("/favicon.ico", "site")
	visit(srv.URL + "/links")
	shows("the sharp icon the page names", "big")
	if cookie.Load() != "seen=1" {
		t.Errorf("the icon was read without the page's cookies: %q", cookie.Load())
	}
	visit(srv.URL + "/bad")
	shows("/favicon.ico after an icon that is no image", "site")
	if _, err := s.Eval(ctx, `document.querySelector('link').href = '/big.png'; document.title = '(1) Bad'`); err != nil {
		t.Fatal(err)
	}
	shows("the icon the page changed to", "big")
	visit(srv.URL + "/data")
	shows("a data: icon", "/>")
	visit(bare.URL + "/")
	shows("no icon on a site without one", "")
	visit(srv.URL + "/plain")
	shows("/favicon.ico again", "site")
	visit("http://127.0.0.1:1/")
	shows("no icon on a page that failed to load", "")
}
