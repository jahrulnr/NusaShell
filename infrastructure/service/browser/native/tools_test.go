package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestOperations(t *testing.T) {
	b := bridgeTools(t, cannedTools())
	c := mustConnect(t, b)
	ctx := context.Background()

	wantTab := dservice.NativeBrowserTab{ID: testTabID, Page: testPage()}

	tab, err := c.Open(ctx, testRoomID, testProfile)
	if err != nil || tab != wantTab {
		t.Fatalf("Open = %+v, %v", tab, err)
	}
	tabs, err := c.List(ctx, testRoomID)
	if err != nil || len(tabs) != 1 || tabs[0] != wantTab {
		t.Fatalf("List = %+v, %v", tabs, err)
	}
	page, err := c.Show(ctx, testRoomID, testTabID)
	if err != nil || page != testPage() {
		t.Fatalf("Show = %+v, %v", page, err)
	}
	if err := c.Close(ctx, testRoomID, testTabID); err != nil {
		t.Fatalf("Close = %v", err)
	}
	state, err := c.State(ctx, testRoomID, testTabID)
	if err != nil || state.Page != testPage() {
		t.Fatalf("State = %+v, %v", state, err)
	}
	page, err = c.Navigate(ctx, testRoomID, testTabID, dservice.BrowserLoad{URL: testPageURL + "next", Wait: true})
	if err != nil || page != testPage() {
		t.Fatalf("Navigate = %+v, %v", page, err)
	}
	page, err = c.History(ctx, testRoomID, testTabID, -1)
	if err != nil || page != testPage() {
		t.Fatalf("History = %+v, %v", page, err)
	}
	page, err = c.Reload(ctx, testRoomID, testTabID, dservice.BrowserReload{Hard: true, Wait: true})
	if err != nil || page != testPage() {
		t.Fatalf("Reload = %+v, %v", page, err)
	}
	page, err = c.Reload(ctx, testRoomID, testTabID, dservice.BrowserReload{})
	if err != nil || page != testPage() {
		t.Fatalf("Reload = %+v, %v", page, err)
	}
	page, err = c.Stop(ctx, testRoomID, testTabID)
	if err != nil || page != testPage() {
		t.Fatalf("Stop = %+v, %v", page, err)
	}
	page, err = c.Mouse(ctx, testRoomID, testTabID, dservice.NativeMouseEvent{
		Type: "press", X: 10, Y: 20, Button: "left", ClickCount: 1,
	})
	if err != nil || page != testPage() {
		t.Fatalf("Mouse = %+v, %v", page, err)
	}
	page, err = c.Wheel(ctx, testRoomID, testTabID, 1, 2, 0, -120)
	if err != nil || page != testPage() {
		t.Fatalf("Wheel = %+v, %v", page, err)
	}
	page, err = c.KeyEvent(ctx, testRoomID, testTabID, dservice.NativeKeyEvent{
		Type: "keyDown", Key: "a", Code: "KeyA", Text: "", WindowsVirtualKeyCode: 65, Modifiers: 0,
	})
	if err != nil || page != testPage() {
		t.Fatalf("KeyEvent = %+v, %v", page, err)
	}
	page, err = c.InsertText(ctx, testRoomID, testTabID, "hi")
	if err != nil || page != testPage() {
		t.Fatalf("InsertText = %+v, %v", page, err)
	}
	page, err = c.Device(ctx, testRoomID, testTabID, dservice.NativeDevice{
		Width: 390, Height: 844, DPR: 3, Mobile: true, Touch: true, UserAgent: "ua", Zoom: 100,
	})
	if err != nil || page != testPage() {
		t.Fatalf("Device = %+v, %v", page, err)
	}
	value, err := c.Evaluate(ctx, testRoomID, testTabID, "1+1", true, false)
	if err != nil || string(value) != "2" {
		t.Fatalf("Evaluate = %s, %v", value, err)
	}
	value, err = c.Evaluate(ctx, testRoomID, testTabID, "2+2", true, true)
	if err != nil || string(value) != "2" {
		t.Fatalf("Evaluate live = %s, %v", value, err)
	}
	png, mime, err := c.Screenshot(ctx, testRoomID, testTabID, "png")
	if err != nil || mime != "image/png" || !bytes.Equal(png, testPNG) {
		t.Fatalf("Screenshot png = %d bytes %q, %v", len(png), mime, err)
	}
	jpg, mime, err := c.Screenshot(ctx, testRoomID, testTabID, "jpeg")
	if err != nil || mime != "image/jpeg" || !bytes.Equal(jpg, testJPEG) {
		t.Fatalf("Screenshot jpeg = %d bytes %q, %v", len(jpg), mime, err)
	}

	var calls []seenRequest
	for _, r := range b.requests() {
		if r.method == "tools/call" {
			calls = append(calls, r)
		}
	}
	want := []struct {
		name string
		args map[string]any
	}{
		{"native_browser_open", map[string]any{"roomId": testRoomID, "profile": testProfile}},
		{"native_browser_list", map[string]any{"roomId": testRoomID}},
		{"native_browser_show", map[string]any{"roomId": testRoomID, "tabId": testTabID}},
		{"native_browser_close", map[string]any{"roomId": testRoomID, "tabId": testTabID}},
		{"native_browser_state", map[string]any{"roomId": testRoomID, "tabId": testTabID}},
		{"native_browser_navigate", map[string]any{"roomId": testRoomID, "tabId": testTabID, "url": testPageURL + "next", "wait": true}},
		{"native_browser_history", map[string]any{"roomId": testRoomID, "tabId": testTabID, "delta": float64(-1)}},
		{"native_browser_reload", map[string]any{"roomId": testRoomID, "tabId": testTabID, "hard": true, "wait": true}},
		{"native_browser_reload", map[string]any{"roomId": testRoomID, "tabId": testTabID, "hard": false, "wait": false}},
		{"native_browser_stop", map[string]any{"roomId": testRoomID, "tabId": testTabID}},
		{"native_browser_mouse", map[string]any{"roomId": testRoomID, "tabId": testTabID, "type": "press", "x": float64(10), "y": float64(20), "button": "left", "clickCount": float64(1)}},
		{"native_browser_wheel", map[string]any{"roomId": testRoomID, "tabId": testTabID, "x": float64(1), "y": float64(2), "deltaX": float64(0), "deltaY": float64(-120)}},
		{"native_browser_key_event", map[string]any{"roomId": testRoomID, "tabId": testTabID, "type": "keyDown", "key": "a", "code": "KeyA", "text": "", "windowsVirtualKeyCode": float64(65), "modifiers": float64(0)}},
		{"native_browser_insert_text", map[string]any{"roomId": testRoomID, "tabId": testTabID, "text": "hi"}},
		{"native_browser_device", map[string]any{"roomId": testRoomID, "tabId": testTabID, "width": float64(390), "height": float64(844), "dpr": float64(3), "mobile": true, "touch": true, "userAgent": "ua", "responsive": false, "zoom": float64(100)}},
		{"native_browser_evaluate", map[string]any{"roomId": testRoomID, "tabId": testTabID, "expression": "1+1", "awaitPromise": true, "live": false}},
		{"native_browser_evaluate", map[string]any{"roomId": testRoomID, "tabId": testTabID, "expression": "2+2", "awaitPromise": true, "live": true}},
		{"native_browser_screenshot", map[string]any{"roomId": testRoomID, "tabId": testTabID, "format": "png"}},
		{"native_browser_screenshot", map[string]any{"roomId": testRoomID, "tabId": testTabID, "format": "jpeg"}},
	}
	if len(calls) != len(want) {
		t.Fatalf("tools/call count = %d, want %d", len(calls), len(want))
	}
	for i, w := range want {
		name, argsRaw := toolCall(calls[i])
		var args map[string]any
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			t.Fatalf("call %d arguments not an object: %s", i, argsRaw)
		}
		if name != w.name || !maps.Equal(args, w.args) {
			t.Errorf("call %d = %s %v, want %s %v", i, name, args, w.name, w.args)
		}
		if got := calls[i].header.Get("Mcp-Protocol-Version"); got != "2025-06-18" {
			t.Errorf("call %d MCP-Protocol-Version = %q", i, got)
		}
	}
}

