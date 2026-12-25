package appbrowser

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	servicebrowser "github.com/jahrulnr/nusashell/infrastructure/service/browser"
)

// loginRepoFake is the drepo.BrowserLogin double: logins by id, their
// passwords aside, Save calls recorded.
type loginRepoFake struct {
	mu        sync.Mutex
	items     map[string]*aggregate.BrowserLogin
	order     []string
	passwords map[string]string
	saved     []loginSaveCall
	err       error
}

type loginSaveCall struct {
	login    aggregate.BrowserLogin
	password string
}

func newLoginRepoFake() *loginRepoFake {
	return &loginRepoFake{items: map[string]*aggregate.BrowserLogin{}, passwords: map[string]string{}}
}

// add stores a login the way Save would and returns its id.
func (f *loginRepoFake) add(t *testing.T, profile, origin, username, password string) string {
	t.Helper()
	l, err := aggregate.NewBrowserLogin("", profile, origin, username, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[l.ID()] = l
	f.order = append(f.order, l.ID())
	f.passwords[l.ID()] = password
	return l.ID()
}

func (f *loginRepoFake) Save(_ context.Context, l *aggregate.BrowserLogin, password string) (*aggregate.BrowserLogin, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.saved = append(f.saved, loginSaveCall{login: *l, password: password})
	f.items[l.ID()] = l
	f.passwords[l.ID()] = password
	return l, nil
}

func (f *loginRepoFake) List(_ context.Context, profile string) ([]aggregate.BrowserLogin, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var out []aggregate.BrowserLogin
	for _, id := range f.order {
		l := f.items[id]
		if profile == "" || l.Profile() == profile {
			out = append(out, *l)
		}
	}
	return out, nil
}

func (f *loginRepoFake) Get(_ context.Context, id string) (*aggregate.BrowserLogin, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if l, ok := f.items[id]; ok {
		cp := *l
		return &cp, nil
	}
	return nil, apperror.NewNotFoundError("saved login "+id, nil)
}

func (f *loginRepoFake) Password(_ context.Context, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	if pw, ok := f.passwords[id]; ok {
		return pw, nil
	}
	return "", apperror.NewNotFoundError("saved login "+id, nil)
}

func (f *loginRepoFake) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if _, ok := f.items[id]; !ok {
		return apperror.NewNotFoundError("saved login "+id, nil)
	}
	delete(f.items, id)
	delete(f.passwords, id)
	return nil
}

func (f *loginRepoFake) saveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.saved)
}

// nativeLoginFixture wires an App with the login vault and a fast drain
// tick; the page programs are the full set.
func nativeLoginFixture(t *testing.T, repo drepo.BrowserLogin) (*App, *connectorFake, *chromedpFake, *nativeFake) {
	t.Helper()
	conn, cf, clock := &connectorFake{}, &chromedpFake{}, newTestClock()
	app := New(cf, nil, repo, nil)
	app.now = clock.Now
	app.UseNativeConnector(conn.connect)
	app.UseKeyEvents(testKeyEvents)
	app.UsePageScripts(testPageScripts())
	app.loginTick = time.Millisecond
	if err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken); err != nil {
		t.Fatal(err)
	}
	return app, conn, cf, conn.live(t)
}

// loginDrainControl is the canned answer the login drain evaluate
// gets. Install it before Navigate — the write must happen-before the
// capture loop's first tick — then fire() stages payloads: the first
// drain takes them, later drains see the empty buffer, the splice
// contract.
type loginDrainControl struct {
	mu   sync.Mutex
	next string // JSON array of payload strings; "" is the empty buffer
}

func (c *loginDrainControl) install(nb *nativeFake) {
	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		if !strings.Contains(expr, "__nusaLogins") {
			return json.RawMessage("null"), nil
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.next == "" {
			return json.RawMessage("[]"), nil
		}
		out := c.next
		c.next = ""
		return json.RawMessage(out), nil
	}
}

