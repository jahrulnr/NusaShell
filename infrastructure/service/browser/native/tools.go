package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// errBadDelta refuses a history step the bridge contract does not have:
// only -1 and 1 exist, so anything else is a Core bug, not a page state.
var errBadDelta = errors.New("native browser history delta must be -1 or 1")

const (
	// maxImageBytes caps a decoded screenshot of either format.
	maxImageBytes = 4 << 20
)

var (
	tabIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	pngSignature  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	jpegSignature = []byte{0xFF, 0xD8, 0xFF}
)

// Open creates a blank tab in the room's native browser, inside the
// named profile's persistent partition; Navigate loads its first page.
func (c *Client) Open(ctx context.Context, roomID, profile string) (dservice.NativeBrowserTab, error) {
	res, err := c.callTool(ctx, "native_browser_open", openArgs{RoomID: roomID, Profile: profile})
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	var out struct {
		TabID *string   `json:"tabId"`
		Page  *pageJSON `json:"page"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	if out.TabID == nil || !tabIDPattern.MatchString(*out.TabID) || out.Page == nil {
		return dservice.NativeBrowserTab{}, dservice.ErrInvalidResponse
	}
	page, err := out.Page.page()
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	return dservice.NativeBrowserTab{ID: *out.TabID, Page: page}, nil
}

// List returns the room's native tabs; an empty room is an empty list.
func (c *Client) List(ctx context.Context, roomID string) ([]dservice.NativeBrowserTab, error) {
	res, err := c.callTool(ctx, "native_browser_list", roomArgs{RoomID: roomID})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tabs *[]tabJSON `json:"tabs"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return nil, err
	}
	if out.Tabs == nil {
		return nil, dservice.ErrInvalidResponse
	}
	tabs := make([]dservice.NativeBrowserTab, 0, len(*out.Tabs))
	for _, t := range *out.Tabs {
		tab, err := t.tab()
		if err != nil {
			return nil, err
		}
		tabs = append(tabs, tab)
	}
	return tabs, nil
}

// Icon returns the icon of the site the tab shows; false when it has none.
func (c *Client) Icon(ctx context.Context, roomID, tabID string) (dservice.BrowserIcon, bool, error) {
	res, err := c.callTool(ctx, "native_browser_icon", tabArgs{RoomID: roomID, TabID: tabID})
	if err != nil {
		return dservice.BrowserIcon{}, false, err
	}
	var out struct {
		Data []byte `json:"data"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.BrowserIcon{}, false, err
	}
	icon, ok := dservice.NewBrowserIcon(out.Data)
	return icon, ok, nil
}

// Show brings the room's tab to the foreground and returns its page.
func (c *Client) Show(ctx context.Context, roomID, tabID string) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_show", tabArgs{RoomID: roomID, TabID: tabID})
}

// Close destroys the room's tab.
func (c *Client) Close(ctx context.Context, roomID, tabID string) error {
	res, err := c.callTool(ctx, "native_browser_close", tabArgs{RoomID: roomID, TabID: tabID})
	if err != nil {
		return err
	}
	var out struct {
		Closed *bool `json:"closed"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return err
	}
	if out.Closed == nil || !*out.Closed {
		return dservice.ErrInvalidResponse
	}
	return nil
}

