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
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// credSave records one SaveCredential call in order.
type credSave struct {
	id string
	c  valueobject.Credential
}

// credRepo is the fake repository CredentialFor tests drive: Load answers
// a fresh aggregate hydrated from the stored credential, SaveCredential
// records the write and rotates the stored credential, and the counters
// prove which seams a case did or did not touch.
type credRepo struct {
	mu      sync.Mutex
	creds   map[string]valueobject.Credential
	saved   []credSave
	saveErr error
	loads   int
}

func newCredRepo() *credRepo {
	return &credRepo{creds: map[string]valueobject.Credential{}}
}

func (r *credRepo) Save(context.Context, *aggregate.Provider) error { return nil }

func (r *credRepo) SaveCredential(_ context.Context, id string, c valueobject.Credential) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.saveErr != nil {
		return r.saveErr
	}
	r.saved = append(r.saved, credSave{id: id, c: c})
	r.creds[id] = c
	return nil
}

func (r *credRepo) Load(_ context.Context, id string) (*aggregate.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loads++
	c, ok := r.creds[id]
	if !ok {
		return nil, apperror.New(apperror.StatusNotFound, "provider not found", nil)
	}
	p, err := aggregate.NewProvider(id, "n", "https://x", enum.StyleCompletion)
	if err != nil {
		return nil, err
	}
	p.SetCredential(c)
	return &p, nil
}

func (r *credRepo) Inspect(context.Context, string) (drepo.ProviderSnapshot, error) {
	return drepo.ProviderSnapshot{}, apperror.New(apperror.StatusNotFound, "provider not found", nil)
}

func (r *credRepo) InspectList(context.Context) ([]drepo.ProviderSnapshot, error) { return nil, nil }

func (r *credRepo) List(context.Context) ([]aggregate.Provider, error) { return nil, nil }

func (r *credRepo) Delete(context.Context, string) error { return nil }

// credSaves returns the recorded SaveCredential calls.
func (r *credRepo) credSaves() []credSave {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]credSave(nil), r.saved...)
}

func (r *credRepo) loadCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loads
}

// fakeRefresher counts calls and delegates to fn.
type fakeRefresher struct {
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, p *aggregate.Provider, t valueobject.OAuthToken) (valueobject.OAuthToken, error)
}

func (f *fakeRefresher) Refresh(ctx context.Context, p *aggregate.Provider, t valueobject.OAuthToken) (valueobject.OAuthToken, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return f.fn(ctx, p, t)
}

func (f *fakeRefresher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func credProvider(t *testing.T, c valueobject.Credential) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCredential(c)
	return &p
}

func credToken(expires time.Time) valueobject.OAuthToken {
	return valueobject.OAuthToken{
		AccessToken:  "at-old",
		RefreshToken: "rt-old",
		ExpiresAt:    expires,
		Account:      valueobject.OAuthAccount{ID: "acct-1", Email: "a@example.com", Name: "A"},
	}
}

// freshToken is what a successful refresh returns: rotated material, same
// account identity.
func freshToken() valueobject.OAuthToken {
	return valueobject.OAuthToken{
		AccessToken:  "at-new",
		RefreshToken: "rt-new",
		ExpiresAt:    time.Now().Add(time.Hour),
		Account:      valueobject.OAuthAccount{ID: "acct-1", Email: "a@example.com", Name: "A"},
	}
}

func credAppError(t *testing.T, err error) apperror.IAppError {
	t.Helper()
	ae := apperror.As(err)
	if ae == nil {
		t.Fatalf("err = %v, want an apperror", err)
	}
	return ae
}

// A1: an api key answers its Bearer directly — no refresh, no reload.
func TestCredentialForAPIKey(t *testing.T) {
	repo := newCredRepo()
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		t.Fatal("refresher called for an api key")
		return valueobject.OAuthToken{}, nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)

	b, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.NewAPIKeyCredential("sk-live")), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Token != "sk-live" || b.AccountID != "" {
		t.Fatalf("bearer = %+v", b)
	}
	if ref.callCount() != 0 || repo.loadCount() != 0 {
		t.Fatalf("refresher=%d loads=%d, want 0/0", ref.callCount(), repo.loadCount())
	}
}