func TestHistoryDelta(t *testing.T) {
	b := bridgeTools(t, cannedTools())
	c := mustConnect(t, b)
	for _, delta := range []int{0, 2, -2} {
		if _, err := c.History(context.Background(), testRoomID, testTabID, delta); err == nil {
			t.Fatalf("History delta %d: no error", delta)
		}
	}
	for _, r := range b.requests() {
		if r.method == "tools/call" {
			t.Fatalf("bad delta reached the bridge: %s", r.params)
		}
	}
}

func TestToolErrors(t *testing.T) {
	secret := "super-secret-server-detail"
	tests := []struct {
		name   string
		result any
		want   error
		// jsDetail, when set, expects a *dservice.JSException carrying
		// this detail instead of a sentinel.
		jsDetail string
	}{
		{"tab not found", toolResultErr("tab_not_found: No native browser tab with that ID in this room"), dservice.ErrTabNotFound, ""},
		{"tab not found with secret", toolResultErr("tab_not_found: " + secret), dservice.ErrTabNotFound, ""},
		{"tab busy", toolResultErr("tab_busy: another operation is running"), dservice.ErrTabBusy, ""},
		{"tab hidden", toolResultErr("tab_hidden: The native tab is not shown in the Browser panel"), dservice.ErrTabHidden, ""},
		{"tab limit", toolResultErr("tab_limit: desktop tab limit reached"), dservice.ErrTabLimit, ""},
		{"page timeout", toolResultErr("page_timeout: evaluate exceeded 15 s"), dservice.ErrPageTimeout, ""},
		{"navigation failed", toolResultErr("navigation_failed: net::ERR_NAME_NOT_RESOLVED"), dservice.ErrNavigationFailed, ""},
		{"no history entry", toolResultErr("no_history_entry: nothing to go back to"), dservice.ErrNoHistoryEntry, ""},
		{"js exception", toolResultErr("js_exception: TypeError: x is not a function"), nil, "TypeError: x is not a function"},
		{"invalid arguments", toolResultErr("invalid_arguments: " + secret), dservice.ErrOperation, ""},
		{"other tool error", toolResultErr("capture_too_large: shot is 5 MiB"), dservice.ErrOperation, ""},
		{"empty tool error", toolResultErr(""), dservice.ErrOperation, ""},
		{"no content", map[string]any{"isError": true}, dservice.ErrOperation, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_open"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			_, err := c.Open(context.Background(), testRoomID, testProfile)
			if tc.jsDetail != "" {
				var jse *dservice.JSException
				if !errors.As(err, &jse) || jse.Detail != tc.jsDetail {
					t.Fatalf("Open = %v, want JSException %q", err, tc.jsDetail)
				}
			} else {
				if !errors.Is(err, tc.want) {
					t.Fatalf("Open = %v, want %v", err, tc.want)
				}
				if err.Error() != tc.want.Error() {
					t.Fatalf("error text = %q, want fixed %q", err.Error(), tc.want.Error())
				}
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("server error text leaked: %v", err)
			}
		})
	}
}

func TestToolJSONRPCError(t *testing.T) {
	secret := "super-secret-server-detail"
	b := newBridge(t, func(req seenRequest) (int, string, string) {
		if req.method == "tools/call" {
			return errorReply(req.id, -32602, "Unknown tool "+secret)
		}
		return dispatch(cannedTools())(req)
	})
	c := mustConnect(t, b)

	_, err := c.Open(context.Background(), testRoomID, testProfile)
	if !errors.Is(err, dservice.ErrOperation) {
		t.Fatalf("Open = %v, want ErrOperation", err)
	}
	if err.Error() != dservice.ErrOperation.Error() || strings.Contains(err.Error(), secret) {
		t.Fatalf("server error text leaked: %v", err)
	}
}

// scResult builds a tools/call result whose structuredContent is present
// (or absent) as asked.
func scResult(sc any, present bool) map[string]any {
	r := map[string]any{"content": []any{map[string]any{"type": "text", "text": "{}"}}}
	if present {
		r["structuredContent"] = sc
	}
	return r
}

