package appbrowser

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// authAnswerCall is one recorded session AnswerAuth.
type authAnswerCall struct {
	id       string
	cancel   bool
	username string
	password string
}

// authSession is the chromedp-path fake: a fixed state, a canned
// screenshot, and recorded AnswerAuth calls.
type authSession struct {
	dservice.BrowserSession
	state     dservice.BrowserState
	answers   []authAnswerCall
	answerErr error
}

func (s *authSession) State() dservice.BrowserState { return s.state }
func (s *authSession) Page() dservice.BrowserPage   { return s.state.Page }
func (s *authSession) Profile() string              { return "default" }
func (s *authSession) Navigate(context.Context, dservice.BrowserLoad) error {
	return nil
}
func (s *authSession) Screenshot(context.Context) ([]byte, error) {
	return []byte("png"), nil
}
func (s *authSession) AnswerAuth(_ context.Context, id string, cancel bool, username, password string) error {
	s.answers = append(s.answers, authAnswerCall{id: id, cancel: cancel, username: username, password: password})
	return s.answerErr
}

// authBrowser serves the fake session on both lookups.
type authBrowser struct {
	dservice.Browser
	session *authSession
}

func (b *authBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}
func (b *authBrowser) Open(context.Context, string) (dservice.BrowserSession, error) {
	return b.session, nil
}
func (b *authBrowser) Session(string) (dservice.BrowserSession, bool) {
	return b.session, b.session != nil
}

// authFixture wires an App on the chromedp path — no native connector —
// with the given session and login vault.
func authFixture(t *testing.T, session *authSession, repo *loginRepoFake) *App {
	t.Helper()
	return New(&authBrowser{session: session}, nil, repo, nil)
}

func authPromptState() dservice.BrowserState {
	return dservice.BrowserState{
		Page:       dservice.BrowserPage{URL: "https://a.test/", Title: "denied"},
		AuthPrompt: &dservice.BrowserAuthPrompt{ID: "prompt-1", Origin: "https://a.test", Realm: "staff"},
	}
}

// A1: chromedp Navigate reports the open prompt with the same text the
// native path gives — realm included.
func TestNavigateAuthPromptText(t *testing.T) {
	s := &authSession{state: authPromptState()}
	app := authFixture(t, s, newLoginRepoFake())
	res, err := app.Navigate(context.Background(), "c1", "https://a.test/")
	if err != nil {
		t.Fatal(err)
	}
	want := `the page waits on an HTTP sign-in for https://a.test (realm "staff"): call browser_vault_fill to answer it with a saved login, or ask the owner to answer it in the Browser panel`
	if res.Text != want {
		t.Fatalf("text = %q, want %q", res.Text, want)
	}
}

// A1b: without a realm the text omits the parenthetical.
func TestNavigateAuthPromptTextNoRealm(t *testing.T) {
	st := authPromptState()
	st.AuthPrompt.Realm = ""
	s := &authSession{state: st}
	app := authFixture(t, s, newLoginRepoFake())
	res, err := app.Navigate(context.Background(), "c1", "https://a.test/")
	if err != nil {
		t.Fatal(err)
	}
	want := "the page waits on an HTTP sign-in for https://a.test: call browser_vault_fill to answer it with a saved login, or ask the owner to answer it in the Browser panel"
	if res.Text != want {
		t.Fatalf("text = %q, want %q", res.Text, want)
	}
}

