package native

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

const testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// seenRequest is one POST the fake bridge received.
type seenRequest struct {
	verb   string // HTTP method
	path   string // URL path
	method string // JSON-RPC method; "" when the body did not parse
	id     json.RawMessage
	params json.RawMessage
	header http.Header
	ctx    context.Context // the HTTP request's context, for blocking handlers
}

// bridge is an httptest MCP endpoint that records every request and answers
// through handler.
type bridge struct {
	srv     *httptest.Server
	mu      sync.Mutex
	seen    []seenRequest
	handler func(seenRequest) (status int, contentType, body string)
}

func newBridge(t *testing.T, handler func(seenRequest) (int, string, string)) *bridge {
	t.Helper()
	b := &bridge{handler: handler}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var msg struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &msg)
		req := seenRequest{
			verb: r.Method, path: r.URL.Path, method: msg.Method, id: msg.ID,
			params: msg.Params, header: r.Header.Clone(), ctx: r.Context(),
		}
		b.mu.Lock()
		b.seen = append(b.seen, req)
		b.mu.Unlock()
		status, contentType, body := b.handler(req)
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *bridge) endpoint() string { return b.srv.URL + "/mcp" }

func (b *bridge) requests() []seenRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]seenRequest(nil), b.seen...)
}

// dispatch is the happy-path handler: a valid initialize, a 202 for the
// initialized notification, and tools/call answered by tools.
func dispatch(tools map[string]func(json.RawMessage) any) func(seenRequest) (int, string, string) {
	return func(req seenRequest) (int, string, string) {
		switch req.method {
		case "initialize":
			return initReply(req.id)
		case "notifications/initialized":
			return http.StatusAccepted, "", ""
		case "tools/call":
			name, args := toolCall(req)
			fn := tools[name]
			if fn == nil {
				return errorReply(req.id, -32602, "Unknown tool")
			}
			return resultReply(req.id, fn(args))
		default:
			return errorReply(req.id, -32601, "method not found")
		}
	}
}

func bridgeTools(t *testing.T, tools map[string]func(json.RawMessage) any) *bridge {
	t.Helper()
	return newBridge(t, dispatch(tools))
}

func toolCall(req seenRequest) (name string, args json.RawMessage) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(req.params, &p)
	return p.Name, p.Arguments
}

const jsonType = "application/json"

func resultReply(id json.RawMessage, result any) (int, string, string) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	return http.StatusOK, jsonType, string(body)
}

func errorReply(id json.RawMessage, code int, message string) (int, string, string) {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
	return http.StatusOK, jsonType, string(body)
}

func initReply(id json.RawMessage) (int, string, string) {
	return resultReply(id, map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": serverName, "version": "test"},
	})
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

func imageResult(png []byte) map[string]any {
	return map[string]any{
		"content": []any{map[string]any{
			"type": "image", "mimeType": "image/png",
			"data": base64.StdEncoding.EncodeToString(png),
		}},
	}
}

const (
	testRoomID  = "room-1"
	testTabID   = "tab-1"
	testPageURL = "https://example.com/"
	testTitle   = "Example"
)

var testPNG = append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("fake-png-body")...)

func cannedTab() map[string]any {
	return map[string]any{"tabId": testTabID, "url": testPageURL, "title": testTitle}
}

func cannedTools() map[string]func(json.RawMessage) any {
	return map[string]func(json.RawMessage) any{
		"native_browser_open":     func(json.RawMessage) any { return toolResultOK(cannedTab()) },
		"native_browser_list":     func(json.RawMessage) any { return toolResultOK(map[string]any{"tabs": []any{cannedTab()}}) },
		"native_browser_navigate": func(json.RawMessage) any { return toolResultOK(cannedTab()) },
		"native_browser_show":     func(json.RawMessage) any { return toolResultOK(cannedTab()) },
		"native_browser_close":    func(json.RawMessage) any { return toolResultOK(map[string]any{"closed": true}) },
		"native_browser_snapshot": func(json.RawMessage) any {
			return toolResultOK(map[string]any{
				"tabId": testTabID, "url": testPageURL, "title": testTitle,
				"text": "heading \"Example\"", "truncated": false,
			})
		},
		"native_browser_screenshot": func(json.RawMessage) any { return imageResult(testPNG) },
	}
}