// State reads the tab's page live plus the security state the bridge
// reports beside it: the pending certificate and open sign-in prompt.
func (c *Client) State(ctx context.Context, roomID, tabID string) (dservice.NativeTabState, error) {
	res, err := c.callTool(ctx, "native_browser_state", tabArgs{RoomID: roomID, TabID: tabID})
	if err != nil {
		return dservice.NativeTabState{}, err
	}
	var out struct {
		Page        *pageJSON   `json:"page"`
		Certificate *certJSON   `json:"certificate"`
		AuthPrompt  *promptJSON `json:"authPrompt"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.NativeTabState{}, err
	}
	if out.Page == nil {
		return dservice.NativeTabState{}, dservice.ErrInvalidResponse
	}
	page, err := out.Page.page()
	if err != nil {
		return dservice.NativeTabState{}, err
	}
	state := dservice.NativeTabState{Page: page}
	if out.Certificate != nil {
		state.Certificate = &dservice.BrowserCertificate{Host: out.Certificate.Host, Code: out.Certificate.Code}
	}
	if out.AuthPrompt != nil {
		state.AuthPrompt = &dservice.BrowserAuthPrompt{ID: out.AuthPrompt.ID, Origin: out.AuthPrompt.Origin, Realm: out.AuthPrompt.Realm}
	}
	return state, nil
}

// Navigate loads url in the tab and returns its new page.
func (c *Client) Navigate(ctx context.Context, roomID, tabID, url string) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_navigate", navigateArgs{RoomID: roomID, TabID: tabID, URL: url})
}

// History moves one entry back (-1) or forward (1); any other delta is a
// Core bug and fails before the call.
func (c *Client) History(ctx context.Context, roomID, tabID string, delta int) (dservice.BrowserPage, error) {
	if delta != -1 && delta != 1 {
		return dservice.BrowserPage{}, errBadDelta
	}
	return c.pageTool(ctx, "native_browser_history", historyArgs{RoomID: roomID, TabID: tabID, Delta: delta})
}

// Reload reloads the tab's page as r says.
func (c *Client) Reload(ctx context.Context, roomID, tabID string, r dservice.BrowserReload) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_reload", reloadArgs{
		RoomID: roomID, TabID: tabID, Hard: r.Hard, Wait: r.Wait,
	})
}

// Stop cancels the tab's load in flight.
func (c *Client) Stop(ctx context.Context, roomID, tabID string) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_stop", tabArgs{RoomID: roomID, TabID: tabID})
}

// Mouse dispatches one mouse event and returns the tab's page.
func (c *Client) Mouse(ctx context.Context, roomID, tabID string, ev dservice.NativeMouseEvent) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_mouse", mouseArgs{
		RoomID: roomID, TabID: tabID, Type: ev.Type, X: ev.X, Y: ev.Y,
		Button: ev.Button, ClickCount: ev.ClickCount,
	})
}

// Wheel dispatches a wheel event and returns the tab's page.
func (c *Client) Wheel(ctx context.Context, roomID, tabID string, x, y, deltaX, deltaY int) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_wheel", wheelArgs{
		RoomID: roomID, TabID: tabID, X: x, Y: y, DeltaX: deltaX, DeltaY: deltaY,
	})
}

// KeyEvent dispatches one raw key event and returns the tab's page.
func (c *Client) KeyEvent(ctx context.Context, roomID, tabID string, ev dservice.NativeKeyEvent) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_key_event", keyArgs{
		RoomID: roomID, TabID: tabID, Type: ev.Type, Key: ev.Key, Code: ev.Code,
		Text: ev.Text, WindowsVirtualKeyCode: ev.WindowsVirtualKeyCode, Modifiers: ev.Modifiers,
	})
}

// InsertText inserts text into the tab's focused element.
func (c *Client) InsertText(ctx context.Context, roomID, tabID, text string) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_insert_text", insertArgs{RoomID: roomID, TabID: tabID, Text: text})
}

// Device applies viewport, ratio, touch, and user-agent emulation.
func (c *Client) Device(ctx context.Context, roomID, tabID string, d dservice.NativeDevice) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_device", deviceArgs{
		RoomID: roomID, TabID: tabID, Width: d.Width, Height: d.Height, DPR: d.DPR,
		Mobile: d.Mobile, Touch: d.Touch, UserAgent: d.UserAgent, Responsive: d.Responsive, Zoom: d.Zoom,
	})
}

// Screenshot captures the tab's viewport; format is "png" or "jpeg" and
// mime is the matching image MIME type.
func (c *Client) Screenshot(ctx context.Context, roomID, tabID, format string) ([]byte, string, error) {
	wantMime := map[string]string{"png": "image/png", "jpeg": "image/jpeg"}[format]
	if wantMime == "" {
		return nil, "", dservice.ErrInvalidConfig
	}
	res, err := c.callTool(ctx, "native_browser_screenshot", screenshotArgs{RoomID: roomID, TabID: tabID, Format: format})
	if err != nil {
		return nil, "", err
	}
	for _, block := range res.Content {
		if block.Type != "image" {
			continue
		}
		if block.MimeType != wantMime {
			return nil, "", dservice.ErrInvalidResponse
		}
		data, err := base64.StdEncoding.DecodeString(block.Data)
		if err != nil || len(data) > maxImageBytes || !validImage(format, data) {
			return nil, "", dservice.ErrInvalidResponse
		}
		return data, wantMime, nil
	}
	return nil, "", dservice.ErrInvalidResponse
}

// Evaluate runs expression in the page and returns its JSON value. It is
// Core's own primitive — not exposed to agents. live skips the bridge's
// busy/loading gates; Core sets it only for read-only programs.
func (c *Client) Evaluate(ctx context.Context, roomID, tabID, expression string, awaitPromise, live bool) (json.RawMessage, error) {
	res, err := c.callTool(ctx, "native_browser_evaluate", evaluateArgs{
		RoomID: roomID, TabID: tabID, Expression: expression, AwaitPromise: awaitPromise, Live: live,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Value json.RawMessage `json:"value"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return nil, err
	}
	if len(out.Value) == 0 {
		return json.RawMessage("null"), nil
	}
	return out.Value, nil
}

