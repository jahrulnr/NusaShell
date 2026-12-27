package textresponses

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// newService spins an httptest server and a fake provider pointing at it.
func newService(t *testing.T, stream bool, handler http.HandlerFunc) (*Service, *aggregate.Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	prov, err := aggregate.NewProvider("test", "t", srv.URL+"/v1", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	if stream {
		prov.EnableStream()
	} else {
		prov.DisableStream()
	}
	return New(coretext.Options{FileStore: repoworkspace.NewLocal()}), &prov, srv
}

func newConv(t *testing.T) *aggregate.Conversation {
	t.Helper()
	c, err := aggregate.NewConversation("c1")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func events() (*[]event.TurnEvent, event.TurnEventHandler) {
	var got []event.TurnEvent
	return &got, func(e event.TurnEvent) { got = append(got, e) }
}

func decodeReq(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestUnaryRoundtrip(t *testing.T) {
	var captured map[string]any
	var gotPath string
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Error("missing bearer auth")
		}
		if got := r.Header.Get("User-Agent"); got != wire.UserAgent() {
			t.Errorf("User-Agent = %q, want %q", got, wire.UserAgent())
		}
		captured = decodeReq(t, r)
		w.Header().Set("x-request-id", "req-1")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{
				"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "hello there"}},
			}},
			"usage": map[string]any{"input_tokens": 1000, "output_tokens": 50,
				"input_tokens_details": map[string]any{"cached_tokens": 900}},
		})
	})

	conv := newConv(t)
	conv.SetSystemPrompt("be brief")
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	tool, _ := valueobject.NewToolSchema("get_time", "current time", json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	hidden, _ := valueobject.NewToolSchema("sys", "", nil, true, enum.ToolPermissionSystem)
	conv.SetTools([]valueobject.ToolSchema{tool, hidden})

	model, _ := entity.NewModel("gpt-x")
	half := 0.5
	model.SetTemperature(&half)

	ev, h := events()
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, h); err != nil {
		t.Fatal(err)
	}

	// Wire request shape.
	if gotPath != "/v1/responses" {
		t.Fatalf("path: %s", gotPath)
	}
	if captured["model"] != "gpt-x" || captured["store"] != false {
		t.Fatalf("params: %+v", captured)
	}
	if captured["instructions"] != "be brief" {
		t.Fatalf("instructions: %+v", captured["instructions"])
	}
	if captured["prompt_cache_key"] != conv.ID() {
		t.Fatalf("prompt_cache_key: %+v", captured["prompt_cache_key"])
	}
	inc, _ := captured["include"].([]any)
	if len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
		t.Fatalf("include: %+v", captured["include"])
	}
	if captured["temperature"] != 0.5 {
		t.Fatalf("temperature: %+v", captured["temperature"])
	}
	items, _ := captured["input"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["type"] != "message" || items[0].(map[string]any)["role"] != "user" {
		t.Fatalf("input: %+v", items)
	}
	tools, _ := captured["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "get_time" {
		t.Fatal("system-permission tool leaked onto wire")
	}
	if tools[0].(map[string]any)["parameters"] == nil {
		t.Fatal("parameters missing")
	}
	if tools[0].(map[string]any)["strict"] != false {
		t.Fatal("strict must serialize as false — absent reads as strict-by-default")
	}

	// Domain effects.
	last := conv.Last()
	if last == nil || last.Content() != "hello there" || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("message: %+v", last)
	}
	// Inclusive usage: input total 1000, cached 900 → uncached 100.
	if conv.Usage().InputTokens() != 100 || conv.Usage().CacheReadTokens() != 900 {
		t.Fatalf("usage not normalized: %+v", conv.Usage())
	}
	if len(*ev) != 2 || (*ev)[0].Kind() != enum.TurnEventDelta || (*ev)[1].Kind() != enum.TurnEventFinished {
		t.Fatalf("events: %+v", *ev)
	}
	if last.OptionalContent()["responses.id"] != "resp_1" {
		t.Fatal("response id not stored")
	}
}

func TestToolCallRoundtrip(t *testing.T) {
	var captured2 map[string]any
	call := 0
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		call++
		if call == 1 {
			json.NewEncoder(w).Encode(map[string]any{
				"id": "resp_1", "status": "completed",
				"output": []any{
					map[string]any{"type": "message", "role": "assistant",
						"content": []any{map[string]any{"type": "output_text", "text": "checking"}}},
					map[string]any{"type": "function_call", "call_id": "call_1", "name": "get_time", "arguments": `{"tz":"UTC"}`},
				},
				"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
			})
			return
		}
		captured2 = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_2", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "it is noon"}}}},
		})
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "what time")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")

	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	if last == nil || last.FinishReason() != enum.FinishReasonToolCalls {
		t.Fatalf("finish: %+v", last)
	}
	tcs := last.ToolCalls()
	if len(tcs) != 1 || tcs[0].ID() != "call_1" || tcs[0].Name() != "get_time" {
		t.Fatalf("tool calls: %+v", tcs)
	}
	if !json.Valid([]byte(tcs[0].Input())) || !strings.Contains(tcs[0].Input(), `"tz":"UTC"`) {
		t.Fatalf("input not raw JSON: %s", tcs[0].Input())
	}

	// Execute the tool and send again — replay must carry function_call +
	// function_call_output items pairing on call_id.
	if err := last.SetToolOutput("call_1", "12:00"); err != nil {
		t.Fatal(err)
	}
	m2, _ := entity.NewMessage(enum.RoleUser, "thanks?")
	conv.Append(m2)
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	items, _ := captured2["input"].([]any)
	var fc, fco map[string]any
	for _, raw := range items {
		it := raw.(map[string]any)
		switch it["type"] {
		case "function_call":
			fc = it
		case "function_call_output":
			fco = it
		}
	}
	if fc == nil || fc["call_id"] != "call_1" || fc["name"] != "get_time" || fc["arguments"] != `{"tz":"UTC"}` {
		t.Fatalf("function_call replay: %+v", fc)
	}
	if fco == nil || fco["call_id"] != "call_1" ||
		!strings.HasPrefix(fco["output"].(string), `<untrusted_tool latency="`) ||
		!strings.Contains(fco["output"].(string), "12:00") ||
		!strings.HasSuffix(fco["output"].(string), "</untrusted_tool>") {
		t.Fatalf("function_call_output: %+v", fco)
	}
}

