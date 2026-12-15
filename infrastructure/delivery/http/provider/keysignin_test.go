package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	httpdelivery "github.com/jahrulnr/nusashell/infrastructure/delivery/http"
	authboundary "github.com/jahrulnr/nusashell/infrastructure/delivery/http/auth"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// These tests run the full NewHandler stack — guard, auth middleware, and
// the webui shell — because the key sign-in contract spans all three: the
// start route's Origin becomes the callback URL, the callback page is a
// public non-/api path, and complete is an authenticated POST. An
// in-package test cannot import the router root (it would cycle), so the
// fixtures here rebuild the same real repository + vault wiring the
// package's internal fixtures use.

const keyTestAuthority = "127.0.0.1:8787"

// keyAuthStub is the test vendor: NewFlow records the callback URL the
// server built and answers a consent URL that echoes it back; Exchange
// records the code and verifier and answers a scripted key.
type keyAuthStub struct {
	codeVerifier string
	key          string
	exchErr      error
	flows        int
	exchanges    int
	callbackURL  string
	lastCode     string
	lastVerifier string
}

func (s *keyAuthStub) NewFlow(callbackURL string) (appprovider.KeyFlow, error) {
	s.flows++
	s.callbackURL = callbackURL
	return appprovider.KeyFlow{
		AuthorizeURL: "https://vendor.example/auth?callback_url=" + url.QueryEscape(callbackURL),
		CodeVerifier: s.codeVerifier,
	}, nil
}

func (s *keyAuthStub) Exchange(_ context.Context, code, codeVerifier string) (string, error) {
	s.exchanges++
	s.lastCode = code
	s.lastVerifier = codeVerifier
	return s.key, s.exchErr
}

// denyAuth is a login-required auth surface that admits nothing — the
// shape the root package's loginRequiredAuth plays there.
type denyAuth struct{}

func (denyAuth) Required() bool                            { return true }
func (denyAuth) HasPassword(context.Context) (bool, error) { return true, nil }
func (denyAuth) Login(context.Context, string, string) (string, string, error) {
	return "", "", errors.New("not used")
}
func (denyAuth) ChangePassword(context.Context, string, string, string) (string, string, error) {
	return "", "", errors.New("not used")
}
func (denyAuth) Authenticate(context.Context, string) (valueobject.Session, error) {
	return valueobject.Session{}, apperror.New(401, "login required", nil)
}
func (denyAuth) Logout(context.Context, string) error { return nil }

type keyFixture struct {
	handler http.Handler
	app     *appprovider.ProviderApp
	secrets drepo.SecretStore
	auth    *keyAuthStub
}

// newKeyFixture wires the real app over the real repository and vault,
// behind the production guard and middleware. The key seam is the
// composition root's shape — OpenRouter's endpoint decides — with the
// stub standing in for the vendor adapter. authSvc nil admits every
// request; denyAuth requires a session.
func newKeyFixture(t *testing.T, authSvc authboundary.Service) *keyFixture {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	repo := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	auth := &keyAuthStub{codeVerifier: "VERIFIER-SENTINEL", key: "sk-or-exchanged"}
	forFn := func(p *aggregate.Provider) (appprovider.KeyAuthorizer, bool) {
		if !enum.OpenRouter.MatchesEndpoint(p.Endpoint()) {
			return nil, false
		}
		return auth, true
	}
	app := appprovider.New(repo, secrets, nil, nil, nil, forFn, nil)
	assets := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<nusa-app></nusa-app>")},
	}
	h := httpdelivery.NewHandler(httpdelivery.Deps{
		Providers:      app,
		ProviderWrites: app,
		ProviderSignIn: app,
		Authorities:    []string{keyTestAuthority},
		WebAssets:      assets,
		Auth:           authSvc,
	})
	return &keyFixture{handler: h, app: app, secrets: secrets, auth: auth}
}

func (f *keyFixture) seed(t *testing.T, id, endpoint string) {
	t.Helper()
	if _, err := f.app.Upsert(context.Background(), appprovider.ProviderInput{
		ID: id, Name: id, Style: enum.StyleCompletion, Endpoint: endpoint,
	}); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}

// doKey issues a request against the full handler. An empty origin omits
// the header entirely.
func doKey(t *testing.T, h http.Handler, method, path, contentType, body, origin string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://"+keyTestAuthority+path, strings.NewReader(body))
	req.Host = keyTestAuthority
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// startKey posts the start route and returns the session id parsed out of
// the authorize URL's callback_url — the only place the id crosses the
// wire, by design.
func startKey(t *testing.T, h http.Handler, id string) (int, map[string]any, string) {
	t.Helper()
	rec := doKey(t, h, "POST", "/api/providers/"+id+"/key-sign-in", "", "", "http://"+keyTestAuthority)
	var body map[string]any
	if rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("start body not json: %v — %s", err, rec.Body.String())
		}
	}
	sid := ""
	if au, _ := body["authorizeUrl"].(string); au != "" {
		u, err := url.Parse(au)
		if err != nil {
			t.Fatalf("authorizeUrl %q: %v", au, err)
		}
		cb, _ := url.QueryUnescape(u.Query().Get("callback_url"))
		sid = cb[strings.LastIndex(cb, "/")+1:]
	}
	return rec.Code, body, sid
}

