package job

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
	textgeneratecontent "github.com/jahrulnr/nusashell/infrastructure/service/core/text/generatecontent"
	textmessages "github.com/jahrulnr/nusashell/infrastructure/service/core/text/messages"
	textresponses "github.com/jahrulnr/nusashell/infrastructure/service/core/text/responses"
)

// wireCapture is an httptest provider that records each request body and
// answers with the minimal completed response for one wire style.
type wireCapture struct {
	bodies [][]byte
}

func (c *wireCapture) server(t *testing.T, style enum.Style) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c.bodies = append(c.bodies, raw)
		w.Header().Set("Content-Type", "application/json")
		var resp any
		switch style {
		case enum.StyleMessages:
			resp = map[string]any{
				"id": "msg_1", "type": "message", "role": "assistant",
				"content":     []any{map[string]any{"type": "text", "text": "ok"}},
				"stop_reason": "end_turn",
				"usage":       map[string]any{"input_tokens": 10, "output_tokens": 5},
			}
		case enum.StyleResponses:
			resp = map[string]any{
				"id": "resp_1", "status": "completed",
				"output": []any{map[string]any{
					"type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": "ok"}},
				}},
				"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
			}
		case enum.StyleGenerateContent:
			resp = map[string]any{
				"candidates": []any{map[string]any{
					"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "ok"}}},
					"finishReason": "STOP",
				}},
				"usageMetadata": map[string]any{"promptTokenCount": 10, "candidatesTokenCount": 5},
			}
		default:
			resp = map[string]any{
				"id": "chatcmpl-x", "object": "chat.completion", "created": 0, "model": "m1",
				"choices": []any{map[string]any{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": "ok"},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
}

// toolsBlock returns the raw `tools` member of a captured request — the
// bytes a provider actually reads — for byte-level comparison.
func toolsBlock(t *testing.T, body []byte) json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("request body not JSON: %v", err)
	}
	tools, ok := m["tools"]
	if !ok {
		t.Fatal("request carries no tools member")
	}
	return tools
}

// toolNamesOnWire extracts every declared tool name from a captured
// request regardless of the adapter's declaration shape.
func toolNamesOnWire(t *testing.T, tools json.RawMessage) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if n, ok := x["name"].(string); ok {
				names[n] = true
			}
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	var v any
	if err := json.Unmarshal(tools, &v); err != nil {
		t.Fatal(err)
	}
	walk(v)
	return names
}

// The deferred-MCP contract at the wire: for every text adapter, the
// serialized tools[] must be byte-identical whether the room's Extra set
// is empty, gains a server, loses it again, or only rewords a
// description — and it must carry mcp_search/mcp_call while no external
// ref ever appears. Turn and fold share roomToolSchemas, so this covers
// both declaration paths.
func TestMCPWireToolsAreByteStableAcrossExtraChanges(t *testing.T) {
	summary := mustSummaryTool(t)
	ping := extToolFor(t, "srv", "srv_ping", `{"type":"object","properties":{"host":{"type":"string"}},"required":["host"]}`, "pong", enum.MCPHTTP)
	reworded, err := valueobject.NewToolSchema("srv_ping", "external srv_ping on srv — v2", json.RawMessage(`{"type":"object","properties":{"host":{"type":"string"}},"required":["host"]}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	pingV2 := &extTool{schema: reworded.WithExternalMCPServer("srv", enum.MCPHTTP), text: "pong"}

	baseTools := map[string]dservice.Tool{"read_file": fatTool{schema: allowlistSchema(t, "read_file")}}
	scenarios := []struct {
		name   string
		extra  stubExtra
		hasExt bool
	}{
		{name: "no external servers"},
		{name: "server added", extra: stubExtra{tools: []dservice.Tool{ping}}, hasExt: true},
		{name: "server removed", extra: stubExtra{}},
		{name: "description-only change", extra: stubExtra{tools: []dservice.Tool{pingV2}}, hasExt: true},
	}

	adapters := []struct {
		name  string
		style enum.Style
		svc   func() dservice.TextModelService
	}{
		{"completion", enum.StyleCompletion, func() dservice.TextModelService { return textcompletion.New(coretext.Options{}) }},
		{"messages", enum.StyleMessages, func() dservice.TextModelService { return textmessages.New(coretext.Options{}) }},
		{"responses", enum.StyleResponses, func() dservice.TextModelService { return textresponses.New(coretext.Options{}) }},
		{"generatecontent", enum.StyleGenerateContent, func() dservice.TextModelService { return textgeneratecontent.New(coretext.Options{}) }},
	}

	for _, ad := range adapters {
		t.Run(ad.name, func(t *testing.T) {
			var baseline []byte
			for i, sc := range scenarios {
				capture := &wireCapture{}
				srv := capture.server(t, ad.style)
				defer srv.Close()

				driver := EnvironmentBundle{Tools: baseTools, Extra: sc.extra}
				conv, err := aggregate.NewConversation("room")
				if err != nil {
					t.Fatal(err)
				}
				set := roomToolSchemas(t.Context(), conv, driver, summary, false)
				conv.SetTools(set.wire)
				u, err := entity.NewMessage(enum.RoleUser, "hi")
				if err != nil {
					t.Fatal(err)
				}
				conv.Append(u)

				prov, err := aggregate.NewProvider("gw", "stub", srv.URL, ad.style)
				if err != nil {
					t.Fatal(err)
				}
				prov.SetCredential(valueobject.NewAPIKeyCredential("wire-test-key"))
				prov.DisableStream()
				model, err := entity.NewModel("m1")
				if err != nil {
					t.Fatal(err)
				}
				handler := func(event.TurnEvent) {}
				reply, err := ad.svc().Send(t.Context(), conv, &prov, "", "", model, handler)
				conv.ApplyReply(reply)
				if err != nil {
					t.Fatalf("%s send: %v", sc.name, err)
				}
				if len(capture.bodies) != 1 {
					t.Fatalf("%s: %d requests captured, want 1", sc.name, len(capture.bodies))
				}
				tools := toolsBlock(t, capture.bodies[0])
				names := toolNamesOnWire(t, tools)
				for _, want := range []string{dservice.ToolMCPSearch, dservice.ToolMCPCall} {
					if !names[want] {
						t.Fatalf("%s/%s: wire missing %q: %v", ad.name, sc.name, want, names)
					}
				}
				if names["srv_ping"] {
					t.Fatalf("%s/%s: external ref leaked onto the wire", ad.name, sc.name)
				}
				if i == 0 {
					baseline = append([]byte(nil), tools...)
					continue
				}
				if string(tools) != string(baseline) {
					t.Fatalf("%s/%s: tools[] bytes differ from baseline\nbaseline: %s\ngot:      %s", ad.name, sc.name, baseline, tools)
				}
			}
		})
	}
}
