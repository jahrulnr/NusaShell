package httpmcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// A contact-scoped token reaches only the built-in servers its rules
// delegate, per request. The browser server delegates on the browser and
// network categories alone — no mcpServers entry, no host reach; which
// browser a call drives is the catalog's per-call decision. Memory needs
// owner memory, and media — like every built-in but memory and browser —
// is refused even when the grant names it. The owner token is suspended
// while any scope lives, a released scope is a 401, and the owner token
// works again after. Catalogs are test echoes only.
func TestScopedGrantEnforcesMCPPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	grants := deliverymcp.NewGrants()
	var memoryCalls, browserCalls, mediaCalls int
	echo := func(name string, calls *int) deliverymcp.Catalog {
		return deliverymcp.Catalog{
			Name:  name,
			Tools: []mcp.Tool{{Name: "ping", InputSchema: json.RawMessage(`{"type":"object"}`)}},
			Call: func(_ context.Context, convID, tool string, args json.RawMessage) (mcp.Result, error) {
				*calls++
				return mcp.TextResult(convID + " " + name + " " + tool), nil
			},
		}
	}
	r := gin.New()
	Register(r.Group("/api"), Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{
		echo("browser", &browserCalls), echo("memory", &memoryCalls), echo("media", &mediaCalls),
	}})
	srv := httptest.NewServer(r)
	defer srv.Close()

	do := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	ownerToken := grants.Token("c_1")

	// Full-host owner grant narrowed only by its daily quota: every
	// category holds, so the browser server delegates and the turn drives
	// the owner's own browser.
	hostRules := valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessExec,
			valueobject.AccessNetwork, valueobject.AccessSendFiles, valueobject.AccessBrowser, valueobject.AccessMemory,
		},
		MCPServers:  []string{"*"},
		Folders:     []string{"*"},
		Projects:    []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: valueobject.MemoryScopeOwner,
		TurnsPerDay: 5,
	}
	hostToken, releaseHost := grants.ScopedToken(
		dservice.WithContactAccess(context.Background(), hostRules), "c_1")

	// A limited contact holding browser+network: the bundled browser
	// delegates on those two categories alone; memory without owner scope
	// and media — a built-in with ambient owner privileges — stay refused.
	limitedRules := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessBrowser, valueobject.AccessNetwork},
		MCPServers: []string{"media"},
	}
	limitedToken, releaseLimited := grants.ScopedToken(
		dservice.WithContactAccess(context.Background(), limitedRules), "c_1")

	// Limited scope: browser lists and calls; memory and media are refused
	// on both verbs and their handlers never run.
	if w := do(http.MethodGet, "/api/mcp/browser", limitedToken, ""); w.Code != http.StatusOK {
		t.Fatalf("limited GET browser = %d, want 200: %s", w.Code, w.Body.String())
	}
	if w := do(http.MethodPost, "/api/mcp/browser", limitedToken, `{"tool":"ping","arguments":{}}`); w.Code != http.StatusOK {
		t.Fatalf("limited POST browser = %d: %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/mcp/memory", "/api/mcp/media"} {
		if w := do(http.MethodGet, path, limitedToken, ""); w.Code != http.StatusForbidden {
			t.Fatalf("limited GET %s = %d, want 403", path, w.Code)
		}
		if w := do(http.MethodPost, path, limitedToken, `{"tool":"ping","arguments":{}}`); w.Code != http.StatusForbidden {
			t.Fatalf("limited POST %s = %d, want 403", path, w.Code)
		}
	}
	if browserCalls != 1 || memoryCalls != 0 || mediaCalls != 0 {
		t.Fatalf("catalog calls = browser:%d memory:%d media:%d, want 1,0,0", browserCalls, memoryCalls, mediaCalls)
	}

	// Host scope: browser lists and calls.
	if w := do(http.MethodGet, "/api/mcp/browser", hostToken, ""); w.Code != http.StatusOK {
		t.Fatalf("host GET browser = %d: %s", w.Code, w.Body.String())
	}
	if w := do(http.MethodPost, "/api/mcp/browser", hostToken, `{"tool":"ping","arguments":{}}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "c_1") {
		t.Fatalf("host POST browser = %d: %s", w.Code, w.Body.String())
	}
	if browserCalls != 2 {
		t.Fatalf("browser calls = %d, want 2", browserCalls)
	}
	// The quota-narrowed host grant is still a scoped contact: media is a
	// built-in with ambient owner privileges, so it stays refused there too.
	if w := do(http.MethodGet, "/api/mcp/media", hostToken, ""); w.Code != http.StatusForbidden {
		t.Fatalf("host GET media = %d, want 403", w.Code)
	}

	// The owner token is suspended while any scope lives.
	if w := do(http.MethodGet, "/api/mcp/browser", ownerToken, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("owner token during scope = %d, want 401", w.Code)
	}

	releaseLimited()
	releaseHost()
	if w := do(http.MethodGet, "/api/mcp/browser", limitedToken, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("released limited token = %d, want 401", w.Code)
	}
	if w := do(http.MethodGet, "/api/mcp/browser", hostToken, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("released host token = %d, want 401", w.Code)
	}
	if w := do(http.MethodGet, "/api/mcp/browser", ownerToken, ""); w.Code != http.StatusOK {
		t.Fatalf("owner token after release = %d, want 200", w.Code)
	}
	if w := do(http.MethodPost, "/api/mcp/media", ownerToken, `{"tool":"ping","arguments":{}}`); w.Code != http.StatusOK {
		t.Fatalf("owner POST media = %d: %s", w.Code, w.Body.String())
	}
	if mediaCalls != 1 {
		t.Fatalf("media calls = %d, want 1", mediaCalls)
	}
}