// A2: an oauth token outside the refresh margin answers its access token —
// no refresh, no reload.
func TestCredentialForOAuthOutsideMargin(t *testing.T) {
	repo := newCredRepo()
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		t.Fatal("refresher called outside the margin")
		return valueobject.OAuthToken{}, nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)
	tok := credToken(time.Now().Add(time.Hour))

	b, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.NewOAuthCredential(tok)), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Token != tok.AccessToken || b.AccountID != tok.Account.ID {
		t.Fatalf("bearer = %+v", b)
	}
	if ref.callCount() != 0 || repo.loadCount() != 0 {
		t.Fatalf("refresher=%d loads=%d, want 0/0", ref.callCount(), repo.loadCount())
	}
}

// A3: an expiring token refreshes once — the refresher runs, the new
// credential is persisted before CredentialFor returns, and the Bearer
// carries the new access token.
func TestCredentialForRefreshesExpiringToken(t *testing.T) {
	repo := newCredRepo()
	tok := credToken(time.Now().Add(2 * time.Minute))
	repo.creds["g"] = valueobject.NewOAuthCredential(tok)
	fresh := freshToken()
	ref := &fakeRefresher{fn: func(_ context.Context, _ *aggregate.Provider, got valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		if got.AccessToken != tok.AccessToken || got.RefreshToken != tok.RefreshToken {
			t.Fatalf("refresher got %+v, want the stored token", got)
		}
		return fresh, nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)

	b, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.NewOAuthCredential(tok)), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Token != fresh.AccessToken || b.AccountID != fresh.Account.ID {
		t.Fatalf("bearer = %+v, want the refreshed token", b)
	}
	if ref.callCount() != 1 {
		t.Fatalf("refresher calls = %d, want 1", ref.callCount())
	}
	saves := repo.credSaves()
	if len(saves) != 1 || saves[0].id != "g" {
		t.Fatalf("SaveCredential calls = %+v, want one for g", saves)
	}
	stored, ok := saves[0].c.OAuth()
	if !ok || stored.AccessToken != fresh.AccessToken || stored.RefreshToken != fresh.RefreshToken {
		t.Fatalf("stored credential = %+v, want the refreshed token", saves[0].c)
	}
}

// A4: twenty concurrent calls on an expiring token share one refresh — the
// per-id lock plus the reload leave exactly one refresher call.
func TestCredentialForConcurrentRefresh(t *testing.T) {
	repo := newCredRepo()
	tok := credToken(time.Now().Add(2 * time.Minute))
	repo.creds["g"] = valueobject.NewOAuthCredential(tok)
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		return freshToken(), nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)
	p := credProvider(t, valueobject.NewOAuthCredential(tok))

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := app.CredentialFor(context.Background(), p, "")
			if err == nil && b.Token != freshToken().AccessToken {
				t.Errorf("bearer token = %q, want the refreshed one", b.Token)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if ref.callCount() != 1 {
		t.Fatalf("refresher calls = %d, want exactly 1", ref.callCount())
	}
}

// A5: a revoked refresh token persists Revoked and answers the stable
// needs-sign-in error — the second call fails the same way without
// refreshing again.
func TestCredentialForRevokedRefresh(t *testing.T) {
	repo := newCredRepo()
	tok := credToken(time.Now().Add(2 * time.Minute))
	repo.creds["g"] = valueobject.NewOAuthCredential(tok)
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		return valueobject.OAuthToken{}, valueobject.ErrRefreshRevoked
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)
	p := credProvider(t, valueobject.NewOAuthCredential(tok))

	_, err := app.CredentialFor(t.Context(), p, "")
	ae := credAppError(t, err)
	if ae.StatusCode() != 401 || ae.Code() != ErrCodeProviderNeedsSignIn ||
		ae.Error() != "sign in again to use this provider" {
		t.Fatalf("err = %d %q %q", ae.StatusCode(), ae.Code(), ae.Error())
	}
	saves := repo.credSaves()
	if len(saves) != 1 {
		t.Fatalf("SaveCredential calls = %d, want 1", len(saves))
	}
	stored, ok := saves[0].c.OAuth()
	if !ok || !stored.Revoked {
		t.Fatalf("stored credential = %+v, want revoked", saves[0].c)
	}

	_, err = app.CredentialFor(t.Context(), p, "")
	ae = credAppError(t, err)
	if ae.StatusCode() != 401 || ae.Code() != ErrCodeProviderNeedsSignIn {
		t.Fatalf("second err = %d %q", ae.StatusCode(), ae.Code())
	}
	if ref.callCount() != 1 {
		t.Fatalf("refresher calls = %d, want 1", ref.callCount())
	}
}

