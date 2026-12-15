package appprovider

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// signInRepo is the fake repository the sign-in tests drive: Inspect
// answers a snapshot for every seeded provider — credential included, so
// the signed_in projection reads what the persist path stored — and Save
// records the aggregate's credential the way the real repository's oauth
// path links record and vault.
type signInRepo struct {
	mu        sync.Mutex
	providers map[string]*aggregate.Provider
	creds     map[string]valueobject.Credential
	saveErr   error
	saved     []credSave
}

func newSignInRepo() *signInRepo {
	return &signInRepo{
		providers: map[string]*aggregate.Provider{},
		creds:     map[string]valueobject.Credential{},
	}
}

func (r *signInRepo) addProvider(t *testing.T, id string) {
	t.Helper()
	p, err := aggregate.NewProvider(id, "n-"+id, "https://"+id+".example", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	r.providers[id] = &p
}

func (r *signInRepo) Save(_ context.Context, p *aggregate.Provider) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.saveErr != nil {
		return r.saveErr
	}
	r.providers[p.ID()] = p
	r.creds[p.ID()] = p.Credential()
	r.saved = append(r.saved, credSave{id: p.ID(), c: p.Credential()})
	return nil
}

func (r *signInRepo) SaveCredential(_ context.Context, id string, c valueobject.Credential) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.saveErr != nil {
		return r.saveErr
	}
	r.saved = append(r.saved, credSave{id: id, c: c})
	r.creds[id] = c
	return nil
}

func (r *signInRepo) Load(_ context.Context, id string) (*aggregate.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[id]
	if !ok {
		return nil, apperror.New(apperror.StatusNotFound, "provider not found", nil)
	}
	return p, nil
}

func (r *signInRepo) Inspect(_ context.Context, id string) (drepo.ProviderSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[id]
	if !ok {
		return drepo.ProviderSnapshot{}, apperror.NewNotFoundError("provider "+id, nil)
	}
	return drepo.ProviderSnapshot{
		ID:          id,
		Provider:    p,
		Credential:  r.creds[id],
		KeyResolved: true,
	}, nil
}

func (r *signInRepo) InspectList(context.Context) ([]drepo.ProviderSnapshot, error) { return nil, nil }

func (r *signInRepo) List(context.Context) ([]aggregate.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]aggregate.Provider, 0, len(r.providers))
	for _, p := range r.providers {
		out = append(out, *p)
	}
	return out, nil
}

func (r *signInRepo) Delete(context.Context, string) error { return nil }

func (r *signInRepo) credSaves() []credSave {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]credSave(nil), r.saved...)
}

// stubPoll is one scripted Poll answer — pending, a token, or an error.
type stubPoll struct {
	poll DevicePoll
	err  error
}

// stubAuthorizer is the test vendor: it records every Start and Poll call
// and answers Poll from a script whose last step repeats.
type stubAuthorizer struct {
	mu       sync.Mutex
	starts   int
	polls    int
	startErr error
	dc       DeviceCode
	steps    []stubPoll
	pollIdx  int
}

func (s *stubAuthorizer) Start(context.Context, *aggregate.Provider) (DeviceCode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	return s.dc, s.startErr
}

func (s *stubAuthorizer) Poll(context.Context, *aggregate.Provider, DeviceCode) (DevicePoll, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.polls++
	if len(s.steps) == 0 {
		return DevicePoll{Pending: true}, nil
	}
	i := s.pollIdx
	if i >= len(s.steps) {
		i = len(s.steps) - 1
	}
	if s.pollIdx < len(s.steps) {
		s.pollIdx++
	}
	return s.steps[i].poll, s.steps[i].err
}

func (s *stubAuthorizer) startCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

func (s *stubAuthorizer) pollCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.polls
}

// signInApp wires an app whose DeviceAuthorizerFor delegates to forFn.
func signInApp(repo drepo.Provider, forFn DeviceAuthorizerFor) *ProviderApp {
	return New(repo, nil, nil, nil, forFn, nil, nil)
}

