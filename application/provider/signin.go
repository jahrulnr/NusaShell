package appprovider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DeviceCode is one pending device-code sign-in as the vendor issued it.
type DeviceCode struct {
	DeviceID        string        // the vendor's opaque handle; never shown to the owner
	UserCode        string        // the one-time code the owner enters
	VerificationURL string        // where the owner enters it
	Interval        time.Duration // minimum wait between polls
	ExpiresAt       time.Time     // the vendor's deadline
}

// DevicePoll is one answer to a poll. When Pending is false, Token is the
// signed-in material.
type DevicePoll struct {
	Pending bool
	Token   valueobject.OAuthToken
}

// DeviceAuthorizer is a vendor's device-code sign-in. Its implementation lives
// in infrastructure/service and is written per vendor (tickets #221 and #222).
type DeviceAuthorizer interface {
	Start(ctx context.Context, p *aggregate.Provider) (DeviceCode, error)
	Poll(ctx context.Context, p *aggregate.Provider, dc DeviceCode) (DevicePoll, error)
}

// DeviceAuthorizerFor returns the authorizer for a provider, if the provider
// supports device-code sign-in. The composition root supplies it. It returns
// false for every provider until a vendor authorizer is wired.
type DeviceAuthorizerFor func(p *aggregate.Provider) (DeviceAuthorizer, bool)

// SignInStatus is a device-code session's state as the owner may see it.
type SignInStatus string

const (
	SignInPending  SignInStatus = "pending"
	SignInSignedIn SignInStatus = "signed_in"
	SignInExpired  SignInStatus = "expired"
	SignInFailed   SignInStatus = "failed"
)

// SignInStart is what a started session hands the owner: the session id the
// poll route addresses, the one-time code, where to enter it, the minimum
// poll interval in whole seconds, and the vendor's deadline.
type SignInStart struct {
	SessionID       string
	UserCode        string
	VerificationURL string
	IntervalSeconds int
	ExpiresAt       time.Time
}

// SignInStatusResult is one poll's answer. Failure is set when Status is
// failed; Provider is set when Status is signed_in and carries the credential
// object through the same projection every provider read uses.
type SignInStatusResult struct {
	Status   SignInStatus
	Failure  string        // set when Status is failed
	Provider *ProviderInfo // set when Status is signed_in
}

// signInSession is one pending device-code sign-in held in memory. The
// session id is the only handle; the vendor's device id stays inside dc.
type signInSession struct {
	id         string
	providerID string
	dc         DeviceCode
	status     SignInStatus // pending | signed_in | expired | failed
	failure    string       // the failure message, never a vendor body
	lastPoll   time.Time
	mu         sync.Mutex
}

// StartSignIn starts a device-code sign-in for one provider. The provider
// must exist and have a wired authorizer; the vendor's Start answer becomes
// the session the owner polls.
func (app *ProviderApp) StartSignIn(ctx context.Context, providerID string) (SignInStart, error) {
	snap, err := app.providers.Inspect(ctx, providerID)
	if err != nil {
		return SignInStart{}, err
	}
	if snap.Provider == nil {
		return SignInStart{}, apperror.NewNotFoundError("provider "+providerID, nil)
	}
	authorizer, ok := app.deviceAuthorizer(snap.Provider)
	if !ok {
		return SignInStart{}, apperror.New(409, "this provider does not support sign-in", nil)
	}
	dc, err := authorizer.Start(ctx, snap.Provider)
	if err != nil {
		return SignInStart{}, apperror.New(503, "sign-in could not start; try again", err)
	}
	id, err := newSignInSessionID()
	if err != nil {
		return SignInStart{}, err
	}
	sess := &signInSession{
		id:         id,
		providerID: providerID,
		dc:         dc,
		status:     SignInPending,
	}
	app.signInMu.Lock()
	// Abandoned sessions are the only leak an in-memory store has: sweep
	// the expired ones each time a new sign-in begins.
	now := time.Now()
	for sid, s := range app.signInSessions {
		if now.After(s.dc.ExpiresAt) {
			delete(app.signInSessions, sid)
		}
	}
	app.signInSessions[id] = sess
	app.signInMu.Unlock()
	return SignInStart{
		SessionID:       id,
		UserCode:        dc.UserCode,
		VerificationURL: dc.VerificationURL,
		IntervalSeconds: int(math.Ceil(dc.Interval.Seconds())),
		ExpiresAt:       dc.ExpiresAt,
	}, nil
}