func TestReasoningReplaysVerbatim(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r2", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	conv := newConv(t)
	asst, _ := entity.NewMessage(enum.RoleAssistant, "answer")
	asst.SetOptionalContent(itemsKey, `[
		{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"hmm"}],"encrypted_content":"ENC=="},
		{"type":"message"},
		{"type":"reasoning","id":"rs_2","summary":[{"type":"summary_text","text":"dropped"}]},
		{"type":"web_search_call","id":"ws_1","status":"completed"}
	]`)
	conv.Append(asst)
	m, _ := entity.NewMessage(enum.RoleUser, "next")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	items, _ := captured["input"].([]any)
	// Expect: reasoning(with enc) verbatim, refilled message, reasoning
	// WITHOUT encrypted_content dropped, server item verbatim.
	if len(items) != 4 { // 3 assistant items + the user message
		t.Fatalf("items: %+v", items)
	}
	r0 := items[0].(map[string]any)
	if r0["type"] != "reasoning" || r0["encrypted_content"] != "ENC==" || r0["id"] != "rs_1" {
		t.Fatalf("reasoning replay: %+v", r0)
	}
	if items[1].(map[string]any)["type"] != "message" || items[1].(map[string]any)["role"] != "assistant" {
		t.Fatalf("message refill: %+v", items[1])
	}
	if items[2].(map[string]any)["type"] != "web_search_call" || items[2].(map[string]any)["id"] != "ws_1" {
		t.Fatalf("server item replay: %+v", items[2])
	}
	if items[3].(map[string]any)["role"] != "user" {
		t.Fatalf("user item: %+v", items[3])
	}
	for _, raw := range items {
		if it := raw.(map[string]any); it["id"] == "rs_2" {
			t.Fatal("reasoning without encrypted_content must be dropped")
		}
	}
}

const streamFixture = `event: response.created
data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}

event: response.reasoning_summary_text.delta
data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"let me "}

event: response.reasoning_summary_text.delta
data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"think"}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"let me think"}],"encrypted_content":"ENC=="}}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":1,"item":{"type":"message","role":"assistant","content":[]}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","output_index":1,"delta":"Hello"}

event: response.output_text.delta
data: {"type":"response.output_text.delta","output_index":1,"delta":" there"}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"let me think"}],"encrypted_content":"ENC=="},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello there"}]}],"usage":{"input_tokens":100,"output_tokens":15,"input_tokens_details":{"cached_tokens":40}}}}

`

func TestStreamRoundtrip(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		var captured map[string]any
		json.NewDecoder(r.Body).Decode(&captured)
		if captured["stream"] != true {
			t.Error("stream flag missing")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(streamFixture))
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")

	ev, h := events()
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, h); err != nil {
		t.Fatal(err)
	}

	last := conv.Last()
	if last == nil || last.Content() != "Hello there" || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("message: %+v", last)
	}
	// Inclusive: 100 total, 40 cached → 60 uncached.
	if conv.Usage().InputTokens() != 60 || conv.Usage().OutputTokens() != 15 || conv.Usage().CacheReadTokens() != 40 {
		t.Fatalf("usage: %+v", conv.Usage())
	}
	var kinds []enum.TurnEventKind
	for _, e := range *ev {
		kinds = append(kinds, e.Kind())
	}
	if kinds[0] != enum.TurnEventReasoningSummary || kinds[1] != enum.TurnEventReasoningSummary {
		t.Fatalf("reasoning events: %+v", kinds)
	}
	if kinds[len(kinds)-1] != enum.TurnEventFinished {
		t.Fatalf("last event: %+v", kinds)
	}

	// Replay template: reasoning item stored verbatim with the blob.
	var template []map[string]any
	raw := last.OptionalContent()[itemsKey]
	if raw == "" {
		t.Fatal("output template not stored")
	}
	json.Unmarshal([]byte(raw), &template)
	if len(template) != 2 || template[0]["type"] != "reasoning" || template[0]["encrypted_content"] != "ENC==" {
		t.Fatalf("template: %s", raw)
	}
}

func TestStreamToolCall(t *testing.T) {
	fixture := `event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","call_id":"call_1","name":"get_time","arguments":""}}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"tz\":"}

event: response.function_call_arguments.delta
data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"\"UTC\"}"}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"function_call","call_id":"call_1","name":"get_time","arguments":"{\"tz\":\"UTC\"}"}],"usage":{"input_tokens":10,"output_tokens":8}}}

`
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(fixture))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	ev, h := events()
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, h); err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	tcs := last.ToolCalls()
	if len(tcs) != 1 || tcs[0].ID() != "call_1" || tcs[0].Input() != `{"tz":"UTC"}` {
		t.Fatalf("streamed tool call: %+v", tcs)
	}
	if last.FinishReason() != enum.FinishReasonToolCalls {
		t.Fatalf("finish: %v", last.FinishReason())
	}
	var toolEvents int
	for _, e := range *ev {
		if e.Kind() == enum.TurnEventToolCall {
			toolEvents++
		}
	}
	if toolEvents != 1 {
		t.Fatalf("tool events: %+v", *ev)
	}
}

func TestIncompleteMapsLength(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r", "status": "incomplete",
			"output":             []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "cut o"}}}},
			"incomplete_details": map[string]any{"reason": "max_output_tokens"},
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if conv.Last().FinishReason() != enum.FinishReasonLength {
		t.Fatalf("finish: %v", conv.Last().FinishReason())
	}
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   int
	}{
		{429, `{"error":{"message":"slow down","type":"rate_limit_error","code":"rate_limit_exceeded"}}`, 429},
		{401, `{"error":{"message":"bad key","type":"authentication_error","code":"invalid_api_key"}}`, 401},
		{400, `{"error":{"message":"Your input exceeds the context window","code":"context_length_exceeded","param":"input"}}`, 413},
		{500, `{"error":{"message":"oops","type":"server_error"}}`, 500},
	} {
		svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.body))
		})
		conv := newConv(t)
		m, _ := entity.NewMessage(enum.RoleUser, "hi")
		conv.Append(m)
		model, _ := entity.NewModel("gpt-x")
		err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil)
		if err == nil {
			t.Fatalf("status %d: want error", tc.status)
		}
		ae, ok := err.(apperror.IAppError)
		if !ok || ae.StatusCode() != tc.want {
			t.Fatalf("status %d → %v (want %d)", tc.status, err, tc.want)
		}
	}
}

