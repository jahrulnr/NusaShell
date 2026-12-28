package browser

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// loopServer serves a page whose script fetches /loop in several lanes
// forever, so paused requests keep matching routes while the test adds them.
func loopServer(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><title>Loop</title><script>
window.fetches = 0;
for (let i = 0; i < 8; i++) {
	(async () => {
		for (;;) {
			window.fetches++;
			try { await fetch('/loop'); } catch (e) {}
		}
	})();
}
</script>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// TestAddRouteAnswersFreshState: a route added while matching requests are
// in flight is answered with the state it was registered with — hits and
// budget untouched — never a mid-match read. The page loops fetches so
// dispatches run throughout; each added rule is the only match for /loop
// while it lives, and the last one stays to prove matches still count.
func TestAddRouteAnswersFreshState(t *testing.T) {
	m := newTabManager(t)
	srv := loopServer(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}

	// One rule that never matches keeps interception armed on every request.
	if _, err := s.AddRoute(RouteRule{Pattern: srv.URL + "/armed", Action: RouteContinue}); err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, "the page's fetch loop", func() bool {
		raw, err := s.Eval(ctx, "window.fetches")
		if err != nil {
			return false
		}
		var n int
		return json.Unmarshal(raw, &n) == nil && n > 0
	})

	prev := ""
	for i := 0; i < 20; i++ {
		if prev != "" {
			s.ClearRoutes(prev)
		}
		st, err := s.AddRoute(RouteRule{Pattern: srv.URL + "/loop", Action: RouteContinue})
		if err != nil {
			t.Fatal(err)
		}
		if st.Hits != 0 || st.Remaining != -1 {
			t.Errorf("add %d answered hits=%d remaining=%d, want the registered state", i, st.Hits, st.Remaining)
		}
		// Keep the rule matchable while in-flight dispatches reach it; the
		// next iteration clears it so the new rule is the only match.
		time.Sleep(2 * time.Millisecond)
		prev = st.ID
	}
	waitUntil(t, 10*time.Second, "the last added rule to record a hit", func() bool {
		for _, st := range s.Routes() {
			if st.ID == prev && st.Hits > 0 {
				return true
			}
		}
		return false
	})
}
