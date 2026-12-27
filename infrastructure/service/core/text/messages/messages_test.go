package textmessages

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/jpeg"
	"image/png"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	prov, err := aggregate.NewProvider("test", "t", srv.URL+"/v1", enum.StyleMessages)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-ant-test"))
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
		if r.Header.Get("x-api-key") != "sk-ant-test" {
			t.Error("missing x-api-key header")
		}
		if r.Header.Get("anthropic-version") == "" {
			t.Error("missing anthropic-version header")
		}
		if got := r.Header.Get("User-Agent"); got != wire.UserAgent() {
			t.Errorf("User-Agent = %q, want %q", got, wire.UserAgent())
		}
		captured = decodeReq(t, r)
		w.Header().Set("request-id", "req-1")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-x",
			"content":     []any{map[string]any{"type": "text", "text": "hello there"}},
			"stop_reason": "end_turn",
			"usage": map[string]any{"input_tokens": 100, "output_tokens": 50,
				"cache_read_input_tokens": 900, "cache_creation_input_tokens": 20},
		})
	})

	conv := newConv(t)
	conv.SetSystemPrompt("be brief")
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	tool, _ := valueobject.NewToolSchema("get_time", "current time", json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	hidden, _ := valueobject.NewToolSchema("sys", "", nil, true, enum.ToolPermissionSystem)
	conv.SetTools([]valueobject.ToolSchema{tool, hidden})

	model, _ := entity.NewModel("claude-x")
	half := 0.5
	model.SetTemperature(&half)

	ev, h := events()
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, h); err != nil {
		t.Fatal(err)
	}

	// Wire request shape.
	if gotPath != "/v1/messages" {
		t.Fatalf("path: %s", gotPath)
	}
	if captured["model"] != "claude-x" || captured["max_tokens"] != float64(defaultMaxTokens) {
		t.Fatalf("params: %+v", captured)
	}
	if captured["system"] != "be brief" {
		t.Fatalf("system: %+v", captured["system"])
	}
	if captured["temperature"] != 0.5 {
		t.Fatalf("temperature: %+v", captured["temperature"])
	}
	msgs, _ := captured["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["role"] != "user" {
		t.Fatalf("messages: %+v", msgs)
	}
	tools, _ := captured["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "get_time" {
		t.Fatal("system-permission tool leaked onto wire")
	}
	if tools[0].(map[string]any)["input_schema"] == nil {
		t.Fatal("input_schema missing")
	}

	// Domain effects.
	last := conv.Last()
	if last == nil || last.Content() != "hello there" || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("message: %+v", last)
	}
	// Disjoint usage: input_tokens is already uncached.
	if conv.Usage().InputTokens() != 100 || conv.Usage().CacheReadTokens() != 900 || conv.Usage().CacheWriteTokens() != 20 {
		t.Fatalf("usage not normalized: %+v", conv.Usage())
	}
	if len(*ev) != 2 || (*ev)[0].Kind() != enum.TurnEventDelta || (*ev)[1].Kind() != enum.TurnEventFinished {
		t.Fatalf("events: %+v", *ev)
	}
}

func TestMaxTokensOverride(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "role": "assistant",
			"content":     []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	mt := 4096
	model.SetMaxOutputTokens(&mt)
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if captured["max_tokens"] != float64(4096) {
		t.Fatalf("max_tokens: %+v", captured["max_tokens"])
	}
}

func TestToolUseRoundtrip(t *testing.T) {
	// First send: model returns a tool_use block.
	var captured2 map[string]any
	call := 0
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		call++
		if call == 1 {
			json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_1", "role": "assistant",
				"content": []any{
					map[string]any{"type": "text", "text": "checking"},
					map[string]any{"type": "tool_use", "id": "toolu_1", "name": "get_time", "input": map[string]any{"tz": "UTC"}},
				},
				"stop_reason": "tool_use",
				"usage":       map[string]any{"input_tokens": 10, "output_tokens": 5},
			})
			return
		}
		captured2 = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_2", "role": "assistant",
			"content":     []any{map[string]any{"type": "text", "text": "it is noon"}},
			"stop_reason": "end_turn",
		})
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "what time")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")

	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	if last == nil || last.FinishReason() != enum.FinishReasonToolCalls {
		t.Fatalf("finish: %+v", last)
	}
	tcs := last.ToolCalls()
	if len(tcs) != 1 || tcs[0].ID() != "toolu_1" || tcs[0].Name() != "get_time" {
		t.Fatalf("tool calls: %+v", tcs)
	}
	if !json.Valid([]byte(tcs[0].Input())) || !strings.Contains(tcs[0].Input(), `"tz":"UTC"`) {
		t.Fatalf("input not raw JSON: %s", tcs[0].Input())
	}

	// Execute the tool and send again — replay must carry tool_use +
	// tool_result, not a tool role.
	if err := last.SetToolOutput("toolu_1", "12:00"); err != nil {
		t.Fatal(err)
	}
	m2, _ := entity.NewMessage(enum.RoleUser, "thanks?")
	conv.Append(m2)
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	msgs, _ := captured2["messages"].([]any)
	var asst, toolResultTurn map[string]any
	for _, raw := range msgs {
		mm := raw.(map[string]any)
		if mm["role"] == "assistant" {
			asst = mm
		}
		if mm["role"] == "user" {
			if blocks, ok := mm["content"].([]any); ok {
				if b0, ok := blocks[0].(map[string]any); ok && b0["type"] == "tool_result" {
					toolResultTurn = mm
				}
			}
		}
	}
	if asst == nil {
		t.Fatal("assistant turn missing on replay")
	}
	blocks := asst["content"].([]any)
	if len(blocks) != 2 || blocks[1].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("assistant blocks: %+v", blocks)
	}
	tu := blocks[1].(map[string]any)
	if tu["id"] != "toolu_1" || tu["name"] != "get_time" {
		t.Fatalf("tool_use replay: %+v", tu)
	}
	if inp, ok := tu["input"].(map[string]any); !ok || inp["tz"] != "UTC" {
		t.Fatalf("tool_use input replay: %+v", tu["input"])
	}
	if toolResultTurn == nil {
		t.Fatal("tool_result user turn missing")
	}
	tr := toolResultTurn["content"].([]any)[0].(map[string]any)
	if tr["tool_use_id"] != "toolu_1" ||
		!strings.HasPrefix(tr["content"].(string), `<untrusted_tool latency="`) ||
		!strings.Contains(tr["content"].(string), "12:00") ||
		!strings.HasSuffix(tr["content"].(string), "</untrusted_tool>") {
		t.Fatalf("tool_result: %+v", tr)
	}
}

