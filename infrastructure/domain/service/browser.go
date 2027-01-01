package service

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/url"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// BrowserPage is where a browser session is: its page and viewport.
type BrowserPage struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Loading bool   `json:"loading"`
	// CanGoBack and CanGoForward say whether the tab has a history entry
	// in that direction.
	CanGoBack    bool `json:"canGoBack"`
	CanGoForward bool `json:"canGoForward"`
	// Error is the load that ended on the browser's error page, nil on a
	// page that loaded. It belongs to the page on screen, so it stays
	// until another page replaces it. Its address never stands in for URL:
	// nothing was reached there, so it says nothing about the page's
	// origin or security.
	Error *BrowserLoadError `json:"error,omitempty"`
	// PendingURL is the address a tab still on its blank page was asked
	// to load; it stays after a stop — a reload loads it — and is gone
	// once any page commits, including an error page. It is display
	// state only: nothing security-related may use it.
	PendingURL string `json:"pendingUrl,omitempty"`
	// RequestedURL is the address the page on screen was asked for,
	// before any redirect; empty when the page moved on from it by
	// itself. It only finds a tab again, so no client reads it.
	RequestedURL string `json:"-"`
	// File is the local path the page shows when it is a document the
	// thread opened — empty on an ordinary web page.
	File string `json:"file,omitempty"`
	// Stopped reports that the local server this page came from stopped
	// listening — set only on pages NusaShell opened for the thread's
	// agent, on the active tab.
	Stopped bool `json:"stopped,omitempty"`
}

// Address is where the page was meant to be: the address that failed to
// load on an error page, the address a blank page is loading, the page's
// own URL otherwise.
func (p BrowserPage) Address() string {
	if p.Error != nil {
		return p.Error.URL
	}
	if p.PendingURL != "" {
		return p.PendingURL
	}
	return p.URL
}

// Holds reports whether the tab is on address: the page is there, failed
// to load there, is still loading it, or was redirected from it. The
// comparison ignores scheme and host case and the default port; the path,
// query, and fragment must be equal. about:blank never matches, and an
// address that does not parse holds nothing.
func (p BrowserPage) Holds(address string) bool {
	want, ok := holdAddress(address)
	if !ok {
		return false
	}
	for _, candidate := range p.holdAddresses() {
		if key, ok := holdAddress(candidate); ok && key == want {
			return true
		}
	}
	return false
}

// holdAddresses are the addresses the page can answer for: the address
// it is on — or was asked for, on an error or still-blank page — and,
// while the page is simply there, the address it was asked for before
// any redirect.
func (p BrowserPage) holdAddresses() []string {
	addresses := []string{p.Address()}
	if p.Error == nil && p.PendingURL == "" && p.RequestedURL != "" {
		addresses = append(addresses, p.RequestedURL)
	}
	return addresses
}

// holdKey is an address reduced to what Holds compares: lower-case
// scheme and host, the default port dropped, an empty path read as "/".
type holdKey struct {
	scheme, host, port, path, query, fragment string
}

func holdAddress(raw string) (holdKey, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return holdKey{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	key := holdKey{
		scheme:   scheme,
		host:     strings.ToLower(u.Hostname()),
		port:     u.Port(),
		path:     u.Path,
		query:    u.RawQuery,
		fragment: u.Fragment,
	}
	if key.path == "" {
		key.path = "/"
	}
	if (scheme == "http" && key.port == "80") || (scheme == "https" && key.port == "443") {
		key.port = ""
	}
	return key, true
}

// BrowserLoadError is a page that failed to load. Code is Chromium's
// error name without the net:: prefix, such as ERR_NAME_NOT_RESOLVED. It
// is state, not a failed call: a browser port reports it on the page.
type BrowserLoadError struct {
	URL  string `json:"url"`
	Code string `json:"code"`
}

// NewBrowserLoadError is the failure of a load of url. reason is
// Chromium's error text; one that names no error is ERR_FAILED.
func NewBrowserLoadError(url, reason string) *BrowserLoadError {
	code := strings.TrimPrefix(reason, "net::")
	if !strings.HasPrefix(code, "ERR_") {
		code = "ERR_FAILED"
	}
	return &BrowserLoadError{URL: url, Code: code}
}

// BrowserLoadAborted reports the error text of a load that was canceled
// — a stop, a download, a newer navigation — which leaves the page as it
// was and is no failure of the page.
func BrowserLoadAborted(reason string) bool {
	return strings.TrimPrefix(reason, "net::") == "ERR_ABORTED"
}

// PastedFile is one file a viewer pastes into the page. Data is the file's
// bytes; on JSON it is base64, as encoding/json does for bytes.
type PastedFile struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Data []byte `json:"data"`
}

