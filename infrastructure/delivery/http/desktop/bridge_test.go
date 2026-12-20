package desktop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	httpdelivery "github.com/jahrulnr/nusashell/infrastructure/delivery/http"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/desktop"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	testKey    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	bridgeTok  = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	testAuth   = "http://127.0.0.1:9876"
	bridgePath = "/api/desktop/browser-bridge"
)

// nativeFake satisfies dservice.NativeBrowser by embedding; the tests
// never reach a bridge call beyond List — the lease's presence is
// observed through the App's routing, not the wire. An empty tab list
// keeps native Status answering open=false, which is how statusOpen
// tells the native route from the chromedp fake's always-open session.
type nativeFake struct{ dservice.NativeBrowser }

func (nativeFake) List(context.Context, string) ([]dservice.NativeBrowserTab, error) {
	return nil, nil
}

type connectCall struct{ endpoint, token string }

type connectorFake struct {
	mu        sync.Mutex
	calls     []connectCall
	err       error
	shutdowns int
}

func (f *connectorFake) connect(_ context.Context, endpoint, token string) (dservice.NativeBrowser, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, connectCall{endpoint, token})
	if f.err != nil {
		return nil, nil, f.err
	}
	return nativeFake{}, func() {
		f.mu.Lock()
		f.shutdowns++
		f.mu.Unlock()
	}, nil
}

func (f *connectorFake) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// browserFake is the chromedp side: Session always reports an open
// session, so App.Status answers "open" exactly when a call routed to
// chromedp.
type browserFake struct{ dservice.Browser }

func (*browserFake) OnLogin(func(dservice.BrowserLoginCapture)) {}
func (*browserFake) OnLoad(func(dservice.BrowserLoaded))        {}
func (*browserFake) Session(string) (dservice.BrowserSession, bool) {
	return sessionFake{}, true
}

type sessionFake struct{ dservice.BrowserSession }

func (sessionFake) State() dservice.BrowserState {
	return dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://chromedp.example/", Title: "chromedp"}}
}

// rig is the real browser App behind the route, with the connector and
// chromedp fakes recording what each side saw.
type rig struct {
	app    *appbrowser.App
	conn   *connectorFake
	engine *gin.Engine
}

func newRig(t *testing.T, connErr error) *rig {
	t.Helper()
	gin.SetMode(gin.TestMode)
	conn := &connectorFake{err: connErr}
	app := appbrowser.New(&browserFake{}, nil, nil, nil, nil)
	app.UseNativeConnector(conn.connect)
	engine := gin.New()
	desktop.Register(engine.Group("/api"), desktop.Deps{Key: testKey, Bridge: app})
	return &rig{app: app, conn: conn, engine: engine}
}

func do(t *testing.T, engine *gin.Engine, method, body, auth string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, bridgePath, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func bearer(key string) string { return "Bearer " + key }

func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code, detail string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d — body: %s", rec.Code, status, rec.Body)
	}
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("response is not a problem: %v — %s", err, rec.Body)
	}
	if p.Code != code || p.Detail != detail {
		t.Fatalf("problem = %s/%q, want %s/%q", p.Code, p.Detail, code, detail)
	}
}

// statusOpen reports whether App.Status routes to chromedp — true only
// when no live lease owns the room.
func (r *rig) statusOpen() bool {
	_, open, err := r.app.Status(context.Background(), "c1")
	return err == nil && open
}

func putBody(endpoint, token string) string {
	return `{"endpoint":"` + endpoint + `","token":"` + token + `"}`
}

func TestPutRequiresCredential(t *testing.T) {
	r := newRig(t, nil)
	body := putBody("http://127.0.0.1:4100/mcp", bridgeTok)
	for _, tc := range []struct {
		name string
		auth string
	}{
		{"no header", ""},
		{"no Bearer prefix", testKey},
		{"wrong key same length", bearer(strings.Repeat("0", 64))},
		{"wrong key other length", bearer("short")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, r.engine, http.MethodPut, body, tc.auth)
			assertProblem(t, rec, http.StatusUnauthorized, "unauthenticated",
				"desktop browser bridge credential is not accepted")
		})
	}
	if r.conn.callCount() != 0 {
		t.Fatal("connector called for a refused request")
	}
}

