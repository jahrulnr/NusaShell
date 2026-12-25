package appbrowser

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// AuthAnswer is the owner's answer to a native tab's open sign-in
// prompt: Cancel declines the challenge; LoginID answers with a saved
// login; Username and Password answer with a typed login, which Save
// keeps in the tab profile's vault. Exactly one kind applies.
type AuthAnswer struct {
	ID       string `json:"id"`
	Cancel   bool   `json:"cancel"`
	LoginID  string `json:"loginId"`
	Username string `json:"username"`
	Password string `json:"password"`
	Save     bool   `json:"save"`
}

// validate is the answer's one invariant: exactly one answer kind, no
// credentials on a cancel, no mixing saved and typed, lengths within
// the bridge's bounds. It runs before any side effect.
func (in AuthAnswer) validate() error {
	invalid := func(msg string) error {
		return apperror.NewCoded(http.StatusBadRequest, "invalid_argument", msg, nil)
	}
	if len(in.ID) < 1 || len(in.ID) > 128 {
		return invalid("browser sign-in id is required")
	}
	if in.Cancel {
		if in.LoginID != "" || in.Username != "" || in.Password != "" || in.Save {
			return invalid("browser sign-in cancel takes no credentials")
		}
		return nil
	}
	if in.LoginID != "" {
		if in.Username != "" || in.Password != "" {
			return invalid("browser sign-in takes a saved login or a typed login, not both")
		}
		if in.Save {
			return invalid("browser sign-in save needs a typed login")
		}
		if len(in.LoginID) > 128 {
			return invalid("browser sign-in login id is too long")
		}
		return nil
	}
	if in.Username == "" || in.Password == "" {
		return invalid("browser sign-in needs a username and a password")
	}
	if len(in.Username) > 256 {
		return invalid("browser sign-in username is too long")
	}
	if len(in.Password) > 1024 {
		return invalid("browser sign-in password is too long")
	}
	return nil
}

// TrustCertificate pins the pending certificate's host in the current
// tab's profile trust store through the desktop bridge; the page is not
// reloaded — the caller navigates again. It answers the room's state
// like the other native status reads.
func (a *App) TrustCertificate(ctx context.Context, convID, host string) (dservice.BrowserState, bool, error) {
	if host == "" || len(host) > 253 {
		return dservice.BrowserState{}, false, apperror.NewCoded(http.StatusBadRequest, "invalid_argument",
			"browser certificate host is required", nil)
	}
	nb, ok := a.nativeLive()
	if !ok {
		return dservice.BrowserState{}, false, errNativeUnsupported
	}
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return dservice.BrowserState{}, false, err
	}
	if cur.ID == "" {
		return dservice.BrowserState{}, false, errNativeNoTab
	}
	if err := nb.TrustCertificate(ctx, convID, cur.ID, host); err != nil {
		if errors.Is(err, dservice.ErrNoPendingCertificate) {
			return dservice.BrowserState{}, false, apperror.New(http.StatusConflict,
				"the desktop browser has no untrusted certificate for that host on this tab", err)
		}
		return dservice.BrowserState{}, false, a.nativeDo(convID, cur.ID, err)
	}
	return a.nativeStatus(ctx, convID, nb)
}

// AnswerAuth resolves the current tab's open sign-in prompt — the
// desktop bridge's under a native lease, the chromedp session's
// otherwise. A saved login must belong to the tab's profile and the
// prompt's origin; a typed login marked Save is stored first — a failed
// store answers 500 and leaves the prompt open. It answers the room's
// state like the other status reads.
func (a *App) AnswerAuth(ctx context.Context, convID string, in AuthAnswer) (dservice.BrowserState, bool, error) {
	if err := in.validate(); err != nil {
		return dservice.BrowserState{}, false, err
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeAnswerAuth(ctx, convID, in, nb)
	}
	s, ok := a.browser.Session(convID)
	if !ok {
		return dservice.BrowserState{}, false, apperror.NewNotFoundError("browser session", nil)
	}
	state := s.State()
	prompt := state.AuthPrompt
	if prompt == nil {
		return dservice.BrowserState{}, false, apperror.New(http.StatusConflict,
			"the sign-in prompt is no longer open", dservice.ErrNoAuthPrompt)
	}
	username, password, err := a.authCredentials(ctx, in, s.Profile(), prompt.Origin)
	if err != nil {
		return dservice.BrowserState{}, false, err
	}
	if err := s.AnswerAuth(ctx, in.ID, in.Cancel, username, password); err != nil {
		if errors.Is(err, dservice.ErrNoAuthPrompt) {
			return dservice.BrowserState{}, false, apperror.New(http.StatusConflict,
				"the sign-in prompt is no longer open", err)
		}
		return dservice.BrowserState{}, false, err
	}
	return s.State(), true, nil
}