func TestOpenStructuredContent(t *testing.T) {
	tab := func(tabID string) map[string]any {
		return map[string]any{"tabId": tabID, "page": cannedPage()}
	}
	tests := []struct {
		name    string
		result  map[string]any
		wantErr bool
	}{
		{"valid", scResult(cannedTab(), true), false},
		{"max length tab id", scResult(tab(strings.Repeat("a", 128)), true), false},
		{"structuredContent absent", scResult(nil, false), true},
		{"structuredContent null", scResult(nil, true), true},
		{"not an object", scResult("hello", true), true},
		{"missing tabId", scResult(map[string]any{"page": cannedPage()}, true), true},
		{"empty tabId", scResult(tab(""), true), true},
		{"bad tabId chars", scResult(tab("bad id!"), true), true},
		{"tabId dot rejected", scResult(tab("tab.1"), true), true},
		{"long tabId", scResult(tab(strings.Repeat("a", 129)), true), true},
		{"tabId wrong type", scResult(map[string]any{"tabId": 42, "page": cannedPage()}, true), true},
		{"missing page", scResult(map[string]any{"tabId": testTabID}, true), true},
		{"page missing width", scResult(map[string]any{"tabId": testTabID, "page": map[string]any{
			"url": testPageURL, "title": testTitle, "height": 800, "loading": false,
		}}, true), true},
		{"page missing loading", scResult(map[string]any{"tabId": testTabID, "page": map[string]any{
			"url": testPageURL, "title": testTitle, "width": 1280, "height": 800,
		}}, true), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_open"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			_, err := c.Open(context.Background(), testRoomID, testProfile)
			if tc.wantErr {
				if !errors.Is(err, dservice.ErrInvalidResponse) {
					t.Fatalf("Open = %v, want ErrInvalidResponse", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Open = %v", err)
			}
		})
	}
}

// The history flags and a load error come through; a shell that sends
// neither reads as no history and no failure.
func TestPageHistoryAndLoadError(t *testing.T) {
	page := cannedPage()
	page["canGoBack"], page["error"] = true, map[string]any{"url": "https://down.test/", "code": "net::ERR_TIMED_OUT"}
	tools := cannedTools()
	tools["native_browser_state"] = func(json.RawMessage) any { return scResult(map[string]any{"page": page}, true) }
	st, err := mustConnect(t, bridgeTools(t, tools)).State(context.Background(), testRoomID, testTabID)
	if err != nil || !st.Page.CanGoBack || st.Page.CanGoForward || st.Page.Error == nil ||
		*st.Page.Error != (dservice.BrowserLoadError{URL: "https://down.test/", Code: "ERR_TIMED_OUT"}) {
		t.Fatalf("State = %+v error %+v, %v", st.Page, st.Page.Error, err)
	}
	st, err = mustConnect(t, bridgeTools(t, cannedTools())).State(context.Background(), testRoomID, testTabID)
	if err != nil || st.Page.CanGoBack || st.Page.Error != nil {
		t.Fatalf("State without the fields = %+v, %v", st.Page, err)
	}
}

// The list names each tab's icon and the icon tool carries its bytes; bytes
// that are no image are no icon.
func TestTabIcon(t *testing.T) {
	tab := cannedTab()
	tab["icon"] = "0123456789abcdef"
	data := "PHN2Zy8+" // <svg/>
	tools := cannedTools()
	tools["native_browser_list"] = func(json.RawMessage) any { return scResult(map[string]any{"tabs": []any{tab}}, true) }
	tools["native_browser_icon"] = func(json.RawMessage) any { return scResult(map[string]any{"data": data}, true) }
	c := mustConnect(t, bridgeTools(t, tools))
	tabs, err := c.List(context.Background(), testRoomID)
	if err != nil || len(tabs) != 1 || tabs[0].Icon != "0123456789abcdef" {
		t.Fatalf("List = %+v, %v", tabs, err)
	}
	icon, ok, err := c.Icon(context.Background(), testRoomID, testTabID)
	if err != nil || !ok || icon.MediaType != "image/svg+xml" || string(icon.Data) != "<svg/>" {
		t.Fatalf("Icon = %+v %v %v", icon, ok, err)
	}
	for _, data = range []string{"", "bm90IGFuIGltYWdl"} {
		if _, ok, err := c.Icon(context.Background(), testRoomID, testTabID); ok || err != nil {
			t.Errorf("icon data %q = %v, %v; want none", data, ok, err)
		}
	}
}

func TestPageResult(t *testing.T) {
	tests := []struct {
		name    string
		result  map[string]any
		wantErr bool
	}{
		{"valid", scResult(map[string]any{"page": cannedPage()}, true), false},
		{"page absent", scResult(map[string]any{}, true), true},
		{"page null", scResult(map[string]any{"page": nil}, true), true},
		{"structuredContent absent", scResult(nil, false), true},
		{"url missing", scResult(map[string]any{"page": map[string]any{
			"title": testTitle, "width": 1280, "height": 800, "loading": false,
		}}, true), true},
		{"width wrong type", scResult(map[string]any{"page": map[string]any{
			"url": testPageURL, "title": testTitle, "width": "wide", "height": 800, "loading": false,
		}}, true), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_state"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			_, err := c.State(context.Background(), testRoomID, testTabID)
			if tc.wantErr {
				if !errors.Is(err, dservice.ErrInvalidResponse) {
					t.Fatalf("State = %v, want ErrInvalidResponse", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("State = %v", err)
			}
		})
	}
}

func TestListStructuredContent(t *testing.T) {
	tests := []struct {
		name    string
		result  map[string]any
		wantLen int
		wantErr bool
	}{
		{"empty list", scResult(map[string]any{"tabs": []any{}}, true), 0, false},
		{"one tab", scResult(map[string]any{"tabs": []any{cannedTab()}}, true), 1, false},
		{"opener id", scResult(map[string]any{"tabs": []any{map[string]any{
			"tabId": testTabID, "page": cannedPage(), "openerId": "parent-1",
		}}}, true), 1, false},
		{"malformed opener id", scResult(map[string]any{"tabs": []any{map[string]any{
			"tabId": testTabID, "page": cannedPage(), "openerId": "bad id!",
		}}}, true), 0, true},
		{"tabs absent", scResult(map[string]any{}, true), 0, true},
		{"tabs null", scResult(map[string]any{"tabs": nil}, true), 0, true},
		{"structuredContent absent", scResult(nil, false), 0, true},
		{"tabs wrong type", scResult(map[string]any{"tabs": "nope"}, true), 0, true},
		{"null element", scResult(map[string]any{"tabs": []any{nil}}, true), 0, true},
		{"bad tab id", scResult(map[string]any{"tabs": []any{map[string]any{
			"tabId": "bad id!", "page": cannedPage(),
		}}}, true), 0, true},
		{"page missing", scResult(map[string]any{"tabs": []any{map[string]any{
			"tabId": testTabID,
		}}}, true), 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_list"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			tabs, err := c.List(context.Background(), testRoomID)
			if tc.wantErr {
				if !errors.Is(err, dservice.ErrInvalidResponse) {
					t.Fatalf("List = %v, want ErrInvalidResponse", err)
				}
				return
			}
			if err != nil || len(tabs) != tc.wantLen {
				t.Fatalf("List = %+v, %v; want %d tabs", tabs, err, tc.wantLen)
			}
			if tc.name == "opener id" && tabs[0].OpenerID != "parent-1" {
				t.Fatalf("OpenerID = %q, want parent-1", tabs[0].OpenerID)
			}
		})
	}
}

// A blank tab's pendingUrl reaches the page: Address() names it while
// url stays about:blank.
func TestListPendingURL(t *testing.T) {
	page := cannedPage()
	page["url"] = "about:blank"
	page["pendingUrl"] = "https://pending.test/"
	tools := cannedTools()
	tools["native_browser_list"] = func(json.RawMessage) any {
		return scResult(map[string]any{"tabs": []any{map[string]any{
			"tabId": testTabID, "page": page,
		}}}, true)
	}
	b := bridgeTools(t, tools)
	c := mustConnect(t, b)

	tabs, err := c.List(context.Background(), testRoomID)
	if err != nil || len(tabs) != 1 {
		t.Fatalf("List = %+v, %v", tabs, err)
	}
	if tabs[0].Page.PendingURL != "https://pending.test/" || tabs[0].Page.Address() != "https://pending.test/" {
		t.Fatalf("pending page = %+v", tabs[0].Page)
	}
}

// A redirected page's requestedUrl reaches the page: Holds answers for
// the address the page was asked for, before the redirect.
func TestListRequestedURL(t *testing.T) {
	page := cannedPage()
	page["url"] = "https://a.test/new"
	page["requestedUrl"] = "https://a.test/old"
	tools := cannedTools()
	tools["native_browser_list"] = func(json.RawMessage) any {
		return scResult(map[string]any{"tabs": []any{map[string]any{
			"tabId": testTabID, "page": page,
		}}}, true)
	}
	b := bridgeTools(t, tools)
	c := mustConnect(t, b)

	tabs, err := c.List(context.Background(), testRoomID)
	if err != nil || len(tabs) != 1 {
		t.Fatalf("List = %+v, %v", tabs, err)
	}
	if tabs[0].Page.RequestedURL != "https://a.test/old" {
		t.Fatalf("requested page = %+v", tabs[0].Page)
	}
	if !tabs[0].Page.Holds("https://a.test/old") || !tabs[0].Page.Holds("https://a.test/new") {
		t.Fatalf("redirected page holds neither address: %+v", tabs[0].Page)
	}
}

func TestCloseResult(t *testing.T) {
	for _, tc := range []struct {
		name    string
		result  map[string]any
		wantErr bool
	}{
		{"closed true", scResult(map[string]any{"closed": true}, true), false},
		{"closed false", scResult(map[string]any{"closed": false}, true), true},
		{"closed missing", scResult(map[string]any{}, true), true},
		{"structuredContent absent", scResult(nil, false), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_close"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			err := c.Close(context.Background(), testRoomID, testTabID)
			if tc.wantErr {
				if !errors.Is(err, dservice.ErrInvalidResponse) {
					t.Fatalf("Close = %v, want ErrInvalidResponse", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Close = %v", err)
			}
		})
	}
}

func TestEvaluateResult(t *testing.T) {
	tests := []struct {
		name    string
		result  map[string]any
		want    string
		wantErr bool
	}{
		{"number", scResult(map[string]any{"value": 2}, true), "2", false},
		{"string", scResult(map[string]any{"value": "hi"}, true), `"hi"`, false},
		{"object", scResult(map[string]any{"value": map[string]any{"a": 1}}, true), `{"a":1}`, false},
		{"missing value", scResult(map[string]any{}, true), "null", false},
		{"structuredContent absent", scResult(nil, false), "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_evaluate"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			v, err := c.Evaluate(context.Background(), testRoomID, testTabID, "x", true, false)
			if tc.wantErr {
				if !errors.Is(err, dservice.ErrInvalidResponse) {
					t.Fatalf("Evaluate = %v, want ErrInvalidResponse", err)
				}
				return
			}
			if err != nil || string(v) != tc.want {
				t.Fatalf("Evaluate = %s, %v; want %s", v, err, tc.want)
			}
		})
	}
}

func TestScreenshotContent(t *testing.T) {
	pngB64 := func(png []byte) string { return base64.StdEncoding.EncodeToString(png) }
	jpegB64 := func(jpg []byte) string { return base64.StdEncoding.EncodeToString(jpg) }
	oversize := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, maxImageBytes+1-8)...)

	tests := []struct {
		name    string
		format  string
		result  map[string]any
		want    []byte
		wantErr bool
	}{
		{"png", "png", imageResult("image/png", testPNG), testPNG, false},
		{"jpeg", "jpeg", imageResult("image/jpeg", testJPEG), testJPEG, false},
		{"jpeg asked png mime", "jpeg", imageResult("image/png", testJPEG), nil, true},
		{"png asked jpeg mime", "png", imageResult("image/jpeg", testPNG), nil, true},
		{"missing mime", "png", map[string]any{"content": []any{map[string]any{
			"type": "image", "data": pngB64(testPNG),
		}}}, nil, true},
		{"bad base64", "png", map[string]any{"content": []any{map[string]any{
			"type": "image", "mimeType": "image/png", "data": "!!!not-base64!!!",
		}}}, nil, true},
		{"bad png signature", "png", map[string]any{"content": []any{map[string]any{
			"type": "image", "mimeType": "image/png", "data": pngB64([]byte("not a png file")),
		}}}, nil, true},
		{"bad jpeg signature", "jpeg", map[string]any{"content": []any{map[string]any{
			"type": "image", "mimeType": "image/jpeg", "data": jpegB64(testPNG),
		}}}, nil, true},
		{"oversize png", "png", map[string]any{"content": []any{map[string]any{
			"type": "image", "mimeType": "image/png", "data": pngB64(oversize),
		}}}, nil, true},
		{"no image content", "png", map[string]any{"content": []any{map[string]any{
			"type": "text", "text": "{}",
		}}}, nil, true},
		{"empty content", "png", map[string]any{"content": []any{}}, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_screenshot"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			png, _, err := c.Screenshot(context.Background(), testRoomID, testTabID, tc.format)
			if tc.wantErr {
				if !errors.Is(err, dservice.ErrInvalidResponse) {
					t.Fatalf("Screenshot = %v, want ErrInvalidResponse", err)
				}
				return
			}
			if err != nil || !bytes.Equal(png, tc.want) {
				t.Fatalf("Screenshot = %d bytes, %v", len(png), err)
			}
		})
	}
}

