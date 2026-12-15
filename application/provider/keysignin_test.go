package appprovider

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// stubKeyAuthorizer is the test vendor for browser key sign-in: it records
// the callback URL, the exchanged code and verifier, and answers from
// scripted fields.
type stubKeyAuthorizer struct {
	mu           sync.Mutex
	flows        int
	exchanges    int
	callbackURL  string
	flow         KeyFlow
	flowErr      error
	key          string
	exchErr      error
	lastCode     string
	lastVerifier string
}

func (s *stubKeyAuthorizer) NewFlow(callbackURL string) (KeyFlow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flows++
	s.callbackURL = callbackURL
	return s.flow, s.flowErr
}

func (s *stubKeyAuthorizer) Exchange(_ context.Context, code, codeVerifier string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exchanges++
	s.lastCode = code
	s.lastVerifier = codeVerifier
	return s.key, s.exchErr
}

func (s *stubKeyAuthorizer) exchangeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exchanges
}

// keySignInApp wires an app whose KeyAuthorizerFor delegates to forFn. The
// secret store is real — CompleteKeySignIn persists through Upsert, whose
// literal-key path requires one.
func keySignInApp(repo drepo.Provider, secrets drepo.SecretStore, forFn KeyAuthorizerFor) *ProviderApp {
	return New(repo, secrets, nil, nil, nil, forFn, nil)
}

func keySignInSecrets(t *testing.T) drepo.SecretStore {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	return secrets
}

func keySignInFlow() KeyFlow {
	return KeyFlow{
		AuthorizeURL: "https://vendor.example/auth?code_challenge=CHALLENGE",
		CodeVerifier: "VERIFIER-SENTINEL",
	}
}

// K1 — a supported provider starts a consent: the authorize URL comes from
// the vendor flow, expiry is about now+10min, and callbackFor saw the
// minted session id.
func TestK1StartKeySignInSupported(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	secrets := keySignInSecrets(t)
	auth := &stubKeyAuthorizer{flow: keySignInFlow()}
	app := keySignInApp(repo, secrets, func(*aggregate.Provider) (KeyAuthorizer, bool) { return auth, true })

	var sessionID, callbackURL string
	start, err := app.StartKeySignIn(context.Background(), "g", func(sid string) string {
		sessionID = sid
		callbackURL = "https://nusa.example/cb/" + sid
		return callbackURL
	})
	if err != nil {
		t.Fatal(err)
	}
	if start.AuthorizeURL != keySignInFlow().AuthorizeURL {
		t.Fatalf("authorizeURL = %q", start.AuthorizeURL)
	}
	if len(sessionID) != 64 {
		t.Fatalf("session id = %q, want 64 hex chars", sessionID)
	}
	if auth.callbackURL != callbackURL {
		t.Fatalf("vendor saw callback %q, want %q", auth.callbackURL, callbackURL)
	}
	remaining := time.Until(start.ExpiresAt)
	if remaining > KeySignInTTL || remaining <= KeySignInTTL-time.Minute {
		t.Fatalf("expiresAt is %v out, want about now+%v", remaining, KeySignInTTL)
	}
}

// K2 — a provider with no key authorizer → 409 with the exact message.
func TestK2StartKeySignInUnsupported(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	app := keySignInApp(repo, keySignInSecrets(t), func(*aggregate.Provider) (KeyAuthorizer, bool) { return nil, false })
	_, err := app.StartKeySignIn(context.Background(), "g", func(string) string { return "cb" })
	ae := signInError(t, err)
	if ae.StatusCode() != 409 || ae.Error() != "this provider does not support key sign-in" {
		t.Fatalf("err = %d %q, want 409 %q", ae.StatusCode(), ae.Error(), "this provider does not support key sign-in")
	}
}

// K3 — a callback with a code signs in: Exchange got the flow's verifier,
// and the provider's stored credential is an api key holding the exchanged
// value in the vault.
func TestK3CompleteKeySignInSignsIn(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	secrets := keySignInSecrets(t)
	auth := &stubKeyAuthorizer{flow: keySignInFlow(), key: "sk-or-exchanged-SENTINEL"}
	app := keySignInApp(repo, secrets, func(*aggregate.Provider) (KeyAuthorizer, bool) { return auth, true })

	var sessionID string
	if _, err := app.StartKeySignIn(context.Background(), "g", func(sid string) string {
		sessionID = sid
		return "cb"
	}); err != nil {
		t.Fatal(err)
	}
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, "the-code"); got != KeySignInSignedIn {
		t.Fatalf("complete = %s, want signed_in", got)
	}
	if auth.lastVerifier != "VERIFIER-SENTINEL" || auth.lastCode != "the-code" {
		t.Fatalf("exchange got code=%q verifier=%q", auth.lastCode, auth.lastVerifier)
	}
	snap, err := repo.Inspect(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Credential.Kind() != enum.CredentialAPIKey {
		t.Fatalf("stored credential kind = %v, want api_key", snap.Credential.Kind())
	}
	if got, _ := secrets.Get(context.Background(), "provider/g/api_key"); got != "sk-or-exchanged-SENTINEL" {
		t.Fatalf("vaulted key = %q, want the exchanged key", got)
	}
}

