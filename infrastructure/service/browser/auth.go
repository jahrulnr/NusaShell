package browser

// HTTP sign-in prompts on the chromedp path. Fetch stays armed on every
// tab (see syncFetchLocked), so an auth challenge reaches this file as a
// Fetch.authRequired event: the tab's one open prompt records the
// challenge's origin and realm for State, an answer or the safety timer
// resolves it through Fetch.continueWithAuth, and a navigation waiting on
// the load wakes when it opens.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/chromedp"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// authPromptWait bounds an unanswered sign-in prompt, the same four
// minutes the Desktop shell's AUTH_PROMPT_TIMEOUT_MS gives its own.
const authPromptWait = 4 * time.Minute

// authPrompt is the tab's open HTTP sign-in challenge: the id an answer
// names, the paused request it resolves, and what the challenge said.
// Guarded by the session's mu.
type authPrompt struct {
	id        string
	requestID fetch.RequestID
	origin    string
	realm     string
	timer     *time.Timer
}

// authPromptView is the prompt as state reports it.
func authPromptView(p *authPrompt) *dservice.BrowserAuthPrompt {
	if p == nil {
		return nil
	}
	return &dservice.BrowserAuthPrompt{ID: p.id, Origin: p.origin, Realm: p.realm}
}

// authPromptID is the 16 lowercase hex characters an answer names.
func authPromptID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// watchAuth answers Fetch auth challenges for the tab's whole life. It
// runs next to watchRoutes, once per tab, started by the first Fetch arm.
func (s *Session) watchAuth(ctx context.Context) {
	tab := chromedp.FromContext(ctx).Target
	for ev, err := range cdp.Events[fetch.EventAuthRequired](ctx, tab, fetch.AuthRequired) {
		if err != nil {
			return
		}
		s.onAuthRequired(ctx, ev)
	}
}

// onAuthRequired resolves one challenge: a proxy challenge defers to
// Chrome, a second server challenge while a prompt is open is cancelled,
// and any other opens the tab's prompt and waits for its answer.
func (s *Session) onAuthRequired(ctx context.Context, ev fetch.EventAuthRequired) {
	chal := ev.AuthChallenge
	// The event iterator must keep draining, so a bare answer runs on its
	// own goroutine — the same rule watchRoutes follows.
	if chal == nil || chal.Source == fetch.AuthChallengeSourceProxy {
		go s.answerAuthNow(ctx, ev.RequestID, fetch.AuthChallengeResponseResponseDefault)
		return
	}
	s.mu.Lock()
	if s.authPrompt != nil {
		s.mu.Unlock()
		go s.answerAuthNow(ctx, ev.RequestID, fetch.AuthChallengeResponseResponseCancelAuth)
		return
	}
	p := &authPrompt{
		id:        authPromptID(),
		requestID: ev.RequestID,
		origin:    chal.Origin,
		realm:     chal.Realm,
	}
	p.timer = time.AfterFunc(authPromptWait, func() { s.authPromptTimeout(p) })
	s.authPrompt = p
	wake := s.promptWake
	s.promptWake = make(chan struct{})
	s.mu.Unlock()
	if wake != nil {
		close(wake)
	}
	s.changed()
}

// authPromptTimeout is the prompt's safety timer: an unanswered challenge
// is cancelled and the prompt cleared when it is still the open one.
func (s *Session) authPromptTimeout(p *authPrompt) {
	s.answerAuthNow(s.ctx, p.requestID, fetch.AuthChallengeResponseResponseCancelAuth)
	if s.clearAuthPrompt(p) {
		s.changed()
	}
}

// AnswerAuth answers the tab's open sign-in prompt named by id: cancel
// declines the challenge so the server's 401 shows; otherwise the
// credentials go to the prompt's request and the load continues. Chrome
// rejecting a gone request reads as the prompt no longer being open.
func (s *Session) AnswerAuth(ctx context.Context, id string, cancel bool, username, password string) error {
	s.mu.Lock()
	p := s.authPrompt
	if p == nil || p.id != id {
		s.mu.Unlock()
		return dservice.ErrNoAuthPrompt
	}
	s.mu.Unlock()

	resp := &fetch.AuthChallengeResponse{
		Response: fetch.AuthChallengeResponseResponseProvideCredentials,
		Username: username,
		Password: password,
	}
	if cancel {
		resp = &fetch.AuthChallengeResponse{Response: fetch.AuthChallengeResponseResponseCancelAuth}
	}
	err := s.respondAuthPrompt(ctx, p, resp)
	if err == nil {
		if s.clearAuthPrompt(p) {
			s.changed()
		}
		return nil
	}
	if isStaleAuth(err) {
		if s.clearAuthPrompt(p) {
			s.changed()
		}
		return dservice.ErrNoAuthPrompt
	}
	return err
}

// cancelAuthPrompt declines the tab's open sign-in prompt, if any, so a
// new navigation is not answered by a stale challenge.
func (s *Session) cancelAuthPrompt(ctx context.Context) {
	s.mu.Lock()
	p := s.authPrompt
	if p == nil {
		s.mu.Unlock()
		return
	}
	s.authPrompt = nil
	if p.timer != nil {
		p.timer.Stop()
	}
	s.mu.Unlock()
	s.answerAuthNow(ctx, p.requestID, fetch.AuthChallengeResponseResponseCancelAuth)
	s.changed()
}

// promptSignal is the channel a waiting Navigate selects on: it closes
// when the next prompt opens, and is already closed when one is open.
func (s *Session) promptSignal() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.authPrompt != nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return s.promptWake
}

// clearAuthPrompt removes p when it is still the open prompt and stops
// its timer; it reports whether it cleared.
func (s *Session) clearAuthPrompt(p *authPrompt) bool {
	s.mu.Lock()
	if s.authPrompt != p {
		s.mu.Unlock()
		return false
	}
	s.authPrompt = nil
	if p.timer != nil {
		p.timer.Stop()
	}
	s.mu.Unlock()
	return true
}

// respondAuthPrompt sends one answer for the prompt's paused request.
func (s *Session) respondAuthPrompt(ctx context.Context, p *authPrompt, resp *fetch.AuthChallengeResponse) error {
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	_, err := chromedp.Call(c, fetch.ContinueWithAuth, fetch.ContinueWithAuthParams{
		RequestID:             p.requestID,
		AuthChallengeResponse: resp,
	})
	return s.fail(err)
}

// answerAuthNow sends a bare answer — Default or CancelAuth — for a
// challenge that never becomes the tab's prompt. The request may already
// be gone; the answer is best-effort either way.
func (s *Session) answerAuthNow(ctx context.Context, id fetch.RequestID, response fetch.AuthChallengeResponseResponse) {
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	_, _ = chromedp.Call(c, fetch.ContinueWithAuth, fetch.ContinueWithAuthParams{
		RequestID:             id,
		AuthChallengeResponse: &fetch.AuthChallengeResponse{Response: response},
	})
}

// isStaleAuth reports Chrome's rejection of an interception id whose
// request is already gone.
func isStaleAuth(err error) bool {
	return err != nil && strings.Contains(err.Error(), "InterceptionId")
}
