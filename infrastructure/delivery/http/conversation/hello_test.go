package conversation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// helloFake is the HelloSurface the route tests read: it records the
// input it was handed and answers with a canned result or error.
type helloFake struct {
	calls  int
	input  appconversation.HelloInput
	result appconversation.HelloResult
	err    error
}

func (h *helloFake) Hello(_ context.Context, in appconversation.HelloInput) (appconversation.HelloResult, error) {
	h.calls++
	h.input = in
	return h.result, h.err
}

func helloRouter(svc HelloSurface) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Hello: svc})
	return r
}

func postHello(t *testing.T, r http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/hello", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// The 200 answer is {reply, latencyMs} — the greeting and the call's
// duration in whole milliseconds — and the body's fields reach the
// application unchanged.
func TestHelloRouteAnswersTheGreeting(t *testing.T) {
	fake := &helloFake{result: appconversation.HelloResult{Reply: "Ready!", Latency: 1200 * time.Millisecond}}
	r := helloRouter(fake)

	rec := postHello(t, r, `{"providerId":"gw1","modelId":"m1","language":"id-ID"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/hello = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Reply     string `json:"reply"`
		LatencyMs int64  `json:"latencyMs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not the hello shape: %v (%s)", err, rec.Body.String())
	}
	if body.Reply != "Ready!" || body.LatencyMs != 1200 {
		t.Fatalf("body = %+v, want reply Ready! and latencyMs 1200", body)
	}
	if !strings.Contains(rec.Body.String(), `"latencyMs":1200`) {
		t.Fatalf("latencyMs is not an integer on the wire: %s", rec.Body.String())
	}
	want := appconversation.HelloInput{ProviderID: "gw1", ModelID: "m1", Language: "id-ID"}
	if fake.calls != 1 || fake.input != want {
		t.Fatalf("surface calls=%d input=%+v, want one call with %+v", fake.calls, fake.input, want)
	}
}

// An unknown body field is a 400 — the contract's body is closed.
func TestHelloRouteRejectsUnknownField(t *testing.T) {
	fake := &helloFake{}
	r := helloRouter(fake)

	rec := postHello(t, r, `{"providerId":"gw1","modelId":"m1","bogus":1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if fake.calls != 0 {
		t.Fatal("a rejected body still reached the surface")
	}
}

// A provider's 401 must never reach the client as 401 — that status
// logs the owner out — so it collapses to the upstream problem while
// the provider's own message stays in detail.
func TestHelloRouteCollapsesProviderAuthFailure(t *testing.T) {
	fake := &helloFake{err: apperror.FromStatus(http.StatusUnauthorized, "No auth credentials found", errors.New("raw upstream body"))}
	r := helloRouter(fake)

	rec := postHello(t, r, `{"providerId":"gw1","modelId":"m1"}`)
	if rec.Code == http.StatusUnauthorized {
		t.Fatalf("provider 401 reached the client as 401: %s", rec.Body.String())
	}
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("provider 401 = %d, want 502: %s", rec.Code, rec.Body.String())
	}
	var p transport.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("problem body: %v (%s)", err, rec.Body.String())
	}
	if !strings.Contains(p.Detail, "No auth credentials found") {
		t.Fatalf("detail = %q, want the provider's message", p.Detail)
	}
}