func TestScreenshotBadFormat(t *testing.T) {
	b := bridgeTools(t, cannedTools())
	c := mustConnect(t, b)
	if _, _, err := c.Screenshot(context.Background(), testRoomID, testTabID, "gif"); !errors.Is(err, dservice.ErrInvalidConfig) {
		t.Fatalf("Screenshot gif = %v, want ErrInvalidConfig", err)
	}
	for _, r := range b.requests() {
		if r.method == "tools/call" {
			t.Fatal("bad format reached the bridge")
		}
	}
}

var testJPEG = append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte("fake-jpeg-body")...)

func testPage() dservice.BrowserPage {
	return dservice.BrowserPage{URL: testPageURL, Title: testTitle, Width: 1280, Height: 800}
}

func cannedPage() map[string]any {
	return map[string]any{"url": testPageURL, "title": testTitle, "width": 1280, "height": 800, "loading": false}
}

func cannedTab() map[string]any {
	return map[string]any{"tabId": testTabID, "page": cannedPage()}
}

func TestProfileTools(t *testing.T) {
	b := bridgeTools(t, cannedTools())
	c := mustConnect(t, b)
	ctx := context.Background()

	applied, err := c.ProfileApply(ctx, testRoomID, testTabID, "http://proxy:8080", []string{"/ext/a", "/ext/b"})
	if err != nil {
		t.Fatalf("ProfileApply = %v", err)
	}
	if !reflect.DeepEqual(applied.Applied, []string{"proxy", "/ext/a"}) ||
		!reflect.DeepEqual(applied.NotApplied, []string{"/ext/b"}) {
		t.Fatalf("ProfileApply = %+v", applied)
	}
	page, err := c.Identity(ctx, testRoomID, testTabID, dservice.NativeIdentity{
		UserAgent: "ua", Locale: "id-ID", Timezone: "Asia/Jakarta",
	})
	if err != nil || page != testPage() {
		t.Fatalf("Identity = %+v, %v", page, err)
	}
	if err := c.ProfileClear(ctx, testProfile); err != nil {
		t.Fatalf("ProfileClear = %v", err)
	}

	var calls []seenRequest
	for _, r := range b.requests() {
		if r.method == "tools/call" {
			calls = append(calls, r)
		}
	}
	want := []struct {
		name string
		args map[string]any
	}{
		{"native_browser_profile_apply", map[string]any{
			"roomId": testRoomID, "tabId": testTabID, "proxy": "http://proxy:8080",
			"extensions": []any{"/ext/a", "/ext/b"},
		}},
		{"native_browser_identity", map[string]any{
			"roomId": testRoomID, "tabId": testTabID,
			"userAgent": "ua", "locale": "id-ID", "timezone": "Asia/Jakarta",
		}},
		{"native_browser_profile_clear", map[string]any{"profile": testProfile}},
	}
	if len(calls) != len(want) {
		t.Fatalf("tools/call count = %d, want %d", len(calls), len(want))
	}
	for i, w := range want {
		name, argsRaw := toolCall(calls[i])
		var args map[string]any
		if err := json.Unmarshal(argsRaw, &args); err != nil {
			t.Fatalf("call %d arguments not an object: %s", i, argsRaw)
		}
		if name != w.name || !reflect.DeepEqual(args, w.args) {
			t.Errorf("call %d = %s %v, want %s %v", i, name, args, w.name, w.args)
		}
	}
}

