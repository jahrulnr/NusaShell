package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appmcp "github.com/jahrulnr/nusashell/application/mcp"
	httpmcp "github.com/jahrulnr/nusashell/infrastructure/delivery/http/mcp"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
	"github.com/jahrulnr/nusashell/migration"
)

// docsMCP is an owner's MCP server over HTTP with one tool.
func docsMCP(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     *json.RawMessage `json:"id"`
			Method string           `json:"method"`
			Params struct {
				Arguments struct {
					ID string `json:"id"`
				} `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "docs", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "lookup", "description": "Look up a document",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []string{"id"}}}}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "document " + req.Params.Arguments.ID}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// The whole path an agent takes to a server added after its session opened:
// the agent runs the shipped relay, which asks the server, which takes in the
// store another process wrote, connects, and runs the tool. The agent's own
// server list stays the one it opened with, and turning the server off ends
// its reach at once.
func TestAgentReachesAnMCPServerAddedDuringItsSession(t *testing.T) {
	nusashellBin, fakeBin := skillE2EBinaries(t)
	base := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(base, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	secrets, err := reposecret.New(filepath.Join(base, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	registry := toolmcp.NewRegistry(nil, "nusashell-owner-mcp-e2e", "0", nil)
	t.Cleanup(registry.Close)
	repo := repomcpserver.New(db, secrets)
	servers := appmcp.New(repo, mcpRuntime{registry}, nil, nil)
	cli := appmcp.New(repo, nil, nil, nil) // `nusashell mcp add` in another process

	grants := deliverymcp.NewGrants()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	httpmcp.Register(router.Group("/api"), httpmcp.Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{deliverymcp.OwnerMCP(servers)}})
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()

	agent, err := aggregate.NewAgent("fake-owner-mcp", "Fake", fakeBin, nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(agent.ID()); err != nil {
		t.Fatal(err)
	}
	rt := serviceagent.New(serviceagent.Options{ClientName: "nusashell-owner-mcp-e2e", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	launch := deliverymcp.Launch{Exec: nusashellBin, URL: httpServer.URL, Grants: grants}
	in := dservice.AgentPrompt{Agent: &agent, Conversation: conv, Workspace: base,
		MCPServers: []dservice.MCPServer{launch.Server(conv.ID(), deliverymcp.OwnerMCPServer)}}

	const call = `mcp-call owner_mcp call {"ref":"docs_lookup","arguments":{"id":"A1"}}`
	if got := skillE2ETurn(t, rt, &in, call); !strings.Contains(got, `mcp error: unknown tool ref "docs_lookup"`) {
		t.Fatalf("before the server exists: %q", got)
	}
	added, err := cli.Create(t.Context(), appmcp.Input{Name: "docs", Transport: "http", URL: docsMCP(t)})
	if err != nil {
		t.Fatal(err)
	}
	if got := skillE2ETurn(t, rt, &in, `mcp-call owner_mcp search {"query":"document"}`); !strings.Contains(got, `"ref": "docs_lookup"`) || !strings.Contains(got, `"state": "connected"`) {
		t.Fatalf("search right after the add: %q", got)
	}
	if got := mcpPayload(t, skillE2ETurn(t, rt, &in, call), "mcp result: "); got != "document A1" {
		t.Fatalf("call = %q", got)
	}
	if _, err := cli.SetEnabled(t.Context(), added.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := skillE2ETurn(t, rt, &in, call); !strings.Contains(got, `mcp error: unknown tool ref "docs_lookup"`) {
		t.Fatalf("after the server was turned off: %q", got)
	}
}