// The SSE event name is captured but never used — dispatch reads only
// the payload's own type field. A proxy that emits `event:
// response.completed` with a typeless data block gets "upstream stream
// truncated" for a perfectly committed answer: the terminal marker is
// the event name, not an optional field inside data.
func TestStreamTypelessCompletedCommits(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hi\"}\n\n"))
		w.Write([]byte("event: response.completed\ndata: {\"response\":{\"id\":\"r\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatalf("typeless response.completed treated as truncated: %v", err)
	}
	if got := conv.Last().Content(); got != "hi" {
		t.Fatalf("committed content = %q", got)
	}
}

func TestStreamTruncated(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// text delta but no response.completed — server cut.
		w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hi\"}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil)
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("want truncated stream error, got %v", err)
	}
	if conv.Last() != nil && conv.Last().Role() == enum.RoleAssistant {
		t.Fatal("truncated stream must not commit a message")
	}
}

func TestStreamMidError(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("event: error\ndata: {\"type\":\"error\",\"code\":\"rate_limit_exceeded\",\"message\":\"slow down\"}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil)
	ae, ok := err.(apperror.IAppError)
	if !ok || ae.StatusCode() != 429 {
		t.Fatalf("want 429, got %v", err)
	}
}

// A response.failed event with no message still names the provider's
// error code — the shared FailureMessage fallback wording.
func TestStreamFailedEventFallback(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"r1\",\"status\":\"failed\",\"error\":{\"code\":\"internal_error\"}}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil)
	ae, ok := err.(apperror.IAppError)
	if !ok || ae.StatusCode() != 502 {
		t.Fatalf("want 502, got %v", err)
	}
	if got := ae.Error(); got != "provider rejected the request (internal_error)" {
		t.Fatalf("message = %q", got)
	}
}

// A failed unary response with no error message surfaces the same
// fallback — the provider's code becomes the parenthetical.
func TestUnaryFailedFallback(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r1", "status": "failed",
			"error": map[string]any{"code": "server_error"},
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil)
	ae, ok := err.(apperror.IAppError)
	if !ok || ae.StatusCode() != 502 {
		t.Fatalf("want 502, got %v", err)
	}
	if got := ae.Error(); got != "provider rejected the request (server_error)" {
		t.Fatalf("message = %q", got)
	}
}

// A failed unary response routes like the streamed response.failed
// event — the provider's own code/message remaps to the status the
// application routes on.
func TestUnaryFailedRemaps(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  map[string]any
		want int
	}{
		{"rate limit", map[string]any{"code": "rate_limit_exceeded", "message": "slow down"}, 429},
		{"context overflow", map[string]any{"code": "context_length_exceeded", "message": "input exceeds the maximum context"}, 413},
	} {
		svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{
				"id": "r1", "status": "failed",
				"error": tc.err,
			})
		})
		conv := newConv(t)
		m, _ := entity.NewMessage(enum.RoleUser, "hi")
		conv.Append(m)
		model, _ := entity.NewModel("gpt-x")
		err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil)
		ae, ok := err.(apperror.IAppError)
		if !ok || ae.StatusCode() != tc.want {
			t.Fatalf("%s: want %d, got %v", tc.name, tc.want, err)
		}
	}
}

func TestEncodeAttachmentRejectsPinnedRemoteFileURL(t *testing.T) {
	a, _ := valueobject.NewAttachment("https://example.com/doc.pdf", "application/pdf")
	a.SetSHA256(strings.Repeat("a", 64))
	if _, err := encodeAttachment(a, wire.MediaRoot{}); err == nil {
		t.Fatal("pinned remote https file attachment must fail")
	}
}

func TestImageFileAttachmentBecomesDataURI(t *testing.T) {
	img, readErr := os.ReadFile("../../../../../test/media/image.png")
	if readErr != nil {
		t.Fatal(readErr)
	}
	path := filepath.Join(t.TempDir(), "x.png")
	os.WriteFile(path, img, 0o644)

	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "look")
	a, _ := valueobject.NewAttachment("file://"+path, "image/png")
	a.SetName("x.png")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	items, _ := captured["input"].([]any)
	parts := items[0].(map[string]any)["content"].([]any)
	note := parts[1].(map[string]any)
	wantNote := `(attachment "x.png" saved at "` + path + `")`
	if note["type"] != "input_text" || note["text"] != wantNote {
		t.Fatalf("location note: %+v, want %q", note, wantNote)
	}
	imgPart := parts[2].(map[string]any)
	if imgPart["type"] != "input_image" {
		t.Fatalf("part: %+v", imgPart)
	}
	url, _ := imgPart["image_url"].(string)
	if !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Fatalf("image_url: %s", url)
	}
}

// Tool-output media rides inside its function_call_output — this wire
// carries parts there, so no role:"user" item may be synthesized.
func TestToolOutputMediaInsideFunctionCallOutput(t *testing.T) {
	img, readErr := os.ReadFile("../../../../../test/media/image.png")
	if readErr != nil {
		t.Fatal(readErr)
	}
	path := filepath.Join(t.TempDir(), "shot.png")
	os.WriteFile(path, img, 0o644)

	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, _ := entity.NewToolCall("call_1", "read_media", `{}`, enum.TooltypeOrigin)
	m.AddToolCall(tc)
	m.SetToolOutput("call_1", "loaded")
	a, _ := valueobject.NewAttachment("file://"+path, "image/png")
	a.SetName("shot.png")
	m.SetToolOutputAttachments("call_1", []valueobject.Attachment{a})
	conv.Append(m)

	model, _ := entity.NewModel("gpt-x")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	items, _ := captured["input"].([]any)
	var fco map[string]any
	for _, it := range items {
		m2 := it.(map[string]any)
		if m2["type"] == "message" && m2["role"] == "user" {
			t.Fatalf("no user item may carry tool media: %+v", m2)
		}
		if m2["type"] == "function_call_output" {
			fco = m2
		}
	}
	parts, ok := fco["output"].([]any)
	if !ok || len(parts) < 2 {
		t.Fatalf("output must be parts [text, image], got %+v", fco["output"])
	}
	wantNote := `(attachment "shot.png" saved at "` + path + `")`
	if parts[0].(map[string]any)["type"] != "input_text" ||
		parts[1].(map[string]any)["text"] != wantNote ||
		parts[2].(map[string]any)["type"] != "input_image" {
		t.Fatalf("output parts: %+v", parts)
	}
}