// BrowserField is one form field for BrowserSession.Fill: a snapshot ref,
// its kind (textbox, checkbox, radio, combobox), and the value to set.
type BrowserField struct {
	Ref   string `json:"ref"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// BrowserDevice is what the tab pretends to be: viewport, pixel ratio, a
// mobile device with touch, and its user agent ("" is the real one).
type BrowserDevice struct {
	// Preset names the device choice: responsive, desktop, mobile, tablet,
	// or custom (a set of fields no preset describes; never selectable).
	Preset    string  `json:"preset"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	DPR       float64 `json:"dpr"`
	Mobile    bool    `json:"mobile"`
	Touch     bool    `json:"touch"`
	UserAgent string  `json:"userAgent,omitempty"`
	// Zoom is the page zoom in percent, 0 at 100%. Width and Height stay the
	// size of the picture: a zoomed page lays out on Layout's.
	Zoom int `json:"zoom,omitempty"`
}

// The page zoom an owner can set, in percent.
const (
	MinBrowserZoom = 50
	MaxBrowserZoom = 200
)

// Layout is the viewport the page lays out on, in CSS px, and its pixel
// ratio: zooming in gives it fewer, larger px on the same picture.
func (d BrowserDevice) Layout() (width, height int, dpr float64) {
	if d.Zoom == 0 {
		return d.Width, d.Height, d.DPR
	}
	z := float64(d.Zoom) / 100
	return int(math.Round(float64(d.Width) / z)), int(math.Round(float64(d.Height) / z)), d.DPR * z
}

// MaxBrowserFindMatches is where counting the matches on a page stops.
const MaxBrowserFindMatches = 1000

// BrowserFind is the result of a search in the page: how many matches it
// has, and which one is current, from 1; 0 when there are none.
type BrowserFind struct {
	Matches int `json:"matches"`
	Active  int `json:"active"`
}

// BrowserLease says who drives the tab's input. The agent always can; a
// viewer can once it took over, unless the agent locked input. A takeover
// ends the agent's lock.
type BrowserLease struct {
	Controller string `json:"controller,omitempty"` // the viewer that took over
	AgentLock  bool   `json:"agentLock"`
}

// BrowserFrame is one live view update: a JPEG of the viewport, or a
// change of page, device, or lease (State set, no image).
type BrowserFrame struct {
	JPEG  []byte
	State *BrowserState
}

// BrowserTab is one tab of a thread's browser: "t1", "t2", … unique within the
// thread while its browser runs. Active is the tab the browser tools act on.
type BrowserTab struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Active bool   `json:"active"`
	// Loading is true while the tab's page loads.
	Loading bool `json:"loading"`
	// Icon is the BrowserIcon.ID of the site's icon, empty when it has none.
	Icon string `json:"icon,omitempty"`
	// File is the local path the tab shows when it is a document the
	// thread opened — empty on an ordinary web page.
	File string `json:"file,omitempty"`
	// Stopped reports that the local server this tab's page came from
	// stopped listening — set only on pages NusaShell opened for the
	// thread's agent.
	Stopped bool `json:"stopped,omitempty"`
}