func TestPutRegistersLease(t *testing.T) {
	r := newRig(t, nil)
	rec := do(t, r.engine, http.MethodPut,
		putBody("http://127.0.0.1:4100/mcp", bridgeTok), bearer(testKey))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d — body: %s", rec.Code, rec.Body)
	}
	if r.conn.callCount() != 1 {
		t.Fatalf("connector calls = %d, want 1", r.conn.callCount())
	}
	call := r.conn.calls[0]
	if call.endpoint != "http://127.0.0.1:4100/mcp" || call.token != bridgeTok {
		t.Fatalf("connector got %v", call)
	}
	if r.statusOpen() {
		t.Fatal("live lease must route the room to native, not chromedp")
	}
}

func TestPutBodyLimits(t *testing.T) {
	r := newRig(t, nil)
	t.Run("oversize", func(t *testing.T) {
		big := `{"endpoint":"` + strings.Repeat("a", 2000) + `"}`
		rec := do(t, r.engine, http.MethodPut, big, bearer(testKey))
		assertProblem(t, rec, http.StatusRequestEntityTooLarge, "input_too_large",
			"desktop browser bridge request is too large")
	})
	t.Run("unknown field", func(t *testing.T) {
		rec := do(t, r.engine, http.MethodPut,
			`{"endpoint":"http://127.0.0.1:1/mcp","token":"`+bridgeTok+`","x":1}`, bearer(testKey))
		assertProblem(t, rec, http.StatusBadRequest, "invalid_argument",
			"desktop browser bridge request is invalid")
	})
	t.Run("trailing document", func(t *testing.T) {
		rec := do(t, r.engine, http.MethodPut,
			putBody("http://127.0.0.1:1/mcp", bridgeTok)+` {}`, bearer(testKey))
		assertProblem(t, rec, http.StatusBadRequest, "invalid_argument",
			"desktop browser bridge request is invalid")
	})
	for _, token := range []string{strings.Repeat("a", 63), strings.Repeat("A", 64)} {
		rec := do(t, r.engine, http.MethodPut,
			putBody("http://127.0.0.1:1/mcp", token), bearer(testKey))
		assertProblem(t, rec, http.StatusBadRequest, "invalid_argument",
			"desktop browser bridge request is invalid")
	}
	if r.conn.callCount() != 0 {
		t.Fatal("connector called for an invalid request")
	}
}

func TestPutHandshakeFailures(t *testing.T) {
	t.Run("invalid config", func(t *testing.T) {
		r := newRig(t, dservice.ErrInvalidConfig)
		rec := do(t, r.engine, http.MethodPut,
			putBody("http://127.0.0.1:1/mcp", bridgeTok), bearer(testKey))
		assertProblem(t, rec, http.StatusBadRequest, "invalid_argument",
			"desktop browser bridge endpoint is invalid")
	})
	t.Run("unavailable", func(t *testing.T) {
		secret := "connector said something private"
		r := newRig(t, errors.New(secret))
		rec := do(t, r.engine, http.MethodPut,
			putBody("http://127.0.0.1:1/mcp", bridgeTok), bearer(testKey))
		assertProblem(t, rec, http.StatusServiceUnavailable, "unavailable",
			"desktop browser bridge did not answer the MCP handshake")
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("response leaked connector error: %s", rec.Body)
		}
	})
}

func TestDeleteReleasesMatchingLease(t *testing.T) {
	r := newRig(t, nil)
	if rec := do(t, r.engine, http.MethodPut,
		putBody("http://127.0.0.1:4100/mcp", bridgeTok), bearer(testKey)); rec.Code != 204 {
		t.Fatalf("put = %d", rec.Code)
	}
	if r.statusOpen() {
		t.Fatal("lease must route native before delete")
	}
	rec := do(t, r.engine, http.MethodDelete,
		`{"token":"`+bridgeTok+`"}`, bearer(testKey))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d — %s", rec.Code, rec.Body)
	}
	if !r.statusOpen() {
		t.Fatal("released lease must fall back to chromedp")
	}
}

func TestDeleteKeepsForeignLease(t *testing.T) {
	r := newRig(t, nil)
	if rec := do(t, r.engine, http.MethodPut,
		putBody("http://127.0.0.1:4100/mcp", bridgeTok), bearer(testKey)); rec.Code != 204 {
		t.Fatalf("put = %d", rec.Code)
	}
	other := strings.Repeat("0", 64)
	rec := do(t, r.engine, http.MethodDelete,
		`{"token":"`+other+`"}`, bearer(testKey))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d — %s", rec.Code, rec.Body)
	}
	if r.statusOpen() {
		t.Fatal("non-matching token must not release the lease")
	}
}