func signInError(t *testing.T, err error) apperror.IAppError {
	t.Helper()
	ae := apperror.As(err)
	if ae == nil {
		t.Fatalf("err = %v, want an apperror", err)
	}
	return ae
}

func signInDC() DeviceCode {
	return DeviceCode{
		DeviceID:        "dev-handle-SENTINEL",
		UserCode:        "ABCD-1234",
		VerificationURL: "https://vendor.example/device",
		Interval:        time.Hour,
		ExpiresAt:       time.Now().Add(15 * time.Minute),
	}
}

// S1 — a provider with no authorizer → 409 with the exact message.
func TestS1StartSignInUnsupported(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return nil, false })
	_, err := app.StartSignIn(context.Background(), "g")
	ae := signInError(t, err)
	if ae.StatusCode() != 409 || ae.Error() != "this provider does not support sign-in" {
		t.Fatalf("err = %d %q, want 409 %q", ae.StatusCode(), ae.Error(), "this provider does not support sign-in")
	}
}

// S1b — no DeviceAuthorizerFor wired at all answers the same 409.
func TestS1bStartSignInNoAuthorizerFunc(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	app := signInApp(repo, nil)
	_, err := app.StartSignIn(context.Background(), "g")
	ae := signInError(t, err)
	if ae.StatusCode() != 409 || ae.Error() != "this provider does not support sign-in" {
		t.Fatalf("err = %d %q, want 409 %q", ae.StatusCode(), ae.Error(), "this provider does not support sign-in")
	}
}

// S2 — a supported provider starts a session: id, user code, URL,
// interval in seconds, and expiry all come back.
func TestS2StartSignInSupported(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubAuthorizer{dc: signInDC()}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(start.SessionID) != 64 {
		t.Fatalf("session id = %q, want 64 hex chars", start.SessionID)
	}
	if start.UserCode != "ABCD-1234" || start.VerificationURL != "https://vendor.example/device" {
		t.Fatalf("start = %+v", start)
	}
	if start.IntervalSeconds != 3600 {
		t.Fatalf("intervalSeconds = %d, want 3600", start.IntervalSeconds)
	}
	if start.ExpiresAt.IsZero() {
		t.Fatal("expiresAt missing")
	}
	if auth.startCount() != 1 {
		t.Fatalf("vendor Start calls = %d, want 1", auth.startCount())
	}
}

// S3 — a pending vendor answer polls to pending; the vendor was called once.
func TestS3PollPending(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubAuthorizer{dc: signInDC()}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != SignInPending || res.Failure != "" || res.Provider != nil {
		t.Fatalf("poll = %+v, want pending", res)
	}
	if auth.pollCount() != 1 {
		t.Fatalf("vendor Poll calls = %d, want 1", auth.pollCount())
	}
}

// S4 — a poll sooner than the interval returns pending without a vendor call.
func TestS4PollInsideIntervalSkipsVendor(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubAuthorizer{dc: signInDC()}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		res, err := app.PollSignIn(context.Background(), "g", start.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != SignInPending {
			t.Fatalf("poll %d = %s, want pending", i+1, res.Status)
		}
	}
	if auth.pollCount() != 1 {
		t.Fatalf("vendor Poll calls = %d, want 1 — the interval gate must skip the vendor", auth.pollCount())
	}
}

