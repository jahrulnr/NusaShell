package service

import (
	"context"
	"encoding/json"
	"errors"
)

// Native browser bridge failures. The bridge is a private, per-launch
// Electron MCP endpoint; these sentinels are the only errors its adapter
// reports, so callers never see wire details or server-supplied text.
var (
	// ErrInvalidConfig is an endpoint or credential the bridge contract
	// cannot accept.
	ErrInvalidConfig = errors.New("native browser bridge configuration is invalid")
	// ErrUnavailable is a bridge that cannot be reached or stopped
	// answering: transport failure, non-2xx status, or shutdown.
	ErrUnavailable = errors.New("native browser bridge is unavailable")
	// ErrInvalidResponse is a 200 answer that is not the negotiated MCP
	// shape: wrong ID, missing or malformed fields, bad content type.
	ErrInvalidResponse = errors.New("native browser bridge returned an invalid response")
	// ErrTabNotFound is the bridge's tab_not_found tool error: the tab is
	// closed or belongs to another room.
	ErrTabNotFound = errors.New("native browser tab no longer exists")
	// ErrTabBusy is the bridge's tab_busy tool error: another operation
	// holds the tab.
	ErrTabBusy = errors.New("native browser tab is busy")
	// ErrTabHidden is the bridge's tab_hidden tool error: a pointer or
	// keyboard op named a tab the Browser panel does not show.
	ErrTabHidden = errors.New("native browser tab is not shown")
	// ErrTabLimit is the bridge's tab_limit tool error: the desktop browser
	// holds as many tabs as it can.
	ErrTabLimit = errors.New("native browser tab limit reached")
	// ErrPageTimeout is the bridge's page_timeout tool error: the page
	// did not answer inside the bridge's bound.
	ErrPageTimeout = errors.New("native browser page timed out")
	// ErrNavigationFailed is the bridge's navigation_failed tool error:
	// the load was canceled and left the page as it was. A page that
	// failed to load is not an error but BrowserPage.Error.
	ErrNavigationFailed = errors.New("native browser navigation failed")
	// ErrCertificateUntrusted is the bridge's certificate_untrusted tool
	// error: the page's certificate is not trusted.
	ErrCertificateUntrusted = errors.New("native browser certificate is not trusted")
	// ErrNoPendingCertificate is the bridge's invalid_arguments answer to
	// trust_certificate: no untrusted certificate for that host waits on
	// the tab.
	ErrNoPendingCertificate = errors.New("native browser has no pending certificate for that host")
	// ErrNoAuthPrompt is the bridge's no_auth_prompt tool error and the
	// chromedp session's stale-answer error: the sign-in prompt the
	// answer named is no longer open.
	ErrNoAuthPrompt = errors.New("no open sign-in prompt")
	// ErrNoHistoryEntry is the bridge's no_history_entry tool error: the
	// requested history step has no entry. It is not a failure — the
	// caller reports the unchanged page, as the chromedp path does.
	ErrNoHistoryEntry = errors.New("native browser has no history entry")
	// ErrOperation is any other tool-level failure the bridge reports.
	ErrOperation = errors.New("native browser operation failed")
)

// ErrRefNotFound is a stale or unknown element ref.
var ErrRefNotFound = errors.New("element ref not found — run browser_snapshot again")

// JSException is the bridge's js_exception tool error: the evaluated
// script threw in the page. Detail is the bridge's bounded one-line
// exception text; the caller maps it to the same problem the chromedp
// eval path reports.
type JSException struct {
	Detail string
}

func (e *JSException) Error() string {
	return "native browser javascript exception: " + e.Detail
}

// NativeBrowserTab is one native browser tab: its bridge ID and the page
// the bridge last reported for it.
type NativeBrowserTab struct {
	ID   string      `json:"id"`
	Page BrowserPage `json:"page"`
	// OpenerID is the tab whose page opened this one, empty for a tab Core opened.
	OpenerID string `json:"openerId,omitempty"`
	// Icon is the BrowserIcon.ID of the site's icon, empty when it has none.
	Icon string `json:"icon,omitempty"`
}