// nativeAnswerAuth is AnswerAuth on the desktop bridge.
func (a *App) nativeAnswerAuth(ctx context.Context, convID string, in AuthAnswer, nb dservice.NativeBrowser) (dservice.BrowserState, bool, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return dservice.BrowserState{}, false, err
	}
	if cur.ID == "" {
		return dservice.BrowserState{}, false, errNativeNoTab
	}
	// The prompt's origin keys the saved-login check and the vault
	// write; a live state read that shows none means the challenge is
	// already gone — the same answer the bridge's stale-id error gives.
	sctx, cancel := context.WithTimeout(ctx, nativeStateWait)
	state, err := nb.State(sctx, convID, cur.ID)
	cancel()
	if err != nil {
		return dservice.BrowserState{}, false, a.nativeDo(convID, cur.ID, err)
	}
	prompt := state.AuthPrompt
	if prompt == nil {
		return dservice.BrowserState{}, false, apperror.New(http.StatusConflict,
			"the sign-in prompt is no longer open", dservice.ErrNoAuthPrompt)
	}
	username, password, err := a.authCredentials(ctx, in, a.nativeProfileOf(convID, cur.ID), prompt.Origin)
	if err != nil {
		return dservice.BrowserState{}, false, err
	}
	if err := nb.AnswerAuth(ctx, convID, cur.ID, in.ID, in.Cancel, username, password); err != nil {
		if errors.Is(err, dservice.ErrNoAuthPrompt) {
			return dservice.BrowserState{}, false, apperror.New(http.StatusConflict,
				"the sign-in prompt is no longer open", err)
		}
		return dservice.BrowserState{}, false, a.nativeDo(convID, cur.ID, err)
	}
	return a.nativeStatus(ctx, convID, nb)
}

// authCredentials resolves the answer's credentials for the prompt's
// profile and origin: a saved login must belong to both — a credential
// never crosses to a site it was not saved for — and a typed login
// marked Save is stored first. A cancel resolves to no credentials.
func (a *App) authCredentials(ctx context.Context, in AuthAnswer, profile, origin string) (username, password string, err error) {
	switch {
	case in.LoginID != "":
		l, err := a.savedAuthLogin(ctx, in.LoginID, profile, origin)
		if err != nil {
			return "", "", err
		}
		pw, err := a.logins.Password(ctx, l.ID())
		if err != nil {
			return "", "", err
		}
		return l.Username(), pw, nil
	case !in.Cancel:
		if in.Save {
			if err := a.saveAuthLogin(ctx, profile, origin, in.Username, in.Password); err != nil {
				return "", "", err
			}
		}
		return in.Username, in.Password, nil
	}
	return "", "", nil
}

// savedAuthLogin reads the login an auth answer names: missing, another
// profile's, or another origin's are refused before the bridge sees the
// answer — a credential never crosses to a site it was not saved for.
func (a *App) savedAuthLogin(ctx context.Context, id, profile, origin string) (*aggregate.BrowserLogin, error) {
	if a.logins == nil {
		return nil, apperror.New(http.StatusNotFound, "the saved login is not found", nil)
	}
	l, err := a.logins.Get(ctx, id)
	if err != nil || l == nil {
		return nil, apperror.New(http.StatusNotFound, "the saved login is not found", err)
	}
	if l.Profile() != profile {
		return nil, apperror.New(http.StatusNotFound, "the saved login is not found", nil)
	}
	if l.Origin() != origin {
		return nil, apperror.New(http.StatusConflict, "the saved login is for another site", nil)
	}
	return l, nil
}

// saveAuthLogin stores a typed auth answer's login in the tab profile's
// vault before the bridge answers — the same record DecideLogin writes.
// A failure answers 500 and the prompt stays open for another try.
func (a *App) saveAuthLogin(ctx context.Context, profile, origin, username, password string) error {
	if a.logins == nil {
		return apperror.New(http.StatusInternalServerError,
			"The login could not be saved: no login vault", nil)
	}
	l, err := aggregate.NewBrowserLogin("", profile, origin, username, time.Now())
	if err != nil {
		return apperror.New(http.StatusInternalServerError,
			"The login could not be saved: "+err.Error(), err)
	}
	if _, err := a.logins.Save(ctx, l, password); err != nil {
		return apperror.New(http.StatusInternalServerError,
			"The login could not be saved: "+err.Error(), err)
	}
	return nil
}