func cannedTools() map[string]func(json.RawMessage) any {
	page := func(json.RawMessage) any { return toolResultOK(map[string]any{"page": cannedPage()}) }
	return map[string]func(json.RawMessage) any{
		"native_browser_open":        func(json.RawMessage) any { return toolResultOK(cannedTab()) },
		"native_browser_list":        func(json.RawMessage) any { return toolResultOK(map[string]any{"tabs": []any{cannedTab()}}) },
		"native_browser_show":        page,
		"native_browser_close":       func(json.RawMessage) any { return toolResultOK(map[string]any{"closed": true}) },
		"native_browser_state":       page,
		"native_browser_navigate":    page,
		"native_browser_history":     page,
		"native_browser_reload":      page,
		"native_browser_stop":        page,
		"native_browser_mouse":       page,
		"native_browser_wheel":       page,
		"native_browser_key_event":   page,
		"native_browser_insert_text": page,
		"native_browser_device":      page,
		"native_browser_evaluate":    func(json.RawMessage) any { return toolResultOK(map[string]any{"value": 2}) },
		"native_browser_net_drain": func(json.RawMessage) any {
			return toolResultOK(map[string]any{
				"events": []any{map[string]any{
					"seq": 3, "kind": "response", "requestId": "r1",
					"url": "https://example.com/a", "status": 200, "time": 1.5,
				}},
				"last": 3, "dropped": 0,
			})
		},
		"native_browser_nav_drain": func(json.RawMessage) any {
			return toolResultOK(map[string]any{
				"events": []any{map[string]any{
					"seq": 4, "kind": "navigate", "url": "https://example.com/b",
					"title": "B", "time": 1700000000000,
				}},
				"last": 4, "dropped": 0,
			})
		},
		"native_browser_profile_apply": func(json.RawMessage) any {
			return toolResultOK(map[string]any{
				"applied":    []any{"proxy", "/ext/a"},
				"notApplied": []any{"/ext/b"},
			})
		},
		"native_browser_identity": page,
		"native_browser_profile_clear": func(json.RawMessage) any {
			return toolResultOK(map[string]any{"cleared": true})
		},
		"native_desktop_notify": func(json.RawMessage) any {
			return toolResultOK(map[string]any{"shown": true})
		},
		"native_browser_trust_certificate": func(json.RawMessage) any {
			return toolResultOK(map[string]any{"trusted": true})
		},
		"native_browser_auth_answer": func(json.RawMessage) any {
			return toolResultOK(map[string]any{"answered": true})
		},
		"native_browser_screenshot": func(args json.RawMessage) any {
			var a struct {
				Format string `json:"format"`
			}
			_ = json.Unmarshal(args, &a)
			if a.Format == "jpeg" {
				return imageResult("image/jpeg", testJPEG)
			}
			return imageResult("image/png", testPNG)
		},
	}
}

