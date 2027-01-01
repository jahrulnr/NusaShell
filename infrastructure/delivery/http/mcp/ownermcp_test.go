package httpmcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appmcp "github.com/jahrulnr/nusashell/application/mcp"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

type ownerTool struct {
	schema valueobject.ToolSchema
	ran    []string
}

func (o *ownerTool) Schema() valueobject.ToolSchema { return o.schema }
func (o *ownerTool) Execute(ctx context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	o.ran = append(o.ran, dservice.ConversationID(ctx)+" "+call.Input())
	return dservice.ToolResult{Text: "found"}, nil
}
func (o *ownerTool) SearchLive(context.Context, string, int) appmcp.LiveCatalog {
	return appmcp.LiveCatalog{}
}
func (o *ownerTool) LiveTool(_ context.Context, ref string) (dservice.Tool, bool) {
	return o, ref == o.schema.Name()
}

// The owner's hooks judge the tool a forwarded call runs, under the name an
// agent would use for it in its own list, and a contact's grant never reaches
// the server.
func TestOwnerMCPCallIsJudgedAsItsTarget(t *testing.T) {
	s, err := valueobject.NewToolSchema("docs_lookup", "Look up", json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	tool := &ownerTool{schema: s.WithExternalMCPServer("docs", enum.MCPStdio).WithMCPTool("look.up")}
	grants := deliverymcp.NewGrants()
	var hooked []string
	r := hookRouter(t, Deps{
		Grants:   grants,
		Catalogs: []deliverymcp.Catalog{deliverymcp.OwnerMCP(tool)},
		Hooks: func(_, _ context.Context, _, server, tool string, args json.RawMessage) (string, func(string, bool) string) {
			hooked = append(hooked, server+"|"+tool+"|"+string(args))
			if strings.Contains(string(args), "secret") {
				return "blocked", nil
			}
			return "", nil
		},
	})
	post := func(token, body string) (mcp.Result, int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/mcp/owner_mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var res mcp.Result
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		return res, w.Code
	}
	token := grants.Token("c_1")
	for _, tc := range []struct{ args, want, hook string }{
		{`{"ref":"docs_lookup","arguments":{"id":"A1"}}`, "found", `docs|look.up|{"id":"A1"}`},
		{`{"ref":"docs_lookup","arguments":{"id":"secret"}}`, "blocked", `docs|look.up|{"id":"secret"}`},
		{`{"ref":"docs_lookup","arguments":{}}`, "invalid arguments for docs_lookup", `docs|look.up|{}`},
		{`{"ref":"gone","arguments":{}}`, `unknown tool ref "gone"`, `owner_mcp|call|{"ref":"gone","arguments":{}}`},
	} {
		hooked = nil
		res, code := post(token, `{"tool":"call","arguments":`+tc.args+`}`)
		if code != http.StatusOK || !strings.Contains(res.Text(), tc.want) || len(hooked) != 1 || hooked[0] != tc.hook {
			t.Errorf("%s = %d %q, hooks saw %v", tc.args, code, res.Text(), hooked)
		}
	}
	if len(tool.ran) != 1 || tool.ran[0] != `c_1 {"id":"A1"}` {
		t.Fatalf("the tool ran %v", tool.ran)
	}

	rules := valueobject.AccessRules{MCPServers: []string{"*"}, Tools: []valueobject.AccessCategory{valueobject.AccessNetwork}}
	scoped, release := grants.ScopedToken(dservice.WithContactAccess(context.Background(), rules), "c_2")
	defer release()
	if _, code := post(scoped, `{"tool":"search","arguments":{}}`); code != http.StatusForbidden {
		t.Fatalf("a contact's turn got %d", code)
	}
}
