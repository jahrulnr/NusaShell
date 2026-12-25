// Package native is the Go side of the Electron shell's private browser
// bridge: a typed dservice.NativeBrowser over the bridge's stateless MCP
// JSON POST transport on loopback. It speaks only the 2025-06-18 subset the
// bridge implements — initialize, the initialized notification, and
// tools/call — behind a per-launch bearer, and reports the domain port's
// fixed sentinels rather than wire or server detail.
package native

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

const (
	// protocolVersion is the only MCP revision the bridge speaks; it is
	// confirmed by initialize and sent on every later POST.
	protocolVersion = "2025-06-18"
	// serverName is the exact serverInfo.name the bridge must report.
	serverName = "nusashell-electron-browser"
	// maxResponseBytes caps one JSON response body.
	maxResponseBytes = 6 << 20
	// callTimeout bounds one POST, response body included; it matches
	// the 4-minute tool-call ceiling so a slow page is not cut off early.
	callTimeout = 4 * time.Minute
)

var _ dservice.NativeBrowser = (*Client)(nil)

var tokenPattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// Client is one connection to the bridge. Calls are safe for concurrent
// use; Shutdown ends them all.
type Client struct {
	endpoint string
	token    string
	http     *http.Client

	protocol string // the version initialize confirmed; "" until then
	timeout  time.Duration

	next           atomic.Int64
	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc
	once           sync.Once
}

// Connect validates endpoint and token, runs the MCP handshake — initialize,
// then the initialized notification — and returns a client ready for calls.
// endpoint must be exactly http://127.0.0.1:<port>/mcp and token a 64-hex
// bearer; anything else fails with ErrInvalidConfig before any traffic.
func Connect(ctx context.Context, endpoint, token string) (*Client, error) {
	u, ok := parseEndpoint(endpoint)
	if !ok || !tokenPattern.MatchString(token) {
		return nil, dservice.ErrInvalidConfig
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // loopback only: never through a proxy
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	c := &Client{
		endpoint:       u.String(),
		token:          token,
		http:           &http.Client{Transport: transport, CheckRedirect: refuseRedirect},
		timeout:        callTimeout,
		shutdownCtx:    shutdownCtx,
		shutdownCancel: shutdownCancel,
	}
	if err := c.initialize(ctx); err != nil {
		c.Shutdown()
		return nil, err
	}
	return c, nil
}

// Shutdown cancels every call in flight, closes idle connections, and makes
// later calls fail with ErrUnavailable. It is idempotent.
func (c *Client) Shutdown() {
	c.once.Do(func() {
		c.shutdownCancel()
		c.http.CloseIdleConnections()
	})
}

// parseEndpoint accepts only http://127.0.0.1:<numeric nonzero port>/mcp —
// no other host, scheme, path, query, fragment, or userinfo.
func parseEndpoint(endpoint string) (*url.URL, bool) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Hostname() != "127.0.0.1" ||
		u.Path != "/mcp" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, false
	}
	port := u.Port()
	n, err := strconv.Atoi(port)
	if port == "" || err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return nil, false
	}
	return u, true
}

// refuseRedirect answers a redirect with its response untouched: the bridge
// credential is never forwarded to a second host.
func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *Client) initialize(ctx context.Context) error {
	var out struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	params := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "nusashell-core", "version": "1"},
	}
	if err := c.request(ctx, "initialize", params, &out); err != nil {
		return err
	}
	if out.ProtocolVersion != protocolVersion || out.ServerInfo.Name != serverName {
		return dservice.ErrInvalidResponse
	}
	c.protocol = protocolVersion
	return c.notify(ctx, "notifications/initialized")
}

// rpcRequest is one JSON-RPC message; ID and Params are omitted on
// notifications.
type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// request posts one JSON-RPC request and decodes its result into out.
func (c *Client) request(ctx context.Context, method string, params any, out any) error {
	id := c.next.Add(1)
	payload, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return dservice.ErrOperation
	}
	raw, err := c.post(ctx, payload, http.StatusOK)
	if err != nil {
		return err
	}
	return decodeResponse(raw, id, out)
}

// notify posts one JSON-RPC notification, which the bridge answers 202.
func (c *Client) notify(ctx context.Context, method string) error {
	payload, err := json.Marshal(rpcRequest{JSONRPC: "2.0", Method: method})
	if err != nil {
		return dservice.ErrOperation
	}
	_, err = c.post(ctx, payload, http.StatusAccepted)
	return err
}

// post sends one message and returns the response body of a 200 answer.
// Transport failure is ErrUnavailable, a wrong status or shape is
// ErrInvalidResponse, and caller or shutdown cancellation is preserved.
func (c *Client) post(ctx context.Context, payload []byte, wantStatus int) ([]byte, error) {
	if c.shutdownCtx.Err() != nil {
		return nil, dservice.ErrUnavailable
	}
	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	stop := context.AfterFunc(c.shutdownCtx, cancel)
	defer stop()

	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, dservice.ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if c.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", c.protocol)
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.failure(ctx, callCtx)
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, dservice.ErrUnavailable
	}
	if res.StatusCode != wantStatus {
		return nil, dservice.ErrInvalidResponse
	}
	if wantStatus != http.StatusOK {
		return nil, nil
	}
	mediaType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || (mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json")) {
		return nil, dservice.ErrInvalidResponse
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		return nil, c.failure(ctx, callCtx)
	}
	if len(body) > maxResponseBytes {
		return nil, dservice.ErrInvalidResponse
	}
	return body, nil
}

// failure maps a failed POST: the caller's own cancellation wins, then
// shutdown, then this client's timeout, then a plain transport failure.
func (c *Client) failure(ctx, callCtx context.Context) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case c.shutdownCtx.Err() != nil:
		return dservice.ErrUnavailable
	case callCtx.Err() != nil:
		return callCtx.Err()
	default:
		return dservice.ErrUnavailable
	}
}

// decodeResponse validates the JSON-RPC envelope — version, matching ID,
// exactly one of result or error — and decodes the result into out. A
// protocol error becomes ErrOperation; its code and message are never
// forwarded.
func decodeResponse(raw []byte, id int64, out any) error {
	var env struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &env) != nil || env.JSONRPC != "2.0" ||
		string(env.ID) != strconv.FormatInt(id, 10) {
		return dservice.ErrInvalidResponse
	}
	hasResult := len(env.Result) > 0 && string(env.Result) != "null"
	hasError := len(env.Error) > 0 && string(env.Error) != "null"
	if hasResult == hasError {
		return dservice.ErrInvalidResponse
	}
	if hasError {
		var rpcErr struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(env.Error, &rpcErr) != nil {
			return dservice.ErrInvalidResponse
		}
		return dservice.ErrOperation
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return dservice.ErrInvalidResponse
	}
	return nil
}