// BrowserState is everything a viewer shows around the picture.
type BrowserState struct {
	Page    BrowserPage   `json:"page"`
	Device  BrowserDevice `json:"device"`
	Lease   BrowserLease  `json:"lease"`
	Profile string        `json:"profile"`
	// Native is true while a desktop bridge lease answers the status: the
	// thread's browser is the desktop shell's Chromium tabs, shown in the
	// Browser panel of the desktop window.
	Native bool `json:"native"`
	// Tabs lists every tab of the thread, a single one included, on the
	// active tab's state.
	Tabs []BrowserTab `json:"tabs,omitempty"`
	// LoginOffer asks the owner whether to save a login the page just
	// submitted; nil when nothing waits.
	LoginOffer *BrowserLoginOffer `json:"loginOffer,omitempty"`
	// Certificate is the current tab's pending untrusted certificate;
	// nil when none waits. AuthPrompt is its open sign-in challenge;
	// nil when none is open. Both describe the active tab only.
	Certificate *BrowserCertificate `json:"certificate,omitempty"`
	AuthPrompt  *BrowserAuthPrompt  `json:"authPrompt,omitempty"`
	// AgentPointer is where the agent last pointed; nil before it has.
	AgentPointer *BrowserPointer `json:"agentPointer,omitempty"`
	// Annotation is the live-lease annotate mode; nil without a lease —
	// the chromedp live view drives picks itself and reports none.
	Annotation *BrowserAnnotation `json:"annotation,omitempty"`
	// AgentOpened reports that the active tab is a page NusaShell opened
	// itself for the thread's agent, in the foreground — the client's cue
	// to bring the pane forward once. It clears when the owner navigates
	// or switches tabs.
	AgentOpened bool `json:"agentOpened"`
	// Stopped reports that the active tab's page came from a local
	// server that stopped listening — the client shows its stopped
	// state in place of the view. It clears when the port listens again.
	Stopped bool `json:"stopped,omitempty"`
}

// BrowserAnnotation is the annotate mode a live native lease reports:
// Armed while the in-page picker listens for the owner's click, Pick
// the last point it recorded (viewport CSS pixels, seq growing inside
// one install's epoch), and Result the comment card's answer while one
// waits. The (epoch, seq) pair identifies a pick — seq restarts at 1 on
// every picker install, so seq alone cannot.
type BrowserAnnotation struct {
	Armed  bool                     `json:"armed"`
	Pick   *BrowserAnnotationPick   `json:"pick,omitempty"`
	Result *BrowserAnnotationResult `json:"result,omitempty"`
}