func mustConnect(t *testing.T, b *bridge) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := Connect(ctx, b.endpoint(), testToken)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(c.Shutdown)
	return c
}

func waitFor(t *testing.T, b *bridge, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(b.requests()) >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("bridge saw %d requests, want at least %d", len(b.requests()), n)
}

func TestConnectHandshake(t *testing.T) {
	b := bridgeTools(t, cannedTools())
	mustConnect(t, b)

	reqs := b.requests()
	if len(reqs) != 2 {
		t.Fatalf("handshake sent %d requests, want 2", len(reqs))
	}
	init, note := reqs[0], reqs[1]

	if init.verb != "POST" || init.path != "/mcp" || init.method != "initialize" || len(init.id) == 0 {
		t.Fatalf("initialize request = %+v", init)
	}
	var initParams struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
		ClientInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(init.params, &initParams); err != nil {
		t.Fatal(err)
	}
	if initParams.ProtocolVersion != "2025-06-18" ||
		initParams.ClientInfo.Name != "nusashell-core" || initParams.ClientInfo.Version != "1" ||
		len(initParams.Capabilities) != 0 {
		t.Fatalf("initialize params = %+v", initParams)
	}
	if got := init.header.Get("Mcp-Protocol-Version"); got != "" {
		t.Fatalf("initialize sent MCP-Protocol-Version %q", got)
	}
	if got := init.header.Get("Authorization"); got != "Bearer "+testToken {
		t.Fatalf("Authorization = %q", got)
	}
	if got := init.header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type = %q", got)
	}

	if note.method != "notifications/initialized" || note.id != nil {
		t.Fatalf("initialized notification = %+v", note)
	}
	if got := note.header.Get("Mcp-Protocol-Version"); got != "2025-06-18" {
		t.Fatalf("initialized notification version = %q", got)
	}
	if got := note.header.Get("Authorization"); got != "Bearer "+testToken {
		t.Fatalf("notification Authorization = %q", got)
	}
}

func TestParseEndpoint(t *testing.T) {
	good := []string{
		"http://127.0.0.1:8080/mcp",
		"http://127.0.0.1:1/mcp",
		"http://127.0.0.1:65535/mcp",
	}
	for _, e := range good {
		if _, ok := parseEndpoint(e); !ok {
			t.Errorf("parseEndpoint(%q) rejected a valid endpoint", e)
		}
	}
	bad := []string{
		"",
		"127.0.0.1:8080/mcp",
		"http://localhost:8080/mcp",
		"http://127.0.0.2:8080/mcp",
		"https://127.0.0.1:8080/mcp",
		"ftp://127.0.0.1:8080/mcp",
		"http://127.0.0.1/mcp",
		"http://127.0.0.1:0/mcp",
		"http://127.0.0.1:65536/mcp",
		"http://127.0.0.1:080/mcp",
		"http://127.0.0.1:80/mcp/",
		"http://127.0.0.1:80/mcp?x=1",
		"http://127.0.0.1:80/mcp?",
		"http://127.0.0.1:80/mcp#frag",
		"http://user@127.0.0.1:80/mcp",
		"http://127.0.0.1:80/other",
		"http://127.0.0.1:80/mcp/extra",
		"http://[::1]:80/mcp",
		"http://127.0.0.1:80",
	}
	for _, e := range bad {
		if _, ok := parseEndpoint(e); ok {
			t.Errorf("parseEndpoint(%q) accepted an invalid endpoint", e)
		}
	}
}