// PollSignIn returns the session's status. A session on a poll sooner than
// its interval since the last vendor poll returns pending without calling
// the vendor. The session mutex serializes polls, so a vendor is called at
// most once per interval even under concurrency.
func (app *ProviderApp) PollSignIn(ctx context.Context, providerID, sessionID string) (SignInStatusResult, error) {
	sess, err := app.signInSession(providerID, sessionID)
	if err != nil {
		return SignInStatusResult{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	now := time.Now()
	switch sess.status {
	case SignInSignedIn, SignInExpired, SignInFailed:
		// A settled session answers its stored state and never calls
		// the vendor again.
		return app.signInResult(ctx, sess)
	}
	if now.After(sess.dc.ExpiresAt) {
		sess.status = SignInExpired
		app.forgetSignIn(sessionID)
		return SignInStatusResult{Status: SignInExpired}, nil
	}
	if now.Sub(sess.lastPoll) < sess.dc.Interval {
		return SignInStatusResult{Status: SignInPending}, nil
	}

	snap, err := app.providers.Inspect(ctx, providerID)
	if err != nil {
		return SignInStatusResult{}, err
	}
	if snap.Provider == nil {
		return SignInStatusResult{}, apperror.NewNotFoundError("provider "+providerID, nil)
	}
	authorizer, ok := app.deviceAuthorizer(snap.Provider)
	if !ok {
		// The wiring changed mid-session — no vendor can ever answer this
		// session, so it fails rather than pending forever.
		sess.status = SignInFailed
		sess.failure = "sign-in was refused"
		return SignInStatusResult{Status: SignInFailed, Failure: sess.failure}, nil
	}
	poll, err := authorizer.Poll(ctx, snap.Provider, sess.dc)
	sess.lastPoll = time.Now()
	if err != nil {
		if errors.Is(err, valueobject.ErrSignInRefused) {
			sess.status = SignInFailed
			sess.failure = "sign-in was refused"
			return SignInStatusResult{Status: SignInFailed, Failure: sess.failure}, nil
		}
		// A transient failure keeps the session pending; the cause is
		// logged here, never carried into the response body.
		slog.Warn("provider sign-in poll failed", "provider", providerID, "error", err)
		return SignInStatusResult{Status: SignInPending}, nil
	}
	if poll.Pending {
		return SignInStatusResult{Status: SignInPending}, nil
	}
	// The credential is persisted before the session reports signed_in —
	// a failed save leaves the session pending so the next poll retries.
	// Save's oauth path vaults the token and points the record's apiKey
	// at the canonical slot in one write: SaveCredential alone would
	// leave the material unreachable on a provider that never held a key.
	// app.mu serializes the inspect→save window against Upsert, the same
	// read-modify-write discipline the management writes keep.
	cred := valueobject.NewOAuthCredential(poll.Token)
	app.mu.Lock()
	fresh, err := app.providers.Inspect(ctx, providerID)
	if err == nil {
		if fresh.Provider == nil {
			err = apperror.NewNotFoundError("provider "+providerID, nil)
		} else {
			fresh.Provider.SetCredential(cred)
			err = app.providers.Save(ctx, fresh.Provider)
		}
	}
	app.mu.Unlock()
	if err != nil {
		return SignInStatusResult{}, err
	}
	sess.status = SignInSignedIn
	return app.signInResult(ctx, sess)
}

// signInResult renders a settled session's stored status. signed_in
// carries the provider read through the same projection GET uses, so the
// route renders the credential object without a second code path.
func (app *ProviderApp) signInResult(ctx context.Context, sess *signInSession) (SignInStatusResult, error) {
	res := SignInStatusResult{Status: sess.status, Failure: sess.failure}
	if sess.status == SignInSignedIn {
		info, err := app.Get(ctx, sess.providerID)
		if err != nil {
			return SignInStatusResult{}, err
		}
		res.Provider = &info
	}
	return res, nil
}

// signInSession resolves a session id for one provider — a session that
// does not exist or belongs to another provider is the same 404.
func (app *ProviderApp) signInSession(providerID, sessionID string) (*signInSession, error) {
	app.signInMu.Lock()
	defer app.signInMu.Unlock()
	sess, ok := app.signInSessions[sessionID]
	if !ok || sess.providerID != providerID {
		return nil, apperror.NewNotFoundError("sign-in", nil)
	}
	return sess, nil
}

func (app *ProviderApp) forgetSignIn(sessionID string) {
	app.signInMu.Lock()
	delete(app.signInSessions, sessionID)
	app.signInMu.Unlock()
}

func (app *ProviderApp) deviceAuthorizer(p *aggregate.Provider) (DeviceAuthorizer, bool) {
	if app.signIn == nil || p == nil {
		return nil, false
	}
	return app.signIn(p)
}

// newSignInSessionID mints the session handle: 32 random bytes,
// hex-encoded — opaque, unguessable, and never a vendor string.
func newSignInSessionID() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