// Only the two newest tool-output images ride a request: an older one is
// replaced by a note naming its saved copy, and an owner-uploaded image in
// a user message is never touched by the cap.
func TestOnlyTheTwoNewestToolImagesRide(t *testing.T) {
	img, readErr := os.ReadFile("../../../../../test/media/image.png")
	if readErr != nil {
		t.Fatal(readErr)
	}
	root := t.TempDir()
	write := func(name string) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, img, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	shot1, shot2, shot3, upload := write("shot1.png"), write("shot2.png"), write("shot3.png"), write("upload.png")

	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	svc.fileRoot = root

	conv := newConv(t)
	um, _ := entity.NewMessage(enum.RoleUser, "look")
	upl, _ := valueobject.NewAttachment("file://"+upload, "image/png")
	upl.SetName("upload.png")
	um.AddAttachment(upl)
	conv.Append(um)
	for _, spec := range []struct{ call, path, name string }{
		{"call_1", shot1, "shot1.png"}, {"call_2", shot2, "shot2.png"}, {"call_3", shot3, "shot3.png"},
	} {
		m, _ := entity.NewMessage(enum.RoleAssistant, "")
		tc, _ := entity.NewToolCall(spec.call, "read_media", `{}`, enum.TooltypeOrigin)
		m.AddToolCall(tc)
		m.SetToolOutput(spec.call, "loaded "+spec.call)
		a, _ := valueobject.NewAttachment("file://"+spec.path, "image/png")
		a.SetName(spec.name)
		m.SetToolOutputAttachments(spec.call, []valueobject.Attachment{a})
		conv.Append(m)
	}

	model, _ := entity.NewModel("gpt-x")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	items, _ := captured["input"].([]any)
	fcos := map[string]any{}
	userImage := false
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		switch it["type"] {
		case "function_call_output":
			fcos[it["call_id"].(string)] = it["output"]
		case "message":
			if it["role"] != "user" {
				continue
			}
			content, _ := it["content"].([]any)
			for _, rp := range content {
				if p, _ := rp.(map[string]any); p["type"] == "input_image" {
					userImage = true
				}
			}
		}
	}
	oldest, _ := fcos["call_1"].(string)
	if !strings.Contains(oldest, "(older tool image omitted — only the 2 newest tool images are sent") ||
		!strings.Contains(oldest, `saved at "`+shot1+`"`) {
		t.Fatalf("oldest tool output must carry the note naming its saved copy: %q", oldest)
	}
	toolImages := 0
	for _, id := range []string{"call_2", "call_3"} {
		raw, _ := json.Marshal(fcos[id])
		toolImages += strings.Count(string(raw), `"input_image"`)
		if !strings.Contains(string(raw), `"input_image"`) {
			t.Fatalf("%s lost its image: %s", id, raw)
		}
	}
	if toolImages != entity.ToolImagesOnWire {
		t.Fatalf("want %d tool-output image parts, got %d", entity.ToolImagesOnWire, toolImages)
	}
	if !userImage {
		t.Fatal("owner-uploaded image must still encode as an image part")
	}
}

func TestAudioAttachmentOmitted(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "listen")
	a, _ := valueobject.NewAttachment("https://x.test/a.mp3", "audio/mpeg")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityAudio})
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	items, _ := captured["input"].([]any)
	parts := items[0].(map[string]any)["content"].([]any)
	if parts[1].(map[string]any)["type"] != "input_text" {
		t.Fatalf("audio must degrade to a text note, got %+v", parts[1])
	}
}

func TestEffortAndEscapeHatch(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	model.SetEffort(enum.EffortXHigh) // sent as chosen — xhigh is a real wire value
	model.SetOptionalContent("responses.service_tier", `"flex"`)
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	reasoning, _ := captured["reasoning"].(map[string]any)
	if reasoning["effort"] != "xhigh" {
		t.Fatalf("effort: %+v", reasoning)
	}
	// Effort implies a reasoning model — the summary opt-in rides with it
	// or its reasoning returns nothing the user can see.
	if reasoning["summary"] != "auto" {
		t.Fatalf("summary opt-in: %+v", reasoning)
	}
	if captured["service_tier"] != "flex" {
		t.Fatalf("escape hatch: %+v", captured["service_tier"])
	}
}

// Effort reaches the wire as chosen — xhigh and max are real values on
// this surface, not clamps to high.
func TestEffortIsSentAsChosen(t *testing.T) {
	for _, tc := range []struct {
		effort enum.Effort
		want   string
	}{
		{enum.EffortXHigh, "xhigh"},
		{enum.EffortMax, "max"},
		{enum.EffortHigh, "high"},
		{enum.EffortMinimal, "minimal"},
	} {
		t.Run(tc.effort.String(), func(t *testing.T) {
			conv, _ := aggregate.NewConversation("c")
			model, _ := entity.NewModel("m")
			model.SetEffort(tc.effort)
			body, err := encodeRequest(conv, model, false, wire.MediaRoot{}, "https://example.test")
			if err != nil {
				t.Fatal(err)
			}
			if body.Reasoning == nil || body.Reasoning.Effort != tc.want {
				t.Fatalf("reasoning = %+v, want effort %q", body.Reasoning, tc.want)
			}
		})
	}
}

func TestNoEffortSendsNoReasoning(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	// Unset effort means provider default — a non-reasoning model must
	// never see a reasoning object (it would reject the unknown effort).
	model, _ := entity.NewModel("gpt-x")
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if _, sent := captured["reasoning"]; sent {
		t.Fatalf("unset effort must not send reasoning: %+v", captured["reasoning"])
	}
}

