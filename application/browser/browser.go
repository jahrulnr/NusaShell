// Package appbrowser is the browser use case: each thread drives its own
// browser tab — navigate, read the page as a snapshot with element refs, and
// act on those refs — while the owner can watch it live.
package appbrowser

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// maxPause caps browser_wait_for's fixed pause.
const maxPause = 30 * time.Second

// Secrets loads the values a thread's [[env:NAME]] references resolve to:
// its agent's saved environment.
type Secrets func(ctx context.Context, convID string) (map[string]string, error)

// PageScripts is the set of page JavaScript programs and result decoders
// the native composition runs through the bridge's evaluate, injected
// once at composition (UsePageScripts) — the same programs the chromedp
// session reads from the pagescript package. Application holds no
// JavaScript text of its own.
type PageScripts struct {
	Snapshot          string
	ActionPoint       func(ref string) string
	Focus             func(ref string) string
	Fill              func(fields []dservice.BrowserField) string
	Select            func(ref string, values []string) string
	WaitText          func(text string, gone bool) string
	Find              func(query string, step int) string
	SnapshotText      func(raw json.RawMessage) (string, error)
	ActionPointDecode func(ref string, raw json.RawMessage) (float64, float64, error)
	FocusDecode       func(ref string, raw json.RawMessage) (bool, error)
	SelectDecode      func(raw json.RawMessage) (string, error)
	FillDecode        func(raw json.RawMessage) (string, error)
	WaitTextDecode    func(ctx context.Context, eval func(context.Context) (json.RawMessage, error), text string, gone bool, abort func(error) error, poll, bound time.Duration) error
	// ConsoleTap is the document-start program that fills the page's
	// console buffer; ConsoleRead is the expression that reads it back.
	// Both install on every native tab at open; empty leaves the console
	// tap unset.
	ConsoleTap  string
	ConsoleRead string
	// WSShim builds the document-start WebSocket rewrite shim for a
	// rule set; nil leaves native WebSocket routing unwired.
	WSShim func(rules []dservice.BrowserWSShimRule) string
	// SecretPrep is the secret-type prepare expression (validation,
	// focus proof, staged replacement) and SecretFinish reads the
	// element's text back for the caller's compare — the secret never
	// enters either expression. Nil leaves native secret typing unwired.
	SecretPrep   func(ref string, replace bool, insLen int) string
	SecretFinish func(ref string, replace bool) string
	// LoginTap is the document-start submit-capture tap installed on
	// every native tab; LoginDrain is the expression the capture loop
	// evaluates to read and clear the tap's buffer — empty pair leaves
	// native login capture unwired. LoginLocate finds the page's login
	// fields, LoginFocus focuses one, LoginCommit fires its change
	// event; values never appear in them. Nil fill programs refuse the
	// vault fill and autofill.
	LoginTap    string
	LoginDrain  string
	LoginLocate func(origin string) string
	LoginFocus  func(which string) string
	LoginCommit func(which string) string
	// Annotate is the mark program set the native annotate flow
	// evaluates; the zero value leaves native annotate unwired.
	Annotate AnnotateScripts
}

// AnnotateScripts is the page-program set the native annotate path
// evaluates through the bridge: the fused hit-test describe, the
// picker's install / disarm / read expressions the annotate mode arms,
// and the page-info, badge-paint, and badge-removal programs the
// chromedp session shares. Application holds no JavaScript text of
// its own — the strings arrive injected, like the rest of
// PageScripts.
type AnnotateScripts struct {
	// DescribeAt builds the merged pick + descriptor expression for a
	// viewport point.
	DescribeAt func(x, y float64) string
	// Picker builds the install expression for one theme — "dark" or
	// "light" — the comment card and hover chip follow.
	Picker func(theme string) string
	// PickerOff removes that listener and the recorded pick.
	PickerOff string
	// PickerRead answers window.__nusaAnnotate or null.
	PickerRead string
	// PickerClear consumes the recorded pick — the pending comment
	// closed — and removes the badge, leaving the picker armed.
	PickerClear string
	// PickerResultRead answers window.__nusaAnnotateResult or null —
	// the comment card's submitted answer while one waits.
	PickerResultRead string
	// PageInfo is the region/page half of the descriptor.
	PageInfo string
	// MarkerPaint and RegionPaint are the badge painter functions,
	// called as (rectJSON, marker).
	MarkerPaint string
	RegionPaint string
	// MarkerRemove is the badge-removal expression.
	MarkerRemove string
	// ChromeHide and ChromeShow take the picker's outline and comment
	// card out of a screenshot and bring them back.
	ChromeHide string
	ChromeShow string
}