func (c *loginDrainControl) fire(payloads ...string) {
	raw, _ := json.Marshal(payloads)
	c.mu.Lock()
	c.next = string(raw)
	c.mu.Unlock()
}

// loginFillControl answers the vault-fill programs: locate reports the
// staged JSON, focus lands, commit is a no-op. Install before Navigate
// for the same happens-before reason; setLoc swaps the locate answer.
type loginFillControl struct {
	mu  sync.Mutex
	loc string
}

func (c *loginFillControl) install(nb *nativeFake) {
	c.loc = `{"status":"no-field"}`
	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		switch {
		case strings.Contains(expr, "login-locate"):
			c.mu.Lock()
			defer c.mu.Unlock()
			return json.RawMessage(c.loc), nil
		case strings.Contains(expr, "login-focus"):
			return json.RawMessage(`{"status":"ok","focused":true}`), nil
		case strings.Contains(expr, "login-commit"):
			return json.RawMessage(`true`), nil
		}
		return json.RawMessage("null"), nil
	}
}

func (c *loginFillControl) setLoc(loc string) {
	c.mu.Lock()
	c.loc = loc
	c.mu.Unlock()
}

// loginOfferOf polls Status until the offer appears and returns it.
func loginOfferOf(t *testing.T, app *App, convID string) dservice.BrowserLoginOffer {
	t.Helper()
	var offer *dservice.BrowserLoginOffer
	waitForCond(t, "login offer", func() bool {
		st, open, err := app.Status(context.Background(), convID)
		if err != nil || !open {
			return false
		}
		offer = st.LoginOffer
		return offer != nil
	})
	return *offer
}

// TestNativeLoginTapInstallAndDrain proves the tap lands as a
// document-start init script on arm and the drain turns a buffered
// submit into the pending offer status reports.
func waitForCond(t *testing.T, name string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", name)
}

func TestNativeLoginTapInstallAndDrain(t *testing.T) {
	repo := newLoginRepoFake()
	app, _, cf, nb := nativeLoginFixture(t, repo)
	ctx := context.Background()
	drn := &loginDrainControl{}
	drn.install(nb)
	if _, err := app.Navigate(ctx, "c1", "https://login.test/"); err != nil {
		t.Fatal(err)
	}

	// The tap installed runImmediately on the armed tab.
	var tapOK bool
	for _, c := range nb.callsOf("AddInitScript") {
		args, ok := c.args.(struct {
			TabID          string
			Source         string
			RunImmediately bool
		})
		if ok && args.Source == servicebrowser.LoginTapJS && args.RunImmediately {
			tapOK = true
		}
	}
	if !tapOK {
		t.Fatalf("login tap not installed: %v", nb.callsOf("AddInitScript"))
	}

	payload := `{"origin":"https://login.test","username":"jane","password":"pw1"}`
	drn.fire(payload)
	offer := loginOfferOf(t, app, "c1")
	if !strings.HasPrefix(offer.ID, "offer_") || offer.Origin != "https://login.test" || offer.Username != "jane" {
		t.Fatalf("offer = %+v", offer)
	}
	// The offer is the status field both modes share.
	st, open, err := app.Status(ctx, "c1")
	if err != nil || !open || st.LoginOffer == nil || st.LoginOffer.ID != offer.ID {
		t.Fatalf("status offer = %+v open=%v err=%v", st.LoginOffer, open, err)
	}
	cf.assertQuiet(t)
}