// toolResultOK mirrors the bridge: a JSON text block plus structuredContent.
func toolResultOK(data any) map[string]any {
	text, _ := json.Marshal(data)
	return map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": string(text)}},
		"structuredContent": data,
	}
}

func toolResultErr(text string) map[string]any {
	return map[string]any{
		"isError": true,
		"content": []any{map[string]any{"type": "text", "text": text}},
	}
}

func imageResult(mime string, data []byte) map[string]any {
	return map[string]any{
		"content": []any{map[string]any{
			"type": "image", "mimeType": mime,
			"data": base64.StdEncoding.EncodeToString(data),
		}},
	}
}

func TestNetDrainResult(t *testing.T) {
	tools := cannedTools()
	var sent map[string]any
	tools["native_browser_net_drain"] = func(args json.RawMessage) any {
		_ = json.Unmarshal(args, &sent)
		return toolResultOK(map[string]any{
			"events":  []any{},
			"last":    7,
			"dropped": 2,
		})
	}
	b := bridgeTools(t, tools)
	c := mustConnect(t, b)

	events, last, dropped, err := c.NetDrain(context.Background(), testRoomID, testTabID, 7, 100)
	if err != nil {
		t.Fatalf("NetDrain = %v", err)
	}
	if last != 7 || dropped != 2 || len(events) != 0 {
		t.Fatalf("NetDrain = %d events last=%d dropped=%d", len(events), last, dropped)
	}
	if sent["roomId"] != testRoomID || sent["tabId"] != testTabID ||
		sent["after"] != float64(7) || sent["limit"] != float64(100) {
		t.Fatalf("args = %v", sent)
	}
}

func TestNavDrainResult(t *testing.T) {
	tools := cannedTools()
	var sent map[string]any
	tools["native_browser_nav_drain"] = func(args json.RawMessage) any {
		_ = json.Unmarshal(args, &sent)
		return toolResultOK(map[string]any{
			"events": []any{map[string]any{
				"seq": 9, "kind": "navigate", "url": "https://example.com/c",
				"time": 1700000000000,
			}},
			"last": 9, "dropped": 1,
		})
	}
	b := bridgeTools(t, tools)
	c := mustConnect(t, b)

	drain, err := c.NavDrain(context.Background(), testRoomID, testTabID, 4, 50)
	if err != nil {
		t.Fatalf("NavDrain = %v", err)
	}
	if drain.Last != 9 || drain.Dropped != 1 || len(drain.Events) != 1 {
		t.Fatalf("NavDrain = %+v", drain)
	}
	ev := drain.Events[0]
	if ev.Seq != 9 || ev.Kind != "navigate" || ev.URL != "https://example.com/c" || ev.Time != 1700000000000 {
		t.Fatalf("NavDrain event = %+v", ev)
	}
	if sent["roomId"] != testRoomID || sent["tabId"] != testTabID ||
		sent["after"] != float64(4) || sent["limit"] != float64(50) {
		t.Fatalf("args = %v", sent)
	}
}

// TestSecurityStateParsing proves the page siblings the bridge sends —
// certificate and authPrompt — land on the state read, and absent keys
// stay nil.
func TestSecurityStateParsing(t *testing.T) {
	page := cannedPage()
	full := map[string]any{
		"page":        page,
		"certificate": map[string]any{"host": "bad.test", "code": "net::ERR_CERT_AUTHORITY_INVALID"},
		"authPrompt":  map[string]any{"id": "p1", "origin": "https://login.test", "realm": "Members"},
	}
	tools := cannedTools()
	tools["native_browser_state"] = func(json.RawMessage) any { return toolResultOK(full) }
	b := bridgeTools(t, tools)
	c := mustConnect(t, b)

	state, err := c.State(context.Background(), testRoomID, testTabID)
	if err != nil {
		t.Fatalf("State = %v", err)
	}
	if state.Page != testPage() {
		t.Fatalf("State.Page = %+v", state.Page)
	}
	wantCert := &dservice.BrowserCertificate{Host: "bad.test", Code: "net::ERR_CERT_AUTHORITY_INVALID"}
	wantPrompt := &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://login.test", Realm: "Members"}
	if !reflect.DeepEqual(state.Certificate, wantCert) {
		t.Fatalf("State.Certificate = %+v", state.Certificate)
	}
	if !reflect.DeepEqual(state.AuthPrompt, wantPrompt) {
		t.Fatalf("State.AuthPrompt = %+v", state.AuthPrompt)
	}

	tools["native_browser_state"] = func(json.RawMessage) any { return toolResultOK(map[string]any{"page": page}) }
	b = bridgeTools(t, tools)
	c = mustConnect(t, b)
	state, err = c.State(context.Background(), testRoomID, testTabID)
	if err != nil {
		t.Fatalf("State = %v", err)
	}
	if state.Certificate != nil || state.AuthPrompt != nil {
		t.Fatalf("absent siblings = %+v / %+v, want nil", state.Certificate, state.AuthPrompt)
	}
}