// App drives the threads' browser sessions.
type App struct {
	browser   dservice.Browser
	secrets   Secrets
	logins    drepo.BrowserLogin
	uploads   drepo.Uploads
	picks     drepo.Picks
	outputs   drepo.ToolOutput
	installer dservice.BrowserInstaller
	history   drepo.BrowserHistory
	profiles  drepo.BrowserProfiles

	// nativeConnector turns a registered bridge's coordinates into a
	// connection; nil leaves RegisterNative unavailable.
	nativeConnector func(ctx context.Context, endpoint, token string) (dservice.NativeBrowser, func(), error)
	// keyEvents is the DOM key name → native key_event sequence the
	// chromedp key encoder produces; nil refuses native key presses.
	keyEvents func(name string, modifiers int) ([]dservice.NativeKeyEvent, error)
	// pageScripts is the injected set of page programs and decoders the
	// composed native operations evaluate; nil refuses them.
	pageScripts PageScripts

	mu          sync.Mutex
	masks       map[string]map[string]string // thread → typed secret → its tag
	pending     map[string]*pendingLogin     // thread → login waiting for the owner
	nativeLease *nativeLease                 // live desktop bridge registration
	nativeRooms map[string]*nativeRoom       // thread → remembered native tabs
	now         func() time.Time             // clock seam; tests set it
	// routeDeadline overrides the native route disposition budget in
	// tests; zero uses nativeRouteDeadline.
	routeDeadline time.Duration
	// routeSyncMu serializes native Fetch arm/disarm across every sync
	// caller — the chromedp session's routeMu role — so a clear and an
	// add cannot interleave a tab's enable and disable.
	routeSyncMu sync.Mutex
	// loginTick overrides the native login-capture drain cadence in
	// tests; zero uses nativeLoginPoll.
	loginTick time.Duration
	// navTick overrides the native navigation drain cadence in tests;
	// zero uses nativeLoginPoll.
	navTick time.Duration
	// nativeProfileApply is the last profile_apply answer per profile —
	// the notApplied source the profile list reports under a lease.
	nativeProfileApply map[string]dservice.NativeProfileApply
	// chats is the browser contacts' chats drive; nil refuses them.
	chats *App

	// pageDeps wires the agent-page watcher; nil leaves it off.
	pageDeps *AgentPageDeps
	// pageMu guards the watcher's registries: openedPages is the
	// once-per-(thread,port) record, openedFiles the once-per-(thread,
	// file) one, agentOpened the foreground page NusaShell opened,
	// agentRuns the agent turns' spans, pageTrack the stopped-server
	// poller over the pages still in a tab, pageWatches the live page
	// watcher per conversation — the newest turn's watch retires the
	// last one's.
	pageMu      sync.Mutex
	openedPages map[string]map[int]bool
	openedFiles map[string]map[string]bool
	agentOpened map[string]agentOpenedPage
	agentRuns   map[string][]*agentRunWindow
	pageTrack   *agentPageTracker
	pageWatches map[string]*agentPageWatch

	// docMu guards the document registry's maps and each capability's
	// fields; documents stays nil until UseDocuments wires file browsing.
	docMu     sync.Mutex
	documents *documentCaps
}

// New wires the use case. secrets may be nil (references are refused);
// logins may be nil (no vault); profiles may be nil (no stored profile settings).
func New(b dservice.Browser, secrets Secrets, logins drepo.BrowserLogin, profiles drepo.BrowserProfiles) *App {
	a := &App{browser: b, secrets: secrets, logins: logins, profiles: profiles, masks: map[string]map[string]string{},
		pending: map[string]*pendingLogin{}, now: time.Now}
	if b != nil {
		b.OnLogin(a.CaptureLogin)
	}
	return a
}

// Result is what an action reports: where the page is now, plus text or a
// screenshot when the action produces one.
type Result struct {
	Page      dservice.BrowserPage
	Text      string
	Image     []byte
	ImageType string // "" is image/jpeg
	// ImageAttachment is the kept tool-output file KeepImage stored for
	// Image; transports name it instead of carrying the bytes alone.
	ImageAttachment *valueobject.Attachment
}

func (a *App) session(ctx context.Context, convID string) (dservice.BrowserSession, error) {
	if convID == "" {
		return nil, apperror.New(400, "the browser needs a thread", nil)
	}
	return a.browser.Open(ctx, convID)
}

// errNoBrowser refuses a control call on a thread that has no browser
// open: the routes act on an open browser and never launch Chrome for it.
var errNoBrowser = apperror.NewCoded(apperror.StatusConflict, "conflict",
	"the thread has no browser open", nil)

// openSession returns the thread's running browser without starting one:
// the control routes act on an open browser — launching Chrome just to
// reload or stop it is wrong, so no session is the 409 conflict.
func (a *App) openSession(convID string) (dservice.BrowserSession, error) {
	s, ok := a.browser.Session(convID)
	if !ok {
		return nil, errNoBrowser
	}
	return s, nil
}

// done reports the page after an action.
func done(s dservice.BrowserSession, text string) (Result, error) {
	return Result{Page: s.Page(), Text: text}, nil
}

// withShot reports the page and a screenshot.
func withShot(ctx context.Context, s dservice.BrowserSession) (Result, error) {
	shot, err := s.Screenshot(ctx)
	if err != nil {
		return Result{}, err
	}
	return Result{Page: s.Page(), Image: shot}, nil
}

// shotWithPrompt is the result a waited load returns — Navigate and
// ReloadPage share it: the page, its screenshot, and the sign-in prompt
// line when the load parked on one. A page that failed to load is an error.
func shotWithPrompt(ctx context.Context, s dservice.BrowserSession) (Result, error) {
	if _, err := Reached(Result{Page: s.Page()}, nil); err != nil {
		return Result{}, err
	}
	res, err := withShot(ctx, s)
	if err != nil {
		return Result{}, err
	}
	// A load parked on a sign-in prompt still reports as loading; the
	// prompt's origin and realm ride the result text so the agent knows
	// browser_vault_fill can answer it.
	if prompt := s.State().AuthPrompt; prompt != nil {
		if res.Text != "" {
			res.Text += "\n"
		}
		res.Text += authPromptText(prompt)
	}
	return res, nil
}

// authPromptText is the result-text line an open sign-in prompt adds to a
// navigation, on both browser paths: the agent learns the challenge's
// origin and realm and that browser_vault_fill can answer it.
func authPromptText(prompt *dservice.BrowserAuthPrompt) string {
	text := "the page waits on an HTTP sign-in for " + prompt.Origin
	if prompt.Realm != "" {
		text += fmt.Sprintf(" (realm %q)", prompt.Realm)
	}
	return text + ": call browser_vault_fill to answer it with a saved login, or ask the owner to answer it in the Browser panel"
}