func completeKey(t *testing.T, h http.Handler, id, sid, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doKey(t, h, "POST", "/api/providers/"+id+"/key-sign-in/"+sid+"/complete", "application/json", body, "http://"+keyTestAuthority)
}

func resultOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("complete body not json: %v — %s", err, rec.Body.String())
	}
	got, _ := res["result"].(string)
	return got
}

// R1 — a supported provider starts a consent: 200 with authorizeUrl and
// expiresAt, and the callback URL is <Origin>/key-sign-in/<id>/<sid>.
func TestR1StartKeySignIn(t *testing.T) {
	f := newKeyFixture(t, nil)
	f.seed(t, "or", "https://openrouter.ai/api/v1")

	code, body, sid := startKey(t, f.handler, "or")
	if code != 200 {
		t.Fatalf("POST key-sign-in = %d", code)
	}
	au, _ := body["authorizeUrl"].(string)
	if au == "" {
		t.Fatalf("authorizeUrl missing: %v", body)
	}
	if body["expiresAt"] == nil || body["expiresAt"] == "" {
		t.Fatalf("expiresAt missing: %v", body)
	}
	if len(sid) != 64 {
		t.Fatalf("session id from callback_url = %q, want 64 hex chars", sid)
	}
	u, _ := url.Parse(au)
	want := "http://" + keyTestAuthority + "/key-sign-in/or/" + sid
	if got := u.Query().Get("callback_url"); got != want {
		t.Fatalf("callback_url = %q, want %q", got, want)
	}
	// The sid is real: a complete on it finds the session (not expired).
	rec := completeKey(t, f.handler, "or", sid, `{"code":"c"}`)
	if got := resultOf(t, rec); got == "" || got == "expired" {
		t.Fatalf("complete on the started session = %q — sid was not accepted: %s", got, rec.Body.String())
	}
}