// S5 — a token answer signs in: the credential persists as oauth first,
// then the status is signed_in and the provider projection carries it.
func TestS5PollTokenSignsIn(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	token := valueobject.OAuthToken{
		AccessToken:  "AT-SENTINEL-signin",
		RefreshToken: "RT-SENTINEL-signin",
		ExpiresAt:    time.Now().Add(time.Hour),
		Account:      valueobject.OAuthAccount{ID: "acct-1", Email: "owner@example.com", Name: "Owner"},
	}
	auth := &stubAuthorizer{
		dc:    signInDC(),
		steps: []stubPoll{{poll: DevicePoll{Pending: false, Token: token}}},
	}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != SignInSignedIn || res.Failure != "" {
		t.Fatalf("poll = %+v, want signed_in", res)
	}
	if res.Provider == nil {
		t.Fatal("signed_in result must carry the provider")
	}
	if res.Provider.Credential.Kind() != enum.CredentialOAuth {
		t.Fatalf("provider credential kind = %s, want oauth", res.Provider.Credential.Kind())
	}
	if res.Provider.Credential.State(time.Now()) != enum.CredentialSignedIn {
		t.Fatalf("provider credential state = %s, want signed_in", res.Provider.Credential.State(time.Now()))
	}
	saves := repo.credSaves()
	if len(saves) != 1 || saves[0].id != "g" {
		t.Fatalf("credential saves = %+v, want one for g", saves)
	}
	got, ok := saves[0].c.OAuth()
	if !ok || got.AccessToken != token.AccessToken || got.RefreshToken != token.RefreshToken {
		t.Fatalf("stored credential = %+v, want the vendor token", got)
	}
	// A settled session answers its stored status — no second vendor call.
	again, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != SignInSignedIn || again.Provider == nil {
		t.Fatalf("second poll = %+v, want signed_in with provider", again)
	}
	if auth.pollCount() != 1 {
		t.Fatalf("vendor Poll calls = %d, want 1 — a settled session never re-polls", auth.pollCount())
	}
}

// S6 — a save failure after a token arrives returns the error, leaves the
// session pending, and the next eligible poll tries again.
func TestS6SaveFailureStaysPending(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	token := valueobject.OAuthToken{AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour)}
	auth := &stubAuthorizer{
		dc:    DeviceCode{DeviceID: "d", UserCode: "U", VerificationURL: "https://v", Interval: 50 * time.Millisecond, ExpiresAt: time.Now().Add(time.Hour)},
		steps: []stubPoll{{poll: DevicePoll{Pending: false, Token: token}}},
	}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	repo.saveErr = errors.New("vault sealed")
	if _, err := app.PollSignIn(context.Background(), "g", start.SessionID); err == nil {
		t.Fatal("poll with a failing save must return the error")
	}
	// Inside the interval the session still reads pending — the failed
	// save never moved it to signed_in or failed.
	res, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != SignInPending {
		t.Fatalf("status after failed save = %s, want pending", res.Status)
	}
	if auth.pollCount() != 1 {
		t.Fatalf("vendor Poll calls = %d, want 1 — the interval gate held", auth.pollCount())
	}
	// Once the interval passes the vendor is asked again; with the vault
	// healthy the retry persists and signs in.
	repo.saveErr = nil
	time.Sleep(60 * time.Millisecond)
	res, err = app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != SignInSignedIn {
		t.Fatalf("retry status = %s, want signed_in", res.Status)
	}
	if auth.pollCount() != 2 {
		t.Fatalf("vendor Poll calls = %d, want 2", auth.pollCount())
	}
}

// S7 — a session past its expiry reports expired and never calls the vendor.
func TestS7ExpiredSession(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	dc := signInDC()
	dc.ExpiresAt = time.Now().Add(-time.Second)
	auth := &stubAuthorizer{dc: dc}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != SignInExpired {
		t.Fatalf("status = %s, want expired", res.Status)
	}
	if auth.pollCount() != 0 {
		t.Fatalf("vendor Poll calls = %d, want 0", auth.pollCount())
	}
	// The expired session is removed on touch — the next poll is a 404.
	if _, err := app.PollSignIn(context.Background(), "g", start.SessionID); err == nil {
		t.Fatal("poll after expiry removal must 404")
	}
}