// UseToolOutputs sets the thread-owned store a result's image is kept in;
// without it an imaged result cannot be answered.
func (a *App) UseToolOutputs(outputs drepo.ToolOutput) { a.outputs = outputs }

// KeepImage stores the result's image as the thread's tool output and pins
// the attachment on the result, so every transport can name the saved file
// — and the provider wrapper can attach it — instead of carrying bytes
// alone. A result with no image is a no-op.
func (a *App) KeepImage(ctx context.Context, convID string, r Result) (Result, error) {
	if len(r.Image) == 0 {
		return r, nil
	}
	if a.outputs == nil {
		return Result{}, apperror.New(503, "browser image storage is unavailable", nil)
	}
	if r.ImageType == "" {
		r.ImageType = "image/jpeg"
	}
	att, err := a.outputs.Keep(ctx, convID, "browser", r.ImageType, r.Image)
	if err != nil {
		return Result{}, apperror.New(500, "could not save the browser image", err)
	}
	r.ImageAttachment = &att
	return r, nil
}

// Reached is an agent's answer to a call that loads a page: one that
// failed to load is that call's error. The owner's calls leave the
// failure on the page, where the Browser panel shows it.
func Reached(r Result, err error) (Result, error) {
	if err != nil {
		return Result{}, err
	}
	if r.Page.Error != nil {
		return Result{}, apperror.New(502, "navigation failed: "+r.Page.Error.Code, nil)
	}
	return r, nil
}

// Navigate opens url for an agent; a bare host gets https://.
func (a *App) Navigate(ctx context.Context, convID, raw string) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeNavigate(ctx, convID, raw, nb)
	}
	target, err := normalizeURL(raw)
	if err != nil {
		return Result{}, err
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	// A dirty document tab is never navigated in place: the owner's
	// unsaved edits would be lost, so the address opens a new tab.
	if a.pageDirtyDoc(s.Page()) {
		s, err = a.browser.NewTab(ctx, convID, dservice.BrowserLoad{URL: target, Wait: true})
	} else {
		err = s.Navigate(ctx, dservice.BrowserLoad{URL: target, Wait: true})
	}
	if err != nil {
		return Result{}, err
	}
	return shotWithPrompt(ctx, s)
}

// Start opens the thread's browser for its owner, who may want to drive it
// before any agent does. It goes to url when one is given — a typed
// address-bar value, classified once for both engines — and otherwise
// leaves the new tab blank.
func (a *App) Start(ctx context.Context, convID, raw string) error {
	target := ""
	if strings.TrimSpace(raw) != "" {
		var err error
		if target, err = addressTarget(raw); err != nil {
			return err
		}
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeStart(ctx, convID, target, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return err
	}
	if target == "" {
		return nil
	}
	// The owner's start never waits on the load: a slow page answers at
	// once and its failure lands on the page, like a link's new tab. A
	// dirty document tab keeps its edits — the address opens a new tab.
	if a.pageDirtyDoc(s.Page()) {
		_, err = a.browser.NewTab(ctx, convID, dservice.BrowserLoad{URL: target})
		return err
	}
	return s.Navigate(ctx, dservice.BrowserLoad{URL: target})
}

func normalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", apperror.New(400, "url is required", nil)
	}
	if raw == "about:blank" {
		return raw, nil
	}
	if !strings.Contains(raw, "://") {
		raw = bareHostScheme(raw) + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", apperror.New(400, "url must be an http or https address", err)
	}
	return u.String(), nil
}

// bareHostScheme picks the scheme a scheme-less address opens over: a
// host on the local network speaks plain http — localhost, a loopback,
// private, or link-local IP literal, a single-label name, or a
// .local/.lan name — while any other bare host keeps https.
func bareHostScheme(raw string) string {
	host := raw
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	// A trailing root dot does not change which side of the network the
	// name lives on: printer.local. is still local.
	host = strings.TrimSuffix(host, ".")
	lower := strings.ToLower(host)
	if lower == "localhost" {
		return "http://"
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() {
			return "http://"
		}
		return "https://"
	}
	if !strings.Contains(lower, ".") ||
		strings.HasSuffix(lower, ".local") || strings.HasSuffix(lower, ".lan") {
		return "http://"
	}
	return "https://"
}

// History goes back (-1) or forward (+1).
func (a *App) History(ctx context.Context, convID string, step int) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeHistory(ctx, convID, step, nb)
	}
	s, err := a.openSession(convID)
	if err != nil {
		return Result{}, err
	}
	if a.pageDirtyDoc(s.Page()) {
		return Result{}, ErrUnsavedEdits
	}
	if err := s.History(ctx, step); err != nil {
		return Result{}, err
	}
	return done(s, "")
}

// Reload reloads the current tab; hard bypasses the browser cache. It
// does not wait for the page to load.
func (a *App) Reload(ctx context.Context, convID string, hard bool) error {
	if nb, ok := a.nativeLive(); ok {
		return a.nativePageCall(ctx, convID, nb, true, func(tabID string) (dservice.BrowserPage, error) {
			return nb.Reload(ctx, convID, tabID, dservice.BrowserReload{Hard: hard})
		})
	}
	s, err := a.openSession(convID)
	if err != nil {
		return err
	}
	if a.pageDirtyDoc(s.Page()) {
		return ErrUnsavedEdits
	}
	return s.Reload(ctx, dservice.BrowserReload{Hard: hard})
}

