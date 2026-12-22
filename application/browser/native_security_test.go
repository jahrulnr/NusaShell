package appbrowser

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// appStatus is the status code an AppError carries; a non-AppError fails
// the test.
func appStatus(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	return apperror.As(err).StatusCode()
}

// The AnswerAuth input invariant: exactly one answer kind, no credentials
// on a cancel, no saved/typed mix, fields within the bridge's bounds —
// all refused before any side effect.
func TestAnswerAuthValidation(t *testing.T) {
	app := New(&chromedpFake{}, nil, nil, nil, nil)
	ctx := context.Background()
	long := strings.Repeat("x", 1100)
	tests := []struct {
		name    string
		in      AuthAnswer
		want    int
		message string
	}{
		{"missing id", AuthAnswer{Cancel: true}, http.StatusBadRequest, "browser sign-in id is required"},
		{"long id", AuthAnswer{ID: strings.Repeat("x", 129), Cancel: true}, http.StatusBadRequest, "browser sign-in id is required"},
		{"cancel with username", AuthAnswer{ID: "p", Cancel: true, Username: "u"}, http.StatusBadRequest, "browser sign-in cancel takes no credentials"},
		{"cancel with password", AuthAnswer{ID: "p", Cancel: true, Password: "p"}, http.StatusBadRequest, "browser sign-in cancel takes no credentials"},
		{"cancel with login id", AuthAnswer{ID: "p", Cancel: true, LoginID: "l"}, http.StatusBadRequest, "browser sign-in cancel takes no credentials"},
		{"cancel with save", AuthAnswer{ID: "p", Cancel: true, Save: true}, http.StatusBadRequest, "browser sign-in cancel takes no credentials"},
		{"saved and typed", AuthAnswer{ID: "p", LoginID: "l", Username: "u", Password: "p"}, http.StatusBadRequest, "browser sign-in takes a saved login or a typed login, not both"},
		{"saved plus typed password", AuthAnswer{ID: "p", LoginID: "l", Password: "p"}, http.StatusBadRequest, "browser sign-in takes a saved login or a typed login, not both"},
		{"save on saved login", AuthAnswer{ID: "p", LoginID: "l", Save: true}, http.StatusBadRequest, "browser sign-in save needs a typed login"},
		{"no answer kind", AuthAnswer{ID: "p"}, http.StatusBadRequest, "browser sign-in needs a username and a password"},
		{"typed without password", AuthAnswer{ID: "p", Username: "u"}, http.StatusBadRequest, "browser sign-in needs a username and a password"},
		{"typed without username", AuthAnswer{ID: "p", Password: "p"}, http.StatusBadRequest, "browser sign-in needs a username and a password"},
		{"username too long", AuthAnswer{ID: "p", Username: long[:257], Password: "p"}, http.StatusBadRequest, "browser sign-in username is too long"},
		{"password too long", AuthAnswer{ID: "p", Username: "u", Password: long[:1025]}, http.StatusBadRequest, "browser sign-in password is too long"},
		{"login id too long", AuthAnswer{ID: "p", LoginID: strings.Repeat("x", 129)}, http.StatusBadRequest, "browser sign-in login id is too long"},
		// Valid shapes pass validation and reach the session lookup,
		// which finds no browser session and refuses them as missing.
		{"cancel", AuthAnswer{ID: "p", Cancel: true}, http.StatusNotFound, ""},
		{"saved login", AuthAnswer{ID: "p", LoginID: "l"}, http.StatusNotFound, ""},
		{"typed login", AuthAnswer{ID: "p", Username: "u", Password: "p"}, http.StatusNotFound, ""},
		{"typed login save", AuthAnswer{ID: "p", Username: "u", Password: "p", Save: true}, http.StatusNotFound, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := app.AnswerAuth(ctx, "c1", tc.in)
			if got := appStatus(t, err); got != tc.want {
				t.Fatalf("status = %d, want %d (%v)", got, tc.want, err)
			}
			if tc.message != "" && !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("message = %q, want %q", err.Error(), tc.message)
			}
		})
	}
}

// securityFixture wires the native lease live with the login vault and
// parks the capture loops, and opens one tab on a page.
func securityFixture(t *testing.T) (*App, *nativeFake, *loginRepoFake, string) {
	t.Helper()
	app, _, _, nb, logins, _, _ := nativeProfileFixture(t)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://good.test/"); err != nil {
		t.Fatalf("open tab: %v", err)
	}
	tabID := nb.lastTabID("c1")
	return app, nb, logins, tabID
}