func TestTokenPattern(t *testing.T) {
	valid := []string{
		strings.Repeat("a", 64),
		strings.Repeat("0123456789ABCDEF", 4),
		strings.Repeat("f", 64),
	}
	for _, token := range valid {
		if !tokenPattern.MatchString(token) {
			t.Errorf("tokenPattern rejected %q…", token[:8])
		}
	}
	invalid := []string{
		"", "abc", strings.Repeat("g", 64),
		strings.Repeat("a", 63), strings.Repeat("a", 65),
		strings.Repeat("a", 64) + " ",
	}
	for _, token := range invalid {
		if tokenPattern.MatchString(token) {
			t.Errorf("tokenPattern accepted %q…", token)
		}
	}
}

func TestConnectInvalidConfig(t *testing.T) {
	b := newBridge(t, func(seenRequest) (int, string, string) {
		return http.StatusInternalServerError, "", ""
	})
	for _, tc := range []struct{ endpoint, token string }{
		{"http://localhost:1/mcp", testToken},
		{"http://127.0.0.1:0/mcp", testToken},
		{b.endpoint(), "short"},
		{b.endpoint(), strings.Repeat("g", 64)},
		{"", testToken},
	} {
		_, err := Connect(context.Background(), tc.endpoint, tc.token)
		if !errors.Is(err, dservice.ErrInvalidConfig) {
			t.Errorf("Connect(%q, %q…) = %v, want ErrInvalidConfig", tc.endpoint, tc.token[:min(8, len(tc.token))], err)
		}
	}
	if n := len(b.requests()); n != 0 {
		t.Fatalf("invalid config sent %d requests", n)
	}
}

func TestNoProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	b := bridgeTools(t, cannedTools())
	c := mustConnect(t, b)

	transport, ok := c.http.Transport.(*http.Transport)
	if !ok || transport.Proxy != nil {
		t.Fatal("transport must not consult a proxy")
	}
	if _, err := c.List(context.Background(), testRoomID); err != nil {
		t.Fatalf("List with proxy env set: %v", err)
	}
}

func TestRedirectRefused(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	var hits atomic.Int32
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", target.URL+"/mcp")
		w.WriteHeader(http.StatusFound)
	}))
	defer redirector.Close()

	_, err := Connect(context.Background(), redirector.URL+"/mcp", testToken)
	if !errors.Is(err, dservice.ErrUnavailable) {
		t.Fatalf("Connect through redirect = %v, want ErrUnavailable", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("redirector saw %d requests, want 1 (no follow, no retry)", hits.Load())
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target received %d requests; credential may have leaked", targetHits.Load())
	}
}

func TestAuthRejected(t *testing.T) {
	var sawAuth atomic.Value
	b := newBridge(t, func(req seenRequest) (int, string, string) {
		sawAuth.Store(req.header.Get("Authorization"))
		return http.StatusUnauthorized, "text/plain", "unauthorized"
	})
	_, err := Connect(context.Background(), b.endpoint(), testToken)
	if !errors.Is(err, dservice.ErrUnavailable) {
		t.Fatalf("Connect with rejected auth = %v, want ErrUnavailable", err)
	}
	if got, _ := sawAuth.Load().(string); got != "Bearer "+testToken {
		t.Fatalf("bridge saw Authorization %q", got)
	}
}