func TestDeleteRequiresCredential(t *testing.T) {
	r := newRig(t, nil)
	rec := do(t, r.engine, http.MethodDelete,
		`{"token":"`+bridgeTok+`"}`, "")
	assertProblem(t, rec, http.StatusUnauthorized, "unauthenticated",
		"desktop browser bridge credential is not accepted")
}

// TestOriginGuard goes through the full HTTP handler so the security
// envelope — not the route — answers the browser Origin.
func TestOriginGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	conn := &connectorFake{}
	app := appbrowser.New(&browserFake{}, nil, nil, nil, nil)
	app.UseNativeConnector(conn.connect)
	handler := httpdelivery.NewHandler(httpdelivery.Deps{
		Authorities: []string{"127.0.0.1:9876"},
		Desktop:     desktop.Deps{Key: testKey, Bridge: app},
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPut, srv.URL+bridgePath,
		strings.NewReader(putBody("http://127.0.0.1:4100/mcp", bridgeTok)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", bearer(testKey))
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	var p struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.Code != "forbidden_origin" {
		t.Fatalf("code = %q, want forbidden_origin", p.Code)
	}
	if conn.callCount() != 0 {
		t.Fatal("connector called behind the guard")
	}
}

// TestBridgeOriginExemption goes through the full HTTP handler: the
// Electron main process is a non-browser client, so the bridge route
// accepts unsafe methods with NO Origin — while Host, a presented
// Origin, and every other path keep the existing rule.
func TestBridgeOriginExemption(t *testing.T) {
	gin.SetMode(gin.TestMode)
	conn := &connectorFake{}
	app := appbrowser.New(&browserFake{}, nil, nil, nil, nil)
	app.UseNativeConnector(conn.connect)
	handler := httpdelivery.NewHandler(httpdelivery.Deps{
		Authorities: []string{"127.0.0.1:9876"},
		Desktop:     desktop.Deps{Key: testKey, Bridge: app},
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	do := func(method, target, body, auth, origin string) *http.Response {
		req, err := http.NewRequest(method, srv.URL+target, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		// The guard reads the Host header, not the dial address.
		req.Host = "127.0.0.1:9876"
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	problemCode := func(resp *http.Response) string {
		defer resp.Body.Close()
		var p struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
			t.Fatalf("response is not a problem: %v", err)
		}
		return p.Code + "/" + p.Detail
	}

	// a. PUT with the real key and no Origin registers the lease.
	resp := do(http.MethodPut, bridgePath,
		putBody("http://127.0.0.1:4100/mcp", bridgeTok), bearer(testKey), "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT no-Origin = %d, want 204", resp.StatusCode)
	}
	resp.Body.Close()
	if conn.callCount() != 1 {
		t.Fatalf("connector calls = %d, want 1", conn.callCount())
	}

	// b. DELETE with the real key and no Origin releases it.
	resp = do(http.MethodDelete, bridgePath,
		`{"token":"`+bridgeTok+`"}`, bearer(testKey), "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE no-Origin = %d, want 204", resp.StatusCode)
	}
	resp.Body.Close()

	// c. A presented foreign Origin is still refused before the route.
	resp = do(http.MethodPut, bridgePath,
		putBody("http://127.0.0.1:4100/mcp", bridgeTok), bearer(testKey), "https://evil.example")
	if got := problemCode(resp); resp.StatusCode != http.StatusForbidden || got != "forbidden_origin/unsafe methods require an Origin matching a configured server host" {
		t.Fatalf("PUT evil-Origin = %d %s", resp.StatusCode, got)
	}
	if conn.callCount() != 1 {
		t.Fatal("connector called behind the guard")
	}

	// d. No Origin does not bypass the credential.
	resp = do(http.MethodPut, bridgePath,
		putBody("http://127.0.0.1:4100/mcp", bridgeTok), bearer(strings.Repeat("0", 64)), "")
	if got := problemCode(resp); resp.StatusCode != http.StatusUnauthorized || got != "unauthenticated/desktop browser bridge credential is not accepted" {
		t.Fatalf("PUT wrong-key = %d %s", resp.StatusCode, got)
	}

	// e. The exemption is path-exact: another unsafe route with no
	// Origin still fails the guard.
	resp = do(http.MethodPost, "/api/agents/probe", `{}`, "", "")
	if got := problemCode(resp); resp.StatusCode != http.StatusForbidden || got != "forbidden_origin/unsafe methods require an Origin matching a configured server host" {
		t.Fatalf("POST other-path = %d %s", resp.StatusCode, got)
	}
}

// loginRequiredAuth is the session boundary with a required login; every
// Authenticate fails, so only public() paths get through.
type loginRequiredAuth struct{}

func (loginRequiredAuth) Required() bool                            { return true }
func (loginRequiredAuth) HasPassword(context.Context) (bool, error) { return true, nil }
func (loginRequiredAuth) Login(context.Context, string, string) (string, string, error) {
	return "", "", errors.New("not used")
}
func (loginRequiredAuth) ChangePassword(context.Context, string, string, string) (string, string, error) {
	return "", "", errors.New("not used")
}
func (loginRequiredAuth) Authenticate(context.Context, string) (valueobject.Session, error) {
	return valueobject.Session{}, apperror.New(401, "login required", nil)
}
func (loginRequiredAuth) Logout(context.Context, string) error { return nil }

// TestBridgeBypassesSessionGate goes through the full HTTP handler with
// the login boundary enabled: the bridge route is public to the session
// middleware exactly like /api/hooks/, and its own bearer check remains
// the authentication.
func TestBridgeBypassesSessionGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	conn := &connectorFake{}
	app := appbrowser.New(&browserFake{}, nil, nil, nil, nil)
	app.UseNativeConnector(conn.connect)
	handler := httpdelivery.NewHandler(httpdelivery.Deps{
		Authorities: []string{"127.0.0.1:9876"},
		Auth:        loginRequiredAuth{},
		Desktop:     desktop.Deps{Key: testKey, Bridge: app},
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	do := func(method, target, body, auth string) *http.Response {
		req, err := http.NewRequest(method, srv.URL+target, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "127.0.0.1:9876"
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	problem := func(resp *http.Response) string {
		defer resp.Body.Close()
		var p struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
			t.Fatalf("response is not a problem: %v", err)
		}
		return p.Code + "/" + p.Detail
	}

	// a. A valid bearer with no session cookie registers the lease.
	resp := do(http.MethodPut, bridgePath,
		putBody("http://127.0.0.1:4100/mcp", bridgeTok), bearer(testKey))
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT bridge auth-on = %d, want 204", resp.StatusCode)
	}
	resp.Body.Close()
	if conn.callCount() != 1 {
		t.Fatalf("connector calls = %d, want 1", conn.callCount())
	}

	// b. A wrong bearer still fails — with the bridge route's own detail,
	// proving the session middleware did not answer first.
	resp = do(http.MethodPut, bridgePath,
		putBody("http://127.0.0.1:4100/mcp", bridgeTok), bearer(strings.Repeat("0", 64)))
	if got := problem(resp); resp.StatusCode != http.StatusUnauthorized ||
		got != "unauthenticated/desktop browser bridge credential is not accepted" {
		t.Fatalf("PUT wrong-key auth-on = %d %s", resp.StatusCode, got)
	}

	// c. A session-protected route still refuses with no session.
	resp = do(http.MethodGet, "/api/conversations", "", "")
	if got := problem(resp); resp.StatusCode != http.StatusUnauthorized ||
		got != "unauthenticated/login required" {
		t.Fatalf("GET protected auth-on = %d %s", resp.StatusCode, got)
	}
}

// TestKeyNeverLeaks sweeps every response and the log buffer for the
// credential after a run of refused and accepted requests.
func TestKeyNeverLeaks(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	r := newRig(t, nil)
	bodies := []string{
		putBody("http://127.0.0.1:4100/mcp", bridgeTok),
		`{"token":"` + bridgeTok + `"}`,
		`{"endpoint":"http://127.0.0.1:4100/mcp","token":"` + bridgeTok + `","x":1}`,
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		for _, auth := range []string{"", bearer("wrong"), bearer(testKey)} {
			for _, body := range bodies {
				rec := do(t, r.engine, method, body, auth)
				if strings.Contains(rec.Body.String(), testKey) {
					t.Fatalf("%s %s leaked the key: %s", method, auth, rec.Body)
				}
			}
		}
	}
	if strings.Contains(logs.String(), testKey) {
		t.Fatalf("log leaked the key: %s", logs.String())
	}
}