// AddInitScript installs source as a document-start script on the tab and
// returns the bridge-held identifier for later removal.
func (c *Client) AddInitScript(ctx context.Context, roomID, tabID, source string, runImmediately bool) (string, error) {
	res, err := c.callTool(ctx, "native_browser_add_init_script", addInitScriptArgs{
		RoomID: roomID, TabID: tabID, Source: source, RunImmediately: runImmediately,
	})
	if err != nil {
		return "", err
	}
	var out struct {
		Identifier string `json:"identifier"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return "", err
	}
	return out.Identifier, nil
}

// RemoveInitScript removes a script the tab holds; an unknown identifier
// answers removed:false, not an error.
func (c *Client) RemoveInitScript(ctx context.Context, roomID, tabID, identifier string) (bool, error) {
	res, err := c.callTool(ctx, "native_browser_remove_init_script", removeInitScriptArgs{
		RoomID: roomID, TabID: tabID, Identifier: identifier,
	})
	if err != nil {
		return false, err
	}
	var out struct {
		Removed bool `json:"removed"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return false, err
	}
	return out.Removed, nil
}

// NetDrain reads the tab's recorded network events after a sequence
// cursor — Core's lazy network log source.
func (c *Client) NetDrain(ctx context.Context, roomID, tabID string, after int64, limit int) ([]dservice.NativeNetEvent, int64, int64, error) {
	res, err := c.callTool(ctx, "native_browser_net_drain", netDrainArgs{
		RoomID: roomID, TabID: tabID, After: after, Limit: limit,
	})
	if err != nil {
		return nil, 0, 0, err
	}
	var out struct {
		Events  []dservice.NativeNetEvent `json:"events"`
		Last    int64                     `json:"last"`
		Dropped int64                     `json:"dropped"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return nil, 0, 0, err
	}
	return out.Events, out.Last, out.Dropped, nil
}

// NavDrain reads the tab's main-frame navigation history after a sequence
// cursor, under the same cursor rules as NetDrain.
func (c *Client) NavDrain(ctx context.Context, roomID, tabID string, after int64, limit int) (dservice.NativeNavDrain, error) {
	res, err := c.callTool(ctx, "native_browser_nav_drain", navDrainArgs{
		RoomID: roomID, TabID: tabID, After: after, Limit: limit,
	})
	if err != nil {
		return dservice.NativeNavDrain{}, err
	}
	var out dservice.NativeNavDrain
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.NativeNavDrain{}, err
	}
	return out, nil
}

// FetchEnable arms the tab's Fetch interception; responseStage also
// pauses responses.
func (c *Client) FetchEnable(ctx context.Context, roomID, tabID string, responseStage bool) error {
	res, err := c.callTool(ctx, "native_browser_fetch_enable", fetchEnableArgs{
		RoomID: roomID, TabID: tabID, ResponseStage: responseStage,
	})
	if err != nil {
		return err
	}
	var out struct {
		Enabled *bool `json:"enabled"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return err
	}
	if out.Enabled == nil || !*out.Enabled {
		return dservice.ErrInvalidResponse
	}
	return nil
}