func TestCallResponseValidation(t *testing.T) {
	envelope := func(id json.RawMessage, fields string) string {
		return `{"jsonrpc":"2.0","id":` + string(id) + fields + `}`
	}
	tests := []struct {
		name    string
		respond func(id json.RawMessage) (int, string, string)
		want    error
	}{
		{"http 500", func(json.RawMessage) (int, string, string) {
			return http.StatusInternalServerError, "", ""
		}, dservice.ErrUnavailable},
		{"http 404", func(json.RawMessage) (int, string, string) {
			return http.StatusNotFound, "", ""
		}, dservice.ErrUnavailable},
		{"http 201 to a request", func(json.RawMessage) (int, string, string) {
			return http.StatusCreated, jsonType, "{}"
		}, dservice.ErrInvalidResponse},
		{"not json", func(json.RawMessage) (int, string, string) {
			return http.StatusOK, jsonType, "not json"
		}, dservice.ErrInvalidResponse},
		{"event stream content type", func(json.RawMessage) (int, string, string) {
			return http.StatusOK, "text/event-stream", "event: message\ndata: {}\n\n"
		}, dservice.ErrInvalidResponse},
		{"wrong content type", func(json.RawMessage) (int, string, string) {
			return http.StatusOK, "text/plain", "{}"
		}, dservice.ErrInvalidResponse},
		{"wrong jsonrpc", func(id json.RawMessage) (int, string, string) {
			return http.StatusOK, jsonType, `{"jsonrpc":"1.0","id":` + string(id) + `,"result":{}}`
		}, dservice.ErrInvalidResponse},
		{"wrong id", func(json.RawMessage) (int, string, string) {
			return http.StatusOK, jsonType, `{"jsonrpc":"2.0","id":999,"result":{}}`
		}, dservice.ErrInvalidResponse},
		{"string id", func(id json.RawMessage) (int, string, string) {
			return http.StatusOK, jsonType, `{"jsonrpc":"2.0","id":"` + string(id) + `","result":{}}`
		}, dservice.ErrInvalidResponse},
		{"missing id", func(json.RawMessage) (int, string, string) {
			return http.StatusOK, jsonType, `{"jsonrpc":"2.0","result":{}}`
		}, dservice.ErrInvalidResponse},
		{"result and error", func(id json.RawMessage) (int, string, string) {
			return http.StatusOK, jsonType, envelope(id, `,"result":{},"error":{"code":1,"message":"x"}`)
		}, dservice.ErrInvalidResponse},
		{"neither result nor error", func(id json.RawMessage) (int, string, string) {
			return http.StatusOK, jsonType, envelope(id, "")
		}, dservice.ErrInvalidResponse},
		{"oversize body", func(json.RawMessage) (int, string, string) {
			return http.StatusOK, jsonType, strings.Repeat("x", maxResponseBytes+1)
		}, dservice.ErrInvalidResponse},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := newBridge(t, func(req seenRequest) (int, string, string) {
				if req.method == "tools/call" {
					return tc.respond(req.id)
				}
				return dispatch(cannedTools())(req)
			})
			c := mustConnect(t, b)
			_, err := c.Open(context.Background(), testRoomID, testPageURL)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Open = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestInitializeResultValidation(t *testing.T) {
	tests := []struct {
		name     string
		result   any
		rpcError bool
		want     error
	}{
		{"wrong server name", map[string]any{
			"protocolVersion": protocolVersion,
			"serverInfo":      map[string]any{"name": "other-server", "version": "1"},
		}, false, dservice.ErrInvalidResponse},
		{"wrong protocol version", map[string]any{
			"protocolVersion": "2024-11-05",
			"serverInfo":      map[string]any{"name": serverName, "version": "1"},
		}, false, dservice.ErrInvalidResponse},
		{"missing serverInfo", map[string]any{
			"protocolVersion": protocolVersion,
		}, false, dservice.ErrInvalidResponse},
		{"missing protocolVersion", map[string]any{
			"serverInfo": map[string]any{"name": serverName, "version": "1"},
		}, false, dservice.ErrInvalidResponse},
		{"json rpc error", nil, true, dservice.ErrOperation},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := newBridge(t, func(req seenRequest) (int, string, string) {
				if req.method == "initialize" {
					if tc.rpcError {
						return errorReply(req.id, -32603, "secret "+tc.name)
					}
					return resultReply(req.id, tc.result)
				}
				return http.StatusAccepted, "", ""
			})
			_, err := Connect(context.Background(), b.endpoint(), testToken)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Connect = %v, want %v", err, tc.want)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("server error text leaked: %v", err)
			}
		})
	}
}

func TestInitializedNotificationStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   error
	}{
		{"200 instead of 202", http.StatusOK, dservice.ErrInvalidResponse},
		{"500", http.StatusInternalServerError, dservice.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBridge(t, func(req seenRequest) (int, string, string) {
				switch req.method {
				case "initialize":
					return initReply(req.id)
				case "notifications/initialized":
					return tc.status, jsonType, "{}"
				default:
					return errorReply(req.id, -32601, "method not found")
				}
			})
			_, err := Connect(context.Background(), b.endpoint(), testToken)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Connect = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDisconnect(t *testing.T) {
	b := bridgeTools(t, cannedTools())
	c := mustConnect(t, b)
	b.srv.Close()

	_, err := c.List(context.Background(), testRoomID)
	if !errors.Is(err, dservice.ErrUnavailable) {
		t.Fatalf("List after disconnect = %v, want ErrUnavailable", err)
	}
}

func TestCallerCancellation(t *testing.T) {
	good := dispatch(cannedTools())
	b := newBridge(t, func(req seenRequest) (int, string, string) {
		if req.method == "tools/call" {
			<-req.ctx.Done()
			return http.StatusOK, jsonType, "{}"
		}
		return good(req)
	})
	c := mustConnect(t, b)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := c.Open(ctx, testRoomID, testPageURL)
		errCh <- err
	}()
	waitFor(t, b, 3)
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled call = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled call did not return")
	}
}

func TestCallTimeout(t *testing.T) {
	good := dispatch(cannedTools())
	b := newBridge(t, func(req seenRequest) (int, string, string) {
		if req.method == "tools/call" {
			<-req.ctx.Done()
			return http.StatusOK, jsonType, "{}"
		}
		return good(req)
	})
	c := mustConnect(t, b)
	c.timeout = 50 * time.Millisecond

	_, err := c.Open(context.Background(), testRoomID, testPageURL)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed-out call = %v, want context.DeadlineExceeded", err)
	}
}

func TestShutdown(t *testing.T) {
	good := dispatch(cannedTools())
	b := newBridge(t, func(req seenRequest) (int, string, string) {
		if req.method == "tools/call" {
			<-req.ctx.Done()
			return http.StatusOK, jsonType, "{}"
		}
		return good(req)
	})
	c := mustConnect(t, b)

	errCh := make(chan error, 1)
	go func() {
		_, err := c.Open(context.Background(), testRoomID, testPageURL)
		errCh <- err
	}()
	waitFor(t, b, 3)
	c.Shutdown()

	select {
	case err := <-errCh:
		if !errors.Is(err, dservice.ErrUnavailable) {
			t.Fatalf("in-flight call after Shutdown = %v, want ErrUnavailable", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown did not cancel the in-flight call")
	}

	if _, err := c.List(context.Background(), testRoomID); !errors.Is(err, dservice.ErrUnavailable) {
		t.Fatalf("call after Shutdown = %v, want ErrUnavailable", err)
	}
	if n := len(b.requests()); n != 3 {
		t.Fatalf("requests after Shutdown = %d, want 3 (no later traffic)", n)
	}
	c.Shutdown() // idempotent
}

func TestNoRetryOnFailure(t *testing.T) {
	var calls atomic.Int32
	good := dispatch(cannedTools())
	b := newBridge(t, func(req seenRequest) (int, string, string) {
		if req.method == "tools/call" {
			calls.Add(1)
			return http.StatusInternalServerError, "text/plain", "boom"
		}
		return good(req)
	})
	c := mustConnect(t, b)

	_, err := c.Open(context.Background(), testRoomID, testPageURL)
	if !errors.Is(err, dservice.ErrUnavailable) {
		t.Fatalf("Open against 500 = %v, want ErrUnavailable", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("tools/call posted %d times, want 1 (no auto-retry)", calls.Load())
	}
}

func TestConnectNoRetry(t *testing.T) {
	var hits atomic.Int32
	b := newBridge(t, func(seenRequest) (int, string, string) {
		hits.Add(1)
		return http.StatusInternalServerError, "text/plain", "boom"
	})
	_, err := Connect(context.Background(), b.endpoint(), testToken)
	if !errors.Is(err, dservice.ErrUnavailable) {
		t.Fatalf("Connect against 500 = %v, want ErrUnavailable", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("initialize posted %d times, want 1 (no auto-retry)", hits.Load())
	}
}