// TestNativeLoginOfferDecide covers save, dismiss, and the unknown-id
// problem.
func TestNativeLoginOfferDecide(t *testing.T) {
	repo := newLoginRepoFake()
	app, _, _, nb := nativeLoginFixture(t, repo)
	ctx := context.Background()
	drn := &loginDrainControl{}
	drn.install(nb)
	if _, err := app.Navigate(ctx, "c1", "https://login.test/"); err != nil {
		t.Fatal(err)
	}
	payload := `{"origin":"https://login.test","username":"jane","password":"pw1"}`
	drn.fire(payload)
	offer := loginOfferOf(t, app, "c1")

	// Unknown id: the chromedp problem.
	err := app.DecideLogin(ctx, "c1", "offer_nope", true, nil, nil)
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotFound {
		t.Fatalf("unknown offer = %d %q", ae.StatusCode(), ae.Error())
	}

	// Save with owner edits: username override lands, password from
	// the capture when the body gives none.
	user := "janet"
	if err := app.DecideLogin(ctx, "c1", offer.ID, true, &user, nil); err != nil {
		t.Fatalf("decide save: %v", err)
	}
	if repo.saveCount() != 1 {
		t.Fatalf("saves = %d", repo.saveCount())
	}
	saved := repo.saved[0]
	if saved.login.Profile() != "default" || saved.login.Origin() != "https://login.test" ||
		saved.login.Username() != "janet" || saved.password != "pw1" {
		t.Fatalf("saved = %+v pw=%q", saved.login, saved.password)
	}
	// Offer cleared.
	st, _, _ := app.Status(ctx, "c1")
	if st.LoginOffer != nil {
		t.Fatalf("offer still pending: %+v", st.LoginOffer)
	}

	// A second capture dismissed with save=false stores nothing.
	payload2 := `{"origin":"https://login.test","username":"bob","password":"pw2"}`
	drn.fire(payload2)
	offer2 := loginOfferOf(t, app, "c1")
	if err := app.DecideLogin(ctx, "c1", offer2.ID, false, nil, nil); err != nil {
		t.Fatalf("decide dismiss: %v", err)
	}
	if repo.saveCount() != 1 {
		t.Fatalf("dismiss saved: %d", repo.saveCount())
	}
}

// TestNativePageLogins filters saved logins to the page's origin in the
// native profile.
func TestNativePageLogins(t *testing.T) {
	repo := newLoginRepoFake()
	match := repo.add(t, "default", "https://login.test", "jane", "pw1")
	repo.add(t, "default", "https://other.test", "other", "pw2")
	repo.add(t, "work", "https://login.test", "jane-work", "pw3")
	app, _, _, _ := nativeLoginFixture(t, repo)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://login.test/signin"); err != nil {
		t.Fatal(err)
	}
	views, err := app.PageLogins(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].ID != match || views[0].Username != "jane" || views[0].Profile != "default" {
		t.Fatalf("views = %+v", views)
	}
}

// loginStepNames reduces the call log to the fill sequence markers.
func loginStepNames(nb *nativeFake) []string {
	var out []string
	for _, c := range nb.calls {
		switch c.name {
		case "Evaluate":
			expr := c.args.(string)
			switch {
			case strings.Contains(expr, "login-locate"):
				out = append(out, "locate")
			case strings.Contains(expr, "login-focus"):
				if strings.Contains(expr, `"u"`) {
					out = append(out, "focus-u")
				} else {
					out = append(out, "focus-pw")
				}
			case strings.Contains(expr, "login-commit"):
				if strings.Contains(expr, `"u"`) {
					out = append(out, "commit-u")
				} else {
					out = append(out, "commit-pw")
				}
			}
		case "InsertText":
			out = append(out, "insert:"+c.args.(string))
		}
	}
	return out
}

// assertPasswordOnlyInInsertText proves the vault password never
// entered an evaluate expression.
func assertPasswordOnlyInInsertText(t *testing.T, nb *nativeFake, password string) {
	t.Helper()
	for _, expr := range evalExpressions(nb) {
		if strings.Contains(expr, password) {
			t.Fatalf("password reached an evaluate expression:\n%s", expr)
		}
	}
}