// FetchDisable drops the tab's interception.
func (c *Client) FetchDisable(ctx context.Context, roomID, tabID string) error {
	res, err := c.callTool(ctx, "native_browser_fetch_disable", tabArgs{RoomID: roomID, TabID: tabID})
	if err != nil {
		return err
	}
	var out struct {
		Enabled *bool `json:"enabled"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return err
	}
	if out.Enabled == nil || *out.Enabled {
		return dservice.ErrInvalidResponse
	}
	return nil
}

// FetchWait long-polls the tab's oldest unanswered pause; nil means none
// arrived inside timeoutMs.
func (c *Client) FetchWait(ctx context.Context, roomID, tabID string, timeoutMs int) (*dservice.NativeFetchPause, error) {
	res, err := c.callTool(ctx, "native_browser_fetch_wait", fetchWaitArgs{
		RoomID: roomID, TabID: tabID, TimeoutMs: timeoutMs,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Request *fetchPauseJSON `json:"request"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return nil, err
	}
	if out.Request == nil {
		return nil, nil
	}
	return out.Request.pause()
}

// FetchAnswer resolves one queued pause; answered=false means the id was
// already gone. The answer's error reason travels in the lowercase route
// vocabulary and leaves here in the wire's own names.
func (c *Client) FetchAnswer(ctx context.Context, roomID, tabID, requestID string, a dservice.NativeFetchAnswer) (bool, error) {
	answer := a
	if answer.ErrorReason != "" {
		wire, ok := dservice.RouteErrorReasonWire[answer.ErrorReason]
		if !ok {
			return false, dservice.ErrInvalidConfig
		}
		answer.ErrorReason = wire
	}
	res, err := c.callTool(ctx, "native_browser_fetch_answer", fetchAnswerArgs{
		RoomID: roomID, TabID: tabID, RequestID: requestID, NativeFetchAnswer: answer,
	})
	if err != nil {
		return false, err
	}
	var out struct {
		Answered *bool `json:"answered"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return false, err
	}
	if out.Answered == nil {
		return false, dservice.ErrInvalidResponse
	}
	return *out.Answered, nil
}

// ProfileApply pushes the profile's proxy and unpacked extensions onto
// the tab's partition and returns what took and what did not.
func (c *Client) ProfileApply(ctx context.Context, roomID, tabID, proxy string, extensions []string) (dservice.NativeProfileApply, error) {
	if extensions == nil {
		extensions = []string{}
	}
	res, err := c.callTool(ctx, "native_browser_profile_apply", profileApplyArgs{
		RoomID: roomID, TabID: tabID, Proxy: proxy, Extensions: extensions,
	})
	if err != nil {
		return dservice.NativeProfileApply{}, err
	}
	var out struct {
		Applied    *[]string `json:"applied"`
		NotApplied *[]string `json:"notApplied"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.NativeProfileApply{}, err
	}
	if out.Applied == nil || out.NotApplied == nil {
		return dservice.NativeProfileApply{}, dservice.ErrInvalidResponse
	}
	return dservice.NativeProfileApply{Applied: *out.Applied, NotApplied: *out.NotApplied}, nil
}

// Identity overrides the tab's user agent, locale, and time zone.
func (c *Client) Identity(ctx context.Context, roomID, tabID string, id dservice.NativeIdentity) (dservice.BrowserPage, error) {
	return c.pageTool(ctx, "native_browser_identity", identityArgs{
		RoomID: roomID, TabID: tabID,
		UserAgent: id.UserAgent, Locale: id.Locale, Timezone: id.Timezone,
	})
}

// ProfileClear wipes a profile partition's storage.
func (c *Client) ProfileClear(ctx context.Context, profile string) error {
	res, err := c.callTool(ctx, "native_browser_profile_clear", profileArgs{Profile: profile})
	if err != nil {
		return err
	}
	var out struct {
		Cleared *bool `json:"cleared"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return err
	}
	if out.Cleared == nil || !*out.Cleared {
		return dservice.ErrInvalidResponse
	}
	return nil
}

// Notify shows a desktop notification through the Desktop shell. The title
// is capped at 256 runes and the body at 4096 — the bridge's bounds — and
// an empty title becomes the app name, since the tool requires one.
func (c *Client) Notify(ctx context.Context, title, body string) error {
	if title == "" {
		title = "NusaShell"
	}
	if r := []rune(title); len(r) > 256 {
		title = string(r[:256])
	}
	if r := []rune(body); len(r) > 4096 {
		body = string(r[:4096])
	}
	res, err := c.callTool(ctx, "native_desktop_notify", notifyArgs{Title: title, Body: body})
	if err != nil {
		return err
	}
	var out struct {
		Shown *bool `json:"shown"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return err
	}
	if out.Shown == nil || !*out.Shown {
		return dservice.ErrInvalidResponse
	}
	return nil
}