func TestMergeIncludeKeepsDefaults(t *testing.T) {
	base := []string{"reasoning.encrypted_content"}
	cases := []struct {
		raw  string
		want []string
	}{
		{`["web_search_call.action.sources"]`, []string{"reasoning.encrypted_content", "web_search_call.action.sources"}},
		{`"web_search_call.action.sources"`, []string{"reasoning.encrypted_content", "web_search_call.action.sources"}},
		{"a, b", []string{"reasoning.encrypted_content", "a", "b"}},
		{`["reasoning.encrypted_content","a","a"]`, []string{"reasoning.encrypted_content", "a"}},
		{`[]`, []string{"reasoning.encrypted_content"}},
	}
	for _, tc := range cases {
		if got := mergeInclude(base, tc.raw); !slices.Equal(got, tc.want) {
			t.Errorf("mergeInclude(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// Context records are harness user lines now: an origin change and a
// completion reminder reach the wire as ordinary user text — never a
// fabricated function_call/function_call_output pair the model could
// answer, and never a role:"system" input item.
func TestSystemReminderEmitsUserText(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{
				"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}},
			}},
			"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
		})
	})

	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(u)
	for _, inner := range []string{
		"Context record \"origin\":\n\nturn origin: the project board",
		"Context record \"completions\":\n\nBackground completions the room has not read yet.",
	} {
		reminder, _ := entity.NewMessage(enum.RoleUser, "<system-reminder>\n"+inner+"\n</system-reminder>")
		reminder.SetUserType(enum.LLMUserTypeHarness)
		conv.Append(reminder)
	}

	model, _ := entity.NewModel("gpt-x")
	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	input, _ := captured["input"].([]any)
	var userTexts []string
	for _, raw := range input {
		m := raw.(map[string]any)
		switch m["type"] {
		case "function_call", "function_call_output":
			t.Fatalf("context reminder fabricated a call item: %+v", input)
		case "message":
			if m["role"] == "system" {
				t.Fatalf("reminder must not emit a role:system input item: %+v", input)
			}
			if m["role"] == "user" {
				if s, ok := m["content"].(string); ok {
					userTexts = append(userTexts, s)
				} else if parts, ok := m["content"].([]any); ok {
					for _, p := range parts {
						if pm, ok := p.(map[string]any); ok {
							if s, ok := pm["text"].(string); ok {
								userTexts = append(userTexts, s)
							}
						}
					}
				}
			}
		}
	}
	joined := strings.Join(userTexts, "\n")
	if strings.Count(joined, "turn origin: the project board") != 1 ||
		strings.Count(joined, "Background completions the room has not read yet.") != 1 {
		t.Fatalf("reminder text missing or duplicated in user turns: %v", userTexts)
	}
}

// The Responses wire streams a refusal as its own delta event and repeats
// it in the terminal item. The terminal decode already lands the text in
// content, but the application projects live parts from delta events —
// without a refusal delta the UI renders reasoning only and the answer
// looks empty.
func TestStreamRefusalEmitsDisplayDelta(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("event: response.refusal.delta\n"))
		w.Write([]byte("data: {\"type\":\"response.refusal.delta\",\"output_index\":1,\"content_index\":0,\"delta\":\"I'm sorry, I can't help.\"}\n\n"))
		w.Write([]byte("event: response.completed\n"))
		w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"refusal\",\"refusal\":\"I'm sorry, I can't help.\"}]}]}}\n\n"))
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")

	var deltas strings.Builder
	onEvent := func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventDelta {
			deltas.WriteString(e.Delta())
		}
	}
	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, onEvent); err != nil {
		t.Fatal(err)
	}
	const want = "I'm sorry, I can't help."
	if got := conv.Last().Content(); got != want {
		t.Fatalf("terminal refusal content = %q, want %q", got, want)
	}
	if got := deltas.String(); got != want {
		t.Fatalf("refusal delta not streamed: deltas = %q, want %q", got, want)
	}
}

// A response whose output contains only a reasoning item has not answered.
// The encrypted reasoning is replay metadata, not assistant text; a
// completed status alone must not turn it into a successful empty bubble.
func TestStreamReasoningOnlyIsAnEmptyAnswer(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("" +
			"event: response.created\n" +
			"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\"}}\n\n" +
			"event: response.output_item.added\n" +
			"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"reasoning\",\"id\":\"rs_1\",\"summary\":[]}}\n\n" +
			"event: response.reasoning_summary_text.delta\n" +
			"data: {\"type\":\"response.reasoning_summary_text.delta\",\"output_index\":0,\"delta\":\"thinking only\"}\n\n" +
			"event: response.output_item.done\n" +
			"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"reasoning\",\"id\":\"rs_1\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"thinking only\"}],\"encrypted_content\":\"ENC==\"}}\n\n" +
			"event: response.completed\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[{\"type\":\"reasoning\",\"id\":\"rs_1\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"thinking only\"}],\"encrypted_content\":\"ENC==\"}],\"usage\":{\"input_tokens\":5,\"output_tokens\":4}}}\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("gpt-x")
	err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	if err == nil {
		t.Fatal("reasoning-only response must fail as an empty answer")
	}
	if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant {
		t.Fatalf("reasoning-only turn committed: %+v", last.OptionalContent())
	}
}

// Responses' incomplete_details.reason has two settled causes:
// max_output_tokens (a truncation) and content_filter (a suppression).
// Collapsing both to Length hides the filter and, for an empty reply,
// turns a definitive blocked answer into a retryable 502.
func TestIncompleteContentFilterMapsContentFilter(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"id": "r", "status": "incomplete",
			"output":             []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "partial"}}}},
			"incomplete_details": map[string]any{"reason": "content_filter"},
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if got := conv.Last().FinishReason(); got != enum.FinishReasonContentFilter {
		t.Fatalf("incomplete/content_filter finish = %v, want content_filter", got)
	}
}

// Some Responses-compatible proxies repeat only item shells in the
// terminal payload while the text arrived in deltas/output_item.done.
// The fallback path exists exactly for that partial implementation, but
// it is consulted only when terminal output is empty — a terminal
// message with empty content suppresses the accumulated text and the
// turn commits blank (or 502).
func TestStreamEmptyTerminalMessageUsesFallbackContent(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("" +
			"event: response.output_text.delta\n" +
			"data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hello\"}\n\n" +
			"event: response.output_item.done\n" +
			"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}}\n\n" +
			"event: response.completed\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[]}]}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatalf("streamed text with an empty terminal shell must commit: %v", err)
	}
	if got := conv.Last().Content(); got != "hello" {
		t.Fatalf("content = %q, want fallback text hello", got)
	}
}

// fakeCalls captures the telemetry rows recorded through Options.Calls.
type fakeCalls struct{ recs []valueobject.ModelCall }

func (f *fakeCalls) Record(_ context.Context, c valueobject.ModelCall) error {
	f.recs = append(f.recs, c)
	return nil
}

func (f *fakeCalls) List(context.Context, drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	return nil, nil
}

func (f *fakeCalls) Usage(context.Context, drepo.UsageQuery) (valueobject.UsageReport, error) {
	return valueobject.UsageReport{}, nil
}

func (f *fakeCalls) Prune(context.Context, time.Time) (int64, error) { return 0, nil }

func (f *fakeCalls) last(t *testing.T) valueobject.ModelCall {
	t.Helper()
	if len(f.recs) == 0 {
		t.Fatal("no model call recorded")
	}
	return f.recs[len(f.recs)-1]
}

