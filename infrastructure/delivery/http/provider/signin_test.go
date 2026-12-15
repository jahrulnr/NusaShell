package provider

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// httpStubAuthorizer is the test vendor at the route boundary: Start
// answers a scripted DeviceCode, Poll a scripted DevicePoll — and every
// poll is counted so a test can prove the interval gate held.
type httpStubAuthorizer struct {
	dc      appprovider.DeviceCode
	poll    appprovider.DevicePoll
	pollErr error
	polls   atomic.Int32
}

func (s *httpStubAuthorizer) Start(context.Context, *aggregate.Provider) (appprovider.DeviceCode, error) {
	return s.dc, nil
}

func (s *httpStubAuthorizer) Poll(context.Context, *aggregate.Provider, appprovider.DeviceCode) (appprovider.DevicePoll, error) {
	s.polls.Add(1)
	return s.poll, s.pollErr
}

// signInFixture wires a real app — real repository, real vault — over a
// stub authorizer, with all three provider surfaces mounted.
type signInFixture struct {
	r    *gin.Engine
	app  *appprovider.ProviderApp
	auth *httpStubAuthorizer
}

func newSignInFixture(t *testing.T, auth *httpStubAuthorizer, supported bool) *signInFixture {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	repo := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	forFn := func(p *aggregate.Provider) (appprovider.DeviceAuthorizer, bool) {
		return auth, supported && p.ID() == "g"
	}
	app := appprovider.New(repo, secrets, nil, nil, forFn, nil, nil)
	return &signInFixture{
		r:    router(Deps{Reads: app, Writes: app, SignIn: app}),
		app:  app,
		auth: auth,
	}
}

// seedProvider writes a provider through the real Upsert with no
// credential — the sign-in flow is what gives it one.
func (f *signInFixture) seedProvider(t *testing.T, id string) {
	t.Helper()
	in := appprovider.ProviderInput{
		ID: id, Name: id, Style: enum.StyleCompletion, Endpoint: "https://" + id + ".example",
	}
	if _, err := f.app.Upsert(context.Background(), in); err != nil {
		t.Fatalf("seed upsert: %v", err)
	}
}

func signInDCFixture() appprovider.DeviceCode {
	return appprovider.DeviceCode{
		// A nanosecond interval keeps every test poll eligible — the
		// route tests are about the wire shape, not the gate (S4/S11
		// prove that at the application layer).
		DeviceID:        "DEV-SENTINEL-device-handle",
		UserCode:        "ABCD-1234",
		VerificationURL: "https://vendor.example/device",
		Interval:        time.Nanosecond,
		ExpiresAt:       time.Now().Add(15 * time.Minute),
	}
}

func startSignIn(t *testing.T, r *gin.Engine, id string) (int, *httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := do(r, "POST", "/api/providers/"+id+"/sign-in")
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("start body not json: %v — %s", err, rec.Body.String())
	}
	return rec.Code, rec, body
}

