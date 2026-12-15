package appprovider

import (
	"context"
	"log/slog"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// KeyAuthorizer is a vendor's browser key sign-in (PKCE). Its end is an API
// key, not an account token. Implemented in infrastructure/service.
type KeyAuthorizer interface {
	// NewFlow mints the PKCE verifier for one sign-in and the vendor consent
	// URL that returns the owner to callbackURL.
	NewFlow(callbackURL string) (KeyFlow, error)
	// Exchange trades the returned code and the verifier for the API key.
	Exchange(ctx context.Context, code, codeVerifier string) (string, error)
}

// KeyFlow is one started consent.
type KeyFlow struct {
	AuthorizeURL string
	CodeVerifier string // server-side only; never logged, never returned
}

// KeyAuthorizerFor returns the key authorizer for a provider, if it has one.
type KeyAuthorizerFor func(p *aggregate.Provider) (KeyAuthorizer, bool)

// KeySignInTTL is the lifetime of one started consent. It matches the
// vendor's authorization-code lifetime.
const KeySignInTTL = 10 * time.Minute

// KeySignInResult is the outcome of a callback.
type KeySignInResult string

const (
	KeySignInSignedIn  KeySignInResult = "signed_in"
	KeySignInCancelled KeySignInResult = "cancelled"
	KeySignInExpired   KeySignInResult = "expired"
	KeySignInFailed    KeySignInResult = "failed"
)

// KeySignInStart is what a started consent hands the owner.
type KeySignInStart struct {
	AuthorizeURL string
	ExpiresAt    time.Time
}

// keySignInSession is one pending browser key sign-in held in memory. The
// session id is the only handle; the PKCE verifier stays inside and is
// consumed with the session — a callback is single use.
type keySignInSession struct {
	id           string
	providerID   string
	codeVerifier string
	expiresAt    time.Time
}

// StartKeySignIn starts a browser key sign-in for one provider. The
// provider must exist and have a wired authorizer; the callback URL the
// transport derives from the session id goes to the vendor's consent page.
func (app *ProviderApp) StartKeySignIn(ctx context.Context, providerID string, callbackFor func(sessionID string) string) (KeySignInStart, error) {
	snap, err := app.providers.Inspect(ctx, providerID)
	if err != nil {
		return KeySignInStart{}, err
	}
	if snap.Provider == nil {
		return KeySignInStart{}, apperror.NewNotFoundError("provider "+providerID, nil)
	}
	authorizer, ok := app.keyAuthorizer(snap.Provider)
	if !ok {
		return KeySignInStart{}, apperror.New(409, "this provider does not support key sign-in", nil)
	}
	id, err := newSignInSessionID()
	if err != nil {
		return KeySignInStart{}, err
	}
	flow, err := authorizer.NewFlow(callbackFor(id))
	if err != nil {
		return KeySignInStart{}, apperror.New(503, "sign-in could not start; try again", err)
	}
	expiresAt := time.Now().Add(KeySignInTTL)
	app.signInMu.Lock()
	// Abandoned consents are the only leak an in-memory store has: sweep
	// the expired ones each time a new sign-in begins.
	now := time.Now()
	for sid, s := range app.keySignIns {
		if now.After(s.expiresAt) {
			delete(app.keySignIns, sid)
		}
	}
	app.keySignIns[id] = &keySignInSession{
		id:           id,
		providerID:   providerID,
		codeVerifier: flow.CodeVerifier,
		expiresAt:    expiresAt,
	}
	app.signInMu.Unlock()
	return KeySignInStart{AuthorizeURL: flow.AuthorizeURL, ExpiresAt: expiresAt}, nil
}

// CompleteKeySignIn consumes a started consent: the session is deleted
// before anything else runs, so a replayed or guessed callback finds
// nothing. Every failure is a result, never an error — the callback route
// redirects on the outcome alone. The exchanged key is persisted through
// Upsert, the same write path a pasted key takes, so validation, probe,
// and model discovery run identically.
func (app *ProviderApp) CompleteKeySignIn(ctx context.Context, providerID, sessionID, code string) KeySignInResult {
	app.signInMu.Lock()
	sess, ok := app.keySignIns[sessionID]
	if ok {
		delete(app.keySignIns, sessionID)
	}
	app.signInMu.Unlock()
	if !ok || sess.providerID != providerID {
		return KeySignInExpired
	}
	if time.Now().After(sess.expiresAt) {
		return KeySignInExpired
	}
	if code == "" {
		return KeySignInCancelled
	}
	snap, err := app.providers.Inspect(ctx, providerID)
	if err != nil || snap.Provider == nil {
		slog.Warn("provider key sign-in failed", "provider", providerID, "error", err)
		return KeySignInFailed
	}
	authorizer, ok := app.keyAuthorizer(snap.Provider)
	if !ok {
		return KeySignInFailed
	}
	key, err := authorizer.Exchange(ctx, code, sess.codeVerifier)
	if err != nil {
		slog.Warn("provider key sign-in failed", "provider", providerID, "error", err)
		return KeySignInFailed
	}
	info, err := app.Get(ctx, providerID)
	if err != nil {
		slog.Warn("provider key sign-in failed", "provider", providerID, "error", err)
		return KeySignInFailed
	}
	in := InputFromInfo(info)
	in.ApiKey = &key
	if _, err := app.Upsert(ctx, in); err != nil {
		slog.Warn("provider key sign-in failed", "provider", providerID, "error", err)
		return KeySignInFailed
	}
	return KeySignInSignedIn
}

func (app *ProviderApp) keyAuthorizer(p *aggregate.Provider) (KeyAuthorizer, bool) {
	if app.keySignIn == nil || p == nil {
		return nil, false
	}
	return app.keySignIn(p)
}