// A2: VaultFill answers an open prompt with the vault's login for the
// prompt's origin — credentials reach only the session call.
func TestVaultFillAuthPrompt(t *testing.T) {
	repo := newLoginRepoFake()
	repo.add(t, "default", "https://a.test", "ops", "s3cret-pw")
	s := &authSession{state: authPromptState()}
	app := authFixture(t, s, repo)

	res, err := app.VaultFill(context.Background(), "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	want := "answered the HTTP sign-in for https://a.test with the saved login for ops; the page continues loading"
	if res.Text != want {
		t.Fatalf("text = %q, want %q", res.Text, want)
	}
	if strings.Contains(res.Text, "s3cret-pw") {
		t.Fatalf("password leaked into the result: %q", res.Text)
	}
	if len(s.answers) != 1 {
		t.Fatalf("answers = %+v", s.answers)
	}
	got := s.answers[0]
	if got.id != "prompt-1" || got.cancel || got.username != "ops" || got.password != "s3cret-pw" {
		t.Fatalf("answer = %+v", got)
	}
}

// A3: a prompt whose origin has no saved login answers nothing and
// points the agent at the owner.
func TestVaultFillAuthPromptNoLogin(t *testing.T) {
	repo := newLoginRepoFake()
	repo.add(t, "default", "https://other.test", "ops", "pw")
	s := &authSession{state: authPromptState()}
	app := authFixture(t, s, repo)

	res, err := app.VaultFill(context.Background(), "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	want := "the page waits on an HTTP sign-in for https://a.test, but no login is saved for it; ask the owner to answer the prompt in the Browser panel and save the login"
	if res.Text != want {
		t.Fatalf("text = %q, want %q", res.Text, want)
	}
	if len(s.answers) != 0 {
		t.Fatalf("session AnswerAuth ran with no matching login: %+v", s.answers)
	}
}

// A4: a typed answer marked Save stores the login for the prompt's
// origin in the tab's profile, then answers with it.
func TestAnswerAuthChromedpTypedSave(t *testing.T) {
	repo := newLoginRepoFake()
	s := &authSession{state: authPromptState()}
	app := authFixture(t, s, repo)

	st, open, err := app.AnswerAuth(context.Background(), "c1",
		AuthAnswer{ID: "prompt-1", Username: "typed", Password: "typed-pw", Save: true})
	if err != nil {
		t.Fatal(err)
	}
	if !open {
		t.Fatal("open = false, want true")
	}
	if st.AuthPrompt == nil || st.AuthPrompt.ID != "prompt-1" {
		t.Fatalf("state = %+v", st)
	}
	if len(s.answers) != 1 {
		t.Fatalf("answers = %+v", s.answers)
	}
	got := s.answers[0]
	if got.id != "prompt-1" || got.cancel || got.username != "typed" || got.password != "typed-pw" {
		t.Fatalf("answer = %+v", got)
	}
	if repo.saveCount() != 1 {
		t.Fatalf("saves = %d, want 1", repo.saveCount())
	}
	l := repo.saved[0].login
	if l.Profile() != "default" || l.Origin() != "https://a.test" || l.Username() != "typed" {
		t.Fatalf("saved login = %+v", l)
	}
	if repo.saved[0].password != "typed-pw" {
		t.Fatalf("saved password = %q", repo.saved[0].password)
	}
}

// A5: no lease and no session is a 404.
func TestAnswerAuthChromedpNoSession(t *testing.T) {
	app := authFixture(t, nil, newLoginRepoFake())
	_, _, err := app.AnswerAuth(context.Background(), "c1", AuthAnswer{ID: "p", Cancel: true})
	if got := appStatus(t, err); got != http.StatusNotFound {
		t.Fatalf("status = %d, want %d (%v)", got, http.StatusNotFound, err)
	}
}

// A6: a session whose state shows no prompt answers 409 and never
// reaches the session's AnswerAuth.
func TestAnswerAuthChromedpNoPrompt(t *testing.T) {
	s := &authSession{state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://a.test/"}}}
	app := authFixture(t, s, newLoginRepoFake())
	_, _, err := app.AnswerAuth(context.Background(), "c1",
		AuthAnswer{ID: "prompt-1", Username: "u", Password: "p"})
	if got := appStatus(t, err); got != http.StatusConflict {
		t.Fatalf("status = %d, want %d (%v)", got, http.StatusConflict, err)
	}
	if !strings.Contains(err.Error(), "the sign-in prompt is no longer open") {
		t.Fatalf("message = %q", err.Error())
	}
	if len(s.answers) != 0 {
		t.Fatalf("session AnswerAuth ran with no open prompt: %+v", s.answers)
	}
}

// A7: the session's stale-id answer maps to the same 409.
func TestAnswerAuthChromedpStalePrompt(t *testing.T) {
	s := &authSession{state: authPromptState(), answerErr: dservice.ErrNoAuthPrompt}
	app := authFixture(t, s, newLoginRepoFake())
	_, _, err := app.AnswerAuth(context.Background(), "c1",
		AuthAnswer{ID: "prompt-1", Username: "u", Password: "p"})
	if got := appStatus(t, err); got != http.StatusConflict {
		t.Fatalf("status = %d, want %d (%v)", got, http.StatusConflict, err)
	}
	if !strings.Contains(err.Error(), "the sign-in prompt is no longer open") {
		t.Fatalf("message = %q", err.Error())
	}
}

// A7b: a session AnswerAuth failure that is not the stale prompt passes
// through unmapped.
func TestAnswerAuthChromedpSessionError(t *testing.T) {
	boom := errors.New("boom")
	s := &authSession{state: authPromptState(), answerErr: boom}
	app := authFixture(t, s, newLoginRepoFake())
	_, _, err := app.AnswerAuth(context.Background(), "c1",
		AuthAnswer{ID: "prompt-1", Username: "u", Password: "p"})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}