func TestInterruptedToolResult(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	conv := newConv(t)
	asst, _ := entity.NewMessage(enum.RoleAssistant, "calling")
	tc, _ := entity.NewToolCall("toolu_9", "exec", `{"cmd":"ls"}`, enum.TooltypeOrigin)
	asst.AddToolCall(tc) // no output — interrupted turn
	conv.Append(asst)
	m, _ := entity.NewMessage(enum.RoleUser, "next")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	found := false
	for _, raw := range msgs {
		blocks, _ := raw.(map[string]any)["content"].([]any)
		for _, b := range blocks {
			bb := b.(map[string]any)
			if bb["type"] == "tool_result" &&
				strings.HasPrefix(bb["content"].(string), "<untrusted_tool>\n(interrupted") &&
				strings.HasSuffix(bb["content"].(string), "</untrusted_tool>") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("interrupted tool_result placeholder missing: %+v", msgs)
	}
}

const streamFixture = `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","content":[],"usage":{"input_tokens":25,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"let me "}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"think"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG9"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hello"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":" there"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":25,"output_tokens":15,"cache_read_input_tokens":7}}

event: message_stop
data: {"type":"message_stop"}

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
	model, _ := entity.NewModel("claude-x")

	ev, h := events()
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, h); err != nil {
		t.Fatal(err)
	}

	last := conv.Last()
	if last == nil || last.Content() != "Hello there" || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("message: %+v", last)
	}
	if conv.Usage().InputTokens() != 25 || conv.Usage().OutputTokens() != 15 || conv.Usage().CacheReadTokens() != 7 {
		t.Fatalf("usage: %+v", conv.Usage())
	}
	// Live events: reasoning chunks, text deltas, finished.
	var kinds []enum.TurnEventKind
	for _, e := range *ev {
		kinds = append(kinds, e.Kind())
	}
	if kinds[0] != enum.TurnEventReasoning || kinds[1] != enum.TurnEventReasoning {
		t.Fatalf("reasoning events: %+v", kinds)
	}
	if kinds[len(kinds)-1] != enum.TurnEventFinished {
		t.Fatalf("last event: %+v", kinds)
	}

	// Replay template: thinking block stored verbatim with signature.
	var template []map[string]any
	raw := last.OptionalContent()[blocksKey]
	if raw == "" {
		t.Fatal("block template not stored")
	}
	json.Unmarshal([]byte(raw), &template)
	if len(template) != 2 || template[0]["type"] != "thinking" || template[0]["signature"] != "SIG9" {
		t.Fatalf("template: %s", raw)
	}
	if template[0]["thinking"] != "let me think" {
		t.Fatalf("thinking text: %v", template[0]["thinking"])
	}
}

// A stored turn's template can carry more than one text placeholder —
// Anthropic emits text blocks interleaved with thinking and tool_use.
// The domain keeps only the concatenated content, so each placeholder
// cannot independently refill the whole text: the wire must receive
// the turn's text once, not once per placeholder.
func TestReplayTemplateEmitsTextOnce(t *testing.T) {
	asst, _ := entity.NewMessage(enum.RoleAssistant, "AB")
	tc, _ := entity.NewToolCall("c1", "exec", `{"cmd":"a"}`, enum.TooltypeOrigin)
	tc.SetOutput("out")
	asst.AddToolCall(tc)
	asst.SetOptionalContent(blocksKey, `[{"type":"text"},{"type":"tool_use"},{"type":"text"}]`)
	msgs, err := encodeMessage(asst, entity.Model{}, wire.MediaRoot{}, entity.NewestToolImages([]entity.Message{asst}))
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("want assistant turn + tool_result turn: %+v", msgs)
	}
	blocks, _ := msgs[0].Content.([]any)
	texts := 0
	for _, b := range blocks {
		if cb, ok := b.(ContentBlock); ok && cb.Type == "text" && cb.Text == "AB" {
			texts++
		}
	}
	if texts != 1 {
		t.Fatalf("stored text emitted %d times — template placeholders must not duplicate it", texts)
	}
}

func TestThinkingReplaysVerbatim(t *testing.T) {
	// Seed a conversation whose assistant message carries a stored
	// template — the encode path must replay the thinking block bytes
	// untouched and refill text at its marked position.
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	conv := newConv(t)
	asst, _ := entity.NewMessage(enum.RoleAssistant, "answer")
	asst.SetOptionalContent(blocksKey, `[{"type":"thinking","thinking":"hmm","signature":"SIG"},{"type":"text"},{"type":"redacted_thinking","data":"XYZ"}]`)
	conv.Append(asst)
	m, _ := entity.NewMessage(enum.RoleUser, "next")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	blocks := msgs[0].(map[string]any)["content"].([]any)
	if len(blocks) != 3 {
		t.Fatalf("blocks: %+v", blocks)
	}
	if blocks[0].(map[string]any)["signature"] != "SIG" || blocks[0].(map[string]any)["thinking"] != "hmm" {
		t.Fatalf("thinking replay: %+v", blocks[0])
	}
	if blocks[1].(map[string]any)["type"] != "text" || blocks[1].(map[string]any)["text"] != "answer" {
		t.Fatalf("text refill: %+v", blocks[1])
	}
	if blocks[2].(map[string]any)["type"] != "redacted_thinking" || blocks[2].(map[string]any)["data"] != "XYZ" {
		t.Fatalf("redacted replay: %+v", blocks[2])
	}
}

const streamToolFixture = `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_time"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"tz\":"}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"UTC\"}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":10,"output_tokens":8}}