// TrustCertificate pins the pending certificate's host and fingerprint in
// the tab profile's trust store. The page is not reloaded — the caller
// navigates again.
func (c *Client) TrustCertificate(ctx context.Context, roomID, tabID, host string) error {
	res, err := c.callTool(ctx, "native_browser_trust_certificate", trustCertificateArgs{
		RoomID: roomID, TabID: tabID, Host: host,
	})
	if err != nil {
		return err
	}
	var out struct {
		Trusted *bool `json:"trusted"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return err
	}
	if out.Trusted == nil || !*out.Trusted {
		return dservice.ErrInvalidResponse
	}
	return nil
}

// AnswerAuth resolves the tab's open sign-in prompt. A cancel carries no
// credentials — username and password go on the wire only when cancel is
// false, and are never logged.
func (c *Client) AnswerAuth(ctx context.Context, roomID, tabID, promptID string, cancel bool, username, password string) error {
	args := authAnswerArgs{RoomID: roomID, TabID: tabID, ID: promptID, Cancel: cancel}
	if !cancel {
		args.Username = &username
		args.Password = &password
	}
	res, err := c.callTool(ctx, "native_browser_auth_answer", args)
	if err != nil {
		return err
	}
	var out struct {
		Answered *bool `json:"answered"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return err
	}
	if out.Answered == nil || !*out.Answered {
		return dservice.ErrInvalidResponse
	}
	return nil
}

// pageTool calls a tool whose structuredContent is {page: {...}}.
func (c *Client) pageTool(ctx context.Context, name string, args any) (dservice.BrowserPage, error) {
	res, err := c.callTool(ctx, name, args)
	if err != nil {
		return dservice.BrowserPage{}, err
	}
	var out struct {
		Page *pageJSON `json:"page"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.BrowserPage{}, err
	}
	if out.Page == nil {
		return dservice.BrowserPage{}, dservice.ErrInvalidResponse
	}
	return out.Page.page()
}

type roomArgs struct {
	RoomID string `json:"roomId"`
}

type openArgs struct {
	RoomID  string `json:"roomId"`
	Profile string `json:"profile"`
}

type tabArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
}

type navigateArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	URL    string `json:"url"`
}

type historyArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	Delta  int    `json:"delta"`
}

type reloadArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	Hard   bool   `json:"hard"`
	Wait   bool   `json:"wait"`
}

type mouseArgs struct {
	RoomID     string `json:"roomId"`
	TabID      string `json:"tabId"`
	Type       string `json:"type"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Button     string `json:"button"`
	ClickCount int    `json:"clickCount"`
}

type wheelArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	DeltaX int    `json:"deltaX"`
	DeltaY int    `json:"deltaY"`
}

type keyArgs struct {
	RoomID                string `json:"roomId"`
	TabID                 string `json:"tabId"`
	Type                  string `json:"type"`
	Key                   string `json:"key"`
	Code                  string `json:"code"`
	Text                  string `json:"text"`
	WindowsVirtualKeyCode int    `json:"windowsVirtualKeyCode"`
	Modifiers             int    `json:"modifiers"`
}

type insertArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	Text   string `json:"text"`
}

