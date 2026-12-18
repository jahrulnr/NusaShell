package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestOperations(t *testing.T) {
	b := bridgeTools(t, cannedTools())
	c := mustConnect(t, b)
	ctx := context.Background()

	wantTab := dservice.NativeBrowserTab{TabID: testTabID, URL: testPageURL, Title: testTitle}

	tab, err := c.Open(ctx, testRoomID, testPageURL)
	if err != nil || tab != wantTab {
		t.Fatalf("Open = %+v, %v", tab, err)
	}
	tabs, err := c.List(ctx, testRoomID)
	if err != nil || len(tabs) != 1 || tabs[0] != wantTab {
		t.Fatalf("List = %+v, %v", tabs, err)
	}
	tab, err = c.Navigate(ctx, testRoomID, testTabID, testPageURL+"next")
	if err != nil || tab != wantTab {
		t.Fatalf("Navigate = %+v, %v", tab, err)
	}
	tab, err = c.Show(ctx, testRoomID, testTabID)
	if err != nil || tab != wantTab {
		t.Fatalf("Show = %+v, %v", tab, err)
	}
	if err := c.Close(ctx, testRoomID, testTabID); err != nil {
		t.Fatalf("Close = %v", err)
	}
	snap, err := c.Snapshot(ctx, testRoomID, testTabID)
	if err != nil {
		t.Fatalf("Snapshot = %v", err)
	}
	if snap.NativeBrowserTab != wantTab || snap.Text != "heading \"Example\"" || snap.Truncated {
		t.Fatalf("Snapshot = %+v", snap)
	}
	png, err := c.Screenshot(ctx, testRoomID, testTabID)
	if err != nil || !bytes.Equal(png, testPNG) {
		t.Fatalf("Screenshot = %d bytes, %v; want %d", len(png), err, len(testPNG))
	}

	var calls []seenRequest
	for _, r := range b.requests() {
		if r.method == "tools/call" {
			calls = append(calls, r)
		}
	}
	want := []struct {
		name string
		args map[string]string
	}{
		{"native_browser_open", map[string]string{"roomId": testRoomID, "url": testPageURL}},
		{"native_browser_list", map[string]string{"roomId": testRoomID}},
		{"native_browser_navigate", map[string]string{"roomId": testRoomID, "tabId": testTabID, "url": testPageURL + "next"}},
		{"native_browser_show", map[string]string{"roomId": testRoomID, "tabId": testTabID}},
		{"native_browser_close", map[string]string{"roomId": testRoomID, "tabId": testTabID}},
		{"native_browser_snapshot", map[string]string{"roomId": testRoomID, "tabId": testTabID}},
		{"native_browser_screenshot", map[string]string{"roomId": testRoomID, "tabId": testTabID}},
	}
	if len(calls) != len(want) {
		t.Fatalf("tools/call count = %d, want %d", len(calls), len(want))
	}
	for i, w := range want {
		name, argsRaw := toolCall(calls[i])
		var args map[string]string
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

func TestToolErrors(t *testing.T) {
	secret := "super-secret-server-detail"
	tests := []struct {
		name   string
		result any
		want   error
	}{
		{"tab not found", toolResultErr("tab_not_found: No native browser tab with that ID in this room"), dservice.ErrTabNotFound},
		{"tab not found with secret", toolResultErr("tab_not_found: " + secret), dservice.ErrTabNotFound},
		{"other tool error", toolResultErr("invalid_arguments: " + secret), dservice.ErrOperation},
		{"empty tool error", toolResultErr(""), dservice.ErrOperation},
		{"no content", map[string]any{"isError": true}, dservice.ErrOperation},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_open"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			_, err := c.Open(context.Background(), testRoomID, testPageURL)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Open = %v, want %v", err, tc.want)
			}
			if err.Error() != tc.want.Error() {
				t.Fatalf("error text = %q, want fixed %q", err.Error(), tc.want.Error())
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

	_, err := c.Open(context.Background(), testRoomID, testPageURL)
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
		return map[string]any{"tabId": tabID, "url": testPageURL, "title": testTitle}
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
		{"missing tabId", scResult(map[string]any{"url": testPageURL, "title": testTitle}, true), true},
		{"empty tabId", scResult(tab(""), true), true},
		{"bad tabId chars", scResult(tab("bad id!"), true), true},
		{"tabId dot rejected", scResult(tab("tab.1"), true), true},
		{"long tabId", scResult(tab(strings.Repeat("a", 129)), true), true},
		{"tabId wrong type", scResult(map[string]any{"tabId": 42, "url": testPageURL, "title": testTitle}, true), true},
		{"missing url", scResult(map[string]any{"tabId": testTabID, "title": testTitle}, true), true},
		{"missing title", scResult(map[string]any{"tabId": testTabID, "url": testPageURL}, true), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_open"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			_, err := c.Open(context.Background(), testRoomID, testPageURL)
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

func TestListStructuredContent(t *testing.T) {
	tests := []struct {
		name    string
		result  map[string]any
		wantLen int
		wantErr bool
	}{
		{"empty list", scResult(map[string]any{"tabs": []any{}}, true), 0, false},
		{"one tab", scResult(map[string]any{"tabs": []any{cannedTab()}}, true), 1, false},
		{"tabs absent", scResult(map[string]any{}, true), 0, true},
		{"tabs null", scResult(map[string]any{"tabs": nil}, true), 0, true},
		{"structuredContent absent", scResult(nil, false), 0, true},
		{"tabs wrong type", scResult(map[string]any{"tabs": "nope"}, true), 0, true},
		{"null element", scResult(map[string]any{"tabs": []any{nil}}, true), 0, true},
		{"bad tab id", scResult(map[string]any{"tabs": []any{map[string]any{
			"tabId": "bad id!", "url": testPageURL, "title": testTitle,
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
		})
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

func TestSnapshotResult(t *testing.T) {
	valid := func() map[string]any {
		return map[string]any{
			"tabId": testTabID, "url": testPageURL, "title": testTitle,
			"text": "body text", "truncated": true,
		}
	}
	tests := []struct {
		name    string
		mutate  func(map[string]any)
		wantErr bool
	}{
		{"valid", func(map[string]any) {}, false},
		{"missing text", func(m map[string]any) { delete(m, "text") }, true},
		{"missing truncated", func(m map[string]any) { delete(m, "truncated") }, true},
		{"truncated wrong type", func(m map[string]any) { m["truncated"] = "yes" }, true},
		{"bad tabId", func(m map[string]any) { m["tabId"] = "bad id!" }, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data := valid()
			tc.mutate(data)
			tools := cannedTools()
			tools["native_browser_snapshot"] = func(json.RawMessage) any { return toolResultOK(data) }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			snap, err := c.Snapshot(context.Background(), testRoomID, testTabID)
			if tc.wantErr {
				if !errors.Is(err, dservice.ErrInvalidResponse) {
					t.Fatalf("Snapshot = %v, want ErrInvalidResponse", err)
				}
				return
			}
			if err != nil || snap.Text != "body text" || !snap.Truncated {
				t.Fatalf("Snapshot = %+v, %v", snap, err)
			}
		})
	}
}

func TestScreenshotContent(t *testing.T) {
	pngB64 := func(png []byte) string { return base64.StdEncoding.EncodeToString(png) }
	oversize := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, maxPNGBytes+1-8)...)

	tests := []struct {
		name    string
		result  map[string]any
		want    []byte
		wantErr bool
	}{
		{"valid png", imageResult(testPNG), testPNG, false},
		{"wrong mime", map[string]any{"content": []any{map[string]any{
			"type": "image", "mimeType": "image/jpeg", "data": pngB64(testPNG),
		}}}, nil, true},
		{"missing mime", map[string]any{"content": []any{map[string]any{
			"type": "image", "data": pngB64(testPNG),
		}}}, nil, true},
		{"bad base64", map[string]any{"content": []any{map[string]any{
			"type": "image", "mimeType": "image/png", "data": "!!!not-base64!!!",
		}}}, nil, true},
		{"bad signature", map[string]any{"content": []any{map[string]any{
			"type": "image", "mimeType": "image/png", "data": pngB64([]byte("not a png file")),
		}}}, nil, true},
		{"oversize png", map[string]any{"content": []any{map[string]any{
			"type": "image", "mimeType": "image/png", "data": pngB64(oversize),
		}}}, nil, true},
		{"no image content", map[string]any{"content": []any{map[string]any{
			"type": "text", "text": "{}",
		}}}, nil, true},
		{"empty content", map[string]any{"content": []any{}}, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tools := cannedTools()
			tools["native_browser_screenshot"] = func(json.RawMessage) any { return tc.result }
			b := bridgeTools(t, tools)
			c := mustConnect(t, b)

			png, err := c.Screenshot(context.Background(), testRoomID, testTabID)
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