// ReloadPage reloads the current tab and answers the page once it has
// loaded, the same result Navigate returns. Like Reload it acts on an
// open browser only and never starts one.
func (a *App) ReloadPage(ctx context.Context, convID string, hard bool) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeReloadPage(ctx, convID, hard, nb)
	}
	s, err := a.openSession(convID)
	if err != nil {
		return Result{}, err
	}
	if a.pageDirtyDoc(s.Page()) {
		return Result{}, ErrUnsavedEdits
	}
	if err := s.Reload(ctx, dservice.BrowserReload{Hard: hard, Wait: true}); err != nil {
		return Result{}, err
	}
	return shotWithPrompt(ctx, s)
}

// StopLoading stops the current tab's load.
func (a *App) StopLoading(ctx context.Context, convID string) error {
	if nb, ok := a.nativeLive(); ok {
		return a.nativePageCall(ctx, convID, nb, false, func(tabID string) (dservice.BrowserPage, error) {
			return nb.Stop(ctx, convID, tabID)
		})
	}
	s, err := a.openSession(convID)
	if err != nil {
		return err
	}
	return s.StopLoading(ctx)
}

// Snapshot returns the page tree with element refs.
func (a *App) Snapshot(ctx context.Context, convID string) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeSnapshot(ctx, convID, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	tree, err := s.Snapshot(ctx)
	if err != nil {
		return Result{}, err
	}
	return done(s, tree)
}

// Screenshot returns the viewport as a JPEG.
func (a *App) Screenshot(ctx context.Context, convID string) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeScreenshot(ctx, convID, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	return withShot(ctx, s)
}

// Point is a spot in the viewport: an element ref, or x/y as fractions
// from 0 to 1 (or CSS pixels when larger).
type Point struct {
	Ref string   `json:"ref"`
	X   *float64 `json:"x"`
	Y   *float64 `json:"y"`
}

func (p Point) resolve(ctx context.Context, s dservice.BrowserSession) (float64, float64, error) {
	if p.Ref != "" {
		return s.Point(ctx, p.Ref)
	}
	if p.X == nil || p.Y == nil {
		return 0, 0, apperror.New(400, "ref or x and y are required", nil)
	}
	x, y := *p.X, *p.Y
	if x >= 0 && x <= 1 && y >= 0 && y <= 1 {
		pg := s.Page()
		x, y = x*float64(pg.Width), y*float64(pg.Height)
	}
	return x, y, nil
}

// ClickInput is a click.
type ClickInput struct {
	Point
	Button      string `json:"button"`
	DoubleClick bool   `json:"doubleClick"`
}

// Click clicks an element or a spot.
func (a *App) Click(ctx context.Context, convID string, in ClickInput) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeClick(ctx, convID, in, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	x, y, err := in.resolve(ctx, s)
	if err != nil {
		return Result{}, err
	}
	count := 1
	if in.DoubleClick {
		count = 2
	}
	s.ShowAgentPointer(x, y, "click")
	if err := s.Click(ctx, x, y, in.Button, count); err != nil {
		return Result{}, err
	}
	return done(s, "")
}

// Hover moves the pointer onto an element or a spot.
func (a *App) Hover(ctx context.Context, convID string, p Point) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeHover(ctx, convID, p, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	x, y, err := p.resolve(ctx, s)
	if err != nil {
		return Result{}, err
	}
	s.ShowAgentPointer(x, y, "hover")
	if err := s.Move(ctx, x, y, 0); err != nil {
		return Result{}, err
	}
	return done(s, "")
}

// TypeInput types into an element (by ref) or the focused one.
type TypeInput struct {
	Ref    string `json:"ref"`
	Text   string `json:"text"`
	Submit bool   `json:"submit"`
}

