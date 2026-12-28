package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// authServer answers / with a Basic challenge (realm "probe") unless the
// request carries user:pass, then 200 <title>ok</title>; /plain never
// challenges.
func authServer(t *testing.T) *httptest.Server {
	t.Helper()
	good := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:pass"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/plain" {
			_, _ = w.Write([]byte(`<title>plain</title>`))
			return
		}
		if r.Header.Get("Authorization") != good {
			w.Header().Set("WWW-Authenticate", `Basic realm="probe"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<title>denied</title>`))
			return
		}
		_, _ = w.Write([]byte(`<title>ok</title><p>authenticated</p>`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func openAuthSession(t *testing.T, conv string) (dservice.BrowserSession, context.Context) {
	t.Helper()
	m := newTabManager(t)
	ctx := tabCtx(t)
	s, err := m.Open(ctx, conv)
	if err != nil {
		t.Fatal(err)
	}
	return s, ctx
}

func pageTitle(t *testing.T, ctx context.Context, s dservice.BrowserSession) string {
	t.Helper()
	raw, err := s.Eval(ctx, "document.title")
	if err != nil {
		return ""
	}
	var title string
	if json.Unmarshal(raw, &title) != nil {
		return ""
	}
	return title
}

func awaitAuthPrompt(t *testing.T, s dservice.BrowserSession) *dservice.BrowserAuthPrompt {
	t.Helper()
	var p *dservice.BrowserAuthPrompt
	waitUntil(t, 10*time.Second, "an auth prompt", func() bool {
		p = s.State().AuthPrompt
		return p != nil
	})
	return p
}

func awaitTitle(t *testing.T, ctx context.Context, s dservice.BrowserSession, want string) {
	t.Helper()
	waitUntil(t, 10*time.Second, `title "`+want+`"`, func() bool {
		return pageTitle(t, ctx, s) == want
	})
}

// A Basic Auth navigation returns once the sign-in prompt opens — well
// under the load wait — and the state carries the challenge.
func TestSessionAuthPromptOpensOnChallenge(t *testing.T) {
	srv := authServer(t)
	s, ctx := openAuthSession(t, "c-auth-prompt")
	start := time.Now()
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("navigate took %v waiting on the sign-in prompt", took)
	}
	p := s.State().AuthPrompt
	if p == nil {
		t.Fatal("state has no auth prompt")
	}
	if p.Origin != srv.URL {
		t.Fatalf("prompt origin = %q, want %q", p.Origin, srv.URL)
	}
	if p.Realm != "probe" {
		t.Fatalf("prompt realm = %q, want %q", p.Realm, "probe")
	}
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(p.ID) {
		t.Fatalf("prompt id = %q, want 16 lowercase hex", p.ID)
	}
}

// AnswerAuth with the saved credentials lets the parked load finish.
func TestSessionAnswerAuthLoadsPage(t *testing.T) {
	srv := authServer(t)
	s, ctx := openAuthSession(t, "c-auth-answer")
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	p := awaitAuthPrompt(t, s)
	if err := s.AnswerAuth(ctx, p.ID, false, "user", "pass"); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "ok")
	if p := s.State().AuthPrompt; p != nil {
		t.Fatalf("prompt still open after the answer: %+v", p)
	}
}

// An id that is not the open prompt's is ErrNoAuthPrompt and leaves it.
func TestSessionAnswerAuthRejectsWrongID(t *testing.T) {
	srv := authServer(t)
	s, ctx := openAuthSession(t, "c-auth-wrongid")
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	p := awaitAuthPrompt(t, s)
	err := s.AnswerAuth(ctx, "0000000000000000", false, "user", "pass")
	if !errors.Is(err, dservice.ErrNoAuthPrompt) {
		t.Fatalf("AnswerAuth = %v, want ErrNoAuthPrompt", err)
	}
	if got := s.State().AuthPrompt; got == nil || got.ID != p.ID {
		t.Fatalf("prompt after the wrong id = %+v, want %+v still open", got, p)
	}
}

// Cancelling declines the challenge; the server's 401 shows instead.
func TestSessionAnswerAuthCancel(t *testing.T) {
	srv := authServer(t)
	s, ctx := openAuthSession(t, "c-auth-cancel")
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	p := awaitAuthPrompt(t, s)
	if err := s.AnswerAuth(ctx, p.ID, true, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := s.State().AuthPrompt; got != nil {
		t.Fatalf("prompt still open after the cancel: %+v", got)
	}
	waitUntil(t, 10*time.Second, "the cancelled navigation to settle", func() bool {
		return !s.State().Page.Loading
	})
	if title := pageTitle(t, ctx, s); title == "ok" {
		t.Fatalf("page title = %q after the cancel", title)
	}
}

// Wrong credentials earn a fresh challenge: a new prompt with a new id.
func TestSessionAnswerAuthWrongCredentialsReprompts(t *testing.T) {
	srv := authServer(t)
	s, ctx := openAuthSession(t, "c-auth-reprompt")
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	p := awaitAuthPrompt(t, s)
	if err := s.AnswerAuth(ctx, p.ID, false, "bad", "bad"); err != nil {
		t.Fatal(err)
	}
	var next *dservice.BrowserAuthPrompt
	waitUntil(t, 10*time.Second, "a second auth prompt", func() bool {
		next = s.State().AuthPrompt
		return next != nil && next.ID != p.ID
	})
	_ = s.AnswerAuth(ctx, next.ID, true, "", "")
}

// A plain page loads prompt-free, and an active route rule does not keep
// a Basic Auth page from prompting — the answer still works.
func TestSessionAuthPromptWithRouteRule(t *testing.T) {
	srv := authServer(t)
	s, ctx := openAuthSession(t, "c-auth-route")
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/plain", Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "plain")
	if p := s.State().AuthPrompt; p != nil {
		t.Fatalf("plain page opened a prompt: %+v", p)
	}
	if _, err := s.AddRoute(RouteRule{Pattern: srv.URL + "/**", Action: RouteContinue}); err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	p := awaitAuthPrompt(t, s)
	if err := s.AnswerAuth(ctx, p.ID, false, "user", "pass"); err != nil {
		t.Fatal(err)
	}
	awaitTitle(t, ctx, s, "ok")
}

// Navigating away declines the open prompt before the new load.
func TestSessionNavigateCancelsOpenPrompt(t *testing.T) {
	srv := authServer(t)
	s, ctx := openAuthSession(t, "c-auth-renav")
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitAuthPrompt(t, s)
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/plain", Wait: true}); err != nil {
		t.Fatal(err)
	}
	if p := s.State().AuthPrompt; p != nil {
		t.Fatalf("prompt survived the new navigation: %+v", p)
	}
	awaitTitle(t, ctx, s, "plain")
}

// StopLoading halts the load and declines the open prompt with it — the
// challenge belonged to the load that was stopped, so the prompt must not
// outlive it.
func TestSessionStopLoadingCancelsOpenPrompt(t *testing.T) {
	srv := authServer(t)
	s, ctx := openAuthSession(t, "c-auth-stop")
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL, Wait: true}); err != nil {
		t.Fatal(err)
	}
	awaitAuthPrompt(t, s)
	if err := s.StopLoading(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.State().AuthPrompt; got != nil {
		t.Fatalf("prompt survived StopLoading: %+v", got)
	}
	waitUntil(t, 10*time.Second, "the stopped load to settle", func() bool {
		return !s.State().Page.Loading
	})
}