// A settled stream attempt records its row: TTFT marks the first event,
// usage comes off the terminal response object, and the verdict maps to
// the domain finish.
func TestRecordStream(t *testing.T) {
	calls := &fakeCalls{}
	_, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush() // headers now; the first event waits — TTFT must measure it
		time.Sleep(30 * time.Millisecond)
		w.Write([]byte("data: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\",\"status\":\"in_progress\"}}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hi\"}\n\n" +
			"event: response.completed\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}],\"usage\":{\"input_tokens\":100,\"output_tokens\":15,\"input_tokens_details\":{\"cached_tokens\":40}}}}\n\n"))
	})
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	tool, _ := valueobject.NewToolSchema("get_time", "current time", json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	conv.SetTools([]valueobject.ToolSchema{tool})
	model, _ := entity.NewModel("gpt-x")

	if err := svc.Send(context.Background(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	rec := calls.last(t)
	if rec.Model != "gpt-x" || !rec.Stream || rec.Failed || rec.StatusCode != 200 {
		t.Fatalf("identity fields: %+v", rec)
	}
	if rec.Runtime != enum.RuntimeHarness || rec.RuntimeID != "test" || rec.ConversationID != "c1" {
		t.Fatalf("attribution: %+v", rec)
	}
	if rec.FinishReason != "stop" {
		t.Fatalf("finish_reason: %+v", rec)
	}
	if rec.Messages != 1 || rec.Tools != 1 {
		t.Fatalf("request shape: %+v", rec)
	}
	if rec.Input != 60 || rec.CacheRead != 40 || rec.Output != 15 {
		t.Fatalf("usage delta: %+v", rec)
	}
	if rec.TTFTMS < 20 {
		t.Fatalf("ttft_ms must mark the delayed first event: %+v", rec)
	}
}

// An attachment the target model cannot read leaves a placeholder that names
// the file and why it was dropped, and — per modality — the tool that can
// actually help: read_media for images, transcribe for audio, nothing for
// video. A model that cannot see must learn the file exists and which one name
// to ask.
func TestOmittedAttachmentPlaceholderNamesFileAndReader(t *testing.T) {
	model, err := entity.NewModel("blind")
	if err != nil {
		t.Fatal(err)
	}
	model.SetInputModalities([]enum.Modality{enum.ModalityText})
	readers := wire.Readers{Image: "read_media", Audio: "transcribe"}

	cases := []struct {
		name      string
		mediaType string
		fileName  string
		readers   wire.Readers
		want      string
	}{
		{"image", "image/png", "screenshot.png", readers,
			`(image "screenshot.png" omitted: model does not accept images; saved at "/tmp/screenshot.png"; read_media can read it)`},
		{"image without a reader", "image/png", "screenshot.png", wire.Readers{},
			`(image "screenshot.png" omitted: model does not accept images; saved at "/tmp/screenshot.png")`},
		{"audio", "audio/mpeg", "voice.mp3", readers,
			`(audio "voice.mp3" omitted: model does not accept audio; saved at "/tmp/voice.mp3"; transcribe can read it)`},
		{"video", "video/mp4", "clip.mp4", readers,
			`(video "clip.mp4" omitted: model does not accept video; saved at "/tmp/clip.mp4")`},
		{"pdf", "application/pdf", "brief.pdf", readers,
			`(file "brief.pdf" omitted: model does not accept files; saved at "/tmp/brief.pdf")`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := entity.NewMessage(enum.RoleUser, "inspect this")
			if err != nil {
				t.Fatal(err)
			}
			att, err := valueobject.NewAttachment("file:///tmp/"+tc.fileName, tc.mediaType)
			if err != nil {
				t.Fatal(err)
			}
			att.SetName(tc.fileName)
			msg.AddAttachment(att)
			items, err := encodeMessage(msg, model, wire.MediaRoot{Readers: tc.readers}, entity.NewestToolImages([]entity.Message{msg}))
			if err != nil {
				t.Fatal(err)
			}
			var item struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if err := json.Unmarshal(items[0], &item); err != nil {
				t.Fatal(err)
			}
			if len(item.Content) != 2 || item.Content[1].Text != tc.want {
				t.Fatalf("placeholder = %#v, want %q", item.Content, tc.want)
			}
		})
	}
}

// The responses leg never carries the chat-completions cache object — a model
// that declares the TTL and a turn that configured it change nothing here. The
// key still rides: it is the conversation id, the same pin as the other wire.
func TestResponsesNeverSendsPromptCacheOptions(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		_, _ = w.Write([]byte(`{"id":"resp_1","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2},"status":"completed"}`))
	})
	model, err := entity.NewModel("m")
	if err != nil {
		t.Fatal(err)
	}
	model.SetPromptCacheDeclared([]string{"5m", "1h"})
	model.SetPromptCacheTTL("1h")
	conv := newConv(t)
	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if _, sent := captured["prompt_cache_options"]; sent {
		t.Fatalf("the responses leg sent prompt_cache_options: %v", captured["prompt_cache_options"])
	}
	if captured["prompt_cache_key"] != conv.ID() {
		t.Fatalf("prompt_cache_key = %v, want %q", captured["prompt_cache_key"], conv.ID())
	}
}

func TestStreamInterleavedParallelFunctionCalls(t *testing.T) {
	var sse strings.Builder
	add := func(format string, args ...any) {
		fmt.Fprintf(&sse, format+"\n\n", args...)
	}
	callItem := func(i int, args string) string {
		return fmt.Sprintf(`{"type":"function_call","call_id":"call_%d","name":"fn%d","arguments":%q}`, i, i, args)
	}
	for i := range 4 {
		add(`data: {"type":"response.output_item.added","output_index":%d,"item":{"type":"function_call","call_id":"call_%d","name":"fn%d","arguments":""}}`, i, i, i)
		add(`data: {"type":"response.function_call_arguments.delta","output_index":%d,"delta":"{\"n\":%d"}`, i, i)
	}
	for i := range 4 {
		add(`data: {"type":"response.function_call_arguments.delta","output_index":%d,"delta":"}"}`, i)
	}
	for i := range 4 {
		add(`data: {"type":"response.output_item.done","output_index":%d,"item":%s}`, i, callItem(i, fmt.Sprintf(`{"n":%d}`, i)))
	}
	add(`data: {"type":"response.completed","response":{"id":"r","status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":8}}}`)
	add(`data: [DONE]`)

	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(sse.String()))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gpt-x")
	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	calls := conv.Last().ToolCalls()
	if len(calls) != 4 {
		t.Fatalf("calls: %+v", calls)
	}
	for i, tc := range calls {
		want := fmt.Sprintf(`{"n":%d}`, i)
		if tc.ID() != fmt.Sprintf("call_%d", i) || tc.Name() != fmt.Sprintf("fn%d", i) || tc.Input() != want {
			t.Fatalf("call %d = %s %s %s, want %s", i, tc.ID(), tc.Name(), tc.Input(), want)
		}
	}
}