// TestNativeAutofillOrder pins VaultFill's sequence: locate, focus and
// insert the username, focus and insert the password — the password
// only ever through InsertText.
func TestNativeAutofillOrder(t *testing.T) {
	repo := newLoginRepoFake()
	id := repo.add(t, "default", "https://login.test", "jane", "vault-pw")
	app, _, _, nb := nativeLoginFixture(t, repo)
	ctx := context.Background()
	fill := &loginFillControl{}
	fill.install(nb)
	if _, err := app.Navigate(ctx, "c1", "https://login.test/signin"); err != nil {
		t.Fatal(err)
	}
	nb.reset()
	fill.setLoc(`{"status":"ready","hasU":true,"curU":"","curPw":""}`)

	filled, err := app.Autofill(ctx, "c1", id)
	if err != nil || !filled {
		t.Fatalf("autofill = %v %v", filled, err)
	}
	want := []string{"locate", "focus-u", "insert:jane", "commit-u", "focus-pw", "insert:vault-pw", "commit-pw"}
	got := loginStepNames(nb)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("sequence = %v, want %v", got, want)
	}
	assertPasswordOnlyInInsertText(t, nb, "vault-pw")
	// The password is masked in tool output from then on.
	if m := app.Mask("c1", "pw vault-pw here"); m != "pw [[vault:password]] here" {
		t.Fatalf("mask = %q", m)
	}
}

// TestNativeAutofillProblems mirrors the chromedp refusals.
func TestNativeAutofillProblems(t *testing.T) {
	repo := newLoginRepoFake()
	other := repo.add(t, "default", "https://other.test", "jane", "pw")
	app, _, _, nb := nativeLoginFixture(t, repo)
	ctx := context.Background()
	fill := &loginFillControl{}
	fill.install(nb)
	if _, err := app.Navigate(ctx, "c1", "https://login.test/signin"); err != nil {
		t.Fatal(err)
	}

	// Unknown id: the repository's not-found.
	_, err := app.Autofill(ctx, "c1", "login_nope")
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusNotFound {
		t.Fatalf("unknown login = %d %q", ae.StatusCode(), ae.Error())
	}
	// Right id, wrong page: the 409 text.
	_, err = app.Autofill(ctx, "c1", other)
	ae = appErr(t, err)
	if ae.StatusCode() != http.StatusConflict || ae.Error() != "that login is not for this page" {
		t.Fatalf("wrong origin = %d %q", ae.StatusCode(), ae.Error())
	}
	// A page with no login form answers filled=false.
	mine := repo.add(t, "default", "https://login.test", "jane", "pw")
	nb.reset()
	fill.setLoc(`{"status":"no-field"}`)
	filled, err := app.Autofill(ctx, "c1", mine)
	if err != nil || filled {
		t.Fatalf("no-field autofill = %v %v", filled, err)
	}
	// other-origin is the same answer.
	fill.setLoc(`{"status":"other-origin"}`)
	filled, err = app.Autofill(ctx, "c1", mine)
	if err != nil || filled {
		t.Fatalf("other-origin autofill = %v %v", filled, err)
	}
}

// TestNativeVaultFill covers the agent-facing fill: the origin's login
// fills empty fields, a different existing password refuses, and the
// result texts mirror the chromedp path.
func TestNativeVaultFill(t *testing.T) {
	repo := newLoginRepoFake()
	repo.add(t, "default", "https://login.test", "jane", "vault-pw")
	app, _, _, nb := nativeLoginFixture(t, repo)
	ctx := context.Background()
	fill := &loginFillControl{}
	fill.install(nb)
	if _, err := app.Navigate(ctx, "c1", "https://login.test/signin"); err != nil {
		t.Fatal(err)
	}

	// Empty fields fill.
	nb.reset()
	fill.setLoc(`{"status":"ready","hasU":true,"curU":"","curPw":""}`)
	res, err := app.VaultFill(ctx, "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "filled the saved login for jane; the form is not submitted" {
		t.Fatalf("text = %q", res.Text)
	}

	// A different existing password is not clobbered (replace=false).
	nb.reset()
	fill.setLoc(`{"status":"ready","hasU":true,"curU":"","curPw":"other-pw"}`)
	res, err = app.VaultFill(ctx, "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "a saved login exists but the page has no matching empty login fields" {
		t.Fatalf("text = %q", res.Text)
	}
	if nb.called("InsertText") {
		t.Fatal("clobbering fill inserted text")
	}

	// No login for the page.
	if _, err := app.Navigate(ctx, "c1", "https://elsewhere.test/"); err != nil {
		t.Fatal(err)
	}
	res, err = app.VaultFill(ctx, "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "no saved login for this page" {
		t.Fatalf("text = %q", res.Text)
	}
}