// A6: a plain refresh failure is a 503 that stores nothing — the stored
// token is unchanged and the next call refreshes again.
func TestCredentialForRefreshFailure(t *testing.T) {
	repo := newCredRepo()
	tok := credToken(time.Now().Add(2 * time.Minute))
	repo.creds["g"] = valueobject.NewOAuthCredential(tok)
	fail := errors.New("vendor unreachable")
	attempts := 0
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		attempts++
		if attempts == 1 {
			return valueobject.OAuthToken{}, fail
		}
		return freshToken(), nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)
	p := credProvider(t, valueobject.NewOAuthCredential(tok))

	_, err := app.CredentialFor(t.Context(), p, "")
	ae := credAppError(t, err)
	if ae.StatusCode() != 503 || ae.Error() != "sign-in refresh failed; try again" {
		t.Fatalf("err = %d %q", ae.StatusCode(), ae.Error())
	}
	if len(repo.credSaves()) != 0 {
		t.Fatalf("SaveCredential calls = %+v, want none", repo.credSaves())
	}

	b, err := app.CredentialFor(t.Context(), p, "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Token != freshToken().AccessToken {
		t.Fatalf("bearer = %+v, want the recovered token", b)
	}
	if ref.callCount() != 2 {
		t.Fatalf("refresher calls = %d, want 2", ref.callCount())
	}
}

// A7: a non-empty account id is refused before any repository or refresher
// work — multiple accounts are not available yet.
func TestCredentialForAccountIDRefused(t *testing.T) {
	repo := newCredRepo()
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		t.Fatal("refresher called for a refused account")
		return valueobject.OAuthToken{}, nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)
	tok := credToken(time.Now().Add(2 * time.Minute))

	_, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.NewOAuthCredential(tok)), "acct-2")
	ae := credAppError(t, err)
	if ae.StatusCode() != 400 || ae.Error() != "multiple accounts are not available yet" {
		t.Fatalf("err = %d %q", ae.StatusCode(), ae.Error())
	}
	if ref.callCount() != 0 || repo.loadCount() != 0 || len(repo.credSaves()) != 0 {
		t.Fatalf("refresher=%d loads=%d saves=%d, want 0/0/0",
			ref.callCount(), repo.loadCount(), len(repo.credSaves()))
	}
}

// A8: a needed refresh with no refresher wired is a 503 — refresh is
// unavailable, not a generic failure.
func TestCredentialForRefreshUnavailable(t *testing.T) {
	repo := newCredRepo()
	tok := credToken(time.Now().Add(2 * time.Minute))
	repo.creds["g"] = valueobject.NewOAuthCredential(tok)
	app := New(repo, nil, nil, nil, nil, nil, nil)

	_, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.NewOAuthCredential(tok)), "")
	ae := credAppError(t, err)
	if ae.StatusCode() != 503 || ae.Error() != "oauth refresh is unavailable" {
		t.Fatalf("err = %d %q", ae.StatusCode(), ae.Error())
	}
	if len(repo.credSaves()) != 0 {
		t.Fatalf("SaveCredential calls = %+v, want none", repo.credSaves())
	}
}

// A9: a refresher that does not restate the account keeps the stored
// identity — the persisted credential merges the empty fields forward.
func TestCredentialForRefreshKeepsAccount(t *testing.T) {
	repo := newCredRepo()
	tok := credToken(time.Now().Add(2 * time.Minute))
	repo.creds["g"] = valueobject.NewOAuthCredential(tok)
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		return valueobject.OAuthToken{
			AccessToken:  "at-new",
			RefreshToken: "rt-new",
			ExpiresAt:    time.Now().Add(time.Hour),
		}, nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)

	if _, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.NewOAuthCredential(tok)), ""); err != nil {
		t.Fatal(err)
	}
	saves := repo.credSaves()
	if len(saves) != 1 {
		t.Fatalf("SaveCredential calls = %d, want 1", len(saves))
	}
	stored, ok := saves[0].c.OAuth()
	if !ok {
		t.Fatalf("stored credential kind = %v, want oauth", saves[0].c.Kind())
	}
	if stored.Account != tok.Account {
		t.Fatalf("stored account = %+v, want %+v", stored.Account, tok.Account)
	}
}