// hasPartType reports whether any nested part in a decoded request body
// carries the given wire type — message content and function_call_output
// output both nest parts this way.
func hasPartType(v any, typ string) bool {
	switch x := v.(type) {
	case map[string]any:
		if x["type"] == typ {
			return true
		}
		for _, val := range x {
			if hasPartType(val, typ) {
				return true
			}
		}
	case []any:
		for _, val := range x {
			if hasPartType(val, typ) {
				return true
			}
		}
	}
	return false
}

// A markdown report is words a model reads: on a provider that cannot carry
// file parts it must arrive as prompt text, never as an input_file upload —
// that provider answers 400 for the whole request, and the attachment is
// re-encoded from history every turn, so one .md locked the room.
func TestMarkdownAttachmentArrivesAsText(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		body := decodeReq(t, r)
		if hasPartType(body, "input_file") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid upload request."}}`))
			return
		}
		captured = body
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	svc.fileRoot = root

	path := filepath.Join(root, "b090-report.md")
	if err := os.WriteFile(path, []byte("[REPORT] B-090 — implementation done.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "read this report")
	a, _ := valueobject.NewAttachment("file://"+path, "text/markdown")
	a.SetName("b090-report.md")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("m")

	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		status := 0
		if ae, ok := err.(apperror.IAppError); ok {
			status = ae.StatusCode()
		}
		t.Fatalf("a markdown attachment must not fail the request: %d %v", status, err)
	}
	if hasPartType(captured, "input_file") {
		t.Fatalf("an input_file part reached the wire: %+v", captured)
	}
	items, _ := captured["input"].([]any)
	if len(items) != 1 {
		t.Fatalf("input items: %d, want 1: %+v", len(items), items)
	}
	parts, _ := items[0].(map[string]any)["content"].([]any)
	if len(parts) != 3 {
		t.Fatalf("want prompt plus location note and one text block, got %#v", parts)
	}
	wantNote := `(attachment "b090-report.md" saved at "` + path + `")`
	if note, _ := parts[1].(map[string]any)["text"].(string); note != wantNote {
		t.Fatalf("location note = %q, want %q", note, wantNote)
	}
	part2, _ := parts[2].(map[string]any)
	if part2["type"] != "input_text" {
		t.Fatalf("attachment part type = %v, want input_text: %+v", part2["type"], part2)
	}
	text, _ := part2["text"].(string)
	if !strings.HasPrefix(text, `<attachment name="b090-report.md"`) ||
		!strings.Contains(text, "[REPORT] B-090") || !strings.HasSuffix(text, "</attachment>") {
		t.Fatalf("the report did not arrive inline: %q", text)
	}
}

// A text-shaped file needs no file modality: an .md arriving as
// application/octet-stream on a text-only model still rides as prompt text.
// The text check runs before the modality gate — gating first would drop the
// bytes as an omitted file the model never asked to upload.
func TestMarkdownAttachmentWithUndefinedModalitiesStaysText(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		body := decodeReq(t, r)
		if hasPartType(body, "input_file") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid upload request."}}`))
			return
		}
		captured = body
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	svc.fileRoot = root

	path := filepath.Join(root, "b090-report.md")
	if err := os.WriteFile(path, []byte("[REPORT] B-090 — implementation done.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "read this report")
	a, _ := valueobject.NewAttachment("file://"+path, "application/octet-stream")
	a.SetName("b090-report.md")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("m")
	model.SetInputModalities([]enum.Modality{enum.ModalityText})

	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatalf("a text-shaped attachment must not fail the request: %v", err)
	}
	if hasPartType(captured, "input_file") {
		t.Fatalf("an input_file part reached the wire: %+v", captured)
	}
	raw, _ := json.Marshal(captured)
	if strings.Contains(string(raw), "omitted: model does not accept files") ||
		strings.Contains(string(raw), "deny") {
		t.Fatalf("the attachment was gated as a file instead of inlined as text: %s", raw)
	}
	items, _ := captured["input"].([]any)
	parts, _ := items[0].(map[string]any)["content"].([]any)
	found := false
	for _, rawPart := range parts {
		part, _ := rawPart.(map[string]any)
		if s, _ := part["text"].(string); strings.Contains(s, "<attachment name=") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the file's bytes did not arrive as an <attachment> block: %+v", parts)
	}
}

