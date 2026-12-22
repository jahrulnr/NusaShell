package appbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The native login vault: the login tap installs as a document-start
// init script on every armed tab and buffers submits on
// window.__nusaLogins; a per-room loop drains the buffer through a live
// evaluate — the recording capture's shape — and feeds each payload to
// CaptureLogin like the chromedp watchLogins binding does. Fills locate
// the page's fields with an expression, then focus and insert_text each
// value: credentials never appear in a page program.

// nativeLoginPoll is the capture loop's drain cadence — faster than the
// recording tick because an offer is owner-facing, not archival.
const nativeLoginPoll = 500 * time.Millisecond

// nativeLogin is the room's login-capture loop: its context, cancel,
// and done channel — the nativeRecording shape minus the writer.
type nativeLogin struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// cancelNativeLoginLocked stops the room's capture loop when the room's
// native state is torn down — lease swap, release, room delete, tab
// sweep. Pending offers survive like a chromedp session's do.
// Callers hold a.mu.
func cancelNativeLoginLocked(r *nativeRoom) {
	if r == nil || r.login == nil {
		return
	}
	r.login.cancel()
	r.login = nil
}

// nativeArmLogin starts the room's capture loop once — called from
// nativeArmTab after the tap installs. Unwired scripts leave capture
// off, like the console tap.
func (a *App) nativeArmLogin(convID string, nb dservice.NativeBrowser) {
	s, err := a.scripts()
	if err != nil || s.LoginTap == "" || s.LoginDrain == "" {
		return
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	if r.login != nil {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &nativeLogin{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	r.login = l
	a.mu.Unlock()
	go a.nativeLoginLoop(convID, nb, l)
}

// nativeLoginLoop drains every live tab's login buffer on the tick.
func (a *App) nativeLoginLoop(convID string, nb dservice.NativeBrowser, l *nativeLogin) {
	defer close(l.done)
	tick := a.loginTick
	if tick <= 0 {
		tick = nativeLoginPoll
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			a.nativeLoginSweep(l.ctx, convID, nb)
		}
	}
}

// nativeLoginSweep is one drain pass over the room's tabs: a live
// evaluate per tab — read-only, so it answers mid-load — each returned
// payload string unmarshaled like watchLogins' binding payloads. A
// failed tab or decode drops that item only.
func (a *App) nativeLoginSweep(ctx context.Context, convID string, nb dservice.NativeBrowser) {
	s, err := a.scripts()
	if err != nil || s.LoginDrain == "" {
		return
	}
	tabs, err := nb.List(ctx, convID)
	if err != nil {
		return
	}
	for _, tab := range tabs {
		raw, err := a.nativeEvalLive(ctx, convID, tab.ID, s.LoginDrain, nb)
		if err != nil || len(raw) == 0 {
			continue
		}
		var payloads []string
		if json.Unmarshal(raw, &payloads) != nil {
			continue
		}
		profile := a.nativeProfileOf(convID, tab.ID)
		for _, payload := range payloads {
			var p struct {
				Kind     string `json:"kind"`
				Origin   string `json:"origin"`
				Username string `json:"username"`
				Password string `json:"password"`
			}
			if json.Unmarshal([]byte(payload), &p) != nil || p.Kind != "" || p.Password == "" {
				continue
			}
			a.CaptureLogin(dservice.BrowserLoginCapture{
				ConversationID: convID,
				Profile:        profile,
				Origin:         p.Origin,
				Username:       p.Username,
				Password:       p.Password,
			})
		}
	}
}

// pageLoginsFor lists the saved logins for an origin or page URL in a
// profile — the one lookup PageLogins, the form fill, and the sign-in
// prompt answer share.
func (a *App) pageLoginsFor(ctx context.Context, profile, pageURL string) ([]LoginView, error) {
	origin, ok := aggregate.NormalizeOrigin(pageURL)
	if !ok || a.logins == nil {
		return []LoginView{}, nil
	}
	saved, err := a.logins.List(ctx, profile)
	if err != nil {
		return nil, err
	}
	out := []LoginView{}
	for _, l := range saved {
		if l.Origin() == origin {
			out = append(out, loginView(l))
		}
	}
	return out, nil
}

// errLoginFill is the fillLoginJS call-failure text the chromedp path
// reports when the fill cannot run.
var errLoginFill = errors.New("the login form could not be filled")

// nativeFillLogin is FillLogin on the native bridge, split the way the
// settled design requires: locate the fields with an expression (no
// secrets), then focus and insert_text each value — the password comes
// from the vault record and travels only through InsertText. The
// locate's current values carry fillLoginJS's don't-clobber rules into
// Go, so replace=false never overwrites a different login.
func (a *App) nativeFillLogin(ctx context.Context, convID, tabID, origin, username, password string, replace bool, nb dservice.NativeBrowser) (bool, error) {
	s, err := a.scripts()
	if err != nil || s.LoginLocate == nil || s.LoginFocus == nil || s.LoginCommit == nil {
		return false, errors.New("the native page scripts are not wired")
	}
	raw, err := a.nativeEval(ctx, convID, tabID, s.LoginLocate(origin), nb)
	if err != nil {
		return false, err
	}
	var loc struct {
		Status string `json:"status"`
		HasU   bool   `json:"hasU"`
		CurU   string `json:"curU"`
		CurPw  string `json:"curPw"`
	}
	if json.Unmarshal(raw, &loc) != nil {
		return false, errLoginFill
	}
	switch loc.Status {
	case "ready":
	case "other-origin", "no-field":
		return false, nil
	default:
		return false, errLoginFill
	}
	// fillLoginJS's guards: without replace a field already holding a
	// different value refuses the whole fill.
	if !replace {
		if loc.CurPw != "" && loc.CurPw != password {
			return false, nil
		}
		if loc.HasU && loc.CurU != "" && loc.CurU != username {
			return false, nil
		}
	}
	doU := loc.HasU && (replace || loc.CurU == "")
	doP := replace || loc.CurPw == ""
	step := func(which, value string) error {
		raw, err := a.nativeEval(ctx, convID, tabID, s.LoginFocus(which), nb)
		if err != nil {
			return err
		}
		var f struct {
			Status  string `json:"status"`
			Focused bool   `json:"focused"`
		}
		if json.Unmarshal(raw, &f) != nil || f.Status != "ok" || !f.Focused {
			return errLoginFill
		}
		if _, err := nb.InsertText(ctx, convID, tabID, value); err != nil {
			return a.nativeDo(convID, tabID, err)
		}
		_, err = a.nativeEval(ctx, convID, tabID, s.LoginCommit(which), nb)
		return err
	}
	if doU {
		if err := step("u", username); err != nil {
			return false, err
		}
	}
	if doP {
		if err := step("pw", password); err != nil {
			return false, err
		}
	}
	return true, nil
}

// nativeAutofill is Autofill on the native bridge: the owner's picked
// login for this page, filled over the current values.
func (a *App) nativeAutofill(ctx context.Context, convID, id string, nb dservice.NativeBrowser) (bool, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return false, err
	}
	if cur.ID == "" {
		return false, errNativeNoTab
	}
	if a.logins == nil {
		return false, apperror.NewNotFoundError("browser session", nil)
	}
	l, err := a.logins.Get(ctx, id)
	if err != nil {
		return false, err
	}
	origin, _ := aggregate.NormalizeOrigin(cur.Page.URL)
	if l.Profile() != a.nativeProfileOf(convID, cur.ID) || l.Origin() != origin {
		return false, apperror.New(http.StatusConflict, "that login is not for this page", nil)
	}
	pw, err := a.logins.Password(ctx, l.ID())
	if err != nil {
		return false, err
	}
	a.remember(convID, map[string]string{pw: vaultTag})
	return a.nativeFillLogin(ctx, convID, cur.ID, l.Origin(), l.Username(), pw, true, nb)
}

// nativeVaultFill is VaultFill on the native bridge: the origin's saved
// login fills the page's empty fields — the agent learns only whether
// one was filled, never the password.
func (a *App) nativeVaultFill(ctx context.Context, convID, username string, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	// An open sign-in prompt is answered from the vault, not filled:
	// the prompt's origin picks the saved login and AnswerAuth carries
	// the credentials to the bridge — the password never reaches a
	// result.
	sctx, cancel := context.WithTimeout(ctx, nativeStateWait)
	state, err := nb.State(sctx, convID, cur.ID)
	cancel()
	if err != nil {
		return Result{}, a.nativeDo(convID, cur.ID, err)
	}
	if prompt := state.AuthPrompt; prompt != nil {
		return a.vaultAuthAnswer(ctx, convID, a.nativeProfileOf(convID, cur.ID), prompt, username, state.Page)
	}
	page := cur.Page
	if a.logins == nil {
		return Result{Page: page, Text: "no saved logins"}, nil
	}
	views, err := a.pageLoginsFor(ctx, a.nativeProfileOf(convID, cur.ID), cur.Page.URL)
	if err != nil {
		return Result{}, err
	}
	for _, v := range views {
		if username != "" && v.Username != username {
			continue
		}
		l, err := a.logins.Get(ctx, v.ID)
		if err != nil {
			return Result{}, err
		}
		pw, err := a.logins.Password(ctx, l.ID())
		if err != nil {
			return Result{}, err
		}
		a.remember(convID, map[string]string{pw: vaultTag})
		filled, err := a.nativeFillLogin(ctx, convID, cur.ID, l.Origin(), l.Username(), pw, false, nb)
		if err != nil {
			return Result{}, err
		}
		if page, err = a.nativeRefresh(ctx, convID, cur.ID, nb); err != nil {
			return Result{}, err
		}
		if filled {
			return Result{Page: page, Text: "filled the saved login for " + v.Username + "; the form is not submitted"}, nil
		}
		return Result{Page: page, Text: "a saved login exists but the page has no matching empty login fields"}, nil
	}
	return Result{Page: page, Text: "no saved login for this page"}, nil
}