type deviceArgs struct {
	RoomID     string  `json:"roomId"`
	TabID      string  `json:"tabId"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	DPR        float64 `json:"dpr"`
	Mobile     bool    `json:"mobile"`
	Touch      bool    `json:"touch"`
	UserAgent  string  `json:"userAgent"`
	Responsive bool    `json:"responsive"`
	Zoom       int     `json:"zoom"`
}

type screenshotArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	Format string `json:"format"`
}

type evaluateArgs struct {
	RoomID       string `json:"roomId"`
	TabID        string `json:"tabId"`
	Expression   string `json:"expression"`
	AwaitPromise bool   `json:"awaitPromise"`
	Live         bool   `json:"live"`
}

type addInitScriptArgs struct {
	RoomID         string `json:"roomId"`
	TabID          string `json:"tabId"`
	Source         string `json:"source"`
	RunImmediately bool   `json:"runImmediately"`
}

type removeInitScriptArgs struct {
	RoomID     string `json:"roomId"`
	TabID      string `json:"tabId"`
	Identifier string `json:"identifier"`
}

type netDrainArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	After  int64  `json:"after"`
	Limit  int    `json:"limit"`
}

// navDrainArgs is the navigation ring's cursor drain — the same wire
// shape as netDrainArgs.
type navDrainArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	After  int64  `json:"after"`
	Limit  int    `json:"limit"`
}

type fetchEnableArgs struct {
	RoomID        string `json:"roomId"`
	TabID         string `json:"tabId"`
	ResponseStage bool   `json:"responseStage"`
}

type fetchWaitArgs struct {
	RoomID    string `json:"roomId"`
	TabID     string `json:"tabId"`
	TimeoutMs int    `json:"timeoutMs"`
}

// fetchAnswerArgs embeds the answer so its fields serialize under the
// bridge's own argument names.
type fetchAnswerArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	// RequestID is the bridge's opaque per-pause id.
	RequestID string `json:"requestId"`
	dservice.NativeFetchAnswer
}

type profileApplyArgs struct {
	RoomID     string   `json:"roomId"`
	TabID      string   `json:"tabId"`
	Proxy      string   `json:"proxy"`
	Extensions []string `json:"extensions"`
}

type identityArgs struct {
	RoomID    string `json:"roomId"`
	TabID     string `json:"tabId"`
	UserAgent string `json:"userAgent"`
	Locale    string `json:"locale"`
	Timezone  string `json:"timezone"`
}

type profileArgs struct {
	Profile string `json:"profile"`
}

type notifyArgs struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type trustCertificateArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	Host   string `json:"host"`
}

// authAnswerArgs carries username and password only on a credential
// answer — a cancel omits both keys entirely.
type authAnswerArgs struct {
	RoomID   string  `json:"roomId"`
	TabID    string  `json:"tabId"`
	ID       string  `json:"id"`
	Cancel   bool    `json:"cancel"`
	Username *string `json:"username,omitempty"`
	Password *string `json:"password,omitempty"`
}

// certJSON and promptJSON are the bridge's optional page siblings;
// absent keys stay nil, a present object maps field for field.
type certJSON struct {
	Host string `json:"host"`
	Code string `json:"code"`
}

type promptJSON struct {
	ID     string `json:"id"`
	Origin string `json:"origin"`
	Realm  string `json:"realm"`
}

// fetchPauseJSON is the bridge's pause wire shape; headers arrive as
// objects and become the domain's plain types here.
type fetchPauseJSON struct {
	RequestID       string            `json:"requestId"`
	Stage           string            `json:"stage"`
	URL             string            `json:"url"`
	Method          string            `json:"method"`
	ResourceType    string            `json:"resourceType"`
	Headers         map[string]string `json:"headers"`
	ResponseStatus  int               `json:"responseStatus"`
	ResponseHeaders map[string]string `json:"responseHeaders"`
}

func (p fetchPauseJSON) pause() (*dservice.NativeFetchPause, error) {
	if p.RequestID == "" || len(p.RequestID) > 128 ||
		(p.Stage != "request" && p.Stage != "response") {
		return nil, dservice.ErrInvalidResponse
	}
	pause := &dservice.NativeFetchPause{
		RequestID:    p.RequestID,
		Stage:        p.Stage,
		URL:          p.URL,
		Method:       p.Method,
		ResourceType: p.ResourceType,
		Headers:      p.Headers,
	}
	if p.Stage == "response" {
		pause.ResponseStatus = p.ResponseStatus
		pause.ResponseHeaders = sortedHeaderEntries(p.ResponseHeaders)
	}
	return pause, nil
}

// sortedHeaderEntries renders a header object as entries sorted by name
// so the same set always produces the same order.
func sortedHeaderEntries(h map[string]string) []dservice.HeaderEntry {
	if len(h) == 0 {
		return nil
	}
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]dservice.HeaderEntry, 0, len(names))
	for _, k := range names {
		out = append(out, dservice.HeaderEntry{Name: k, Value: h[k]})
	}
	return out
}

// toolResult is the tools/call result: content blocks, the typed
// structuredContent the data operations read, and the isError flag. Output
// metadata is not modeled — it is never trusted.
type toolResult struct {
	IsError           bool            `json:"isError"`
	Content           []mcp.Content   `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
}