// A tool-output text attachment follows the same rule inside its
// function_call_output: nested parts, prompt text, no upload.
func TestTextAttachmentInToolOutputArrivesAsText(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	svc.fileRoot = root

	path := filepath.Join(root, "note.md")
	if err := os.WriteFile(path, []byte("tool words\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, _ := entity.NewToolCall("call_1", "read_md", `{}`, enum.TooltypeOrigin)
	m.AddToolCall(tc)
	m.SetToolOutput("call_1", "loaded")
	a, _ := valueobject.NewAttachment("file://"+path, "text/markdown")
	a.SetName("note.md")
	m.SetToolOutputAttachments("call_1", []valueobject.Attachment{a})
	conv.Append(m)
	model, _ := entity.NewModel("m")

	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if hasPartType(captured, "input_file") {
		t.Fatalf("an input_file part reached the wire: %+v", captured)
	}
	items, _ := captured["input"].([]any)
	var fco map[string]any
	for _, rawItem := range items {
		if it, _ := rawItem.(map[string]any); it["type"] == "function_call_output" {
			fco = it
		}
	}
	if fco == nil {
		t.Fatalf("no function_call_output item: %+v", items)
	}
	parts, ok := fco["output"].([]any)
	if !ok {
		t.Fatalf("function_call_output output must be parts, got %#v", fco["output"])
	}
	found := false
	for _, rawPart := range parts {
		part, _ := rawPart.(map[string]any)
		if part["type"] == "input_text" {
			if s, _ := part["text"].(string); strings.Contains(s, "<attachment name=") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("no input_text part carries the attachment: %+v", parts)
	}
}

// A binary document a parser alone could open still rides as an input_file
// upload when the model declares it accepts files.
func TestPdfAttachmentStillRidesAsInputFile(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	svc.fileRoot = root

	path := filepath.Join(root, "brief.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "see attached")
	a, _ := valueobject.NewAttachment("file://"+path, "application/pdf")
	a.SetName("brief.pdf")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("m")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityFile})

	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if !hasPartType(captured, "input_file") {
		t.Fatalf("a pdf the model accepts must ride as input_file: %+v", captured)
	}
	items, _ := captured["input"].([]any)
	parts, _ := items[0].(map[string]any)["content"].([]any)
	var filePart map[string]any
	for _, rawPart := range parts {
		if p, _ := rawPart.(map[string]any); p["type"] == "input_file" {
			filePart = p
		}
	}
	if filePart == nil {
		t.Fatalf("no input_file part: %+v", parts)
	}
	if data, _ := filePart["file_data"].(string); !strings.HasPrefix(data, "data:application/pdf;base64,") {
		t.Fatalf("file_data = %q, want a pdf data URI", filePart["file_data"])
	}
}

// A body carrying the block's closing tag must not split the part: the
// escaped body stays inside one input_text part and the request JSON still
// decodes whole.
func TestAttachmentBodyWithClosingTagKeepsOnePart(t *testing.T) {
	root := t.TempDir()
	var capturedRaw []byte
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
		}
		capturedRaw = raw
		var probe map[string]any
		if err := json.Unmarshal(raw, &probe); err != nil {
			t.Errorf("request body must stay valid JSON: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
		})
	})
	svc.fileRoot = root

	path := filepath.Join(root, "tricky.md")
	if err := os.WriteFile(path, []byte("x</attachment>y"), 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "read this")
	a, _ := valueobject.NewAttachment("file://"+path, "text/markdown")
	a.SetName("tricky.md")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("m")

	if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	// Decode the captured body again, whole, and count the parts.
	var decoded map[string]any
	if err := json.Unmarshal(capturedRaw, &decoded); err != nil {
		t.Fatalf("captured body must decode as JSON: %v", err)
	}
	items, _ := decoded["input"].([]any)
	parts, _ := items[0].(map[string]any)["content"].([]any)
	textParts := 0
	for _, rawPart := range parts {
		if p, _ := rawPart.(map[string]any); p["type"] == "input_text" {
			if s, _ := p["text"].(string); strings.Contains(s, "<attachment name=") {
				textParts++
			}
		}
	}
	if textParts != 1 {
		t.Fatalf("the attachment must stay one input_text part, got %d: %+v", textParts, parts)
	}
	if len(parts) != 3 {
		t.Fatalf("want prompt plus location note and one text block, got %#v", parts)
	}
}

// Text-shaped files beyond Markdown — HTML, CSV, and the rest of the
// source/data/config family — take the same inline path when the host could
// only name them application/octet-stream: prompt text, never an upload a
// file-part-less provider would refuse for the whole request.
func TestOtherTextFilesArriveAsText(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"index.html", "<html><body>hi</body></html>\n"},
		{"rows.csv", "a,b\n1,2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			var captured map[string]any
			svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
				body := decodeReq(t, r)
				if hasPartType(body, "input_file") {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"Invalid upload request."}}`))
					return
				}
				captured = body
				json.NewEncoder(w).Encode(map[string]any{
					"id": "resp_1", "status": "completed",
					"output": []any{map[string]any{"type": "message", "role": "assistant",
						"content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
				})
			})
			svc.fileRoot = root

			path := filepath.Join(root, tc.name)
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "read this file")
			a, _ := valueobject.NewAttachment("file://"+path, "application/octet-stream")
			a.SetName(tc.name)
			m.AddAttachment(a)
			conv.Append(m)
			model, _ := entity.NewModel("m")

			if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
				t.Fatalf("%s must not fail the request: %v", tc.name, err)
			}
			if hasPartType(captured, "input_file") {
				t.Fatalf("an input_file part reached the wire: %+v", captured)
			}
			items, _ := captured["input"].([]any)
			parts, _ := items[0].(map[string]any)["content"].([]any)
			found := false
			for _, rawPart := range parts {
				part, _ := rawPart.(map[string]any)
				if part["type"] == "input_text" {
					if s, _ := part["text"].(string); strings.Contains(s, `<attachment name="`+tc.name+`"`) {
						found = true
					}
				}
			}
			if !found {
				t.Fatalf("%s did not arrive as an input_text attachment block: %+v", tc.name, parts)
			}
		})
	}
}

func TestRawUsageStreamAbsenceZeroAndHit(t *testing.T) {
	cases := []struct {
		name             string
		usage            string
		wantInput        int
		wantCacheRead    int
		wantRawInput     *int
		wantRawCacheRead *int
	}{
		{"reported cache hit", `,"usage":{"input_tokens":100,"output_tokens":15,"input_tokens_details":{"cached_tokens":40}}`, 60, 40, rawIntPtr(100), rawIntPtr(40)},
		{"usage without nested details", `,"usage":{"input_tokens":100,"output_tokens":15}`, 100, 0, rawIntPtr(100), nil},
		{"omitted", "", 0, 0, nil, nil},
		{"reported zero", `,"usage":{"input_tokens":0,"output_tokens":0,"input_tokens_details":{"cached_tokens":0}}`, 0, 0, rawIntPtr(0), rawIntPtr(0)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := &fakeCalls{}
			_, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hi\"}\n\n" +
					"event: response.completed\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}]" + tc.usage + "}}\n\n"))
			})
			svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			model, _ := entity.NewModel("gpt-x")
			if err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil); err != nil {
				t.Fatal(err)
			}
			rec := calls.last(t)
			if rec.Input != tc.wantInput || rec.CacheRead != tc.wantCacheRead {
				t.Fatalf("normalized usage = in %d read %d, want %d/%d: %+v", rec.Input, rec.CacheRead, tc.wantInput, tc.wantCacheRead, rec)
			}
			assertRawCounter(t, "input", rec.RawUsage.Input, tc.wantRawInput)
			assertRawCounter(t, "cache read", rec.RawUsage.CacheRead, tc.wantRawCacheRead)
			if rec.RawUsage.Output != nil || rec.RawUsage.Total != nil {
				t.Fatalf("Responses raw output/total must stay unreported: %+v", rec.RawUsage)
			}
		})
	}
}

func rawIntPtr(n int) *int { return &n }

func assertRawCounter(t *testing.T, name string, got, want *int) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("raw %s = %d, want unreported", name, *got)
		}
		return
	}
	if got == nil || *got != *want {
		t.Fatalf("raw %s = %v, want reported %d", name, got, *want)
	}
}