// TestNativeVaultFillNoLoginsStore answers the no-vault text like the
// chromedp path.
func TestNativeVaultFillNoLoginsStore(t *testing.T) {
	app, _, _, _ := nativeLoginFixture(t, nil)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://login.test/"); err != nil {
		t.Fatal(err)
	}
	res, err := app.VaultFill(ctx, "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "no saved logins" {
		t.Fatalf("text = %q", res.Text)
	}
}

// #356: an open sign-in prompt is answered through AnswerAuth with the
// vault's login for the prompt's origin — the password reaches only the
// bridge, never the result text.
func TestNativeVaultFillAuthPrompt(t *testing.T) {
	repo := newLoginRepoFake()
	repo.add(t, "default", "https://a.test", "ops", "s3cret-pw")
	app, _, _, nb := nativeLoginFixture(t, repo)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "prompt-1", Origin: "https://a.test", Realm: "staff"}

	res, err := app.VaultFill(ctx, "c1", "")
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
	if res.Page.URL != "https://a.test/" {
		t.Fatalf("page = %+v", res.Page)
	}
	if len(nb.authAnswers) != 1 {
		t.Fatalf("authAnswers = %+v", nb.authAnswers)
	}
	got := nb.authAnswers[0]
	if got.promptID != "prompt-1" || got.cancel || got.username != "ops" || got.password != "s3cret-pw" {
		t.Fatalf("auth answer = %+v", got)
	}
}

// The username argument picks the matching saved login when several
// exist for the prompt's origin.
func TestNativeVaultFillAuthPromptUsername(t *testing.T) {
	repo := newLoginRepoFake()
	repo.add(t, "default", "https://a.test", "a", "pw-a")
	repo.add(t, "default", "https://a.test", "b", "pw-b")
	app, _, _, nb := nativeLoginFixture(t, repo)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "prompt-1", Origin: "https://a.test"}

	res, err := app.VaultFill(ctx, "c1", "b")
	if err != nil {
		t.Fatal(err)
	}
	want := "answered the HTTP sign-in for https://a.test with the saved login for b; the page continues loading"
	if res.Text != want {
		t.Fatalf("text = %q, want %q", res.Text, want)
	}
	if len(nb.authAnswers) != 1 {
		t.Fatalf("authAnswers = %+v", nb.authAnswers)
	}
	got := nb.authAnswers[0]
	if got.cancel || got.username != "b" || got.password != "pw-b" {
		t.Fatalf("auth answer = %+v", got)
	}
}

// A prompt whose origin has no saved login answers nothing and points
// the agent at the owner.
func TestNativeVaultFillAuthPromptNoLogin(t *testing.T) {
	repo := newLoginRepoFake()
	repo.add(t, "default", "https://other.test", "ops", "pw")
	app, _, _, nb := nativeLoginFixture(t, repo)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.statePrompt = &dservice.BrowserAuthPrompt{ID: "prompt-1", Origin: "https://a.test"}

	res, err := app.VaultFill(ctx, "c1", "")
	if err != nil {
		t.Fatal(err)
	}
	want := "the page waits on an HTTP sign-in for https://a.test, but no login is saved for it; ask the owner to answer the prompt in the Browser panel and save the login"
	if res.Text != want {
		t.Fatalf("text = %q, want %q", res.Text, want)
	}
	if len(nb.authAnswers) != 0 {
		t.Fatalf("AnswerAuth ran with no matching login: %+v", nb.authAnswers)
	}
}