// S8 — a terminal vendor error fails the session with the exact message;
// the vendor's own error text never reaches the result.
func TestS8TerminalVendorError(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubAuthorizer{
		dc:    signInDC(),
		steps: []stubPoll{{err: fmt.Errorf("vendor said no: %w", valueobject.ErrSignInRefused)}},
	}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != SignInFailed || res.Failure != "sign-in was refused" {
		t.Fatalf("poll = %+v, want failed/\"sign-in was refused\"", res)
	}
	if res.Provider != nil {
		t.Fatal("failed result must not carry a provider")
	}
	// The session is kept until expiry — a later poll reads the stored
	// failure without another vendor call.
	again, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != SignInFailed || again.Failure != "sign-in was refused" {
		t.Fatalf("second poll = %+v, want the stored failure", again)
	}
	if auth.pollCount() != 1 {
		t.Fatalf("vendor Poll calls = %d, want 1", auth.pollCount())
	}
}

// S9 — a transient vendor error keeps the session pending.
func TestS9TransientVendorError(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubAuthorizer{
		dc:    signInDC(),
		steps: []stubPoll{{err: errors.New("vendor 503: try later")}},
	}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != SignInPending || res.Failure != "" {
		t.Fatalf("poll = %+v, want pending with no failure", res)
	}
	// Pending again on the next in-interval poll — never failed.
	again, err := app.PollSignIn(context.Background(), "g", start.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != SignInPending {
		t.Fatalf("second poll = %s, want pending", again.Status)
	}
}

// S10 — an unknown session id, or one belonging to another provider, is
// the same 404 "sign-in not found".
func TestS10SessionNotFound(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	repo.addProvider(t, "other")
	auth := &stubAuthorizer{dc: signInDC()}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ provider, session string }{
		{"g", "no-such-session"},
		{"other", start.SessionID},
	} {
		_, err := app.PollSignIn(context.Background(), tc.provider, tc.session)
		ae := signInError(t, err)
		if ae.StatusCode() != 404 || ae.Error() != "sign-in not found" {
			t.Fatalf("poll(%s, %s) = %d %q, want 404 \"sign-in not found\"", tc.provider, tc.session, ae.StatusCode(), ae.Error())
		}
	}
}

// S11 — twenty concurrent polls on one session serialize on the session
// mutex: the vendor is called at most once per interval.
func TestS11ConcurrentPollsCallVendorOnce(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubAuthorizer{dc: signInDC()}
	app := signInApp(repo, func(*aggregate.Provider) (DeviceAuthorizer, bool) { return auth, true })
	start, err := app.StartSignIn(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	statuses := make([]SignInStatus, 20)
	errs := make([]error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := app.PollSignIn(context.Background(), "g", start.SessionID)
			statuses[i], errs[i] = res.Status, err
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("poll %d err = %v", i, errs[i])
		}
		if statuses[i] != SignInPending {
			t.Fatalf("poll %d status = %s, want pending", i, statuses[i])
		}
	}
	if auth.pollCount() != 1 {
		t.Fatalf("vendor Poll calls = %d, want at most 1", auth.pollCount())
	}
}

// S12 — signInSupported is false without an authorizer and true when
// DeviceAuthorizerFor answers one, read through the provider projection.
func TestS12SignInSupportedProjection(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "plain")
	repo.addProvider(t, "oauthable")
	auth := &stubAuthorizer{dc: signInDC()}
	forFn := func(p *aggregate.Provider) (DeviceAuthorizer, bool) {
		if p.ID() == "oauthable" {
			return auth, true
		}
		return nil, false
	}
	app := signInApp(repo, forFn)
	plain, err := app.Get(context.Background(), "plain")
	if err != nil {
		t.Fatal(err)
	}
	if plain.SignInSupported {
		t.Fatal("plain provider reports signInSupported")
	}
	oauthable, err := app.Get(context.Background(), "oauthable")
	if err != nil {
		t.Fatal(err)
	}
	if !oauthable.SignInSupported {
		t.Fatal("oauthable provider does not report signInSupported")
	}
}