func (c *Client) callTool(ctx context.Context, name string, args any) (toolResult, error) {
	params := struct {
		Name      string `json:"name"`
		Arguments any    `json:"arguments"`
	}{Name: name, Arguments: args}
	var res toolResult
	if err := c.request(ctx, "tools/call", params, &res); err != nil {
		return toolResult{}, err
	}
	if res.IsError {
		return toolResult{}, toolFailure(res.Content, name)
	}
	return res, nil
}

// toolFailure maps a tool error to the port's sentinels. Only the
// code prefix before ':' is read; every other server message collapses
// to ErrOperation. name scopes the codes only one tool raises —
// trust_certificate's invalid_arguments means no certificate waits.
func toolFailure(content []mcp.Content, name string) error {
	for _, block := range content {
		if block.Type != "text" {
			continue
		}
		code, detail, _ := strings.Cut(block.Text, ":")
		switch code {
		case "tab_not_found":
			return dservice.ErrTabNotFound
		case "tab_busy":
			return dservice.ErrTabBusy
		case "tab_hidden":
			return dservice.ErrTabHidden
		case "tab_limit":
			return dservice.ErrTabLimit
		case "page_timeout":
			return dservice.ErrPageTimeout
		case "navigation_failed":
			return dservice.ErrNavigationFailed
		case "certificate_untrusted":
			return dservice.ErrCertificateUntrusted
		case "no_auth_prompt":
			return dservice.ErrNoAuthPrompt
		case "invalid_arguments":
			if name == "native_browser_trust_certificate" {
				return dservice.ErrNoPendingCertificate
			}
		case "no_history_entry":
			return dservice.ErrNoHistoryEntry
		case "js_exception":
			return &dservice.JSException{Detail: strings.TrimSpace(detail)}
		}
		break
	}
	return dservice.ErrOperation
}

// tabJSON is one list entry: the tab ID and its page.
type tabJSON struct {
	TabID    *string   `json:"tabId"`
	Page     *pageJSON `json:"page"`
	Icon     string    `json:"icon"`
	OpenerID string    `json:"openerId"`
}

func (t tabJSON) tab() (dservice.NativeBrowserTab, error) {
	if t.TabID == nil || !tabIDPattern.MatchString(*t.TabID) || t.Page == nil ||
		(t.OpenerID != "" && !tabIDPattern.MatchString(t.OpenerID)) {
		return dservice.NativeBrowserTab{}, dservice.ErrInvalidResponse
	}
	page, err := t.Page.page()
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	return dservice.NativeBrowserTab{ID: *t.TabID, Page: page, Icon: t.Icon, OpenerID: t.OpenerID}, nil
}

// pageJSON is the bridge's page shape; pointer fields tell a missing key
// from an empty string.
type pageJSON struct {
	URL     *string `json:"url"`
	Title   *string `json:"title"`
	Width   *int    `json:"width"`
	Height  *int    `json:"height"`
	Loading *bool   `json:"loading"`
	// A shell that predates these reads as no history and no failure.
	CanGoBack    bool `json:"canGoBack"`
	CanGoForward bool `json:"canGoForward"`
	Error        *struct {
		URL  string `json:"url"`
		Code string `json:"code"`
	} `json:"error"`
}

func (p pageJSON) page() (dservice.BrowserPage, error) {
	if p.URL == nil || p.Title == nil || p.Width == nil || p.Height == nil || p.Loading == nil {
		return dservice.BrowserPage{}, dservice.ErrInvalidResponse
	}
	page := dservice.BrowserPage{
		URL: *p.URL, Title: *p.Title,
		Width: *p.Width, Height: *p.Height, Loading: *p.Loading,
		CanGoBack: p.CanGoBack, CanGoForward: p.CanGoForward,
	}
	if p.Error != nil {
		page.Error = dservice.NewBrowserLoadError(p.Error.URL, p.Error.Code)
	}
	return page, nil
}

// validImage checks the decoded bytes carry the format's signature.
func validImage(format string, data []byte) bool {
	switch format {
	case "png":
		return len(data) >= len(pngSignature) && bytes.Equal(data[:len(pngSignature)], pngSignature)
	case "jpeg":
		return len(data) >= len(jpegSignature) && bytes.Equal(data[:len(jpegSignature)], jpegSignature)
	}
	return false
}

// structured decodes structuredContent, reporting any malformed payload as
// ErrInvalidResponse.
func structured(raw json.RawMessage, out any) error {
	if err := json.Unmarshal(raw, out); err != nil {
		return dservice.ErrInvalidResponse
	}
	return nil
}
