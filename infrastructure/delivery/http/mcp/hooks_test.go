package httpmcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// hookCatalog is a built-in server whose one tool counts its runs and answers
// what the test scripted.
type hookCatalog struct {
	calls int
	res   mcp.Result
	err   error
}

func (h *hookCatalog) catalog() deliverymcp.Catalog {
	return deliverymcp.Catalog{
		Name:  "echo",
		Tools: []mcp.Tool{{Name: "say", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(_ context.Context, _ string, tool string, _ json.RawMessage) (mcp.Result, error) {
			if tool != "say" {
				return mcp.Result{}, errors.New("no such tool")
			}
			h.calls++
			return h.res, h.err
		},
	}
}

func hookRouter(t *testing.T, d Deps) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), d)
	return r
}

func postHookCall(t *testing.T, r *gin.Engine, ctx context.Context, token, tool, args string) (mcp.Result, int) {
	t.Helper()
	body := `{"tool":` + strconvQuote(tool) + `,"arguments":` + args + `}`
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/echo", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var res mcp.Result
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("result body: %v (%s)", err, w.Body)
		}
	}
	return res, w.Code
}

func strconvQuote(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// TestHooksBlockReturnsFailedResultAndSkipsTheTool pins ADR-0023 §8's relay
// hook: a refusal is the call's failed result, and the tool never runs — the
// guard runs first and an unknown tool runs neither.
func TestHooksBlockReturnsFailedResultAndSkipsTheTool(t *testing.T) {
	cat := &hookCatalog{res: mcp.TextResult("ran")}
	grants := deliverymcp.NewGrants()
	var hooked []string
	r := hookRouter(t, Deps{
		Grants:   grants,
		Catalogs: []deliverymcp.Catalog{cat.catalog()},
		Hooks: func(_ context.Context, turn context.Context, convID, server, tool string, args json.RawMessage) (string, func(string, bool) string) {
			hooked = append(hooked, convID+"|"+server+"|"+tool+"|"+string(args))
			if turn != nil {
				t.Error("an owner token passes no turn context")
			}
			return "error: a PreToolUse hook blocked this call: relay says no", nil
		},
	})
	token := grants.Token("c_1")
	res, code := postHookCall(t, r, nil, token, "say", `{"x":1}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if !res.IsError || res.Text() != "error: a PreToolUse hook blocked this call: relay says no" {
		t.Fatalf("result = %+v", res)
	}
	if cat.calls != 0 {
		t.Fatalf("the tool ran %d times for a blocked call", cat.calls)
	}
	if len(hooked) != 1 || hooked[0] != `c_1|echo|say|{"x":1}` {
		t.Fatalf("hooks saw %v", hooked)
	}

	// The guard answers first: its refusal spends no hook. A contact-scoped
	// token of the built-in memory server — the one a restricted turn's grant
	// reaches.
	cat2 := &hookCatalog{res: mcp.TextResult("ran")}
	memory := cat2.catalog()
	memory.Name = "memory"
	memory.Tools = []mcp.Tool{{Name: "say", InputSchema: json.RawMessage(`{"type":"object"}`)}}
	var guardHooked bool
	r2 := hookRouter(t, Deps{
		Grants:   grants,
		Catalogs: []deliverymcp.Catalog{memory},
		Guard: func(context.Context, context.Context, string, string, json.RawMessage) string {
			return "error: tool not permitted"
		},
		Hooks: func(context.Context, context.Context, string, string, string, json.RawMessage) (string, func(string, bool) string) {
			guardHooked = true
			return "", nil
		},
	})
	rules := valueobject.AccessRules{
		MCPServers:  []string{"memory"},
		Tools:       []valueobject.AccessCategory{valueobject.AccessMemory},
		MemoryScope: valueobject.MemoryScopeOwner,
	}
	scoped, release := grants.ScopedToken(dservice.WithContactAccess(context.Background(), rules), "c_2")
	defer release()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/memory", strings.NewReader(`{"tool":"say","arguments":{}}`))
	req.Header.Set("Authorization", "Bearer "+scoped)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r2.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("guard POST = %d: %s", w.Code, w.Body)
	}
	var guarded mcp.Result
	if err := json.Unmarshal(w.Body.Bytes(), &guarded); err != nil {
		t.Fatal(err)
	}
	if !guarded.IsError || guarded.Text() != "error: tool not permitted" {
		t.Fatalf("guard refusal = %+v", guarded)
	}
	if guardHooked {
		t.Fatal("the hooks ran after the guard refused")
	}
	if cat2.calls != 0 {
		t.Fatalf("the tool ran %d times after the guard refused", cat2.calls)
	}

	// An unknown tool spends no hook either.
	r3 := hookRouter(t, Deps{
		Grants:   grants,
		Catalogs: []deliverymcp.Catalog{cat.catalog()},
		Hooks: func(context.Context, context.Context, string, string, string, json.RawMessage) (string, func(string, bool) string) {
			t.Error("hooks ran for an unknown tool")
			return "", nil
		},
	})
	if res, _ := postHookCall(t, r3, nil, token, "nope", `{}`); !res.IsError {
		t.Fatalf("unknown tool = %+v", res)
	}
}

// TestHooksAfterAppendsOneTextContent pins that what the post hooks add is
// one more text content on the same result; the tool's own content is not
// changed, a failed call adds nothing when the hooks say so, and the hook
// sees the output and the failure.
func TestHooksAfterAppendsOneTextContent(t *testing.T) {
	cat := &hookCatalog{res: mcp.TextResult("hello")}
	grants := deliverymcp.NewGrants()
	var seen []string
	r := hookRouter(t, Deps{
		Grants:   grants,
		Catalogs: []deliverymcp.Catalog{cat.catalog()},
		Hooks: func(context.Context, context.Context, string, string, string, json.RawMessage) (string, func(string, bool) string) {
			return "", func(output string, failed bool) string {
				seen = append(seen, output)
				if failed {
					return ""
				}
				return "added context"
			}
		},
	})
	res, _ := postHookCall(t, r, nil, grants.Token("c_1"), "say", `{}`)
	if len(res.Content) != 2 || res.Content[0].Type != "text" || res.Content[0].Text != "hello" || res.Content[1].Text != "added context" {
		t.Fatalf("content = %+v", res)
	}
	if len(seen) != 1 || seen[0] != "hello" {
		t.Fatalf("after saw %v", seen)
	}

	// A failed call: the hook is told failed, and nothing is appended when it
	// answers "".
	cat2 := &hookCatalog{res: mcp.ErrorResult("boom")}
	r2 := hookRouter(t, Deps{
		Grants:   grants,
		Catalogs: []deliverymcp.Catalog{cat2.catalog()},
		Hooks: func(context.Context, context.Context, string, string, string, json.RawMessage) (string, func(string, bool) string) {
			return "", func(output string, failed bool) string {
				if !failed {
					t.Errorf("failed = false for an error result (output %q)", output)
				}
				return ""
			}
		},
	})
	res, _ = postHookCall(t, r2, nil, grants.Token("c_1"), "say", `{}`)
	if len(res.Content) != 1 || !res.IsError || res.Content[0].Text != "boom" {
		t.Fatalf("failed content = %+v", res)
	}
}

// TestHooksCanceledRequestSkipsTheTool pins that a request whose context ends
// while the pre hooks run never starts the tool.
func TestHooksCanceledRequestSkipsTheTool(t *testing.T) {
	cat := &hookCatalog{res: mcp.TextResult("ran")}
	grants := deliverymcp.NewGrants()
	ctx, cancel := context.WithCancel(context.Background())
	r := hookRouter(t, Deps{
		Grants:   grants,
		Catalogs: []deliverymcp.Catalog{cat.catalog()},
		Hooks: func(callCtx, _ context.Context, _, _, _ string, _ json.RawMessage) (string, func(string, bool) string) {
			// The request ends while the hook runs.
			cancel()
			return "", nil
		},
	})
	res, _ := postHookCall(t, r, ctx, grants.Token("c_1"), "say", `{}`)
	if cat.calls != 0 {
		t.Fatalf("the tool ran %d times for a canceled request", cat.calls)
	}
	if !res.IsError {
		t.Fatalf("result = %+v, want a failed result", res)
	}
}