// NativeTabState is a tab's page plus the security state the bridge
// reports beside every page result — the current tab's pending
// certificate and open sign-in prompt, nil when absent.
type NativeTabState struct {
	Page        BrowserPage
	Certificate *BrowserCertificate
	AuthPrompt  *BrowserAuthPrompt
}

// NativeMouseEvent is one mouse dispatch: Type is move, press, or
// release; Button is left, middle, or right; ClickCount is 1 to 3.
type NativeMouseEvent struct {
	Type       string `json:"type"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Button     string `json:"button"`
	ClickCount int    `json:"clickCount"`
}

// NativeKeyEvent is one raw key dispatch: Type is keyDown, keyUp, or
// char; the fields pass through to the bridge unchanged — Core maps key
// names before calling.
type NativeKeyEvent struct {
	Type                  string `json:"type"`
	Key                   string `json:"key"`
	Code                  string `json:"code"`
	Text                  string `json:"text"`
	WindowsVirtualKeyCode int    `json:"windowsVirtualKeyCode"`
	Modifiers             int    `json:"modifiers"`
}

// NativeDevice is the emulation one tab runs under. UserAgent "" restores
// the tab's real user agent; Responsive tells the bridge to clear fixed
// device metrics for Core's responsive preset, while the preset itself
// remains Core's bookkeeping.
type NativeDevice struct {
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	DPR        float64 `json:"dpr"`
	Mobile     bool    `json:"mobile"`
	Touch      bool    `json:"touch"`
	UserAgent  string  `json:"userAgent"`
	Responsive bool    `json:"responsive"`
	// Zoom is the page zoom in percent, 100 for none.
	Zoom int `json:"zoom"`
}

// NativeDeviceOf is d as the bridge takes it.
func NativeDeviceOf(d BrowserDevice) NativeDevice {
	zoom := d.Zoom
	if zoom == 0 {
		zoom = 100
	}
	return NativeDevice{Width: d.Width, Height: d.Height, DPR: d.DPR, Mobile: d.Mobile, Touch: d.Touch,
		UserAgent: d.UserAgent, Responsive: d.Preset == "responsive", Zoom: zoom}
}

// NativeBrowser drives the Electron shell's own browser windows through
// its private MCP bridge. Every call names the room the tab belongs to;
// the bridge scopes tabs per room and rejects foreign IDs.
type NativeBrowser interface {
	// Open creates a tab on about:blank in the named profile's partition, so
	// its settings and scripts are in place before Navigate loads the first
	// page; the name follows the bridge's rule [A-Za-z0-9_-]{1,64} and is
	// validated by Core before the call.
	Open(ctx context.Context, roomID, profile string) (NativeBrowserTab, error)
	List(ctx context.Context, roomID string) ([]NativeBrowserTab, error)
	// Icon returns the icon of the site the tab shows; false when it has none.
	Icon(ctx context.Context, roomID, tabID string) (BrowserIcon, bool, error)
	Show(ctx context.Context, roomID, tabID string) (BrowserPage, error)
	Close(ctx context.Context, roomID, tabID string) error
	State(ctx context.Context, roomID, tabID string) (NativeTabState, error)
	Navigate(ctx context.Context, roomID, tabID string, load BrowserLoad) (BrowserPage, error)
	// History moves one entry back (-1) or forward (1); any other delta
	// is a Core bug and fails before the call.
	History(ctx context.Context, roomID, tabID string, delta int) (BrowserPage, error)
	Reload(ctx context.Context, roomID, tabID string, r BrowserReload) (BrowserPage, error)
	Stop(ctx context.Context, roomID, tabID string) (BrowserPage, error)
	Mouse(ctx context.Context, roomID, tabID string, ev NativeMouseEvent) (BrowserPage, error)
	Wheel(ctx context.Context, roomID, tabID string, x, y, deltaX, deltaY int) (BrowserPage, error)
	KeyEvent(ctx context.Context, roomID, tabID string, ev NativeKeyEvent) (BrowserPage, error)
	InsertText(ctx context.Context, roomID, tabID, text string) (BrowserPage, error)
	Device(ctx context.Context, roomID, tabID string, d NativeDevice) (BrowserPage, error)
	// Screenshot captures the viewport; format is "png" or "jpeg" and
	// mime is the matching image MIME type.
	Screenshot(ctx context.Context, roomID, tabID, format string) (data []byte, mime string, err error)
	// Evaluate runs expression in the page and returns its JSON value.
	// It is Core's own primitive — snapshot composition in P1b2 — and is
	// not exposed to agents. live skips the bridge's busy/loading gates
	// for read-only programs (the status picker read); every other caller
	// passes false.
	Evaluate(ctx context.Context, roomID, tabID, expression string, awaitPromise, live bool) (json.RawMessage, error)
	// AddInitScript installs source as a document-start script on the tab
	// and returns the identifier RemoveInitScript takes.
	AddInitScript(ctx context.Context, roomID, tabID, source string, runImmediately bool) (string, error)
	// RemoveInitScript removes a script the tab holds; an identifier the
	// tab does not hold answers removed=false.
	RemoveInitScript(ctx context.Context, roomID, tabID, identifier string) (bool, error)
	// NetDrain returns the tab's recorded network events with seq > after,
	// oldest first, at most limit. last is the last returned seq (or after
	// when none); dropped counts the seq > after the ring evicted.
	NetDrain(ctx context.Context, roomID, tabID string, after int64, limit int) ([]NativeNetEvent, int64, int64, error)
	// NavDrain returns the tab's main-frame navigations with seq > after
	// under the same cursor rules as NetDrain.
	NavDrain(ctx context.Context, roomID, tabID string, after int64, limit int) (NativeNavDrain, error)
	// FetchEnable arms the tab's request interception; responseStage also
	// pauses responses, which response header rewrites need. Re-arming
	// replaces the pattern set.
	FetchEnable(ctx context.Context, roomID, tabID string, responseStage bool) error
	// FetchDisable drops interception, continuing every queued pause
	// unchanged first so no request hangs.
	FetchDisable(ctx context.Context, roomID, tabID string) error
	// FetchWait long-polls the tab's oldest unanswered pause for up to
	// timeoutMs milliseconds; a nil pause means none arrived in time.
	FetchWait(ctx context.Context, roomID, tabID string, timeoutMs int) (*NativeFetchPause, error)
	// FetchAnswer resolves one queued pause; answered=false means the id
	// was already gone — stale, not an error.
	FetchAnswer(ctx context.Context, roomID, tabID, requestID string, a NativeFetchAnswer) (bool, error)
	// ProfileApply pushes a profile's session settings — proxy rules and
	// unpacked extension paths — onto the tab's partition. applied and
	// notApplied name what took and what the partition refused.
	ProfileApply(ctx context.Context, roomID, tabID, proxy string, extensions []string) (NativeProfileApply, error)
	// Identity overrides the tab's user agent, locale, and time zone;
	// an empty user agent restores the real one the tab opened with.
	Identity(ctx context.Context, roomID, tabID string, id NativeIdentity) (BrowserPage, error)
	// ProfileClear wipes a profile partition's storage — cookies, cache,
	// and site data — for every tab sharing it, open or not, leaving
	// the partition folder on disk.
	ProfileClear(ctx context.Context, profile string) error
	// TrustCertificate pins the pending certificate's host and
	// fingerprint in the tab profile's trust store; the page is not
	// reloaded. ErrNoPendingCertificate when no untrusted certificate
	// for host waits on the tab.
	TrustCertificate(ctx context.Context, roomID, tabID, host string) error
	// AnswerAuth resolves the tab's open sign-in prompt; promptID names
	// it and ErrNoAuthPrompt answers a stale one. cancel declines the
	// challenge; otherwise username and password answer it.
	AnswerAuth(ctx context.Context, roomID, tabID, promptID string, cancel bool, username, password string) error
	// Notify shows a desktop notification through the Desktop shell, so it
	// carries the app's own name and icon.
	Notify(ctx context.Context, title, body string) error
}

// NativeProfileApply is the bridge's answer to profile_apply: the
// settings it took and the extension paths it could not load.
type NativeProfileApply struct {
	Applied    []string `json:"applied"`
	NotApplied []string `json:"notApplied"`
}

// NativeIdentity is the tab's emulation identity: userAgent "" is the
// tab's real agent, locale and timezone "" the host defaults.
type NativeIdentity struct {
	UserAgent string `json:"userAgent"`
	Locale    string `json:"locale"`
	Timezone  string `json:"timezone"`
}

// NativeFetchPause is one interception pause the bridge reported: the
// request it belongs to and, at response stage, the status and headers
// that came back. Stage is the bridge's own word — "request" or
// "response" — never inferred from the status fields, which an
// error-response pause may leave empty.
type NativeFetchPause struct {
	RequestID       string            `json:"requestId"`
	Stage           string            `json:"stage"`
	URL             string            `json:"url"`
	Method          string            `json:"method"`
	ResourceType    string            `json:"resourceType"`
	Headers         map[string]string `json:"headers"`
	ResponseStatus  int               `json:"responseStatus,omitempty"`
	ResponseHeaders []HeaderEntry     `json:"responseHeaders,omitempty"`
}

// NativeFetchAnswer is Core's answer to one pause, in the bridge's own
// argument names. Action is fulfill, fail, continue, or
// continueResponse. Headers carries the request headers a continue
// rewrites and the response headers a fulfill serves — the bridge reads
// the same argument for both; ResponseHeaders is the response-stage
// continue's header list, sent whole so repeated names survive —
// omitzero keeps an empty non-nil list on the wire as [].
// ErrorReason is the lowercase route vocabulary; the transport maps it
// onto the wire's enum.
type NativeFetchAnswer struct {
	Action          string            `json:"action"`
	URL             string            `json:"url,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	Status          int               `json:"status,omitempty"`
	ResponseHeaders []HeaderEntry     `json:"responseHeaders,omitzero"`
	BodyBase64      string            `json:"bodyBase64,omitempty"`
	ErrorReason     string            `json:"errorReason,omitempty"`
}