// A10: a failed SaveCredential after a successful refresh surfaces the
// error — no Bearer is returned for a token that was not persisted.
func TestCredentialForSaveFailure(t *testing.T) {
	repo := newCredRepo()
	tok := credToken(time.Now().Add(2 * time.Minute))
	repo.creds["g"] = valueobject.NewOAuthCredential(tok)
	repo.saveErr = errors.New("vault write failed")
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		return freshToken(), nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)

	b, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.NewOAuthCredential(tok)), "")
	if err == nil {
		t.Fatalf("bearer = %+v, want the save error", b)
	}
	if b.Token != "" {
		t.Fatalf("bearer = %+v, want empty on failure", b)
	}
}

// A11: no credential answers an empty Bearer — callers send no key, which
// is the provider's own refusal to surface, not a local error.
func TestCredentialForNone(t *testing.T) {
	repo := newCredRepo()
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		t.Fatal("refresher called for an unset credential")
		return valueobject.OAuthToken{}, nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)

	b, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.Credential{}), "")
	if err != nil {
		t.Fatal(err)
	}
	if b != (Bearer{}) {
		t.Fatalf("bearer = %+v, want empty", b)
	}
	if ref.callCount() != 0 || repo.loadCount() != 0 {
		t.Fatalf("refresher=%d loads=%d, want 0/0", ref.callCount(), repo.loadCount())
	}
}

// A12: an expired sign-in with no refresh token is needs-sign-in — the
// stable 401 answers before any lock, reload, or refresher work.
func TestCredentialForNeedsSignIn(t *testing.T) {
	repo := newCredRepo()
	tok := credToken(time.Now().Add(-time.Hour))
	tok.RefreshToken = ""
	ref := &fakeRefresher{fn: func(context.Context, *aggregate.Provider, valueobject.OAuthToken) (valueobject.OAuthToken, error) {
		t.Fatal("refresher called for a dead credential")
		return valueobject.OAuthToken{}, nil
	}}
	app := New(repo, nil, nil, ref, nil, nil, nil)

	_, err := app.CredentialFor(t.Context(), credProvider(t, valueobject.NewOAuthCredential(tok)), "")
	ae := credAppError(t, err)
	if ae.StatusCode() != 401 || ae.Code() != ErrCodeProviderNeedsSignIn ||
		ae.Error() != "sign in again to use this provider" {
		t.Fatalf("err = %d %q %q", ae.StatusCode(), ae.Code(), ae.Error())
	}
	if ref.callCount() != 0 || repo.loadCount() != 0 {
		t.Fatalf("refresher=%d loads=%d, want 0/0", ref.callCount(), repo.loadCount())
	}
}

// fakeCloud records AccessToken calls and delegates to fn.
type fakeCloud struct {
	mu    sync.Mutex
	calls []cloudCall
	fn    func(ctx context.Context, source valueobject.CloudIdentitySource, saJSON string) (string, error)
}

type cloudCall struct {
	source valueobject.CloudIdentitySource
	saJSON string
}

func (f *fakeCloud) AccessToken(ctx context.Context, source valueobject.CloudIdentitySource, saJSON string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, cloudCall{source: source, saJSON: saJSON})
	f.mu.Unlock()
	return f.fn(ctx, source, saJSON)
}