// S14 — the routes render through the handlers: POST answers 202 with
// the session fields, GET reports the status shape, and signed_in embeds
// the provider projection.
func TestS14SignInRoutes(t *testing.T) {
	auth := &httpStubAuthorizer{
		dc:   signInDCFixture(),
		poll: appprovider.DevicePoll{Pending: true},
	}
	f := newSignInFixture(t, auth, true)
	f.seedProvider(t, "g")
	f.seedProvider(t, "plain")

	code, rec, body := startSignIn(t, f.r, "g")
	if code != 202 {
		t.Fatalf("POST sign-in = %d: %s", code, rec.Body.String())
	}
	sid, _ := body["signInId"].(string)
	if len(sid) != 64 {
		t.Fatalf("signInId = %q, want 64 hex chars", sid)
	}
	if body["userCode"] != "ABCD-1234" || body["verificationUrl"] != "https://vendor.example/device" {
		t.Fatalf("start body = %v", body)
	}
	if body["intervalSeconds"] != float64(1) {
		t.Fatalf("intervalSeconds = %v, want 1", body["intervalSeconds"])
	}
	if body["expiresAt"] == nil || body["expiresAt"] == "" {
		t.Fatalf("expiresAt missing: %v", body)
	}

	// Pending first — the stub has not been given a token yet.
	rec = do(f.r, "GET", "/api/providers/g/sign-in/"+sid)
	if rec.Code != 200 {
		t.Fatalf("GET sign-in = %d: %s", rec.Code, rec.Body.String())
	}
	var st map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st["status"] != "pending" {
		t.Fatalf("status = %v, want pending", st)
	}
	if _, present := st["provider"]; present {
		t.Fatalf("pending must not carry a provider: %v", st)
	}
	if _, present := st["failure"]; present {
		t.Fatalf("pending must not carry a failure: %v", st)
	}

	// The vendor answers with a token — the next poll signs in and the
	// provider arrives with its credential object.
	auth.poll = appprovider.DevicePoll{Pending: false, Token: valueobject.OAuthToken{
		AccessToken:  "AT-SENTINEL-route",
		RefreshToken: "RT-SENTINEL-route",
		ExpiresAt:    time.Now().Add(time.Hour),
		Account:      valueobject.OAuthAccount{Email: "owner@example.com", Name: "Owner"},
	}}
	rec = do(f.r, "GET", "/api/providers/g/sign-in/"+sid)
	if rec.Code != 200 {
		t.Fatalf("GET sign-in after token = %d: %s", rec.Code, rec.Body.String())
	}
	st = map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st["status"] != "signed_in" {
		t.Fatalf("status = %v, want signed_in (%s)", st["status"], rec.Body.String())
	}
	prov, ok := st["provider"].(map[string]any)
	if !ok {
		t.Fatalf("signed_in must carry the provider: %s", rec.Body.String())
	}
	cred, _ := prov["credential"].(map[string]any)
	if cred["kind"] != "oauth" || cred["state"] != "signed_in" {
		t.Fatalf("embedded credential = %v", cred)
	}
	if prov["signInSupported"] != true {
		t.Fatalf("embedded provider signInSupported = %v", prov["signInSupported"])
	}

	// An unknown session and a session under another provider id are the
	// same 404 "sign-in not found".
	for _, path := range []string{
		"/api/providers/g/sign-in/no-such-session",
		"/api/providers/plain/sign-in/" + sid,
	} {
		rec = do(f.r, "GET", path)
		if rec.Code != 404 {
			t.Fatalf("GET %s = %d, want 404: %s", path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "sign-in not found") {
			t.Fatalf("GET %s body = %s, want \"sign-in not found\"", path, rec.Body.String())
		}
	}

	// A provider without an authorizer answers 409 with the exact message.
	rec = do(f.r, "POST", "/api/providers/plain/sign-in")
	if rec.Code != 409 {
		t.Fatalf("POST unsupported = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "this provider does not support sign-in") {
		t.Fatalf("409 body = %s", rec.Body.String())
	}
}

// S13 — redaction: the device handle and every token string seeded with
// sentinel values appear in no response body. The user code, the
// verification URL, and the account email appear by design.
func TestS13SignInRedaction(t *testing.T) {
	const (
		device    = "DEV-SENTINEL-device-handle"
		access    = "AT-SENTINEL-route"
		refresh   = "RT-SENTINEL-route"
		email     = "owner-SENTINEL@example.com"
		verifyURL = "https://vendor.example/device"
	)
	auth := &httpStubAuthorizer{
		dc: signInDCFixture(),
		poll: appprovider.DevicePoll{Pending: false, Token: valueobject.OAuthToken{
			AccessToken:  access,
			RefreshToken: refresh,
			ExpiresAt:    time.Now().Add(time.Hour),
			Account:      valueobject.OAuthAccount{Email: email, Name: "Owner"},
		}},
	}
	f := newSignInFixture(t, auth, true)
	f.seedProvider(t, "g")

	var bodies []string
	rec := do(f.r, "POST", "/api/providers/g/sign-in")
	if rec.Code != 202 {
		t.Fatalf("POST sign-in = %d: %s", rec.Code, rec.Body.String())
	}
	bodies = append(bodies, rec.Body.String())
	var start map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil {
		t.Fatal(err)
	}
	sid, _ := start["signInId"].(string)

	rec = do(f.r, "GET", "/api/providers/g/sign-in/"+sid)
	if rec.Code != 200 {
		t.Fatalf("GET sign-in = %d: %s", rec.Code, rec.Body.String())
	}
	bodies = append(bodies, rec.Body.String())

	// The provider read itself is part of the surface the credential
	// crosses — it must not leak the token either.
	rec = do(f.r, "GET", "/api/providers/g")
	if rec.Code != 200 {
		t.Fatalf("GET provider = %d: %s", rec.Code, rec.Body.String())
	}
	bodies = append(bodies, rec.Body.String())

	for _, leak := range []string{device, access, refresh, "secret:provider", "env:"} {
		for _, b := range bodies {
			if strings.Contains(b, leak) {
				t.Fatalf("response leaks %q: %s", leak, b)
			}
		}
	}
	// The owner-facing strings are the only vendor values allowed out.
	joined := strings.Join(bodies, "\n")
	if !strings.Contains(joined, "ABCD-1234") || !strings.Contains(joined, verifyURL) {
		t.Fatalf("owner-facing code/URL missing from responses: %s", joined)
	}
	if !strings.Contains(joined, email) {
		t.Fatalf("account email missing from the signed_in provider: %s", joined)
	}
}