// BrowserAnnotationPick is one recorded picker pick: an element at a
// point, or a dragged region's box.
type BrowserAnnotationPick struct {
	Epoch  string  `json:"epoch"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Seq    int64   `json:"seq"`
	Kind   string  `json:"kind"`
	Width  int     `json:"width,omitempty"`
	Height int     `json:"height,omitempty"`
}

// BrowserAnnotationResult is the owner's answer in the page's annotate
// card: the comment submitted for the pending pick, or its cancel. Its
// (epoch, seq) names the pick it answers.
type BrowserAnnotationResult struct {
	Epoch      string `json:"epoch"`
	Seq        int64  `json:"seq"`
	Action     string `json:"action"`
	Comment    string `json:"comment,omitempty"`
	Screenshot bool   `json:"screenshot"`
}

// BrowserPointer is a spot the agent acted on, in viewport CSS pixels.
// Seq grows with every action, so the same spot pointed at twice is
// still news.
type BrowserPointer struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Action string  `json:"action"` // click, hover, scroll, type
	Seq    int64   `json:"seq"`
}

// BrowserLoginOffer is a submitted login waiting for the owner's answer;
// its password stays on the server.
type BrowserLoginOffer struct {
	ID       string `json:"id"`
	Origin   string `json:"origin"`
	Username string `json:"username"`
}

// BrowserCertificate is the tab's pending untrusted certificate: the
// host that presented it and the bridge's error code. The trust decision
// itself lives in the desktop shell's per-profile store.
type BrowserCertificate struct {
	Host string `json:"host"`
	Code string `json:"code"`
}

// BrowserAuthPrompt is the tab's open HTTP sign-in challenge: the id an
// answer names, the origin credentials would go to, and the server's
// realm. The answer callback never leaves the bridge.
type BrowserAuthPrompt struct {
	ID     string `json:"id"`
	Origin string `json:"origin"`
	Realm  string `json:"realm"`
}

// BrowserLoginCapture is a login a page submitted.
type BrowserLoginCapture struct {
	ConversationID string
	Profile        string
	Origin         string
	Username       string
	Password       string
}

// BrowserLoaded is a page a thread's tab finished loading.
type BrowserLoaded struct {
	ConversationID string
	Profile        string
	URL            string
	Title          string
}

// BrowserProfile is a named profile as the owner sees it: its settings, whether
// its browser process is up, and how many sessions are open in it.
type BrowserProfile struct {
	Name     string                             `json:"name"`
	Settings valueobject.BrowserProfileSettings `json:"settings"`
	Running  bool                               `json:"running"` // its browser process is up
	Tabs     int                                `json:"tabs"`    // sessions open in it
	// NotApplied names the settings fields the runtime cannot honor —
	// always present, empty when everything applied. Under a live
	// desktop lease it lists the process-level fields plus the
	// extension paths the last profile_apply refused.
	NotApplied []string `json:"notApplied"`
}

// BrowserImportRequest names the source profile and the NusaShell profile to
// create or replace from it.
type BrowserImportRequest struct {
	Name        string `json:"name"`              // NusaShell profile to create (or replace)
	Kind        string `json:"kind"`              // chromium | firefox
	Browser     string `json:"browser,omitempty"` // "" = custom
	UserDataDir string `json:"userDataDir"`
	Profile     string `json:"profile,omitempty"` // chromium only; "" = Default
	Exec        string `json:"exec,omitempty"`    // chromium: binary to pair with; "" = detect from Browser
	Replace     bool   `json:"replace,omitempty"` // allowed to overwrite an existing profile
}

// BrowserImportResult reports the imported profile and what came across.
type BrowserImportResult struct {
	Profile     BrowserProfile `json:"profile"`
	CopiedBytes int64          `json:"copiedBytes,omitempty"` // chromium
	Cookies     int            `json:"cookies,omitempty"`     // firefox: cookies set
	Skipped     int            `json:"skipped,omitempty"`     // firefox: expired/partitioned/container/rejected
	Warnings    []string       `json:"warnings,omitempty"`
}

// Browser runs one browser session per thread. Sessions run in named,
// persistent profiles ("default" unless switched), so logins carry over
// between threads of a profile.
type Browser interface {
	// Open returns the thread's session, starting one when none runs.
	Open(ctx context.Context, conversationID string) (BrowserSession, error)
	// SwitchProfile moves the thread's tab to another profile, reopening
	// its page there; it returns the new session.
	SwitchProfile(ctx context.Context, conversationID, profile string) (BrowserSession, error)
	// Profiles lists the profiles that exist, the default one first.
	Profiles() []BrowserProfile
	// RestartProfile closes the profile's sessions and stops its browser; the
	// next open starts it again with the profile's current settings.
	RestartProfile(name string)
	// DeleteProfile removes a profile's folder, its browser stopped first.
	// The default profile cannot be deleted.
	DeleteProfile(name string) error
	// ImportSources lists the browser profiles on this host that can be imported.
	ImportSources() []valueobject.BrowserImportSource
	// Import creates or replaces a NusaShell profile from a source browser profile.
	Import(ctx context.Context, req BrowserImportRequest) (BrowserImportResult, error)
	// OnLogin sets what receives the logins pages submit.
	OnLogin(fn func(BrowserLoginCapture))
	// OnLoad sets what hears of every page a tab finished loading.
	OnLoad(fn func(BrowserLoaded))
	// Session returns the thread's active tab, when a browser runs.
	Session(conversationID string) (BrowserSession, bool)
	// Tabs lists the thread's tabs in open order; nil when none runs.
	Tabs(conversationID string) []BrowserTab
	// TabIcon returns the icon of the site a tab shows; false when it has none.
	TabIcon(conversationID, id string) (BrowserIcon, bool)
	// NewTab opens a tab in the thread's profile (default when none runs), carrying the active tab's device, routes, init scripts and WebSocket routes; it becomes active and loads load's address when set.
	NewTab(ctx context.Context, conversationID string, load BrowserLoad) (BrowserSession, error)
	// AddTab opens a tab like NewTab; activate false leaves the thread's
	// active tab alone — the new tab joins the strip and loads load's
	// address in the background.
	AddTab(ctx context.Context, conversationID string, load BrowserLoad, activate bool) (BrowserSession, error)
	// NavigateTab loads load's address in the named tab without changing
	// which tab is active.
	NavigateTab(ctx context.Context, conversationID, tabID string, load BrowserLoad) error
	// TabHolding returns the id of the thread's tab on address — the page is there,
	// failed there, is loading it, or was redirected from it — the active
	// one first, else the last in tab order; false when none holds it.
	TabHolding(conversationID, address string) (string, bool)
	// SelectTab makes a tab active.
	SelectTab(conversationID, id string) (BrowserSession, error)
	// CloseTab closes one tab; the most recently active remaining tab becomes active; closing the last one ends the thread's browser.
	CloseTab(conversationID, id string) error
	// Close ends the thread's session; a no-op when none runs.
	Close(conversationID string)
	// Shutdown ends every session and the browser.
	Shutdown()
}

// Network tools of a session, carried over from NusaMation.

// RouteRule is one interception rule as accepted from the agent. Fields not
// used by Action are ignored.
type BrowserRouteRule struct {
	// Pattern is a URL glob by default: ** spans '/', * stops at '/', ? is one
	// character. With Regex set it is a Go regular expression.
	Pattern string `json:"pattern"`
	Regex   bool   `json:"regex,omitempty"`
	// Method limits the rule to one HTTP method (case-insensitive).
	Method string `json:"method,omitempty"`
	// ResourceType limits the rule to one CDP resource type, e.g. xhr, fetch,
	// document, script, image, preflight, websocket.
	ResourceType string `json:"resourceType,omitempty"`
	// Action is one of fulfill, abort, delay, continue.
	Action string `json:"action"`
	// Status is the synthetic response status for fulfill (default 200).
	Status int64 `json:"status,omitempty"`
	// Headers are the synthetic response headers for fulfill.
	Headers map[string]string `json:"headers,omitempty"`
	// Body is the synthetic response body for fulfill. A JSON body without an
	// explicit Content-Type is served as application/json.
	Body string `json:"body,omitempty"`
	// BodyBase64 decodes Body as base64 (binary payloads).
	BodyBase64 bool `json:"bodyBase64,omitempty"`
	// DelayMS pauses the request before it continues (action=delay).
	DelayMS int `json:"delayMs,omitempty"`
	// TargetURL rewrites the request URL (action=continue). Absolute and
	// http/https/ws/wss only.
	TargetURL string `json:"targetUrl,omitempty"`
	// ErrorReason fails the request with this network error (action=abort),
	// e.g. failed, aborted, timedout, connectionrefused, internetdisconnected.
	ErrorReason string `json:"errorReason,omitempty"`
	// Times caps how many requests the rule matches; 0 means unlimited.
	Times int `json:"times,omitempty"`
	// HeaderOps change headers of the request (or, with response set, of the
	// response) before it continues. Valid with action continue or delay.
	HeaderOps []valueobject.BrowserHeaderOp `json:"headerOps,omitempty"`
}

// RouteState is a rule as reported back to the agent: the body is replaced by
// its size so a listing cannot flood the tool result.
type BrowserRouteState struct {
	ID           string                        `json:"id"`
	Pattern      string                        `json:"pattern"`
	Regex        bool                          `json:"regex,omitempty"`
	Method       string                        `json:"method,omitempty"`
	ResourceType string                        `json:"resourceType,omitempty"`
	Action       string                        `json:"action"`
	Status       int64                         `json:"status,omitempty"`
	Headers      map[string]string             `json:"headers,omitempty"`
	BodyBytes    int                           `json:"bodyBytes,omitempty"`
	DelayMS      int                           `json:"delayMs,omitempty"`
	TargetURL    string                        `json:"targetUrl,omitempty"`
	ErrorReason  string                        `json:"errorReason,omitempty"`
	Times        int                           `json:"times,omitempty"`
	Hits         int64                         `json:"hits"`
	Remaining    int                           `json:"remaining"` // -1 when unlimited
	LastError    string                        `json:"lastError,omitempty"`
	HeaderOps    []valueobject.BrowserHeaderOp `json:"headerOps,omitempty"`
}

// WSRouteRule is one WebSocket rewrite rule as accepted from the agent.
type BrowserWSRouteRule struct {
	Pattern string `json:"pattern"`
	Target  string `json:"target"`
}

// WSRouteState is a stored WebSocket rule.
type BrowserWSRouteState struct {
	ID      string `json:"id"`
	Pattern string `json:"pattern"`
	Target  string `json:"target"`
}

// BrowserWSShimRule is one compiled WebSocket rewrite the page shim
// evaluates: Re is the regexp source, Target the ws(s):// destination.
type BrowserWSShimRule struct {
	Re     string `json:"re"`
	Target string `json:"target"`
}

// AgentInitScript is one stored init script as reported back to the agent.
type BrowserInitScript struct {
	ID     string `json:"id"`
	Source string `json:"source"`
}

// NetEntry is one request in the network log.
type BrowserNetEntry struct {
	Seq    int64  `json:"seq,omitempty"`
	TS     int64  `json:"ts"`
	Method string `json:"method"`
	URL    string `json:"url"`
	Status int64  `json:"status,omitempty"`
	Type   string `json:"type,omitempty"`
	Error  string `json:"error,omitempty"`
}

// BrowserMark asks for one mark on the live page: X/Y is an element's
// point, X/Y/Width/Height a region; Marker is the badge number.
type BrowserMark struct {
	Kind   enum.AnnotationKind
	X, Y   float64
	Width  float64
	Height float64
	Marker int
}

// BrowserMarkPreview is the element under a hover point. Missed means no
// element; Skipped means a mark was in flight and the hover was dropped.
type BrowserMarkPreview struct {
	Missed   bool                        `json:"missed"`
	Skipped  bool                        `json:"skipped,omitempty"`
	Rect     *valueobject.AnnotationRect `json:"rect,omitempty"`
	TagName  string                      `json:"tagName,omitempty"`
	Name     string                      `json:"name,omitempty"`
	Selector string                      `json:"selector,omitempty"`
}

// BrowserReload is how a tab reloads. Hard bypasses the browser cache, so
// the page refetches its assets; cookies and storage stay. Wait returns once
// the page has loaded, or once its load parks on an HTTP sign-in prompt, and
// reports a page that failed to load; without it the call returns as soon as
// the browser accepts the reload.
type BrowserReload struct {
	Hard bool
	Wait bool
}

// BrowserLoad is an address a tab opens. Wait returns once the page has
// loaded, or once its load parks on an HTTP sign-in prompt; without it the
// call returns as soon as the load has started, and a page that then fails
// is on Page as its error.
type BrowserLoad struct {
	URL  string
	Wait bool
}

// BrowserSession is one tab. Coordinates are CSS pixels in the viewport.
// Element refs come from the latest Snapshot; a stale ref fails with a hint
// to snapshot again.
type BrowserSession interface {
	Page() BrowserPage
	Profile() string
	Device() BrowserDevice
	// UpdateDevice reads the current device, applies change, and writes the
	// result in one transaction under the device lock.
	UpdateDevice(ctx context.Context, change func(BrowserDevice) (BrowserDevice, error)) error
	// State is the page, device, lease, and profile together.
	State() BrowserState
	// NotifyState pushes the current state to watchers without a page
	// change — the stopped-server check's signal.
	NotifyState()
	Navigate(ctx context.Context, load BrowserLoad) error
	// Reload reloads the page as r says.
	Reload(ctx context.Context, r BrowserReload) error
	// StopLoading stops the page's current load.
	StopLoading(ctx context.Context) error
	// PasteFiles pastes files into the focused file input, or as a paste
	// event on the page when no file input has focus.
	PasteFiles(ctx context.Context, files []PastedFile) error
	// History moves back (-1) or forward (+1); a missing entry is a no-op.
	History(ctx context.Context, step int) error
	Snapshot(ctx context.Context) (string, error)
	Screenshot(ctx context.Context) ([]byte, error)
	// Annotate marks an element, a drawn region, or the whole page: it
	// reads the page's descriptor of the mark, paints the numbered badge,
	// and returns a full-viewport PNG with the badge on it. One mark at a
	// time; a second one while the first runs is a 409.
	Annotate(ctx context.Context, m BrowserMark) (valueobject.AnnotationDescriptor, []byte, error)
	// PreviewAnnotate is the element under a point, for a hover outline.
	// It never waits for a mark in flight; it reports Skipped instead.
	PreviewAnnotate(ctx context.Context, x, y float64) (BrowserMarkPreview, error)
	// ClearAnnotate removes a painted badge left on the page.
	ClearAnnotate(ctx context.Context)
	// Point is the center of a ref's element, scrolled into view; it fails
	// when the element cannot take a click (hidden, disabled, covered).
	Point(ctx context.Context, ref string) (x, y float64, err error)
	// ShowAgentPointer tells viewers the agent is about to act at x, y.
	ShowAgentPointer(x, y float64, action string)
	// Focus focuses a ref's element; false when focus did not land.
	Focus(ctx context.Context, ref string) (bool, error)
	// Click presses and releases a button (a tap on a touch device).
	Click(ctx context.Context, x, y float64, button string, count int) error
	// Press is one half of a click — down or up — for drags.
	Press(ctx context.Context, x, y float64, button string, count int, down bool) error
	// Move moves the pointer; buttons is the held-buttons mask of a drag.
	Move(ctx context.Context, x, y float64, buttons int) error
	// Touch is one touch phase: touchStart, touchMove, touchEnd, touchCancel.
	Touch(ctx context.Context, phase string, x, y float64) error
	// Type inserts text into the focused element.
	Type(ctx context.Context, text string) error
	// TypeSecret types a secret into a ref's element (or the focused one)
	// through real text input, never through page JavaScript; replace
	// replaces the field's contents.
	TypeSecret(ctx context.Context, ref, text string, replace bool) error
	// Key presses one key by its DOM name (Enter, Tab, ArrowDown, "a");
	// modifiers is the CDP mask (1 Alt, 2 Ctrl, 4 Meta, 8 Shift).
	Key(ctx context.Context, key string, modifiers int) error
	Scroll(ctx context.Context, x, y, dx, dy float64) error
	Select(ctx context.Context, ref string, values []string) (string, error)
	Fill(ctx context.Context, fields []BrowserField) (string, error)
	// WaitText waits until text appears (or, gone, disappears).
	WaitText(ctx context.Context, text string, gone bool) error
	// Eval runs a JavaScript expression, awaiting a promise.
	Eval(ctx context.Context, expression string) (json.RawMessage, error)
	// Console is the page's captured console and errors, newest last.
	Console(ctx context.Context) (json.RawMessage, error)
	// FocusedEditable reports whether the focused element takes text — a
	// touch viewer opens its keyboard then.
	FocusedEditable(ctx context.Context) (bool, error)
	Lease() BrowserLease
	// Takeover gives a viewer the input and ends the agent's lock.
	Takeover(viewer string)
	// Release hands input back when viewer holds it.
	Release(viewer string)
	// SetAgentLock keeps viewers' input out while on.
	SetAgentLock(on bool)
	// SetLoginOffer shows (or, with nil, clears) a save-login question.
	SetLoginOffer(offer *BrowserLoginOffer)
	// FillLogin fills the page's login form for origin when the tab is
	// still on it: the username field and the first password field. With
	// replace it overwrites what is there; otherwise it fills only empty or
	// matching fields. It reports whether it filled.
	FillLogin(ctx context.Context, origin, username, password string, replace bool) (bool, error)
	// AnswerAuth answers the tab's open HTTP sign-in prompt named by id:
	// cancel declines it and the server's 401 shows; otherwise username
	// and password go to the prompt's origin and the load continues.
	// ErrNoAuthPrompt when id is not the open prompt.
	AnswerAuth(ctx context.Context, id string, cancel bool, username, password string) error
	// AddRoute intercepts requests matching a rule; rules match first-wins.
	AddRoute(rule BrowserRouteRule) (BrowserRouteState, error)
	// ClearRoutes removes one rule, or all with "", and reports how many.
	ClearRoutes(id string) int
	Routes() []BrowserRouteState
	// AddWSRoute sends WebSockets the page opens to another endpoint;
	// reload reloads the page so sockets opened at boot are caught.
	AddWSRoute(ctx context.Context, rule BrowserWSRouteRule, reload bool) (BrowserWSRouteState, error)
	ClearWSRoutes(ctx context.Context, reload bool) (int, error)
	WSRoutes() []BrowserWSRouteState
	// AddInitScript runs source before page scripts in every frame; an id
	// replaces that script.
	AddInitScript(ctx context.Context, source, id string, runImmediately bool) (BrowserInitScript, error)
	RemoveInitScript(id string) bool
	InitScripts() []BrowserInitScript
	// NetLog is the requests seen since the tab opened, oldest first.
	NetLog() []BrowserNetEntry
	// Watch streams live frames until ctx ends or the session closes.
	Watch(ctx context.Context) <-chan BrowserFrame
	// Done is closed when the session ends.
	Done() <-chan struct{}
}

// BrowserInstallMethod is one way this host can get a Chromium: the Chrome
// for Testing download into the data folder (no root), or a package
// manager. ID is what Install takes; Detail is the exact download or
// command, shown before anything runs. CanRun says whether NusaShell can
// run it here — root, or sudo without a password for exactly these steps;
// when it cannot, Commands are what an administrator runs instead.
type BrowserInstallMethod struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Detail    string   `json:"detail"`
	NeedsRoot bool     `json:"needsRoot,omitempty"`
	CanRun    bool     `json:"canRun"`
	Commands  []string `json:"commands,omitempty"`
}

// BrowserUnusable is a browser the search found that cannot start on this
// host — an old Chrome archive without its libraries, a stub — with one
// plain line saying why.
type BrowserUnusable struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// BrowserInstallOffer says whether a browser executable resolves and, when
// none does, what was searched and how to get one, most preferred first.
// Verified says that NusaShell saw the one at ExecPath start; on macOS and
// Windows a browser can be found without that, since asking it may open a
// window, and then it is only known to be there.
// Unusable names a browser that was found but cannot start, Guide and
// Commands carry host-specific advice (the RHEL family's EPEL repository
// is an administrator's choice, never something NusaShell adds).
type BrowserInstallOffer struct {
	Missing  bool                   `json:"missing"`
	ExecPath string                 `json:"execPath,omitempty"`
	Verified bool                   `json:"verified"`
	Searched string                 `json:"searched,omitempty"`
	Platform string                 `json:"platform"`
	Proot    bool                   `json:"proot,omitempty"`
	Unusable []BrowserUnusable      `json:"unusable,omitempty"`
	Guide    string                 `json:"guide,omitempty"`
	Commands []string               `json:"commands,omitempty"`
	Methods  []BrowserInstallMethod `json:"methods"`
}

// BrowserInstallManual refuses an install method NusaShell cannot run on
// this host: it needs an administrator. Commands are what the owner runs
// instead, in the order they run.
type BrowserInstallManual struct {
	Commands []string
}

func (e *BrowserInstallManual) Error() string {
	if len(e.Commands) == 0 {
		return "this install method needs an administrator on the machine running NusaShell"
	}
	quoted := make([]string, len(e.Commands))
	for i, c := range e.Commands {
		quoted[i] = "`" + c + "`"
	}
	return "this install method needs an administrator on the machine running NusaShell: run " + strings.Join(quoted, ", then ") + ", then check again"
}

// BrowserInstaller gets the browser executable the threads' browser runs.
type BrowserInstaller interface {
	InstallOffer() BrowserInstallOffer
	// Install runs one offered method, writing its output to log, and
	// returns the executable that resolves afterwards. Success is what
	// resolves, not the installer's exit status.
	Install(ctx context.Context, method string, log io.Writer) (string, error)
}
