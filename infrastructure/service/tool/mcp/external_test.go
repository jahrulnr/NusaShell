package toolmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// mcpServer is a minimal streamable-HTTP MCP server: initialize, tools/list,
// 202 for notifications. hits counts every request it saw.
func mcpServer(t *testing.T, tools int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var req struct {
			ID     *json.RawMessage `json:"id"`
			Method string           `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "t", "version": "1"}}
		case "tools/list":
			list := make([]map[string]any, tools)
			for i := range list {
				list[i] = map[string]any{"name": fmt.Sprintf("tool%d", i), "description": "d", "inputSchema": map[string]any{"type": "object"}}
			}
			result = map[string]any{"tools": list}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func statusOf(t *testing.T, reg *Registry, name string) ExternalStatus {
	t.Helper()
	for _, st := range reg.Status() {
		if st.Name == name {
			return st
		}
	}
	t.Fatalf("no status for %q", name)
	return ExternalStatus{}
}

func waitStatus(t *testing.T, reg *Registry, name string, ok func(ExternalStatus) bool) ExternalStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st := statusOf(t, reg, name); ok(st) {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("status for %q never satisfied: %+v", name, statusOf(t, reg, name))
	return ExternalStatus{}
}

// Load returns before the network answers: a changed server reports
// "starting" — no verdict — until its fresh connect lands, so a status read
// right after enable is never the previous attempt's error.
func TestLoadClearsVerdictUntilReconnect(t *testing.T) {
	reg := NewRegistry(nil, "test", "1", nil)
	dead := External{Name: "srv", Transport: enum.MCPHTTP, URL: "http://127.0.0.1:1"}
	reg.Load(context.Background(), []External{dead})
	waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Error != "" })

	reg.Load(context.Background(), []External{dead})
	st := statusOf(t, reg, "srv")
	if st.Error != "" || st.Connected {
		t.Fatalf("status right after reload = %+v, want a cleared verdict", st)
	}
	st = waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Error != "" })
	if st.ErrorKind != "unreachable" {
		t.Fatalf("errorKind = %q, want unreachable", st.ErrorKind)
	}
}

// A server whose launch did not change keeps its connection across Loads —
// the request that triggered the reload does not restart it.
func TestLoadKeepsUnchangedServers(t *testing.T) {
	srv, hits := mcpServer(t, 2)
	reg := NewRegistry(nil, "test", "1", nil)
	ext := []External{{Name: "srv", Transport: enum.MCPHTTP, URL: srv.URL}}
	reg.Load(context.Background(), ext)
	waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Connected })
	before := hits.Load()

	reg.Load(context.Background(), ext)
	time.Sleep(150 * time.Millisecond)
	if got := hits.Load(); got != before {
		t.Fatalf("unchanged server reconnected: %d → %d requests", before, got)
	}
	if st := statusOf(t, reg, "srv"); !st.Connected || st.Tools != 2 {
		t.Fatalf("status after reload = %+v", st)
	}
}

// A changed launch reconnects: the old connection closes and the new
// verdict replaces the old one.
func TestLoadReconnectsChangedServers(t *testing.T) {
	srv, hits := mcpServer(t, 1)
	reg := NewRegistry(nil, "test", "1", nil)
	reg.Load(context.Background(), []External{{Name: "srv", Transport: enum.MCPHTTP, URL: srv.URL}})
	waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Connected })
	before := hits.Load()

	reg.Load(context.Background(), []External{{Name: "srv", Transport: enum.MCPHTTP, URL: srv.URL, Headers: map[string]string{"X-Key": "k"}}})
	waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Connected && hits.Load() > before })
}

func TestErrorKind(t *testing.T) {
	// 401 → unauthorized; 500 → failed; a closed port → unreachable.
	for name, tc := range map[string]struct {
		handler func(http.ResponseWriter, *http.Request)
		want    string
	}{
		"unauthorized": {func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusUnauthorized) }, "unauthorized"},
		"forbidden":    {func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusForbidden) }, "unauthorized"},
		"server error": {func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", http.StatusInternalServerError) }, "failed"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(tc.handler))
		reg := NewRegistry(nil, "test", "1", nil)
		reg.Load(context.Background(), []External{{Name: "srv", Transport: enum.MCPHTTP, URL: srv.URL}})
		st := waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Error != "" })
		if st.ErrorKind != tc.want {
			t.Fatalf("%s: errorKind = %q, want %q", name, st.ErrorKind, tc.want)
		}
		reg.Close()
		srv.Close()
	}
}

// toolName is the wire name providers validate: safe characters only,
// ≤64 bytes, and never leading with a digit — Gemini rejects identifier-
// breaking names with a 400 before the turn starts.
func TestToolName(t *testing.T) {
	for name, tc := range map[string]struct {
		server, tool, want string
	}{
		"plain":       {"srv", "read", "srv_read"},
		"unsafe tool": {"srv", "a/b.c d", "srv_a_b_c_d"},
		"unsafe srv":  {"my srv", "read", "my_srv_read"},
		"digit srv":   {"9srv", "read", "mcp9srv_read"},
	} {
		if got := toolName(tc.server, tc.tool); got != tc.want {
			t.Errorf("%s: toolName(%q, %q) = %q, want %q", name, tc.server, tc.tool, got, tc.want)
		}
	}
	if got := toolName("srv", strings.Repeat("a", 100)); len(got) != 64 {
		t.Fatalf("truncated name = %d bytes, want 64", len(got))
	}
	if got := toolName("9srv", strings.Repeat("a", 100)); len(got) != 64 || got[0] == '9' {
		t.Fatalf("digit-prefixed truncated name = %q", got[:8])
	}
}

// A server that never answers must not hold up the others, the status page,
// or the change that removes it.
func TestHangingServerBlocksNothing(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); slow.Close() })
	srv, _ := mcpServer(t, 2)
	reg := NewRegistry(nil, "nusashell", "test", nil)
	t.Cleanup(reg.Close)
	good := External{Name: "srv", Transport: enum.MCPHTTP, URL: srv.URL}
	start := time.Now()
	reg.Load(context.Background(), []External{{Name: "slow", Transport: enum.MCPHTTP, URL: slow.URL}, good})
	waitStatus(t, reg, "srv", func(st ExternalStatus) bool { return st.Connected })
	if st := waitStatus(t, reg, "slow", func(ExternalStatus) bool { return true }); st.Connected || st.Error != "" {
		t.Fatalf("slow server verdict = %+v, want still starting", st)
	}
	reg.Load(context.Background(), []External{good})
	if got := reg.Status(); len(got) != 1 || !got[0].Connected {
		t.Fatalf("status after removal = %+v", got)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("a hanging server held the registry for %s", took)
	}
}