event: message_stop
data: {"type":"message_stop"}

`

func TestStreamToolUse(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(streamToolFixture))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	ev, h := events()
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, h); err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	tcs := last.ToolCalls()
	if len(tcs) != 1 || tcs[0].ID() != "toolu_1" || tcs[0].Input() != `{"tz":"UTC"}` {
		t.Fatalf("streamed tool call: %+v", tcs)
	}
	if last.FinishReason() != enum.FinishReasonToolCalls {
		t.Fatalf("finish: %v", last.FinishReason())
	}
	// Tool call surfaces at commit, not mid-stream.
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

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   int
	}{
		{429, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`, 429},
		{401, `{"type":"error","error":{"type":"authentication_error","message":"bad key"}}`, 401},
		{400, `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 213462 tokens > 200000 maximum"}}`, 413},
		{529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, 529},
	} {
		svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.body))
		})
		conv := newConv(t)
		m, _ := entity.NewMessage(enum.RoleUser, "hi")
		conv.Append(m)
		model, _ := entity.NewModel("claude-x")
		err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil)
		if err == nil {
			t.Fatalf("status %d: want error", tc.status)
		}
		ae, ok := err.(apperror.IAppError)
		if !ok || ae.StatusCode() != tc.want {
			t.Fatalf("status %d → %v (want %d)", tc.status, err, tc.want)
		}
	}
}

func TestStreamTruncated(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// message_start + delta but no message_stop — server cut.
		w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"x\",\"content\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil)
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
		w.Write([]byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil)
	ae, ok := err.(apperror.IAppError)
	if !ok || ae.StatusCode() != 529 {
		t.Fatalf("want 529, got %v", err)
	}
}

func TestEncodeAttachmentRejectsPinnedRemoteURL(t *testing.T) {
	a, _ := valueobject.NewAttachment("https://example.com/x.png", "image/png")
	a.SetSHA256(strings.Repeat("a", 64))
	if _, err := encodeAttachment(a, wire.MediaRoot{}); err == nil {
		t.Fatal("pinned remote https attachment must fail")
	}
}

func TestImageFileAttachmentBecomesBase64(t *testing.T) {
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
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "look")
	a, _ := valueobject.NewAttachment("file://"+path, "image/png")
	a.SetName("x.png")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	blocks := msgs[0].(map[string]any)["content"].([]any)
	note := blocks[1].(map[string]any)
	wantNote := `(attachment "x.png" saved at "` + path + `")`
	if note["type"] != "text" || note["text"] != wantNote {
		t.Fatalf("location note: %+v, want %q", note, wantNote)
	}
	imgBlock := blocks[2].(map[string]any)
	if imgBlock["type"] != "image" {
		t.Fatalf("block: %+v", imgBlock)
	}
	src := imgBlock["source"].(map[string]any)
	if src["type"] != "base64" || src["media_type"] != "image/png" || src["data"] == "" {
		t.Fatalf("source: %+v", src)
	}
}

func TestAudioAttachmentOmitted(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "listen")
	a, _ := valueobject.NewAttachment("data:audio/mp3;base64,AAAA", "audio/mp3")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityAudio})
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	blocks := msgs[0].(map[string]any)["content"].([]any)
	last := blocks[len(blocks)-1].(map[string]any)
	if last["type"] != "text" || !strings.Contains(last["text"].(string), "cannot carry") {
		t.Fatalf("audio must degrade to a text placeholder: %+v", last)
	}
}

func TestEffortAndEscapeHatch(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	model.SetEffort(enum.EffortXHigh)
	model.SetOptionalContent("messages.thinking", `{"type":"enabled","budget_tokens":4096}`)
	model.SetOptionalContent("completion.reasoning_effort", `"high"`) // other adapter's prefix — must not leak
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if captured["output_config"].(map[string]any)["effort"] != "xhigh" {
		t.Fatalf("output_config: %+v", captured["output_config"])
	}
	// The escape hatch lands verbatim — overriding the adapter's own
	// adaptive default for this id.
	th, ok := captured["thinking"].(map[string]any)
	if !ok || th["type"] != "enabled" || th["budget_tokens"] != float64(4096) {
		t.Fatalf("thinking escape hatch: %+v", captured["thinking"])
	}
	if _, leaked := captured["reasoning_effort"]; leaked {
		t.Fatal("completion.-prefixed param leaked onto messages wire")
	}
}