func (f *fakeCloud) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// C1: an adc cloud identity asks the token port with no document — the
// machine's default chain answers, and the Bearer carries the minted token.
func TestCredentialForCloudADC(t *testing.T) {
	repo := newCredRepo()
	cloud := &fakeCloud{fn: func(context.Context, valueobject.CloudIdentitySource, string) (string, error) {
		return "ya29.minted", nil
	}}
	app := New(repo, nil, nil, nil, nil, nil, cloud)
	cred, err := valueobject.NewCloudIdentityCredential(valueobject.CloudSourceADC, "")
	if err != nil {
		t.Fatal(err)
	}

	b, err := app.CredentialFor(t.Context(), credProvider(t, cred), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Token != "ya29.minted" || b.AccountID != "" {
		t.Fatalf("bearer = %+v", b)
	}
	if cloud.callCount() != 1 || cloud.calls[0].source != valueobject.CloudSourceADC || cloud.calls[0].saJSON != "" {
		t.Fatalf("cloud calls = %+v", cloud.calls)
	}
}

// C2: a service-account identity resolves its JSON through the vault on
// every call and hands the document to the token port — the record itself
// only ever names the entry.
func TestCredentialForCloudServiceAccount(t *testing.T) {
	repo := newCredRepo()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	const saJSON = `{"type":"service_account","client_email":"w@p.iam.gserviceaccount.com"}`
	if err := secrets.Set(t.Context(), "provider/g/cloud_identity", saJSON); err != nil {
		t.Fatal(err)
	}
	cloud := &fakeCloud{fn: func(_ context.Context, source valueobject.CloudIdentitySource, saJSON string) (string, error) {
		if source != valueobject.CloudSourceServiceAccount {
			t.Fatalf("source = %q", source)
		}
		if saJSON == "" || saJSON[0] != '{' {
			t.Fatalf("saJSON not passed through: %q", saJSON)
		}
		return "ya29.sa", nil
	}}
	app := New(repo, secrets, nil, nil, nil, nil, cloud)
	cred, err := valueobject.NewCloudIdentityCredential(valueobject.CloudSourceServiceAccount, "provider/g/cloud_identity")
	if err != nil {
		t.Fatal(err)
	}

	b, err := app.CredentialFor(t.Context(), credProvider(t, cred), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Token != "ya29.sa" {
		t.Fatalf("bearer = %+v", b)
	}
	if cloud.callCount() != 1 {
		t.Fatalf("cloud calls = %d", cloud.callCount())
	}
}

// C3: a token-source failure — no ADC, rejected document, refused refresh —
// is the one needs-sign-in refusal carrying the exact owner-facing text.
func TestCredentialForCloudIdentityFailure(t *testing.T) {
	repo := newCredRepo()
	cloud := &fakeCloud{fn: func(context.Context, valueobject.CloudIdentitySource, string) (string, error) {
		return "", errors.New("could not find default credentials")
	}}
	app := New(repo, nil, nil, nil, nil, nil, cloud)
	cred, err := valueobject.NewCloudIdentityCredential(valueobject.CloudSourceADC, "")
	if err != nil {
		t.Fatal(err)
	}

	_, err = app.CredentialFor(t.Context(), credProvider(t, cred), "")
	ae := credAppError(t, err)
	if ae.StatusCode() != 401 {
		t.Fatalf("status = %d", ae.StatusCode())
	}
	want := "Google Cloud identity is not available. On this machine, run `gcloud auth application-default login`, or update the service account in Settings → Providers."
	if ae.Error() != want {
		t.Fatalf("message = %q, want %q", ae.Error(), want)
	}
}

// C4: a service-account credential whose vault entry is gone reports the
// same needs-sign-in refusal — the document is gone, not the record.
func TestCredentialForCloudMissingVaultEntry(t *testing.T) {
	repo := newCredRepo()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	cloud := &fakeCloud{fn: func(context.Context, valueobject.CloudIdentitySource, string) (string, error) {
		t.Fatal("token port called without the document")
		return "", nil
	}}
	app := New(repo, secrets, nil, nil, nil, nil, cloud)
	cred, err := valueobject.NewCloudIdentityCredential(valueobject.CloudSourceServiceAccount, "provider/g/cloud_identity")
	if err != nil {
		t.Fatal(err)
	}

	_, err = app.CredentialFor(t.Context(), credProvider(t, cred), "")
	ae := credAppError(t, err)
	if ae.StatusCode() != 401 || cloud.callCount() != 0 {
		t.Fatalf("status=%d cloud calls=%d", ae.StatusCode(), cloud.callCount())
	}
}