// K4 — the session is single use: a second Complete is expired and the
// vendor is not asked again.
func TestK4CompleteKeySignInSingleUse(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubKeyAuthorizer{flow: keySignInFlow(), key: "sk-or-k4"}
	app := keySignInApp(repo, keySignInSecrets(t), func(*aggregate.Provider) (KeyAuthorizer, bool) { return auth, true })

	var sessionID string
	if _, err := app.StartKeySignIn(context.Background(), "g", func(sid string) string {
		sessionID = sid
		return "cb"
	}); err != nil {
		t.Fatal(err)
	}
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, "c1"); got != KeySignInSignedIn {
		t.Fatalf("first complete = %s, want signed_in", got)
	}
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, "c1"); got != KeySignInExpired {
		t.Fatalf("second complete = %s, want expired", got)
	}
	if auth.exchangeCount() != 1 {
		t.Fatalf("exchange calls = %d, want 1", auth.exchangeCount())
	}
}

// K5 — an empty code cancels; the session is still consumed.
func TestK5CompleteKeySignInCancelled(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubKeyAuthorizer{flow: keySignInFlow(), key: "sk-or-k5"}
	app := keySignInApp(repo, keySignInSecrets(t), func(*aggregate.Provider) (KeyAuthorizer, bool) { return auth, true })

	var sessionID string
	if _, err := app.StartKeySignIn(context.Background(), "g", func(sid string) string {
		sessionID = sid
		return "cb"
	}); err != nil {
		t.Fatal(err)
	}
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, ""); got != KeySignInCancelled {
		t.Fatalf("complete = %s, want cancelled", got)
	}
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, "late-code"); got != KeySignInExpired {
		t.Fatalf("second complete = %s, want expired", got)
	}
	if auth.exchangeCount() != 0 {
		t.Fatalf("exchange calls = %d, want 0", auth.exchangeCount())
	}
}

// K6 — an exchange failure is failed and the stored credential is
// unchanged.
func TestK6CompleteKeySignInExchangeFails(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubKeyAuthorizer{flow: keySignInFlow(), exchErr: errors.New("vendor refused")}
	app := keySignInApp(repo, keySignInSecrets(t), func(*aggregate.Provider) (KeyAuthorizer, bool) { return auth, true })

	var sessionID string
	if _, err := app.StartKeySignIn(context.Background(), "g", func(sid string) string {
		sessionID = sid
		return "cb"
	}); err != nil {
		t.Fatal(err)
	}
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, "bad-code"); got != KeySignInFailed {
		t.Fatalf("complete = %s, want failed", got)
	}
	snap, err := repo.Inspect(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Credential.Kind() != enum.CredentialNone {
		t.Fatalf("stored credential kind = %v, want none — a failed exchange writes nothing", snap.Credential.Kind())
	}
}

// K7 — a session past its expiry is expired even with a code.
func TestK7CompleteKeySignInExpired(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubKeyAuthorizer{flow: keySignInFlow(), key: "sk-or-k7"}
	app := keySignInApp(repo, keySignInSecrets(t), func(*aggregate.Provider) (KeyAuthorizer, bool) { return auth, true })

	var sessionID string
	if _, err := app.StartKeySignIn(context.Background(), "g", func(sid string) string {
		sessionID = sid
		return "cb"
	}); err != nil {
		t.Fatal(err)
	}
	app.signInMu.Lock()
	app.keySignIns[sessionID].expiresAt = time.Now().Add(-time.Second)
	app.signInMu.Unlock()
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, "code"); got != KeySignInExpired {
		t.Fatalf("complete = %s, want expired", got)
	}
	if auth.exchangeCount() != 0 {
		t.Fatalf("exchange calls = %d, want 0", auth.exchangeCount())
	}
}

// K8 — a callback addressed to another provider consumes the session and
// answers expired.
func TestK8CompleteKeySignInProviderMismatch(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	repo.addProvider(t, "other")
	auth := &stubKeyAuthorizer{flow: keySignInFlow(), key: "sk-or-k8"}
	app := keySignInApp(repo, keySignInSecrets(t), func(*aggregate.Provider) (KeyAuthorizer, bool) { return auth, true })

	var sessionID string
	if _, err := app.StartKeySignIn(context.Background(), "g", func(sid string) string {
		sessionID = sid
		return "cb"
	}); err != nil {
		t.Fatal(err)
	}
	if got := app.CompleteKeySignIn(context.Background(), "other", sessionID, "code"); got != KeySignInExpired {
		t.Fatalf("complete = %s, want expired", got)
	}
	// The session was consumed — the rightful provider's retry finds nothing.
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, "code"); got != KeySignInExpired {
		t.Fatalf("retry complete = %s, want expired", got)
	}
	if auth.exchangeCount() != 0 {
		t.Fatalf("exchange calls = %d, want 0", auth.exchangeCount())
	}
}

// K9 — the authorizer seam is consulted again at complete: one removed
// between start and callback fails the sign-in.
func TestK9CompleteKeySignInAuthorizerRemoved(t *testing.T) {
	repo := newSignInRepo()
	repo.addProvider(t, "g")
	auth := &stubKeyAuthorizer{flow: keySignInFlow(), key: "sk-or-k9"}
	var wired bool
	app := keySignInApp(repo, keySignInSecrets(t), func(*aggregate.Provider) (KeyAuthorizer, bool) {
		return auth, wired
	})

	wired = true
	var sessionID string
	if _, err := app.StartKeySignIn(context.Background(), "g", func(sid string) string {
		sessionID = sid
		return "cb"
	}); err != nil {
		t.Fatal(err)
	}
	wired = false
	if got := app.CompleteKeySignIn(context.Background(), "g", sessionID, "code"); got != KeySignInFailed {
		t.Fatalf("complete = %s, want failed", got)
	}
	if auth.exchangeCount() != 0 {
		t.Fatalf("exchange calls = %d, want 0", auth.exchangeCount())
	}
}