// Anthropic needs the explicit opt-in or reasoning never reaches the
// user — open-source reasoning models emit by default, claude does not.
// The generation split keeps the contract each era accepts: enabled
// budgets for ≤4.5, adaptive+summarized for current ids.
func TestThinkingOptIn(t *testing.T) {
	cases := []struct {
		name       string
		modelID    string
		effort     enum.Effort
		maxOut     *int
		want       map[string]any // nil → no thinking key on the wire
		wantEffort string         // "" → no output_config assertion
	}{
		{"adaptive-era asks for the summary by default", "claude-haiku-5-5", "", nil,
			map[string]any{"type": "adaptive", "display": "summarized"}, ""},
		{"adaptive-era ignores effort for the shape", "claude-haiku-5-5", enum.EffortMax, nil,
			map[string]any{"type": "adaptive", "display": "summarized"}, "max"},
		{"4.5-era rides the user's effort", "claude-sonnet-4-5", enum.EffortHigh, nil,
			map[string]any{"type": "enabled", "budget_tokens": float64(8192)}, "high"},
		{"4.5-era date suffix is not a minor", "claude-sonnet-4-5-20250929", enum.EffortMedium, nil,
			map[string]any{"type": "enabled", "budget_tokens": float64(4096)}, ""},
		{"missing minor reads as .0 — still enabled-era", "claude-sonnet-4-20250514", enum.EffortLow, nil,
			map[string]any{"type": "enabled", "budget_tokens": float64(2048)}, ""},
		{"namespaced prefix id qualifies", "anthropic/claude-sonnet-4-5", enum.EffortLow, nil,
			map[string]any{"type": "enabled", "budget_tokens": float64(2048)}, ""},
		{"minimal clamps to low on the wire", "claude-sonnet-4-5", enum.EffortMinimal, nil,
			map[string]any{"type": "enabled", "budget_tokens": float64(1024)}, "low"},
		{"3.7 is where thinking arrived", "claude-3-7-sonnet-20250219", enum.EffortMedium, nil,
			map[string]any{"type": "enabled", "budget_tokens": float64(4096)}, ""},
		{"4.5-era silent without effort", "claude-sonnet-4-5", "", nil, nil, ""},
		{"3.5 predates thinking — the field would 400", "claude-3-5-sonnet-20241022", enum.EffortHigh, nil, nil, ""},
		{"3.5 dot-form parses the same", "claude-3.5-sonnet", enum.EffortHigh, nil, nil, ""},
		{"claude 2 never thinks", "claude-2.1", enum.EffortHigh, nil, nil, ""},
		{"4.6 dropped the enabled contract", "claude-sonnet-4-6", enum.EffortHigh, nil,
			map[string]any{"type": "adaptive", "display": "summarized"}, ""},
		{"none stays silent — no safe disabled wire", "claude-haiku-5-5", enum.EffortNone, nil, nil, ""},
		{"non-claude family keeps the escape hatch", "qwen3-coder", enum.EffortHigh, nil, nil, ""},
		{"a claude-ish name without the marker stays out", "notaclaude-v2", "", nil, nil, ""},
		{"unparseable id reads as current", "claude-x", "", nil,
			map[string]any{"type": "adaptive", "display": "summarized"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured map[string]any
			svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
				captured = decodeReq(t, r)
				json.NewEncoder(w).Encode(map[string]any{
					"id": "m", "role": "assistant",
					"content":     []any{map[string]any{"type": "text", "text": "ok"}},
					"stop_reason": "end_turn",
				})
			})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			model, _ := entity.NewModel(tc.modelID)
			if tc.effort != "" {
				model.SetEffort(tc.effort)
			}
			if tc.maxOut != nil {
				model.SetMaxOutputTokens(tc.maxOut)
			}
			if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
				t.Fatal(err)
			}
			got, sent := captured["thinking"].(map[string]any)
			if tc.want == nil {
				if sent {
					t.Fatalf("thinking must stay silent: %+v", got)
				}
				return
			}
			if !sent {
				t.Fatalf("thinking opt-in missing: %+v", captured)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("thinking.%s = %v, want %v (body %+v)", k, got[k], v, got)
				}
			}
			if tc.wantEffort != "" {
				oc, _ := captured["output_config"].(map[string]any)
				if oc["effort"] != tc.wantEffort {
					t.Fatalf("output_config.effort = %v, want %s", oc["effort"], tc.wantEffort)
				}
			}
		})
	}
}

// A budget that can't fit under max_tokens skips thinking rather than
// silently shrinking the effort the user asked for.
func TestThinkingBudgetNeedsHeadroom(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant",
			"content":     []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("claude-sonnet-4-5")
	model.SetEffort(enum.EffortHigh) // 8192 budget vs a 2048 cap
	cap := 2048
	model.SetMaxOutputTokens(&cap)
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if _, sent := captured["thinking"]; sent {
		t.Fatalf("budget >= max_tokens must not send: %+v", captured["thinking"])
	}
}