// TestSecurityToolErrors maps the new tool error prefixes to the port's
// sentinels, scoped to the tool that raises them.
func TestSecurityToolErrors(t *testing.T) {
	ctx := context.Background()

	tools := cannedTools()
	tools["native_browser_trust_certificate"] = func(json.RawMessage) any {
		return toolResultErr("invalid_arguments: no untrusted certificate for that host is pending on this tab")
	}
	c := mustConnect(t, bridgeTools(t, tools))
	if err := c.TrustCertificate(ctx, testRoomID, testTabID, "bad.test"); !errors.Is(err, dservice.ErrNoPendingCertificate) {
		t.Fatalf("TrustCertificate = %v, want ErrNoPendingCertificate", err)
	}

	// The same prefix on another tool stays the generic operation error.
	tools = cannedTools()
	tools["native_browser_navigate"] = func(json.RawMessage) any {
		return toolResultErr("invalid_arguments: url is required")
	}
	c = mustConnect(t, bridgeTools(t, tools))
	if _, err := c.Navigate(ctx, testRoomID, testTabID, dservice.BrowserLoad{URL: "https://x.test/", Wait: true}); !errors.Is(err, dservice.ErrOperation) {
		t.Fatalf("Navigate invalid_arguments = %v, want ErrOperation", err)
	}

	tools = cannedTools()
	tools["native_browser_auth_answer"] = func(json.RawMessage) any {
		return toolResultErr("no_auth_prompt: The sign-in prompt is no longer open")
	}
	c = mustConnect(t, bridgeTools(t, tools))
	if err := c.AnswerAuth(ctx, testRoomID, testTabID, "p1", false, "u", "p"); !errors.Is(err, dservice.ErrNoAuthPrompt) {
		t.Fatalf("AnswerAuth = %v, want ErrNoAuthPrompt", err)
	}

	tools = cannedTools()
	tools["native_browser_navigate"] = func(json.RawMessage) any {
		return toolResultErr("certificate_untrusted: bad.test presented a certificate that is not trusted (net::ERR_CERT_AUTHORITY_INVALID)")
	}
	c = mustConnect(t, bridgeTools(t, tools))
	if _, err := c.Navigate(ctx, testRoomID, testTabID, dservice.BrowserLoad{URL: "https://bad.test/", Wait: true}); !errors.Is(err, dservice.ErrCertificateUntrusted) {
		t.Fatalf("Navigate certificate_untrusted = %v, want ErrCertificateUntrusted", err)
	}
}

// TestSecurityToolArgs proves the two calls carry the bridge's argument
// names — and that a cancel sends no credentials at all.
func TestSecurityToolArgs(t *testing.T) {
	ctx := context.Background()
	var sent []map[string]any
	tools := cannedTools()
	for _, name := range []string{"native_browser_trust_certificate", "native_browser_auth_answer"} {
		tools[name] = func(args json.RawMessage) any {
			var m map[string]any
			_ = json.Unmarshal(args, &m)
			sent = append(sent, m)
			if name == "native_browser_trust_certificate" {
				return toolResultOK(map[string]any{"trusted": true})
			}
			return toolResultOK(map[string]any{"answered": true})
		}
	}
	b := bridgeTools(t, tools)
	c := mustConnect(t, b)

	if err := c.TrustCertificate(ctx, testRoomID, testTabID, "bad.test"); err != nil {
		t.Fatalf("TrustCertificate = %v", err)
	}
	if err := c.AnswerAuth(ctx, testRoomID, testTabID, "p1", true, "", ""); err != nil {
		t.Fatalf("AnswerAuth cancel = %v", err)
	}
	if err := c.AnswerAuth(ctx, testRoomID, testTabID, "p2", false, "user", "s3cret"); err != nil {
		t.Fatalf("AnswerAuth = %v", err)
	}
	if len(sent) != 3 {
		t.Fatalf("calls = %d, want 3", len(sent))
	}
	trust := sent[0]
	if trust["roomId"] != testRoomID || trust["tabId"] != testTabID || trust["host"] != "bad.test" {
		t.Fatalf("trust args = %v", trust)
	}
	cancel := sent[1]
	if cancel["id"] != "p1" || cancel["cancel"] != true {
		t.Fatalf("cancel args = %v", cancel)
	}
	if _, ok := cancel["username"]; ok {
		t.Fatalf("cancel carried username: %v", cancel)
	}
	if _, ok := cancel["password"]; ok {
		t.Fatalf("cancel carried password: %v", cancel)
	}
	answer := sent[2]
	if answer["id"] != "p2" || answer["cancel"] != false ||
		answer["username"] != "user" || answer["password"] != "s3cret" {
		t.Fatalf("answer args = %v", answer)
	}
}

