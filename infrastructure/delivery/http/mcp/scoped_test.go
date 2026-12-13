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
// delegate, per request. The browser server is not an isolated capability —
// it exposes the owner's persistent profiles — so it delegates only under a
// full-host grant (here narrowed by quota alone); a limited contact naming
// browser+network is refused on both verbs and its handler never runs, as
// is memory without owner scope. The media server is refused even when the
// grant names it: no built-in outside memory and browser delegates to a
// scoped contact. The owner token is suspended while any scope lives, a
// released scope is a 401, and the owner token works again after. Catalogs
// are test echoes only.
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

	// Full-host owner grant narrowed only by its daily quota: AllowsHostExec
	// holds, so the browser server delegates.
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

	// A limited contact naming browser+network+media: no host exec, no
	// memory scope — all three servers fail closed.
	limitedRules := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessBrowser, valueobject.AccessNetwork},
		MCPServers: []string{"browser", "media"},
	}
	limitedToken, releaseLimited := grants.ScopedToken(
		dservice.WithContactAccess(context.Background(), limitedRules), "c_1")

	// Limited scope: browser, memory, and media are refused on both verbs
	// and no handler runs.
	for _, path := range []string{"/api/mcp/browser", "/api/mcp/memory", "/api/mcp/media"} {
		if w := do(http.MethodGet, path, limitedToken, ""); w.Code != http.StatusForbidden {
			t.Fatalf("limited GET %s = %d, want 403", path, w.Code)
		}
		if w := do(http.MethodPost, path, limitedToken, `{"tool":"ping","arguments":{}}`); w.Code != http.StatusForbidden {
			t.Fatalf("limited POST %s = %d, want 403", path, w.Code)
		}
	}
	if browserCalls != 0 || memoryCalls != 0 || mediaCalls != 0 {
		t.Fatalf("denied catalogs were invoked: browser=%d memory=%d media=%d", browserCalls, memoryCalls, mediaCalls)
	}

	// Host scope: browser and media list and call.
	if w := do(http.MethodGet, "/api/mcp/browser", hostToken, ""); w.Code != http.StatusOK {
		t.Fatalf("host GET browser = %d: %s", w.Code, w.Body.String())
	}
	if w := do(http.MethodPost, "/api/mcp/browser", hostToken, `{"tool":"ping","arguments":{}}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "c_1") {
		t.Fatalf("host POST browser = %d: %s", w.Code, w.Body.String())
	}
	if browserCalls != 1 {
		t.Fatalf("browser calls = %d, want 1", browserCalls)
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