// NativeNetEvent is one normalized network event the bridge recorded for
// a tab. Kind is request, response, failed, or finished; fields a kind
// does not carry are absent. Canceled marks a load the page itself
// stopped — the Core's log skips it like chromedp does.
type NativeNetEvent struct {
	Seq          int64             `json:"seq"`
	Kind         string            `json:"kind"`
	RequestID    string            `json:"requestId"`
	URL          string            `json:"url,omitempty"`
	Method       string            `json:"method,omitempty"`
	ResourceType string            `json:"resourceType,omitempty"`
	Status       int64             `json:"status,omitempty"`
	StatusText   string            `json:"statusText,omitempty"`
	MimeType     string            `json:"mimeType,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	ErrorText    string            `json:"errorText,omitempty"`
	Canceled     bool              `json:"canceled,omitempty"`
	Time         float64           `json:"time"`
}

// NativeNavDrain is one navigation ring drain answer: the events after
// the cursor, the cursor to continue from, and how many seqs the ring
// evicted past it.
type NativeNavDrain struct {
	Events  []NativeNavEvent `json:"events"`
	Last    int64            `json:"last"`
	Dropped int64            `json:"dropped"`
}

// NativeNavEvent is one main-frame navigation the bridge committed —
// a full load or an in-page move (pushState, hash, history traversal).
// Kind is "navigate" at commit or "loaded" when the document finishes
// loading — the latter carries the parsed title history records.
// Title is the page title at commit time —
// provisional, often the URL until the document parses — and absent
// when empty. Time is Date.now() milliseconds.
type NativeNavEvent struct {
	Seq   int64  `json:"seq"`
	Kind  string `json:"kind"`
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	Time  int64  `json:"time"`
}