func TestNotify(t *testing.T) {
	ctx := context.Background()

	// shown:true → nil, and the bridge saw native_desktop_notify with the
	// title and body as sent.
	b := bridgeTools(t, cannedTools())
	c := mustConnect(t, b)
	if err := c.Notify(ctx, "T", "B"); err != nil {
		t.Fatalf("Notify = %v", err)
	}
	var name string
	var args map[string]any
	for _, r := range b.requests() {
		if r.method != "tools/call" {
			continue
		}
		n, raw := toolCall(r)
		if n == "native_desktop_notify" {
			name, _ = n, json.Unmarshal(raw, &args)
		}
	}
	if name != "native_desktop_notify" {
		t.Fatalf("tool = %q, want native_desktop_notify", name)
	}
	if args["title"] != "T" || args["body"] != "B" {
		t.Fatalf("args = %v", args)
	}

	// A 300-rune title is cut to exactly 256 runes on a rune boundary.
	b = bridgeTools(t, cannedTools())
	c = mustConnect(t, b)
	long := strings.Repeat("é", 300)
	if err := c.Notify(ctx, long, "B"); err != nil {
		t.Fatalf("Notify long = %v", err)
	}
	for _, r := range b.requests() {
		if r.method != "tools/call" {
			continue
		}
		n, raw := toolCall(r)
		if n != "native_desktop_notify" {
			continue
		}
		_ = json.Unmarshal(raw, &args)
		got, _ := args["title"].(string)
		if n := len([]rune(got)); n != 256 {
			t.Fatalf("title runes = %d, want 256", n)
		}
	}

	// An empty title becomes the app name — the tool requires minLength 1.
	b = bridgeTools(t, cannedTools())
	c = mustConnect(t, b)
	if err := c.Notify(ctx, "", "B"); err != nil {
		t.Fatalf("Notify empty = %v", err)
	}
	for _, r := range b.requests() {
		if r.method != "tools/call" {
			continue
		}
		n, raw := toolCall(r)
		if n != "native_desktop_notify" {
			continue
		}
		_ = json.Unmarshal(raw, &args)
		if args["title"] != "NusaShell" {
			t.Fatalf("empty title became %q, want NusaShell", args["title"])
		}
	}
}

func TestNotifyShownFalse(t *testing.T) {
	b := bridgeTools(t, map[string]func(json.RawMessage) any{
		"native_desktop_notify": func(json.RawMessage) any {
			return toolResultOK(map[string]any{"shown": false})
		},
	})
	c := mustConnect(t, b)
	if err := c.Notify(context.Background(), "T", "B"); !errors.Is(err, dservice.ErrInvalidResponse) {
		t.Fatalf("Notify shown:false = %v, want ErrInvalidResponse", err)
	}
}

// The fetch bridge passes headers whole: a pause's response header list
// keeps every {name, value} entry in order, and an answer's
// responseHeaders serializes as that same list — an empty non-nil one
// still goes out as [].
func TestFetchPauseHeadersAndAnswer(t *testing.T) {
	tools := cannedTools()
	longCookie := strings.Repeat("c", 3000)
	bigCookie := strings.Repeat("k", 5000)
	tools["native_browser_fetch_wait"] = func(json.RawMessage) any {
		return toolResultOK(map[string]any{"request": map[string]any{
			"requestId": "f1-abc", "stage": "response",
			"url": "https://example.com/", "method": "GET",
			"resourceType":   "XHR",
			"headers":        map[string]any{"Cookie": bigCookie},
			"responseStatus": 200,
			"responseHeaders": []any{
				map[string]any{"name": "Set-Cookie", "value": "a=1"},
				map[string]any{"name": "Set-Cookie", "value": longCookie},
			},
		}})
	}
	var answerArgs []json.RawMessage
	tools["native_browser_fetch_answer"] = func(args json.RawMessage) any {
		answerArgs = append(answerArgs, append(json.RawMessage(nil), args...))
		return toolResultOK(map[string]any{"answered": true})
	}
	b := bridgeTools(t, tools)
	c := mustConnect(t, b)
	ctx := context.Background()

	pause, err := c.FetchWait(ctx, testRoomID, testTabID, 0)
	if err != nil || pause == nil {
		t.Fatalf("FetchWait = %+v, %v", pause, err)
	}
	if pause.Headers["Cookie"] != bigCookie {
		t.Fatalf("request Cookie length = %d, want %d whole", len(pause.Headers["Cookie"]), len(bigCookie))
	}
	wantHeaders := []dservice.HeaderEntry{
		{Name: "Set-Cookie", Value: "a=1"},
		{Name: "Set-Cookie", Value: longCookie},
	}
	if !reflect.DeepEqual(pause.ResponseHeaders, wantHeaders) {
		t.Fatalf("response headers = %+v", pause.ResponseHeaders)
	}

	// A continueResponse answer serializes responseHeaders as the
	// {name, value} list, duplicates and all.
	answered, err := c.FetchAnswer(ctx, testRoomID, testTabID, "f1-abc", dservice.NativeFetchAnswer{
		Action: "continueResponse",
		ResponseHeaders: []dservice.HeaderEntry{
			{Name: "Set-Cookie", Value: "a=1"},
			{Name: "Set-Cookie", Value: longCookie},
			{Name: "X-Resp", Value: "yes"},
		},
	})
	if err != nil || !answered {
		t.Fatalf("FetchAnswer = %v, %v", answered, err)
	}
	var sent struct {
		ResponseHeaders []map[string]string `json:"responseHeaders"`
	}
	if err := json.Unmarshal(answerArgs[0], &sent); err != nil {
		t.Fatalf("answer args = %s: %v", answerArgs[0], err)
	}
	if len(sent.ResponseHeaders) != 3 ||
		sent.ResponseHeaders[1]["value"] != longCookie ||
		!reflect.DeepEqual(sent.ResponseHeaders[2], map[string]string{"name": "X-Resp", "value": "yes"}) {
		t.Fatalf("answer responseHeaders = %+v", sent.ResponseHeaders)
	}

	// An empty non-nil list is still sent, as [].
	if _, err := c.FetchAnswer(ctx, testRoomID, testTabID, "f1-abc", dservice.NativeFetchAnswer{
		Action:          "continueResponse",
		ResponseHeaders: []dservice.HeaderEntry{},
	}); err != nil {
		t.Fatalf("FetchAnswer empty = %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(answerArgs[1], &raw); err != nil {
		t.Fatalf("answer args = %s: %v", answerArgs[1], err)
	}
	if got, ok := raw["responseHeaders"]; !ok || string(got) != "[]" {
		t.Fatalf("empty responseHeaders = %s (present=%v)", got, ok)
	}
}
