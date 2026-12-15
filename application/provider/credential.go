package appprovider

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ErrCodeProviderNeedsSignIn is the stable error identity of a provider whose
// credential cannot be used until the owner signs in again.
const ErrCodeProviderNeedsSignIn = "provider_needs_sign_in"

// credentialRefreshMargin: an access token expiring within this window is refreshed first.
const credentialRefreshMargin = 5 * time.Minute

// Bearer is the material one provider call sends.
type Bearer struct {
	Token     string // the api key, or the oauth access token
	AccountID string // the vendor account id; "" for an api key
}

// OAuthRefresher is the application's port for the vendor's refresh call.
// Its implementation lives in infrastructure/service and is not written in this chapter.
type OAuthRefresher interface {
	Refresh(ctx context.Context, p *aggregate.Provider, t valueobject.OAuthToken) (valueobject.OAuthToken, error)
}

// CredentialResolver is the seam every use case calls to obtain the bearer
// material for one provider call. *ProviderApp satisfies it; the account
// identifier is the multi-account seam and stays "" until accounts exist.
type CredentialResolver interface {
	CredentialFor(ctx context.Context, p *aggregate.Provider, accountID string) (Bearer, error)
}

// CredentialFor returns the bearer material for one provider call. An
// account sign-in whose access token is inside the refresh margin is
// renewed first — serialized per provider id, persisted through the
// repository before the new token is returned — so two concurrent calls
// share one refresh and a revoked refresh token surfaces as the stable
// needs-sign-in error rather than a generic upstream 401.
func (app *ProviderApp) CredentialFor(ctx context.Context, p *aggregate.Provider, accountID string) (Bearer, error) {
	if accountID != "" {
		return Bearer{}, apperror.New(400, "multiple accounts are not available yet", nil)
	}
	cred := p.Credential()
	switch cred.Kind() {
	case enum.CredentialNone:
		return Bearer{}, nil
	case enum.CredentialAPIKey:
		return Bearer{Token: cred.APIKey()}, nil
	}
	now := time.Now()
	if cred.State(now) == enum.CredentialNeedsSignIn {
		return Bearer{}, needsSignIn()
	}
	t, _ := cred.OAuth()
	if outsideMargin(t, now) {
		return bearer(t), nil
	}

	// A refresh is needed. The per-id lock plus the reload is what makes
	// concurrent callers share one refresh: the first inside refreshes and
	// persists, the rest re-read the record and answer from the new token.
	mu := app.refreshLock(p.ID())
	mu.Lock()
	defer mu.Unlock()

	loaded, err := app.providers.Load(ctx, p.ID())
	if err != nil {
		return Bearer{}, err
	}
	lc := loaded.Credential()
	lt, ok := lc.OAuth()
	if !ok {
		// The credential changed kind while this call waited — answer
		// from what the record now holds rather than the stale shape.
		switch lc.Kind() {
		case enum.CredentialNone:
			return Bearer{}, nil
		case enum.CredentialAPIKey:
			return Bearer{Token: lc.APIKey()}, nil
		}
	}
	now = time.Now()
	if lc.State(now) == enum.CredentialNeedsSignIn {
		return Bearer{}, needsSignIn()
	}
	if outsideMargin(lt, now) {
		return bearer(lt), nil
	}
	if lt.RefreshToken == "" {
		return Bearer{}, needsSignIn()
	}
	if app.oauth == nil {
		return Bearer{}, apperror.New(503, "oauth refresh is unavailable", nil)
	}
	fresh, err := app.oauth.Refresh(ctx, loaded, lt)
	if err != nil {
		if errors.Is(err, valueobject.ErrRefreshRevoked) {
			revoked := lt
			revoked.Revoked = true
			if serr := app.providers.SaveCredential(ctx, p.ID(), valueobject.NewOAuthCredential(revoked)); serr != nil {
				return Bearer{}, serr
			}
			return Bearer{}, needsSignIn()
		}
		return Bearer{}, apperror.New(503, "sign-in refresh failed; try again", err)
	}
	// A refresher that does not restate the account keeps the previous
	// identity — vendors rotate tokens, not sign-ins.
	if fresh.Account.ID == "" {
		fresh.Account.ID = lt.Account.ID
	}
	if fresh.Account.Email == "" {
		fresh.Account.Email = lt.Account.Email
	}
	if fresh.Account.Name == "" {
		fresh.Account.Name = lt.Account.Name
	}
	if err := app.providers.SaveCredential(ctx, p.ID(), valueobject.NewOAuthCredential(fresh)); err != nil {
		return Bearer{}, err
	}
	return Bearer{Token: fresh.AccessToken, AccountID: fresh.Account.ID}, nil
}

// needsSignIn is the one 401 a dead credential reports — code
// provider_needs_sign_in, so transports and the UI can tell "sign in
// again" apart from an upstream refusal.
func needsSignIn() apperror.IAppError {
	return apperror.NewCoded(401, ErrCodeProviderNeedsSignIn, "sign in again to use this provider", nil)
}

// outsideMargin reports whether the access token needs no refresh: the
// vendor never said when it expires, or it outlives the margin.
func outsideMargin(t valueobject.OAuthToken, now time.Time) bool {
	return t.ExpiresAt.IsZero() || t.ExpiresAt.After(now.Add(credentialRefreshMargin))
}

func bearer(t valueobject.OAuthToken) Bearer {
	return Bearer{Token: t.AccessToken, AccountID: t.Account.ID}
}

// refreshLocks serializes refreshes per provider id. Provider count is
// small and bounded by configuration, so an entry per id is fine.
func (app *ProviderApp) refreshLock(id string) *sync.Mutex {
	v, _ := app.refreshLocks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}