// R2 — the same POST without an Origin header dies in the guard before
// routing: 403 forbidden_origin.
func TestR2StartKeySignInNoOrigin(t *testing.T) {
	f := newKeyFixture(t, nil)
	f.seed(t, "or", "https://openrouter.ai/api/v1")
	rec := doKey(t, f.handler, "POST", "/api/providers/or/key-sign-in", "", "", "")
	if rec.Code != 403 {
		t.Fatalf("POST without Origin = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "forbidden_origin") {
		t.Fatalf("body = %s, want forbidden_origin", rec.Body.String())
	}
}

// R3 — a provider with no key authorizer answers 409 with the exact
// message.
func TestR3StartKeySignInUnsupported(t *testing.T) {
	f := newKeyFixture(t, nil)
	f.seed(t, "plain", "https://plain.example")
	rec := doKey(t, f.handler, "POST", "/api/providers/plain/key-sign-in", "", "", "http://"+keyTestAuthority)
	if rec.Code != 409 {
		t.Fatalf("POST unsupported = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "this provider does not support key sign-in") {
		t.Fatalf("409 body = %s", rec.Body.String())
	}
}

// R4 — start then complete signs in: the result is signed_in, the stub
// saw the code and the flow's verifier, and the provider reads back an
// api_key credential.
func TestR4CompleteKeySignInSignedIn(t *testing.T) {
	f := newKeyFixture(t, nil)
	f.seed(t, "or", "https://openrouter.ai/api/v1")

	_, _, sid := startKey(t, f.handler, "or")
	rec := completeKey(t, f.handler, "or", sid, `{"code":"c1"}`)
	if rec.Code != 200 {
		t.Fatalf("complete = %d: %s", rec.Code, rec.Body.String())
	}
	if got := resultOf(t, rec); got != "signed_in" {
		t.Fatalf("result = %q, want signed_in", got)
	}
	if f.auth.lastCode != "c1" || f.auth.lastVerifier != "VERIFIER-SENTINEL" {
		t.Fatalf("exchange saw code=%q verifier=%q", f.auth.lastCode, f.auth.lastVerifier)
	}
	rec = doKey(t, f.handler, "GET", "/api/providers/or", "", "", "")
	var prov map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &prov); err != nil {
		t.Fatal(err)
	}
	cred, _ := prov["credential"].(map[string]any)
	if cred["kind"] != "api_key" || cred["state"] != "api_key_set" {
		t.Fatalf("credential = %v, want api_key/api_key_set", cred)
	}
	if got, _ := f.secrets.Get(context.Background(), "provider/or/api_key"); got != "sk-or-exchanged" {
		t.Fatalf("vaulted key = %q, want the exchanged key", got)
	}
}

// R5 — the session is single use: a repeated complete answers expired.
func TestR5CompleteKeySignInReplayExpired(t *testing.T) {
	f := newKeyFixture(t, nil)
	f.seed(t, "or", "https://openrouter.ai/api/v1")

	_, _, sid := startKey(t, f.handler, "or")
	if rec := completeKey(t, f.handler, "or", sid, `{"code":"c1"}`); rec.Code != 200 {
		t.Fatalf("first complete = %d: %s", rec.Code, rec.Body.String())
	}
	if got := resultOf(t, completeKey(t, f.handler, "or", sid, `{"code":"c1"}`)); got != "expired" {
		t.Fatalf("replay result = %q, want expired", got)
	}
	if f.auth.exchanges != 1 {
		t.Fatalf("exchange calls = %d, want 1", f.auth.exchanges)
	}
}

// R6 — an empty code cancels; the session is still consumed.
func TestR6CompleteKeySignInCancelled(t *testing.T) {
	f := newKeyFixture(t, nil)
	f.seed(t, "or", "https://openrouter.ai/api/v1")

	_, _, sid := startKey(t, f.handler, "or")
	if got := resultOf(t, completeKey(t, f.handler, "or", sid, `{}`)); got != "cancelled" {
		t.Fatalf("result = %q, want cancelled", got)
	}
	if got := resultOf(t, completeKey(t, f.handler, "or", sid, `{"code":"late"}`)); got != "expired" {
		t.Fatalf("second complete = %q, want expired", got)
	}
	if f.auth.exchanges != 0 {
		t.Fatalf("exchange calls = %d, want 0", f.auth.exchanges)
	}
}

// R7 — a non-JSON complete body is a 400, not a result.
func TestR7CompleteKeySignInBadBody(t *testing.T) {
	f := newKeyFixture(t, nil)
	f.seed(t, "or", "https://openrouter.ai/api/v1")

	_, _, sid := startKey(t, f.handler, "or")
	rec := doKey(t, f.handler, "POST", "/api/providers/or/key-sign-in/"+sid+"/complete", "application/json", "this is not json", "http://"+keyTestAuthority)
	if rec.Code != 400 {
		t.Fatalf("non-JSON complete = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// R8 — the callback page is public and serves the SPA shell with 200:
// the vendor's redirect must boot the app without a session.
func TestR8KeySignInCallbackPage(t *testing.T) {
	f := newKeyFixture(t, denyAuth{})
	rec := doKey(t, f.handler, "GET", "/key-sign-in/or/abc123", "", "", "")
	if rec.Code != 200 {
		t.Fatalf("GET callback page = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), "<nusa-app></nusa-app>") {
		t.Fatalf("body missing the shell marker: %s", rec.Body.String())
	}
}

// R9 — keySignInSupported follows the endpoint seam: true for
// openrouter.ai, false for another host. The seam is the composition
// root's shape (enum.OpenRouter.MatchesEndpoint) with the stub vendor —
// the real seam is an unexported literal inside admin.LoadBoot, so the
// test passes the equivalent one.
func TestR9KeySignInSupportedProjection(t *testing.T) {
	f := newKeyFixture(t, nil)
	f.seed(t, "or", "https://openrouter.ai/api/v1")
	f.seed(t, "oai", "https://api.openai.com/v1")

	for _, tc := range []struct {
		id   string
		want bool
	}{{"or", true}, {"oai", false}} {
		rec := doKey(t, f.handler, "GET", "/api/providers/"+tc.id, "", "", "")
		var prov map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &prov); err != nil {
			t.Fatal(err)
		}
		if prov["keySignInSupported"] != tc.want {
			t.Fatalf("%s keySignInSupported = %v, want %v", tc.id, prov["keySignInSupported"], tc.want)
		}
	}
}

// R10 — with login required, the sign-in POSTs are 401 without a
// session: the Strict-cookie callback page cannot carry the session, so
// the complete call must come from the page itself.
func TestR10KeySignInRequiresSession(t *testing.T) {
	f := newKeyFixture(t, denyAuth{})
	f.seed(t, "or", "https://openrouter.ai/api/v1")

	rec := doKey(t, f.handler, "POST", "/api/providers/or/key-sign-in", "", "", "http://"+keyTestAuthority)
	if rec.Code != 401 {
		t.Fatalf("start without session = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	rec = completeKey(t, f.handler, "or", "sid", `{"code":"c"}`)
	if rec.Code != 401 {
		t.Fatalf("complete without session = %d, want 401: %s", rec.Code, rec.Body.String())
	}
}