// TrustCertificate refuses a bad host before the bridge, maps the
// bridge's no-pending answer to 409, and answers the room's state.
func TestTrustCertificate(t *testing.T) {
	app, nb, _, _ := securityFixture(t)
	ctx := context.Background()

	for _, host := range []string{"", strings.Repeat("x", 254)} {
		if _, _, err := app.TrustCertificate(ctx, "c1", host); appStatus(t, err) != http.StatusBadRequest ||
			!strings.Contains(err.Error(), "browser certificate host is required") {
			t.Fatalf("host %q: %v", host, err)
		}
	}
	if nb.called("TrustCertificate") {
		t.Fatal("bad host reached the bridge")
	}

	if _, _, err := app.TrustCertificate(ctx, "c1", "bad.test"); err != nil {
		t.Fatalf("trust: %v", err)
	}
	args, _ := nb.argsOf("TrustCertificate")
	if args != "bad.test" {
		t.Fatalf("TrustCertificate arg = %v", args)
	}

	nb.failCall("TrustCertificate", dservice.ErrNoPendingCertificate)
	_, _, err := app.TrustCertificate(ctx, "c1", "bad.test")
	if appStatus(t, err) != http.StatusConflict ||
		!strings.Contains(err.Error(), "the desktop browser has no untrusted certificate for that host on this tab") {
		t.Fatalf("no pending: %v", err)
	}
	nb.healCall("TrustCertificate")
}

// The state read carries the tab's certificate and sign-in prompt to the
// room's BrowserState.
func TestNativeStatusSecurityFields(t *testing.T) {
	app, nb, _, _ := securityFixture(t)
	ctx := context.Background()
	nb.stateCert = &dservice.BrowserCertificate{Host: "bad.test", Code: "net::ERR_CERT_AUTHORITY_INVALID"}
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://login.test", Realm: "Members"}

	st, native, err := app.Status(ctx, "c1")
	if err != nil || !native {
		t.Fatalf("status: %v native=%v", err, native)
	}
	if st.Certificate == nil || st.Certificate.Host != "bad.test" {
		t.Fatalf("certificate = %+v", st.Certificate)
	}
	if st.AuthPrompt == nil || st.AuthPrompt.ID != "p1" || st.AuthPrompt.Origin != "https://login.test" {
		t.Fatalf("authPrompt = %+v", st.AuthPrompt)
	}
}

// AnswerAuth cancel declines the prompt with no credentials on the wire.
func TestAnswerAuthCancel(t *testing.T) {
	app, nb, _, _ := securityFixture(t)
	ctx := context.Background()
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://login.test", Realm: ""}

	if _, _, err := app.AnswerAuth(ctx, "c1", AuthAnswer{ID: "p1", Cancel: true}); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if len(nb.authAnswers) != 1 {
		t.Fatalf("answers = %v", nb.authAnswers)
	}
	got := nb.authAnswers[0]
	if !got.cancel || got.promptID != "p1" || got.username != "" || got.password != "" {
		t.Fatalf("answer = %+v", got)
	}
}