func TestConsecutiveUserTurnsMerge(t *testing.T) {
	// An assistant turn with calls emits a tool_result user turn; a
	// following user message must fold into it — Anthropic rejects two
	// consecutive same-role turns.
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "what time")
	conv.Append(m)
	asst, _ := entity.NewMessage(enum.RoleAssistant, "checking")
	tc, _ := entity.NewToolCall("toolu_1", "get_time", `{"tz":"UTC"}`, enum.TooltypeOrigin)
	asst.AddToolCall(tc)
	if err := asst.SetToolOutput("toolu_1", "12:00"); err != nil {
		t.Fatal(err)
	}
	conv.Append(asst)
	follow, _ := entity.NewMessage(enum.RoleUser, "thanks")
	conv.Append(follow)
	model, _ := entity.NewModel("claude-x")
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("want user, assistant, one merged user turn — got %+v", msgs)
	}
	merged := msgs[2].(map[string]any)
	if merged["role"] != "user" {
		t.Fatalf("merged turn role: %+v", merged)
	}
	blocks, _ := merged["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("want tool_result + text blocks, got %+v", blocks)
	}
	if b := blocks[0].(map[string]any); b["type"] != "tool_result" || b["tool_use_id"] != "toolu_1" {
		t.Fatalf("tool_result block: %+v", b)
	}
	if b := blocks[1].(map[string]any); b["type"] != "text" || b["text"] != "thanks" {
		t.Fatalf("user text block: %+v", b)
	}
}

func TestContentBlocksKeepsUnknownContent(t *testing.T) {
	// A content shape the switch predates must survive the merge as its
	// own block — returning nil would drop the turn's content silently.
	unknown := map[string]any{"type": "future_block", "data": "x"}
	got := contentBlocks(unknown)
	if len(got) != 1 || got[0].(map[string]any)["type"] != "future_block" {
		t.Fatalf("unknown content must ride as a block: %+v", got)
	}
	if got := contentBlocks(nil); got != nil {
		t.Fatalf("nil content has nothing to merge: %+v", got)
	}
}

func TestSanitizeCompactedTailDropsReasoningOnly(t *testing.T) {
	plain, _ := entity.NewMessage(enum.RoleUser, "plain")
	reasoning, _ := entity.NewMessage(enum.RoleAssistant, "answer")
	raw := `[{"type":"thinking","thinking":"secret","signature":"SIG"},` +
		`{"type":"redacted_thinking","data":"ENC"},` +
		`{"type":"text","text":"answer"}]`
	reasoning.SetOptionalContent(blocksKey, raw)
	onlyReasoning, _ := entity.NewMessage(enum.RoleAssistant, "")
	onlyReasoning.SetOptionalContent(blocksKey,
		`[{"type":"thinking","thinking":"secret","signature":"SIG"}]`)

	svc := &Service{}
	got := svc.SanitizeCompactedTail([]entity.Message{plain, reasoning, onlyReasoning})
	if len(got) != 3 {
		t.Fatalf("sanitizer changed length: %d", len(got))
	}
	if got[0].ID() != plain.ID() || got[0].OptionalContent()[blocksKey] != "" {
		t.Fatalf("plain message changed: %+v", got[0])
	}
	if got[1].ID() != reasoning.ID() {
		t.Fatalf("sanitizer reordered messages: %+v", got)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(got[1].OptionalContent()[blocksKey]), &blocks); err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 || blocks[0].Type != "text" || blocks[0].Text != "answer" {
		t.Fatalf("kept blocks = %+v", blocks)
	}
	if _, ok := got[2].OptionalContent()[blocksKey]; ok {
		t.Fatalf("reasoning-only message kept blocks: %+v", got[2].OptionalContent())
	}
	// The input must stay untouched: later turns still replay exactly what
	// the provider sent.
	if reasoning.OptionalContent()[blocksKey] != raw {
		t.Fatal("sanitizer mutated the input message")
	}
}

