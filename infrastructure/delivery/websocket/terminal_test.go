package websocket

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// blockedTerminalService refuses every open with the host's diagnosis.
type blockedTerminalService struct {
	block dservice.WorkloadBlock
	code  string
}

func (s blockedTerminalService) OpenTerminal(context.Context, appconversation.Place, string, int, int, string) (*appconversation.TerminalView, error) {
	if s.code == "gone" {
		return nil, apperror.New(400, "bad request", nil)
	}
	return nil, apperror.NewCodedExtra(503, "workload_unavailable", s.block.Message, map[string]any{"blocked": s.block}, dservice.ErrWorkloadUnavailable)
}

// A refused open answers the problem contract: 503 workload_unavailable,
// with the blocked diagnosis beside detail — the same object the terminal
// list carries, because a browser cannot read this body on a failed
// WebSocket handshake.
func TestTerminalOpenRefusalCarriesTheWorkloadBlock(t *testing.T) {
	gin.SetMode(gin.TestMode)
	block := dservice.WorkloadBlock{
		Code:     dservice.WorkloadBlockCPUNotDelegated,
		Message:  "systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands.",
		Commands: []string{"sudo systemctl restart user@1000.service"},
		Note:     "The last command restarts user@1000.service.",
	}
	h := NewTerminalHandler(blockedTerminalService{block: block}, nil, []string{"127.0.0.1:18640"})
	r := gin.New()
	r.GET("/api/conversations/:id/terminal", h.Serve)

	req := httptest.NewRequest(http.MethodGet, "/api/conversations/c_abc/terminal", nil)
	req.Header.Set("Origin", "http://127.0.0.1:18640")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content type = %q", ct)
	}
	var body struct {
		Code    string                  `json:"code"`
		Detail  string                  `json:"detail"`
		Blocked *dservice.WorkloadBlock `json:"blocked"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "workload_unavailable" {
		t.Fatalf("code = %q, want workload_unavailable", body.Code)
	}
	if body.Detail != block.Message {
		t.Fatalf("detail = %q", body.Detail)
	}
	if body.Blocked == nil || body.Blocked.Code != dservice.WorkloadBlockCPUNotDelegated || len(body.Blocked.Commands) != 1 {
		t.Fatalf("blocked = %+v, want the diagnosis", body.Blocked)
	}
}

// An ordinary refusal keeps its classed code: a 400 stays invalid_argument.
func TestTerminalOpenRefusalKeepsTheClassedCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewTerminalHandler(blockedTerminalService{code: "gone"}, nil, []string{"127.0.0.1:18640"})
	r := gin.New()
	r.GET("/api/conversations/:id/terminal", h.Serve)
	req := httptest.NewRequest(http.MethodGet, "/api/conversations/c_abc/terminal", nil)
	req.Header.Set("Origin", "http://127.0.0.1:18640")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "invalid_argument" {
		t.Fatalf("code = %q, want invalid_argument", body.Code)
	}
}