// Type focuses the ref'd element — clicking it when focus does not land —
// inserts the text, and presses Enter when asked.
func (a *App) Type(ctx context.Context, convID string, in TypeInput) (Result, error) {
	if in.Text == "" && !in.Submit {
		return Result{}, apperror.New(400, "text is required", nil)
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeType(ctx, convID, in, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	values, err := a.secretValues(ctx, convID, in.Text)
	if err != nil {
		return Result{}, err
	}
	text, bindings, err := resolveSecrets(in.Text, values)
	a.remember(convID, bindings)
	if err != nil {
		return Result{}, err
	}
	if len(bindings) > 0 {
		// A secret goes through real text input into the element itself.
		if err := s.TypeSecret(ctx, in.Ref, text, false); err != nil {
			return Result{}, err
		}
		if in.Submit {
			if err := s.Key(ctx, "Enter", 0); err != nil {
				return Result{}, err
			}
		}
		return done(s, "")
	}
	in.Text = text
	if in.Ref != "" {
		focused, err := s.Focus(ctx, in.Ref)
		if err != nil {
			return Result{}, err
		}
		if !focused {
			x, y, err := s.Point(ctx, in.Ref)
			if err != nil {
				return Result{}, err
			}
			s.ShowAgentPointer(x, y, "click")
			if err := s.Click(ctx, x, y, "", 1); err != nil {
				return Result{}, err
			}
		}
	}
	if in.Text != "" {
		if err := s.Type(ctx, in.Text); err != nil {
			return Result{}, err
		}
	}
	if in.Submit {
		if err := s.Key(ctx, "Enter", 0); err != nil {
			return Result{}, err
		}
	}
	return done(s, "")
}

// Key presses one key.
func (a *App) Key(ctx context.Context, convID, key string) (Result, error) {
	if strings.TrimSpace(key) == "" {
		return Result{}, apperror.New(400, "key is required", nil)
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeKey(ctx, convID, key, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	if err := s.Key(ctx, key, 0); err != nil {
		return Result{}, err
	}
	return done(s, "")
}

// ScrollInput turns the wheel at a spot (default: the viewport center).
type ScrollInput struct {
	X      *float64 `json:"x"`
	Y      *float64 `json:"y"`
	DeltaX float64  `json:"deltaX"`
	DeltaY float64  `json:"deltaY"`
}

// Scroll scrolls the page.
func (a *App) Scroll(ctx context.Context, convID string, in ScrollInput) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeScroll(ctx, convID, in, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	half := 0.5
	p := Point{X: in.X, Y: in.Y}
	if p.X == nil {
		p.X = &half
	}
	if p.Y == nil {
		p.Y = &half
	}
	x, y, err := p.resolve(ctx, s)
	if err != nil {
		return Result{}, err
	}
	s.ShowAgentPointer(x, y, "scroll")
	if err := s.Scroll(ctx, x, y, in.DeltaX, in.DeltaY); err != nil {
		return Result{}, err
	}
	return done(s, "")
}

// Select picks options of a <select>.
func (a *App) Select(ctx context.Context, convID, ref string, values []string) (Result, error) {
	if ref == "" || len(values) == 0 {
		return Result{}, apperror.New(400, "ref and values are required", nil)
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeSelect(ctx, convID, ref, values, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	detail, err := s.Select(ctx, ref, values)
	if err != nil {
		return Result{}, err
	}
	return done(s, detail)
}

// Fill sets several form fields at once.
func (a *App) Fill(ctx context.Context, convID string, fields []dservice.BrowserField) (Result, error) {
	if len(fields) == 0 {
		return Result{}, apperror.New(400, "fields are required", nil)
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeFill(ctx, convID, fields, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	texts := make([]string, len(fields))
	for i, f := range fields {
		texts[i] = f.Value
	}
	values, err := a.secretValues(ctx, convID, texts...)
	if err != nil {
		return Result{}, err
	}
	detail, err := a.fillSecrets(ctx, convID, s, fields, values)
	if err != nil {
		return Result{}, err
	}
	return done(s, detail)
}

// WaitInput is exactly one of a pause in seconds, text to appear, or text to
// disappear.
type WaitInput struct {
	Time     float64 `json:"time"`
	Text     string  `json:"text"`
	TextGone string  `json:"textGone"`
}

// WaitFor waits on the page.
func (a *App) WaitFor(ctx context.Context, convID string, in WaitInput) (Result, error) {
	set := 0
	for _, on := range []bool{in.Time > 0, in.Text != "", in.TextGone != ""} {
		if on {
			set++
		}
	}
	if set != 1 {
		return Result{}, apperror.New(400, "give exactly one of time, text, or textGone", nil)
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeWait(ctx, convID, in, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	switch {
	case in.Time > 0:
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(min(time.Duration(in.Time*float64(time.Second)), maxPause)):
		}
	case in.Text != "":
		err = s.WaitText(ctx, in.Text, false)
	default:
		err = s.WaitText(ctx, in.TextGone, true)
	}
	if err != nil {
		return Result{}, err
	}
	return done(s, "")
}

// Evaluate runs JavaScript: an expression, or a function called with no
// arguments.
func (a *App) Evaluate(ctx context.Context, convID, expression, function string) (Result, error) {
	expr := strings.TrimSpace(expression)
	if fn := strings.TrimSpace(function); fn != "" {
		expr = "(" + fn + ")()"
	}
	if expr == "" {
		return Result{}, apperror.New(400, "expression or function is required", nil)
	}
	if nb, ok := a.nativeLive(); ok {
		page, raw, err := a.nativeEvaluate(ctx, convID, expr, nb)
		if err != nil {
			return Result{}, err
		}
		return Result{Page: page, Text: "result: " + string(raw)}, nil
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	raw, err := s.Eval(ctx, expr)
	if err != nil {
		return Result{}, err
	}
	return done(s, "result: "+string(raw))
}

// Console returns the page's console messages.
func (a *App) Console(ctx context.Context, convID string) (Result, error) {
	var raw json.RawMessage
	var page dservice.BrowserPage
	if nb, ok := a.nativeLive(); ok {
		p, r, err := a.nativeConsoleRead(ctx, convID, nb)
		if err != nil {
			return Result{}, err
		}
		page, raw = p, r
	} else {
		s, err := a.session(ctx, convID)
		if err != nil {
			return Result{}, err
		}
		r, err := s.Console(ctx)
		if err != nil {
			return Result{}, err
		}
		raw, page = r, s.Page()
	}
	var msgs []struct {
		Level string `json:"level"`
		Text  string `json:"text"`
	}
	_ = json.Unmarshal(raw, &msgs)
	var b strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&b, "[%s] %s\n", m.Level, m.Text)
	}
	if b.Len() == 0 {
		b.WriteString("no console messages")
	}
	return Result{Page: page, Text: strings.TrimSpace(b.String())}, nil
}

// Resize sets the viewport size, keeping the rest of the device.
func (a *App) Resize(ctx context.Context, convID string, width, height int) (Result, error) {
	if width <= 0 || height <= 0 {
		return Result{}, apperror.New(400, "width and height are required", nil)
	}
	if nb, ok := a.nativeLive(); ok {
		d := a.nativeRoomDevice(convID)
		d.Preset, d.Width, d.Height = "custom", width, height
		tab, err := a.nativeDevice(ctx, convID, d, nb)
		if err != nil {
			return Result{}, err
		}
		return a.nativeShot(ctx, convID, tab.ID, tab.Page, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	if err := s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
		d.Preset, d.Width, d.Height = "custom", width, height
		return d, nil
	}); err != nil {
		return Result{}, err
	}
	return withShot(ctx, s)
}

// Presets are the named devices: desktop restores a plain viewport with
// the real user agent; the others are touch devices with a matching agent.
var Presets = map[string]dservice.BrowserDevice{
	"desktop": {Preset: "desktop", Width: 1280, Height: 800, DPR: 1},
	"mobile": {Preset: "mobile", Width: 390, Height: 844, DPR: 3, Mobile: true, Touch: true,
		UserAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"},
	"tablet": {Preset: "tablet", Width: 768, Height: 1024, DPR: 2, Mobile: true, Touch: true,
		UserAgent: "Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"},
}

// DevicePatch changes part of a device; nil keeps a field.
type DevicePatch struct {
	Preset    string   `json:"preset"`
	Width     *int     `json:"width"`
	Height    *int     `json:"height"`
	DPR       *float64 `json:"dpr"`
	Mobile    *bool    `json:"mobile"`
	UserAgent *string  `json:"ua"`
	Touch     *bool    `json:"touch"`
}

// patchDevice applies p to d: preset first, then the field overrides,
// then the custom marker when the result matches no preset.
func patchDevice(d dservice.BrowserDevice, p DevicePatch) (dservice.BrowserDevice, error) {
	switch p.Preset {
	case "responsive":
		if p.DPR != nil || p.Mobile != nil || p.UserAgent != nil || p.Touch != nil {
			return d, apperror.New(400, "responsive only accepts width and height overrides", nil)
		}
		d = dservice.BrowserDevice{Preset: "responsive", Width: d.Width, Height: d.Height, DPR: 1}
	case "":
		if p.Width == nil && p.Height == nil && p.DPR == nil && p.Mobile == nil && p.UserAgent == nil && p.Touch == nil {
			return d, apperror.New(400, "give a preset or device fields", nil)
		}
		d.Preset = "custom"
		if p.Width != nil || p.Height != nil || p.DPR != nil {
			d.Zoom = 0 // the caller asked for that exact viewport
		}
	default:
		base, ok := Presets[p.Preset]
		if !ok {
			return d, apperror.New(400, "preset must be responsive, desktop, mobile, or tablet", nil)
		}
		d = base
	}
	base := d
	if p.Width != nil {
		d.Width = *p.Width
	}
	if p.Height != nil {
		d.Height = *p.Height
	}
	if p.DPR != nil {
		d.DPR = *p.DPR
	}
	if p.Mobile != nil {
		d.Mobile = *p.Mobile
	}
	if p.UserAgent != nil {
		d.UserAgent = *p.UserAgent
	}
	if p.Touch != nil {
		d.Touch = *p.Touch
	} else if p.Mobile != nil {
		d.Touch = d.Mobile
	}
	if d.Preset != "responsive" && d != base {
		d.Preset = "custom"
	}
	return d, nil
}

// applyDevicePatch runs the patch against the session's device in one
// transaction.
func applyDevicePatch(ctx context.Context, s dservice.BrowserSession, p DevicePatch) error {
	return s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
		return patchDevice(d, p)
	})
}

// Emulate applies a preset and/or changes to the current device. Turning
// mobile on or off without saying touch moves touch with it.
func (a *App) Emulate(ctx context.Context, convID string, p DevicePatch) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		d, err := patchDevice(a.nativeRoomDevice(convID), p)
		if err != nil {
			return Result{}, err
		}
		tab, err := a.nativeDevice(ctx, convID, d, nb)
		if err != nil {
			return Result{}, err
		}
		return a.nativeShot(ctx, convID, tab.ID, tab.Page, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	if err := applyDevicePatch(ctx, s, p); err != nil {
		return Result{}, err
	}
	return withShot(ctx, s)
}

// SetDevicePreset applies one named device preset — the same patch the
// live view's emulate frame sends — without the screenshot Emulate takes.
func (a *App) SetDevicePreset(ctx context.Context, convID, preset string) error {
	p := DevicePatch{Preset: preset}
	if nb, ok := a.nativeLive(); ok {
		d, err := patchDevice(a.nativeRoomDevice(convID), p)
		if err != nil {
			return err
		}
		_, err = a.nativeDevice(ctx, convID, d, nb)
		return err
	}
	s, err := a.openSession(convID)
	if err != nil {
		return err
	}
	return applyDevicePatch(ctx, s, p)
}

// SetZoom sets the page zoom, in percent. It belongs to the device: a preset
// or an exact viewport brings it back to 100.
func (a *App) SetZoom(ctx context.Context, convID string, percent int) error {
	if percent < dservice.MinBrowserZoom || percent > dservice.MaxBrowserZoom {
		return apperror.New(400, fmt.Sprintf("zoom is %d to %d percent", dservice.MinBrowserZoom, dservice.MaxBrowserZoom), nil)
	}
	if percent == 100 {
		percent = 0
	}
	if nb, ok := a.nativeLive(); ok {
		d := a.nativeRoomDevice(convID)
		d.Zoom = percent
		_, err := a.nativeDevice(ctx, convID, d, nb)
		return err
	}
	s, err := a.openSession(convID)
	if err != nil {
		return err
	}
	return s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
		d.Zoom = percent
		return d, nil
	})
}

// maxFindQuery is the longest text Find looks for, in characters.
const maxFindQuery = 200

// Find marks query's matches in the page and moves step matches from the
// current one: 1 next, -1 previous, 0 stay. An empty query clears the marks.
func (a *App) Find(ctx context.Context, convID, query string, step int) (dservice.BrowserFind, error) {
	if utf8.RuneCountInString(query) > maxFindQuery {
		return dservice.BrowserFind{}, apperror.New(400, fmt.Sprintf("find takes at most %d characters", maxFindQuery), nil)
	}
	if step < -1 || step > 1 {
		return dservice.BrowserFind{}, apperror.New(400, "find step must be -1, 0, or 1", nil)
	}
	scripts, err := a.scripts()
	if err != nil {
		return dservice.BrowserFind{}, err
	}
	var raw json.RawMessage
	if nb, ok := a.nativeLive(); ok {
		_, cur, err := a.nativeTabs(ctx, convID, nb)
		if err != nil {
			return dservice.BrowserFind{}, err
		}
		if cur.ID == "" {
			return dservice.BrowserFind{}, errNativeNoTab
		}
		// Live: the page may still load a slow image while its text is read.
		if raw, err = a.nativeEvalLive(ctx, convID, cur.ID, scripts.Find(query, step), nb); err != nil {
			return dservice.BrowserFind{}, err
		}
	} else {
		s, err := a.openSession(convID)
		if err != nil {
			return dservice.BrowserFind{}, err
		}
		if raw, err = s.Eval(ctx, scripts.Find(query, step)); err != nil {
			return dservice.BrowserFind{}, err
		}
	}
	var found dservice.BrowserFind
	if json.Unmarshal(raw, &found) != nil || found.Matches < 0 || found.Matches > dservice.MaxBrowserFindMatches || found.Active < 0 || found.Active > found.Matches {
		return dservice.BrowserFind{}, apperror.New(502, "the page did not answer the search", nil)
	}
	return found, nil
}

// Profile moves the thread's tab to a profile ("" or default for the
// default one); the page reloads there.
func (a *App) Profile(ctx context.Context, convID, profile string) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeSwitchProfile(ctx, convID, profile, nb)
	}
	if _, err := a.session(ctx, convID); err != nil {
		return Result{}, err
	}
	s, err := a.browser.SwitchProfile(ctx, convID, profile)
	if err != nil {
		return Result{}, err
	}
	return done(s, "profile: "+s.Profile())
}

// Lock takes (on) or releases the input lease for the agent: while held,
// viewers watch but cannot drive, until one takes over.
func (a *App) Lock(ctx context.Context, convID string, on bool) (Result, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeLock(ctx, convID, on, nb)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	s.SetAgentLock(on)
	state := "released: viewers can take over"
	if on {
		state = "locked: viewers cannot drive until one takes over"
	}
	return done(s, "input "+state)
}

// Input is one thing a viewer does in the live view. Coordinates are CSS
// pixels in the viewport.
type Input struct {
	Type       string                `json:"type"` // takeover, release, move, down, up, click, wheel, touch, key, text, paste_files, navigate, back, forward, reload, stop, emulate, fit
	X          float64               `json:"x"`
	Y          float64               `json:"y"`
	Button     string                `json:"button"`
	ClickCount int                   `json:"clickCount"`
	Buttons    int                   `json:"buttons"`
	DeltaX     float64               `json:"deltaX"`
	DeltaY     float64               `json:"deltaY"`
	Phase      string                `json:"phase"`
	Key        string                `json:"key"`
	Modifiers  int                   `json:"modifiers"`
	Text       string                `json:"text"`
	Files      []dservice.PastedFile `json:"files"`
	URL        string                `json:"url"`
	Preset     string                `json:"preset"`
	// Hard makes a "reload" bypass the browser cache.
	Hard bool `json:"hard"`
	// Width and Height are the viewport a "fit" asks for: the viewer's pane.
	Width  int `json:"width"`
	Height int `json:"height"`
	// A login offer's answer, or the saved login to fill.
	ID       string  `json:"id"`
	Save     bool    `json:"save"`
	Username *string `json:"username"`
	Password *string `json:"password"`
}

// The sides a viewer's pane may ask the viewport to have.
const (
	minViewport = 200
	maxViewport = 4096
)

// ErrNotDriving refuses input from a viewer that does not hold the lease.
var ErrNotDriving = apperror.New(409, "take over the browser first", nil)

// ViewerDrive applies a viewer's input to the session its watch opened —
// the same tab the frames came from, even after a profile switch replaced
// the thread's session.
type ViewerDrive func(context.Context, string, Input) (bool, error)

// drive applies a viewer's input on s. Takeover, release, and the other
// pre-lease cases need no lease — fit only sizes a responsive tab and the
// driver, if any, owns the size; everything else needs this viewer to hold
// the lease, with the agent not locked. It reports whether the focused
// element takes text, for touch keyboards.
func (a *App) drive(ctx context.Context, convID string, s dservice.BrowserSession, viewer string, in Input) (bool, error) {
	switch in.Type {
	case "fit":
		// Sizing a Responsive tab is not taking over its input. The driver, if any, owns the size.
		return false, s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
			if l := s.Lease(); d.Preset != "responsive" || (l.Controller != "" && l.Controller != viewer) {
				return d, nil // stale size report or another viewer is driving
			}
			if in.Width < minViewport || in.Width > maxViewport || in.Height < minViewport || in.Height > maxViewport {
				return d, apperror.New(400, fmt.Sprintf("a viewport is %d to %d px on each side", minViewport, maxViewport), nil)
			}
			d.Width, d.Height = in.Width, in.Height
			return d, nil
		})
	case "takeover":
		s.Takeover(viewer)
		return false, nil
	case "release":
		s.Release(viewer)
		return false, nil
	case "login":
		// Answering the save question is the owner's, lease or not.
		return false, a.DecideLogin(ctx, convID, in.ID, in.Save, in.Username, in.Password)
	}
	if l := s.Lease(); l.AgentLock || l.Controller != viewer {
		return false, ErrNotDriving
	}
	var err error
	switch in.Type {
	case "move":
		err = s.Move(ctx, in.X, in.Y, in.Buttons)
	case "down", "up":
		err = s.Press(ctx, in.X, in.Y, in.Button, in.ClickCount, in.Type == "down")
	case "click":
		err = s.Click(ctx, in.X, in.Y, in.Button, in.ClickCount)
	case "wheel":
		err = s.Scroll(ctx, in.X, in.Y, in.DeltaX, in.DeltaY)
	case "touch":
		err = s.Touch(ctx, in.Phase, in.X, in.Y)
		if err == nil && in.Phase == "touchEnd" {
			return s.FocusedEditable(ctx)
		}
	case "key":
		err = s.Key(ctx, in.Key, in.Modifiers)
	case "text":
		err = s.Type(ctx, in.Text)
	case "navigate":
		var target string
		if target, err = addressTarget(in.URL); err == nil {
			// Same rule as Navigate: a dirty document tab opens a new
			// tab rather than losing the owner's edits.
			if a.pageDirtyDoc(s.Page()) {
				_, err = a.browser.NewTab(ctx, convID, dservice.BrowserLoad{URL: target, Wait: true})
			} else {
				err = s.Navigate(ctx, dservice.BrowserLoad{URL: target, Wait: true})
			}
		}
	case "back", "forward":
		step := -1
		if in.Type == "forward" {
			step = 1
		}
		if a.pageDirtyDoc(s.Page()) {
			err = ErrUnsavedEdits
		} else {
			err = s.History(ctx, step)
		}
	case "reload":
		if a.pageDirtyDoc(s.Page()) {
			err = ErrUnsavedEdits
		} else {
			err = s.Reload(ctx, dservice.BrowserReload{Hard: in.Hard})
		}
	case "stop":
		err = s.StopLoading(ctx)
	case "paste_files":
		err = s.PasteFiles(ctx, in.Files)
	case "emulate":
		err = applyDevicePatch(ctx, s, DevicePatch{Preset: in.Preset})
	case "autofill":
		var filled bool
		if filled, err = a.Autofill(ctx, convID, in.ID); err == nil && !filled {
			err = apperror.New(409, "the page has no login form to fill", nil)
		}
	default:
		err = apperror.New(400, "unknown input "+in.Type, nil)
	}
	return false, err
}

// Status is the thread's browser, if one runs. Document addresses read
// as the files they show — the raw host never leaves the use case.
func (a *App) Status(ctx context.Context, convID string) (dservice.BrowserState, bool, error) {
	if nb, ok := a.nativeLive(); ok {
		st, open, err := a.nativeStatus(ctx, convID, nb)
		if open && err == nil {
			st = a.presentState(convID, st)
		}
		return st, open, err
	}
	s, ok := a.browser.Session(convID)
	if !ok {
		return dservice.BrowserState{}, false, nil
	}
	return a.presentState(convID, s.State()), true, nil
}

// Watch streams the thread's live browser view. The stream follows the active
// tab: when the tab it watches stops being active, the stream moves to the
// tab that is active now, and its first frame redraws the viewer. The drive
// acts on the tab being watched at the time of the input. It needs a running
// session; watching never starts one.
func (a *App) Watch(ctx context.Context, convID string) (<-chan dservice.BrowserFrame, ViewerDrive, error) {
	if _, ok := a.nativeLive(); ok {
		return nil, nil, errNativeUnsupported
	}
	s, ok := a.browser.Session(convID)
	if !ok {
		return nil, nil, apperror.NewNotFoundError("browser session", nil)
	}
	cur := &atomic.Pointer[watchedTab]{}
	cur.Store(&watchedTab{s})
	out := make(chan dservice.BrowserFrame, watchBuffer)
	go a.followTabs(ctx, convID, cur, out)
	return out, func(ctx context.Context, viewer string, in Input) (bool, error) {
		return a.drive(ctx, convID, cur.Load().s, viewer, in)
	}, nil
}

// watchBuffer is how many frames a viewer's stream queues.
const watchBuffer = 8

// watchedTab is the session a viewer's stream follows, behind an atomic pointer.
type watchedTab struct{ s dservice.BrowserSession }

// followTabs forwards the frames of the tab being watched. When that tab's
// stream ends while the viewer is still there, it asks for the thread's active
// tab and continues with it; the stream ends when the viewer leaves or the
// thread has no browser.
func (a *App) followTabs(ctx context.Context, convID string, cur *atomic.Pointer[watchedTab], out chan<- dservice.BrowserFrame) {
	defer close(out)
	for {
		for f := range cur.Load().s.Watch(ctx) {
			if f.State != nil {
				st := a.presentState(convID, *f.State)
				f.State = &st
			}
			select {
			case out <- f:
			case <-ctx.Done():
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		next, ok := a.browser.Session(convID)
		if !ok {
			return
		}
		// The viewer driving the tab keeps driving the next one: the switch is
		// not a takeover they must repeat.
		prev := cur.Load().s
		if controller := prev.Lease().Controller; controller != "" {
			next.Takeover(controller)
		}
		cur.Store(&watchedTab{next})
	}
}

// Close ends the thread's browser session, forgets its secrets, and
// revokes every document capability it held.
func (a *App) Close(convID string) {
	if nb, ok := a.nativeLive(); ok {
		a.nativeClose(convID, nb)
	}
	a.browser.Close(convID)
	a.revokeDocuments(convID)
	a.mu.Lock()
	delete(a.masks, convID)
	delete(a.pending, convID)
	a.mu.Unlock()
	a.pageMu.Lock()
	// openedPages and openedFiles stay: closing the last tab is not the
	// room's end, and a later watch must not reopen what was dismissed.
	// ForgetAgentPages clears them when the room is deleted.
	delete(a.agentOpened, convID)
	track := a.pageTrack
	for agent, runs := range a.agentRuns {
		kept := runs[:0]
		for _, win := range runs {
			if win.convID != convID {
				kept = append(kept, win)
			}
		}
		if len(kept) == 0 {
			delete(a.agentRuns, agent)
		} else {
			a.agentRuns[agent] = kept
		}
	}
	a.pageMu.Unlock()
	if track != nil {
		track.drop(convID)
	}
}