// AnswerAuth with a typed login sends the credentials; Save stores them
// in the tab profile's vault first.
func TestAnswerAuthTypedLogin(t *testing.T) {
	app, nb, logins, _ := securityFixture(t)
	ctx := context.Background()
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://login.test", Realm: ""}

	if _, _, err := app.AnswerAuth(ctx, "c1", AuthAnswer{ID: "p1", Username: "u", Password: "p"}); err != nil {
		t.Fatalf("typed: %v", err)
	}
	if logins.saveCount() != 0 {
		t.Fatal("unsaved typed login was stored")
	}
	got := nb.authAnswers[0]
	if got.cancel || got.username != "u" || got.password != "p" {
		t.Fatalf("answer = %+v", got)
	}

	nb.statePrompt.ID = "p2"
	if _, _, err := app.AnswerAuth(ctx, "c1", AuthAnswer{ID: "p2", Username: "u2", Password: "p2", Save: true}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if logins.saveCount() != 1 {
		t.Fatalf("saves = %d", logins.saveCount())
	}
	saved := logins.saved[0]
	if saved.login.Origin() != "https://login.test" || saved.login.Username() != "u2" || saved.password != "p2" {
		t.Fatalf("saved = %+v", saved)
	}
	if got := nb.authAnswers[1]; got.username != "u2" || got.password != "p2" {
		t.Fatalf("answer = %+v", got)
	}
}

// A failed vault write answers 500 and the bridge is never called — the
// prompt stays open for another try.
func TestAnswerAuthSaveFailureKeepsPrompt(t *testing.T) {
	app, nb, logins, _ := securityFixture(t)
	ctx := context.Background()
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://login.test", Realm: ""}
	logins.err = errors.New("disk full")

	_, _, err := app.AnswerAuth(ctx, "c1", AuthAnswer{ID: "p1", Username: "u", Password: "p", Save: true})
	if appStatus(t, err) != http.StatusInternalServerError ||
		!strings.Contains(err.Error(), "The login could not be saved: disk full") {
		t.Fatalf("save failure: %v", err)
	}
	if nb.called("AnswerAuth") {
		t.Fatal("bridge answered despite the failed save")
	}
}

// A saved login answers with its stored credentials — only when it
// belongs to the tab's profile and the prompt's origin.
func TestAnswerAuthSavedLogin(t *testing.T) {
	app, nb, logins, _ := securityFixture(t)
	ctx := context.Background()
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://login.test", Realm: ""}

	id := logins.add(t, "default", "https://login.test", "saved-u", "saved-p")
	if _, _, err := app.AnswerAuth(ctx, "c1", AuthAnswer{ID: "p1", LoginID: id}); err != nil {
		t.Fatalf("saved: %v", err)
	}
	got := nb.authAnswers[0]
	if got.cancel || got.username != "saved-u" || got.password != "saved-p" {
		t.Fatalf("answer = %+v", got)
	}

	// Another site's login is a conflict; a missing or foreign-profile
	// one is not found. None reaches the bridge.
	other := logins.add(t, "default", "https://other.test", "o", "o")
	foreign := logins.add(t, "work", "https://login.test", "w", "w")
	before := len(nb.authAnswers)
	for name, in := range map[string]AuthAnswer{
		"other origin":  {ID: "p1", LoginID: other},
		"other profile": {ID: "p1", LoginID: foreign},
		"missing":       {ID: "p1", LoginID: "login_nope"},
	} {
		_, _, err := app.AnswerAuth(ctx, "c1", in)
		want := http.StatusConflict
		if name != "other origin" {
			want = http.StatusNotFound
		}
		if appStatus(t, err) != want {
			t.Fatalf("%s: status = %v, want %d", name, err, want)
		}
	}
	_, _, otherErr := app.AnswerAuth(ctx, "c1", AuthAnswer{ID: "p1", LoginID: other})
	if otherErr == nil || !strings.Contains(otherErr.Error(), "the saved login is for another site") {
		t.Fatalf("other origin message = %v", otherErr)
	}
	if len(nb.authAnswers) != before {
		t.Fatal("a refused saved login reached the bridge")
	}
}

// A prompt the state read no longer shows — or one the bridge reports
// stale — answers the same 409 without side effects.
func TestAnswerAuthNoPrompt(t *testing.T) {
	app, nb, _, _ := securityFixture(t)
	ctx := context.Background()

	// No prompt on the tab at all.
	_, _, err := app.AnswerAuth(ctx, "c1", AuthAnswer{ID: "p1", Cancel: true})
	if appStatus(t, err) != http.StatusConflict ||
		!strings.Contains(err.Error(), "the sign-in prompt is no longer open") {
		t.Fatalf("no prompt: %v", err)
	}
	if nb.called("AnswerAuth") {
		t.Fatal("bridge answered with no open prompt")
	}

	// The prompt shows in state but the bridge says it is gone.
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://login.test", Realm: ""}
	nb.failCall("AnswerAuth", dservice.ErrNoAuthPrompt)
	_, _, err = app.AnswerAuth(ctx, "c1", AuthAnswer{ID: "p1", Cancel: true})
	if appStatus(t, err) != http.StatusConflict ||
		!strings.Contains(err.Error(), "the sign-in prompt is no longer open") {
		t.Fatalf("stale prompt: %v", err)
	}
}

// AnswerAuth on a room with no open tab is the same 404 the other
// tab-scoped native calls give.
func TestAnswerAuthNoTab(t *testing.T) {
	app, _, _, _ := securityFixture(t)
	ctx := context.Background()
	_, _, err := app.AnswerAuth(ctx, "c-empty", AuthAnswer{ID: "p1", Cancel: true})
	if appStatus(t, err) != http.StatusNotFound {
		t.Fatalf("no tab: %v", err)
	}
}