func TestBetaHeaderValueFormats(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`["beta-a","beta-b"]`, "beta-a, beta-b"},
		{`"beta-a"`, "beta-a"},
		{"beta-a, beta-b", "beta-a, beta-b"},
		{"beta-a  beta-a\nbeta-b", "beta-a, beta-b"},
		{``, ""},
		{`[]`, ""},
	}
	for _, tc := range cases {
		model, _ := entity.NewModel("m")
		if tc.raw != "" {
			model.SetOptionalContent(betaKey, tc.raw)
		}
		if got := betaHeaderValue(model); got != tc.want {
			t.Errorf("betaHeaderValue(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

// Context records are harness user lines now: an origin change and a
// completion reminder reach the wire as ordinary user text — never a
// fabricated tool_use/tool_result pair the model could answer.
func TestSystemReminderEmitsUserText(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-x",
			"content":     []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 10, "output_tokens": 5},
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

	model, _ := entity.NewModel("claude-x")
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	var userTexts []string
	for _, raw := range msgs {
		m := raw.(map[string]any)
		blocks, _ := m["content"].([]any)
		for _, rawB := range blocks {
			b := rawB.(map[string]any)
			switch b["type"] {
			case "tool_use", "tool_result":
				t.Fatalf("context reminder fabricated a tool block: %+v", b)
			case "text":
				if m["role"] == "user" {
					userTexts = append(userTexts, b["text"].(string))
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

// This stream waits for EOF after message_stop, so a connection reset
// can arrive after the terminal marker — it must not discard a
// completed turn: once stop is seen, a transport error on the tail is a
// flaky network, not a truncated response.
func TestStreamResetAfterMessageStopCommits(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		payload := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		hj, ok := w.(http.Hijacker)
		if !ok {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte(payload))
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			return
		}
		buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n" + payload)
		buf.Flush()
		time.Sleep(150 * time.Millisecond) // client consumes events, hits read
		if tc, ok := conn.(*net.TCPConn); ok {
			tc.SetLinger(0) // RST — the realistic flaky-network tail
		}
		conn.Close()
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")
	if err := svc.Send(t.Context(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatalf("post-message_stop reset must not fail a completed turn: %v", err)
	}
	if last := conv.Last(); last == nil || last.Content() != "hi" {
		t.Fatalf("completed turn lost: %+v", conv.Last())
	}
}

// A 200 response carrying an error envelope — some Anthropic-compatible
// providers do this — must not commit as an empty assistant turn: the
// unary path inspects the envelope and routes it through the status
// classifier so an overloaded_error surfaces as 5xx for the retry loop.
func TestUnaryErrorEnvelopeOn200Fails(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")
	err := svc.Send(t.Context(), conv, prov, "sk-ant-test", "", model, nil)
	if err == nil {
		t.Fatal("error envelope on 200 must not commit a turn")
	}
	if got := apperror.As(err).StatusCode(); got < 500 {
		t.Fatalf("overloaded_error → %d, want 5xx so the retry classifier can work", got)
	}
	if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant {
		t.Fatal("error envelope must not append an assistant message")
	}
}

// Thinking is replay metadata and a collapsed UI block, never the
// assistant's answer. A stream that ends after the thinking block with no
// text and no tool use is an empty answer, not a successful turn.
func TestStreamThinkingOnlyIsAnEmptyAnswer(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("" +
			"event: message_start\n" +
			"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"content\":[],\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n" +
			"event: content_block_start\n" +
			"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n" +
			"event: content_block_delta\n" +
			"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"thinking only\"}}\n\n" +
			"event: content_block_delta\n" +
			"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"SIG9\"}}\n\n" +
			"event: content_block_stop\n" +
			"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\n" +
			"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":5,\"output_tokens\":4}}\n\n" +
			"event: message_stop\n" +
			"data: {\"type\":\"message_stop\"}\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("claude-x")
	err := svc.Send(t.Context(), conv, prov, "sk-ant-test", "", model, nil)
	if err == nil {
		t.Fatal("thinking-only stream must fail as an empty answer")
	}
	if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant {
		t.Fatalf("thinking-only turn committed: %+v", last.OptionalContent())
	}
}

// A model may declare only a small total context. This adapter must fill
// the wire-required max_tokens, but its 16k default must not exceed what
// the model can hold — a 4k model would receive a request that can never
// fit. Capping the default (or rejecting the model) keeps the request
// honest; the provider default is not a substitute for an impossible
// explicit max.
func TestDefaultMaxTokensRespectsSmallContext(t *testing.T) {
	conv := newConv(t)
	model, _ := entity.NewModel("small-context")
	model.SetContextWindow(4096)
	body, err := encodeRequest(conv, model, false, wire.MediaRoot{})
	if err != nil {
		return // rejecting the model is also safe
	}
	if body.MaxTokens > 4096 {
		t.Fatalf("max_tokens=%d exceeds declared contextWindow=4096", body.MaxTokens)
	}
}

// Capping the default at the raw context window is not enough: the
// prompt already consumes part of that window. A 4k model with a
// one-thousand-token prompt and max_tokens=4096 asks for more than the
// model can hold. The wire cap must leave room for the input it ships
// alongside.
func TestDefaultMaxTokensLeavesRoomForPrompt(t *testing.T) {
	conv := newConv(t)
	user, _ := entity.NewMessage(enum.RoleUser, strings.Repeat("x", 4000))
	conv.Append(user)
	model, _ := entity.NewModel("small-context")
	model.SetContextWindow(4096)
	body, err := encodeRequest(conv, model, false, wire.MediaRoot{})
	if err != nil {
		return // rejecting the model is also safe
	}
	input := conv.EstimatedTokens()
	if input == 0 {
		t.Fatal("test setup has no input estimate")
	}
	if body.MaxTokens+input > 4096 {
		t.Fatalf("max_tokens=%d plus estimated input=%d exceeds contextWindow=4096",
			body.MaxTokens, input)
	}
}

// The explicit request cap is bounded against the raw context at write
// time, but not against the prompt that shares that context. A user-set
// max_tokens must still leave room for the input this request sends.
func TestExplicitMaxTokensLeavesRoomForPrompt(t *testing.T) {
	conv := newConv(t)
	user, _ := entity.NewMessage(enum.RoleUser, strings.Repeat("x", 4000))
	conv.Append(user)
	maxOut := 4096
	model, _ := entity.NewModel("small-context")
	model.SetContextWindow(4096)
	model.SetMaxOutputTokens(&maxOut)
	body, err := encodeRequest(conv, model, false, wire.MediaRoot{})
	if err != nil {
		return // rejecting the model is also safe
	}
	input := conv.EstimatedTokens()
	if input == 0 {
		t.Fatal("test setup has no input estimate")
	}
	if body.MaxTokens+input > 4096 {
		t.Fatalf("max_tokens=%d plus estimated input=%d exceeds contextWindow=4096",
			body.MaxTokens, input)
	}
}

// A large screenshot goes out smaller, and the request says what it now is:
// the API refuses a block whose media_type does not match its bytes.
func TestLargeImageIsSentAsTheJPEGItBecame(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	pic := image.NewNRGBA(image.Rect(0, 0, 700, 700))
	for i := range pic.Pix {
		pic.Pix[i] = uint8(rng.Intn(256))
		if i%4 == 3 {
			pic.Pix[i] = 255
		}
	}
	var enc bytes.Buffer
	if err := png.Encode(&enc, pic); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "frame.png")
	if err := os.WriteFile(path, enc.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "look")
	a, _ := valueobject.NewAttachment("file://"+path, "image/png")
	a.SetName("frame.png")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	src := msgs[0].(map[string]any)["content"].([]any)[2].(map[string]any)["source"].(map[string]any)
	if src["media_type"] != "image/jpeg" {
		t.Fatalf("media_type = %v, want image/jpeg", src["media_type"])
	}
	raw, err := base64.StdEncoding.DecodeString(src["data"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if _, format, err := image.DecodeConfig(bytes.NewReader(raw)); err != nil || format != "jpeg" {
		t.Fatalf("payload is %q, %v; want a jpeg", format, err)
	}
	if len(raw) >= enc.Len() {
		t.Fatalf("payload %d bytes is not smaller than the file %d", len(raw), enc.Len())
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

// A settled stream attempt records its row: TTFT marks the first payload
// event, usage rides the last message_delta, and the verdict comes off
// the committed message.
func TestRecordStream(t *testing.T) {
	calls := &fakeCalls{}
	_, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush() // headers now; the first event waits — TTFT must measure it
		time.Sleep(30 * time.Millisecond)
		w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"content\":[],\"usage\":{\"input_tokens\":25,\"output_tokens\":1}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":25,\"output_tokens\":15,\"cache_read_input_tokens\":7}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	})
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	tool, _ := valueobject.NewToolSchema("get_time", "current time", json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	conv.SetTools([]valueobject.ToolSchema{tool})
	model, _ := entity.NewModel("claude-x")

	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	rec := calls.last(t)
	if rec.Model != "claude-x" || !rec.Stream || rec.Failed {
		t.Fatalf("identity fields: %+v", rec)
	}
	if rec.Runtime != enum.RuntimeHarness || rec.RuntimeID != "test" || rec.ConversationID != "c1" {
		t.Fatalf("attribution: %+v", rec)
	}
	if rec.FinishReason != "stop" || rec.StatusCode != 200 {
		t.Fatalf("outcome fields: %+v", rec)
	}
	if rec.Messages != 1 || rec.Tools != 1 {
		t.Fatalf("request shape: %+v", rec)
	}
	if rec.Input != 25 || rec.CacheRead != 7 || rec.Output != 15 {
		t.Fatalf("usage delta: %+v", rec)
	}
	if rec.TTFTMS < 20 {
		t.Fatalf("ttft_ms must mark the delayed first event: %+v", rec)
	}
	if rec.DurationMS < 20 {
		t.Fatalf("duration_ms: %+v", rec)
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
			msgs, err := encodeMessage(msg, model, wire.MediaRoot{Readers: tc.readers}, entity.NewestToolImages([]entity.Message{msg}))
			if err != nil {
				t.Fatal(err)
			}
			blocks, ok := msgs[0].Content.([]any)
			if !ok || len(blocks) != 2 {
				t.Fatalf("want text plus placeholder, got %#v", msgs[0].Content)
			}
			placeholder, ok := blocks[1].(ContentBlock)
			if !ok || placeholder.Text != tc.want {
				t.Fatalf("placeholder = %#v, want %q", blocks[1], tc.want)
			}
		})
	}
}

// A markdown report whose host could only call it application/octet-stream
// is words a model reads: it rides as prompt text, never as a document block
// this wire documents only for PDF and plain text.
func TestMarkdownAttachmentArrivesAsText(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	svc.fileRoot = root

	path := filepath.Join(root, "report.md")
	if err := os.WriteFile(path, []byte("[REPORT] implementation done.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "read this report")
	a, _ := valueobject.NewAttachment("file://"+path, "application/octet-stream")
	a.SetName("report.md")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("m")

	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	blocks, _ := msgs[0].(map[string]any)["content"].([]any)
	if len(blocks) != 3 {
		t.Fatalf("want prompt plus location note and one text block, got %#v", blocks)
	}
	for _, raw := range blocks {
		if b, _ := raw.(map[string]any); b["type"] == "document" {
			t.Fatalf("a document block reached the wire: %+v", b)
		}
	}
	last, _ := blocks[2].(map[string]any)
	text, _ := last["text"].(string)
	if last["type"] != "text" || !strings.Contains(text, `<attachment name="report.md"`) ||
		!strings.Contains(text, "[REPORT] implementation done.") {
		t.Fatalf("the report did not arrive as text: %+v", last)
	}
}

func TestPdfAttachmentStaysADocument(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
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

	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	blocks, _ := msgs[0].(map[string]any)["content"].([]any)
	var doc map[string]any
	for _, raw := range blocks {
		if b, _ := raw.(map[string]any); b["type"] == "document" {
			doc = b
		}
	}
	if doc == nil {
		t.Fatalf("a pdf must stay a document block: %+v", blocks)
	}
	src, _ := doc["source"].(map[string]any)
	if src["type"] != "base64" || src["media_type"] != "application/pdf" {
		t.Fatalf("document source: %+v", src)
	}
}

// A document format this wire does not document is named with its local
// copy, never sent as a document block the provider would refuse wholesale.
func TestUnsupportedDocumentIsNamed(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
		})
	})
	svc.fileRoot = root

	path := filepath.Join(root, "brief.docx")
	if err := os.WriteFile(path, []byte{'P', 'K', 3, 4, 0x14, 0, 0, 0, 8, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "see attached")
	a, _ := valueobject.NewAttachment("file://"+path, "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	a.SetName("brief.docx")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("m")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityFile})

	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	blocks, _ := msgs[0].(map[string]any)["content"].([]any)
	found := false
	for _, raw := range blocks {
		b, _ := raw.(map[string]any)
		if b["type"] == "document" {
			t.Fatalf("an unsupported document reached the wire: %+v", b)
		}
		if b["type"] == "text" {
			if s, _ := b["text"].(string); strings.Contains(s, "not carried") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("the docx must be named, not carried: %+v", blocks)
	}
}

// Text tool output rides the same way inside its tool_result: text blocks,
// never a document.
func TestToolOutputMarkdownArrivesAsText(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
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
	a, _ := valueobject.NewAttachment("file://"+path, "application/octet-stream")
	a.SetName("note.md")
	m.SetToolOutputAttachments("call_1", []valueobject.Attachment{a})
	conv.Append(m)
	model, _ := entity.NewModel("m")

	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := captured["messages"].([]any)
	var result map[string]any
	for _, raw := range msgs {
		msg, _ := raw.(map[string]any)
		content, _ := msg["content"].([]any)
		for _, rawBlock := range content {
			if b, _ := rawBlock.(map[string]any); b["type"] == "tool_result" {
				result = b
			}
		}
	}
	if result == nil {
		t.Fatalf("no tool_result block: %+v", msgs)
	}
	parts, _ := result["content"].([]any)
	found := false
	for _, raw := range parts {
		b, _ := raw.(map[string]any)
		if b["type"] == "document" {
			t.Fatalf("a document block rode the tool result: %+v", b)
		}
		if b["type"] == "text" {
			if s, _ := b["text"].(string); strings.Contains(s, "<attachment name=") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("the tool-output report did not arrive as text: %+v", parts)
	}
}

// Only the two newest tool-output images ride a request: an older one is
// replaced by a note naming its saved copy inside its tool_result, and an
// owner-uploaded image in a user message is never touched by the cap.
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
			"id": "m", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}},
			"stop_reason": "end_turn",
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

	model, _ := entity.NewModel("m")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	if err := svc.Send(context.Background(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	msgs, _ := captured["messages"].([]any)
	var oldest string
	toolImages := 0
	userImage := false
	for _, raw := range msgs {
		mm, _ := raw.(map[string]any)
		content, _ := mm["content"].([]any)
		results := false
		for _, rb := range content {
			if b, _ := rb.(map[string]any); b["type"] == "tool_result" {
				results = true
			}
		}
		for _, rb := range content {
			b, _ := rb.(map[string]any)
			switch b["type"] {
			case "tool_result":
				switch c := b["content"].(type) {
				case string:
					if b["tool_use_id"] == "call_1" {
						oldest = c
					}
				case []any:
					for _, cb := range c {
						if blk, _ := cb.(map[string]any); blk["type"] == "image" {
							toolImages++
						}
					}
				}
			case "image":
				if !results {
					userImage = true
				}
			}
		}
	}
	if !strings.Contains(oldest, "(older tool image omitted — only the 2 newest tool images are sent") ||
		!strings.Contains(oldest, `saved at "`+shot1+`"`) {
		t.Fatalf("oldest tool output must carry the note naming its saved copy: %q", oldest)
	}
	if toolImages != entity.ToolImagesOnWire {
		t.Fatalf("want %d tool-output image blocks, got %d", entity.ToolImagesOnWire, toolImages)
	}
	if !userImage {
		t.Fatal("owner-uploaded image must still encode as an image block")
	}
}

func TestRawUsageStreamKeepsMessageStartCountersMissingFromDelta(t *testing.T) {
	calls := &fakeCalls{}
	_, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("event: message_start\n" +
			"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"content\":[],\"usage\":{\"input_tokens\":25,\"output_tokens\":1,\"cache_read_input_tokens\":7}}}\n\n" +
			"event: content_block_start\n" +
			"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\n" +
			"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
			"event: message_delta\n" +
			"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":15}}\n\n" +
			"event: message_stop\n" +
			"data: {\"type\":\"message_stop\"}\n\n"))
	})
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("claude-x")
	if err := svc.Send(t.Context(), conv, prov, "sk-ant-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	rec := calls.last(t)
	// Normalized usage still comes from the final cumulative frame exactly as
	// before; the raw ledger retains what message_start reported.
	if rec.Input != 0 || rec.CacheRead != 0 || rec.Output != 15 {
		t.Fatalf("normalized usage changed: %+v", rec)
	}
	if rec.RawUsage.Input == nil || *rec.RawUsage.Input != 25 {
		t.Fatalf("raw input lost: %+v", rec.RawUsage)
	}
	if rec.RawUsage.CacheRead == nil || *rec.RawUsage.CacheRead != 7 {
		t.Fatalf("raw cache read lost: %+v", rec.RawUsage)
	}
	if rec.RawUsage.CacheCreationInput != nil {
		t.Fatalf("unreported cache creation = %d: %+v", *rec.RawUsage.CacheCreationInput, rec.RawUsage)
	}
}
