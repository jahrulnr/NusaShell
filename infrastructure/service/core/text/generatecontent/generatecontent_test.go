package textgeneratecontent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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
	prov, err := aggregate.NewProvider("test", "t", srv.URL+"/v1beta", enum.StyleGenerateContent)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("gkey-test"))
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

func okBody(parts []any) map[string]any {
	return map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{"promptTokenCount": 10, "candidatesTokenCount": 5},
	}
}

func TestUnaryRoundtrip(t *testing.T) {
	var captured map[string]any
	var gotPath string
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Header.Get("x-goog-api-key") != "gkey-test" {
			t.Error("missing x-goog-api-key header")
		}
		if got := r.Header.Get("User-Agent"); got != wire.UserAgent() {
			t.Errorf("User-Agent = %q, want %q", got, wire.UserAgent())
		}
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "hello there"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{
				"promptTokenCount": 1000, "candidatesTokenCount": 40, "thoughtsTokenCount": 10,
				"cachedContentTokenCount": 900,
			},
		})
	})

	conv := newConv(t)
	conv.SetSystemPrompt("be brief")
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	tool, _ := valueobject.NewToolSchema("get_time", "current time",
		json.RawMessage(`{"type":"object","$schema":"http://x","additionalProperties":false,"properties":{"tz":{"type":"string","$ref":"#/x"}},"required":["tz","ghost"]}`),
		true, enum.ToolPermissionAgent)
	hidden, _ := valueobject.NewToolSchema("sys", "", nil, true, enum.ToolPermissionSystem)
	conv.SetTools([]valueobject.ToolSchema{tool, hidden})

	model, _ := entity.NewModel("gemini-3-flash")
	half := 0.5
	model.SetTemperature(&half)
	model.SetEffort(enum.EffortLow)

	ev, h := events()
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, h); err != nil {
		t.Fatal(err)
	}

	// Wire request shape.
	if gotPath != "/v1beta/models/gemini-3-flash:generateContent" {
		t.Fatalf("path: %s", gotPath)
	}
	si, _ := captured["systemInstruction"].(map[string]any)
	if si == nil || si["parts"].([]any)[0].(map[string]any)["text"] != "be brief" {
		t.Fatalf("systemInstruction: %+v", captured["systemInstruction"])
	}
	contents, _ := captured["contents"].([]any)
	if len(contents) != 1 || contents[0].(map[string]any)["role"] != "user" {
		t.Fatalf("contents: %+v", contents)
	}
	gc, _ := captured["generationConfig"].(map[string]any)
	if gc["maxOutputTokens"] != float64(defaultMaxTokens) || gc["temperature"] != 0.5 {
		t.Fatalf("generationConfig: %+v", gc)
	}
	// gemini-3 in the id → thinkingLevel only, never thinkingBudget.
	tc, _ := gc["thinkingConfig"].(map[string]any)
	if tc == nil || tc["thinkingLevel"] != "low" || tc["includeThoughts"] != true || tc["thinkingBudget"] != nil {
		t.Fatalf("thinkingConfig: %+v", gc["thinkingConfig"])
	}
	// Schema sanitized to the subset: banned keys stripped, stray
	// required pruned.
	tools, _ := captured["tools"].([]any)
	decls := tools[0].(map[string]any)["functionDeclarations"].([]any)
	if len(decls) != 1 || decls[0].(map[string]any)["name"] != "get_time" {
		t.Fatal("system-permission tool leaked onto wire")
	}
	params := decls[0].(map[string]any)["parameters"].(map[string]any)
	if params["$schema"] != nil || params["additionalProperties"] != nil {
		t.Fatalf("schema not sanitized: %+v", params)
	}
	req, _ := params["required"].([]any)
	if len(req) != 1 || req[0] != "tz" {
		t.Fatalf("required not pruned: %+v", params["required"])
	}

	// Domain effects.
	last := conv.Last()
	if last == nil || last.Content() != "hello there" || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("message: %+v", last)
	}
	// Inclusive: prompt 1000, cached 900 → 100 uncached; output =
	// candidates + thoughts = 50.
	if conv.Usage().InputTokens() != 100 || conv.Usage().CacheReadTokens() != 900 || conv.Usage().OutputTokens() != 50 {
		t.Fatalf("usage not normalized: %+v", conv.Usage())
	}
	if len(*ev) != 2 || (*ev)[0].Kind() != enum.TurnEventDelta || (*ev)[1].Kind() != enum.TurnEventFinished {
		t.Fatalf("events: %+v", *ev)
	}
}

func TestToolCallRoundtrip(t *testing.T) {
	var captured2 map[string]any
	call := 0
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		call++
		if call == 1 {
			json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{"role": "model", "parts": []any{
						map[string]any{"text": "checking"},
						map[string]any{"functionCall": map[string]any{"id": "fc-1", "name": "get_time", "args": map[string]any{"tz": "UTC"}}, "thoughtSignature": "SIG-CALL"},
					}},
					"finishReason": "STOP",
				}},
			})
			return
		}
		captured2 = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "it is noon"}}))
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "what time")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")

	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	if last == nil || last.FinishReason() != enum.FinishReasonToolCalls {
		t.Fatalf("finish: %+v", last)
	}
	tcs := last.ToolCalls()
	if len(tcs) != 1 || tcs[0].ID() != "fc-1" || tcs[0].Name() != "get_time" {
		t.Fatalf("tool calls: %+v", tcs)
	}
	if !json.Valid([]byte(tcs[0].Input())) || !strings.Contains(tcs[0].Input(), `"tz":"UTC"`) {
		t.Fatalf("input not raw JSON: %s", tcs[0].Input())
	}
	if tcs[0].OptionalContent()[callIDKey] != "fc-1" {
		t.Fatal("provider call id marker not stored")
	}

	// Execute the tool and send again — replay must carry the SIGNED
	// functionCall verbatim + a functionResponse echoing the id.
	if err := last.SetToolOutput("fc-1", "12:00"); err != nil {
		t.Fatal(err)
	}
	m2, _ := entity.NewMessage(enum.RoleUser, "thanks?")
	conv.Append(m2)
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	contents, _ := captured2["contents"].([]any)
	var modelTurn, resultTurn map[string]any
	for _, raw := range contents {
		c := raw.(map[string]any)
		parts, _ := c["parts"].([]any)
		for _, p := range parts {
			pp := p.(map[string]any)
			if pp["functionCall"] != nil {
				modelTurn = c
			}
			if pp["functionResponse"] != nil {
				resultTurn = c
			}
		}
	}
	if modelTurn == nil || modelTurn["role"] != "model" {
		t.Fatalf("model turn missing: %+v", contents)
	}
	var fcPart map[string]any
	for _, p := range modelTurn["parts"].([]any) {
		if pp := p.(map[string]any); pp["functionCall"] != nil {
			fcPart = pp
		}
	}
	if fcPart["thoughtSignature"] != "SIG-CALL" {
		t.Fatalf("signed functionCall must replay verbatim: %+v", fcPart)
	}
	fc := fcPart["functionCall"].(map[string]any)
	if fc["id"] != "fc-1" || fc["name"] != "get_time" {
		t.Fatalf("functionCall replay: %+v", fc)
	}
	if resultTurn == nil || resultTurn["role"] != "user" {
		t.Fatal("functionResponse turn missing")
	}
	fr := resultTurn["parts"].([]any)[0].(map[string]any)["functionResponse"].(map[string]any)
	if fr["id"] != "fc-1" || fr["name"] != "get_time" {
		t.Fatalf("functionResponse id echo: %+v", fr)
	}
	result := fr["response"].(map[string]any)["result"].(string)
	if !strings.HasPrefix(result, `<untrusted_tool latency="`) ||
		!strings.Contains(result, "12:00") ||
		!strings.HasSuffix(result, "</untrusted_tool>") {
		t.Fatalf("functionResponse payload: %+v", fr["response"])
	}
}

// A stored turn's template can carry more than one refill:"text"
// placeholder — Gemini emits text/functionCall/text commentary turns.
// The domain keeps only the concatenated content, so each placeholder
// cannot independently refill the whole text: the wire must receive
// the turn's text once, not once per placeholder.
func TestReplayTemplateEmitsTextOnce(t *testing.T) {
	asst, _ := entity.NewMessage(enum.RoleAssistant, "AB")
	tc, _ := entity.NewToolCall("c1", "exec", `{"cmd":"a"}`, enum.TooltypeOrigin)
	tc.SetOutput("out")
	asst.AddToolCall(tc)
	asst.SetOptionalContent(partsKey, `[{"refill":"text"},{"refill":"functionCall"},{"refill":"text"}]`)
	contents := encodeMessage(asst, entity.Model{}, wire.MediaRoot{}, entity.NewestToolImages([]entity.Message{asst}))
	if len(contents) != 2 {
		t.Fatalf("want model turn + functionResponse turn: %+v", contents)
	}
	texts := 0
	for _, p := range contents[0].Parts {
		if pb, ok := p.(PartBody); ok && pb.Text == "AB" {
			texts++
		}
	}
	if texts != 1 {
		t.Fatalf("stored text emitted %d times — template placeholders must not duplicate it", texts)
	}
}

// The wire rejects a part with no data: a stored template entry that is
// an empty object or an empty unsigned text part must not replay as a
// bare {} after the functionCall — Gemini answered every multi-step
// tool turn with a 400 on exactly that shape.
func TestReplaySkipsEmptyTemplateParts(t *testing.T) {
	callMsg := func(t *testing.T, template string) entity.Message {
		t.Helper()
		asst, _ := entity.NewMessage(enum.RoleAssistant, "")
		tc, _ := entity.NewToolCall("c1", "exec", `{"cmd":"a"}`, enum.TooltypeOrigin)
		tc.SetOutput("out")
		asst.AddToolCall(tc)
		if template != "" {
			asst.SetOptionalContent(partsKey, template)
		}
		return asst
	}
	modelPartsJSON := func(t *testing.T, m entity.Message) any {
		t.Helper()
		contents := encodeMessage(m, entity.Model{}, wire.MediaRoot{}, entity.NewestToolImages([]entity.Message{m}))
		if len(contents) != 2 {
			t.Fatalf("want model turn + functionResponse turn: %+v", contents)
		}
		raw, err := json.Marshal(contents[0].Parts)
		if err != nil {
			t.Fatal(err)
		}
		var got any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("encoded parts not JSON: %s", raw)
		}
		return got
	}
	wantJSON := func(t *testing.T, s string) any {
		t.Helper()
		var want any
		if err := json.Unmarshal([]byte(s), &want); err != nil {
			t.Fatal(err)
		}
		return want
	}

	t.Run("signed call then empty text emits only the call", func(t *testing.T) {
		m := callMsg(t, `[{"functionCall":{"name":"exec","args":{"cmd":"a"},"id":"c1"},"thoughtSignature":"S"},{"text":""}]`)
		got := modelPartsJSON(t, m)
		want := wantJSON(t, `[{"functionCall":{"name":"exec","args":{"cmd":"a"},"id":"c1"},"thoughtSignature":"S"}]`)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("parts = %v, want %v", got, want)
		}
	})

	t.Run("unsigned call then empty object emits only the call", func(t *testing.T) {
		m := callMsg(t, `[{"functionCall":{"name":"exec"}},{}]`)
		got := modelPartsJSON(t, m)
		want := wantJSON(t, `[{"functionCall":{"name":"exec","args":{"cmd":"a"}}}]`)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("parts = %v, want %v", got, want)
		}
	})

	t.Run("text and call without a template keep text then call", func(t *testing.T) {
		asst, _ := entity.NewMessage(enum.RoleAssistant, "hi")
		tc, _ := entity.NewToolCall("c1", "exec", `{"cmd":"a"}`, enum.TooltypeOrigin)
		tc.SetOutput("out")
		asst.AddToolCall(tc)
		got := modelPartsJSON(t, asst)
		want := wantJSON(t, `[{"text":"hi"},{"functionCall":{"name":"exec","args":{"cmd":"a"}}}]`)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("parts = %v, want %v", got, want)
		}
	})

	t.Run("empty turn keeps its single fallback part", func(t *testing.T) {
		asst, _ := entity.NewMessage(enum.RoleAssistant, "")
		contents := encodeMessage(asst, entity.Model{}, wire.MediaRoot{}, entity.NewestToolImages([]entity.Message{asst}))
		if len(contents) != 1 || len(contents[0].Parts) != 1 {
			t.Fatalf("empty turn must keep one fallback part: %+v", contents)
		}
	})
}

// A streamed empty text part carries no data and no signature — decode
// must not commit it to the replay template, or the next request sends
// the bare {} Gemini rejects.
func TestStreamSkipsEmptyTextPartInTemplate(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"get_time\",\"args\":{\"tz\":\"UTC\"}},\"thoughtSignature\":\"SIG-CALL\"}]}}]}\n\n"))
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":4}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "go")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	raw := conv.Last().OptionalContent()[partsKey]
	var template []map[string]any
	if err := json.Unmarshal([]byte(raw), &template); err != nil {
		t.Fatalf("template not JSON: %s", raw)
	}
	if len(template) != 1 || template[0]["functionCall"] == nil || template[0]["thoughtSignature"] != "SIG-CALL" {
		t.Fatalf("template kept the empty text part: %s", raw)
	}
}

// Parts the adapter does not model — executableCode, codeExecutionResult,
// future kinds — are committed to the replay template verbatim. A text
// part that follows one must not be merged INTO it: the merge gate
// reserializes through the lossy PartBody shape, so the unmodeled
// payload is erased from history and from every later replay.
func TestStreamKeepsUnmodeledPartBeforeText(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"executableCode\":{\"language\":\"PYTHON\",\"code\":\"print(1)\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":4}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "go")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	raw := conv.Last().OptionalContent()[partsKey]
	if !strings.Contains(raw, "executableCode") {
		t.Fatalf("unmodeled part was destroyed by a following text part: %s", raw)
	}
	if !strings.Contains(raw, `"hi"`) {
		t.Fatalf("text part lost: %s", raw)
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// Context records are harness user lines now: an origin change and a
// completion reminder reach the wire as ordinary user text — never
// functionCall/functionResponse parts the model could answer.
func TestSystemReminderEmitsUserText(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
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

	model, _ := entity.NewModel("gemini-3-flash")
	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	wire := mustJSON(captured)
	for _, banned := range []string{"functionCall", "functionResponse"} {
		if strings.Contains(wire, `"`+banned+`"`) {
			t.Fatalf("context reminder fabricated a %s part: %s", banned, wire)
		}
	}
	if strings.Count(wire, "turn origin: the project board") != 1 ||
		strings.Count(wire, "Background completions the room has not read yet.") != 1 {
		t.Fatalf("reminder text missing or duplicated on the wire: %s", wire)
	}
}

func TestSignatureReplayAndMerge(t *testing.T) {
	// Template: signed thought part → verbatim; text marker → refill;
	// signed text → verbatim. Plus two parallel unsigned calls whose
	// results must merge into ONE user turn (same-role rule).
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
	})
	conv := newConv(t)
	asst, _ := entity.NewMessage(enum.RoleAssistant, "answer")
	tc1, _ := entity.NewToolCall("c1", "exec", `{"cmd":"a"}`, enum.TooltypeOrigin)
	tc2, _ := entity.NewToolCall("c2", "exec", `{"cmd":"b"}`, enum.TooltypeOrigin)
	tc1.SetOutput("out-a")
	tc2.SetOutput("out-b")
	asst.AddToolCall(tc1)
	asst.AddToolCall(tc2)
	asst.SetOptionalContent(partsKey, `[
		{"text":"hmm","thought":true,"thoughtSignature":"SIG-T"},
		{"refill":"text"},
		{"refill":"functionCall"},
		{"functionCall":{"name":"exec","args":{"cmd":"b"}},"thoughtSignature":"SIG-B"}
	]`)
	conv.Append(asst)
	m, _ := entity.NewMessage(enum.RoleUser, "next")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	contents, _ := captured["contents"].([]any)
	// model turn + ONE user turn (functionResponses + the "next" text
	// merged by the same-role rule).
	if len(contents) != 2 {
		t.Fatalf("contents: %+v", contents)
	}
	modelTurn := contents[0].(map[string]any)
	if modelTurn["role"] != "model" {
		t.Fatalf("first turn: %+v", contents)
	}
	parts := modelTurn["parts"].([]any)
	if len(parts) != 4 {
		t.Fatalf("model parts: %+v", parts)
	}
	if parts[0].(map[string]any)["thoughtSignature"] != "SIG-T" {
		t.Fatalf("thought part replay: %+v", parts[0])
	}
	if parts[1].(map[string]any)["text"] != "answer" {
		t.Fatalf("text refill: %+v", parts[1])
	}
	if parts[2].(map[string]any)["functionCall"] == nil {
		t.Fatalf("call refill: %+v", parts[2])
	}
	// Signed functionCall replays verbatim AND consumed tc2's slot —
	// so the refilled call must be tc1's (cmd a) and signed is cmd b.
	if !strings.Contains(mustJSON(parts[2]), `"cmd":"a"`) {
		t.Fatalf("unsigned call must refill first domain call: %+v", parts[2])
	}
	if parts[3].(map[string]any)["thoughtSignature"] != "SIG-B" {
		t.Fatalf("signed call replay: %+v", parts[3])
	}
	// functionResponses + the following user msg merge into ONE user turn.
	userTurn := contents[1].(map[string]any)
	if userTurn["role"] != "user" {
		t.Fatalf("result turn: %+v", userTurn)
	}
	var respCount int
	var sawNextText bool
	for _, p := range userTurn["parts"].([]any) {
		pp := p.(map[string]any)
		if pp["functionResponse"] != nil {
			respCount++
		}
		if pp["text"] == "next" {
			sawNextText = true
		}
	}
	if respCount != 2 || !sawNextText {
		t.Fatalf("merged user turn: %+v", userTurn)
	}
}

const streamFixture = `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"let me ","thought":true}]}}]}

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"think","thought":true,"thoughtSignature":"SIG-TH"}]}}]}

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}

data: {"candidates":[{"content":{"role":"model","parts":[{"text":" there","thoughtSignature":"SIG-A"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":15,"cachedContentTokenCount":40}}

`

func TestStreamRoundtrip(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ":streamGenerateContent") || r.URL.Query().Get("alt") != "sse" {
			t.Errorf("stream path: %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(streamFixture))
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")

	ev, h := events()
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, h); err != nil {
		t.Fatal(err)
	}

	last := conv.Last()
	if last == nil || last.Content() != "Hello there" || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("message: %+v", last)
	}
	if conv.Usage().InputTokens() != 60 || conv.Usage().OutputTokens() != 15 || conv.Usage().CacheReadTokens() != 40 {
		t.Fatalf("usage: %+v", conv.Usage())
	}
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

	// Template: thought part merged + signed; text merged with adopted sig.
	var template []map[string]any
	raw := last.OptionalContent()[partsKey]
	if raw == "" {
		t.Fatal("part template not stored")
	}
	json.Unmarshal([]byte(raw), &template)
	if len(template) != 2 || template[0]["thought"] != true || template[0]["thoughtSignature"] != "SIG-TH" {
		t.Fatalf("template: %s", raw)
	}
	if template[0]["text"] != "let me think" || template[1]["thoughtSignature"] != "SIG-A" {
		t.Fatalf("merged parts: %s", raw)
	}
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   int
	}{
		{429, `{"error":{"code":429,"message":"quota","status":"RESOURCE_EXHAUSTED"}}`, 429},
		{401, `{"error":{"code":401,"message":"bad key","status":"UNAUTHENTICATED"}}`, 401},
		{400, `{"error":{"code":400,"message":"input exceeds the maximum number of tokens","status":"INVALID_ARGUMENT"}}`, 413},
		{500, `{"error":{"code":500,"message":"boom","status":"INTERNAL"}}`, 500},
	} {
		svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.body))
		})
		conv := newConv(t)
		m, _ := entity.NewMessage(enum.RoleUser, "hi")
		conv.Append(m)
		model, _ := entity.NewModel("gemini-3-flash")
		err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil)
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
		// Nothing — the connection died before the first chunk.
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil)
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("want truncated stream error, got %v", err)
	}
}

func TestStreamMidError(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"error\":{\"code\":429,\"message\":\"quota\",\"status\":\"RESOURCE_EXHAUSTED\"}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil)
	ae, ok := err.(apperror.IAppError)
	if !ok || ae.StatusCode() != 429 {
		t.Fatalf("want 429, got %v", err)
	}
	if !ae.IsUpstream() {
		t.Fatal("provider failure must be marked upstream")
	}
}

// A mid-stream error with no message still names the provider status —
// the shared FailureMessage fallback wording.
func TestStreamMidErrorFallback(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"error\":{\"code\":500,\"status\":\"INTERNAL\"}}\n\n"))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil)
	ae, ok := err.(apperror.IAppError)
	if !ok || ae.StatusCode() != 500 {
		t.Fatalf("want 500, got %v", err)
	}
	if got := ae.Error(); got != "provider rejected the request (INTERNAL)" {
		t.Fatalf("message = %q", got)
	}
	if !ae.IsUpstream() {
		t.Fatal("provider failure must be marked upstream")
	}
}

func TestEncodeAttachmentRejectsPinnedRemoteURL(t *testing.T) {
	a, _ := valueobject.NewAttachment("https://example.com/x.png", "image/png")
	a.SetSHA256(strings.Repeat("a", 64))
	if _, err := encodeAttachment(a, wire.MediaRoot{}); err == nil {
		t.Fatal("pinned remote https attachment must fail")
	}
}

func TestImageFileAttachmentBecomesInlineData(t *testing.T) {
	img, readErr := os.ReadFile("../../../../../test/media/image.png")
	if readErr != nil {
		t.Fatal(readErr)
	}
	path := filepath.Join(t.TempDir(), "x.png")
	os.WriteFile(path, img, 0o644)

	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "look")
	a, _ := valueobject.NewAttachment("file://"+path, "image/png")
	a.SetName("x.png")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	contents, _ := captured["contents"].([]any)
	parts := contents[0].(map[string]any)["parts"].([]any)
	note := parts[1].(map[string]any)
	wantNote := `(attachment "x.png" saved at "` + path + `")`
	if note["text"] != wantNote {
		t.Fatalf("location note: %+v, want %q", note, wantNote)
	}
	imgPart := parts[2].(map[string]any)
	blob := imgPart["inlineData"].(map[string]any)
	if blob["mimeType"] != "image/png" || blob["data"] != base64.StdEncoding.EncodeToString(img) {
		t.Fatalf("inlineData: %+v", blob)
	}
}

func TestModelPathStripsPrefix(t *testing.T) {
	var gotPath string
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("google/gemini-3.6-flash")
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1beta/models/gemini-3.6-flash:generateContent" {
		t.Fatalf("path: %s", gotPath)
	}
}

func TestThinkingConfigFamilies(t *testing.T) {
	for _, tc := range []struct {
		modelID   string
		wantLevel string // "" → level must be absent
		wantNone  bool   // thinkingConfig omitted entirely
	}{
		{"gemini-3-flash", "low", false},
		{"gemini-3-pro", "high", false}, // xhigh clamps to high
		{"gemini-2.5-pro", "", false},   // includeThoughts only
		{"gemma-3-27b", "", true},       // rejects thinkingConfig
	} {
		var captured map[string]any
		svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
			captured = decodeReq(t, r)
			json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
		})
		conv := newConv(t)
		m, _ := entity.NewMessage(enum.RoleUser, "hi")
		conv.Append(m)
		model, _ := entity.NewModel(tc.modelID)
		eff := enum.EffortLow
		if tc.wantLevel == "high" {
			eff = enum.EffortXHigh
		}
		model.SetEffort(eff)
		if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
			t.Fatal(err)
		}
		gc, _ := captured["generationConfig"].(map[string]any)
		th, hasTh := gc["thinkingConfig"].(map[string]any)
		if tc.wantNone {
			if hasTh {
				t.Fatalf("%s: thinkingConfig must be omitted: %+v", tc.modelID, th)
			}
			continue
		}
		if !hasTh || th["includeThoughts"] != true {
			t.Fatalf("%s: thinkingConfig: %+v", tc.modelID, gc["thinkingConfig"])
		}
		if tc.wantLevel == "" {
			if th["thinkingLevel"] != nil || th["thinkingBudget"] != nil {
				t.Fatalf("%s: 2.5 must carry neither level nor budget: %+v", tc.modelID, th)
			}
		} else if th["thinkingLevel"] != tc.wantLevel {
			t.Fatalf("%s: thinkingLevel: %+v", tc.modelID, th)
		}
	}
}

func TestEscapeHatch(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	model.SetOptionalContent("generatecontent.toolConfig", `{"functionCallingConfig":{"mode":"ANY"}}`)
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	tc, _ := captured["toolConfig"].(map[string]any)
	fcc, _ := tc["functionCallingConfig"].(map[string]any)
	if fcc["mode"] != "ANY" {
		t.Fatalf("escape hatch: %+v", captured["toolConfig"])
	}
}

// A transport reset after a completed turn must not discard accumulated
// data. This wire uses EOF as its terminal marker, but a finishReason
// already proves the turn ended — an RST on the tail is a flaky
// network, not a truncated response.
func TestStreamResetAfterFinishReasonCommits(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		payload := "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1,\"candidatesTokenCount\":1,\"totalTokenCount\":2}}\n\n"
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
		time.Sleep(150 * time.Millisecond) // client consumes the chunk, blocks on read
		if tc, ok := conn.(*net.TCPConn); ok {
			tc.SetLinger(0) // RST — the realistic flaky-network tail
		}
		conn.Close()
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")
	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatalf("reset after finishReason must not fail a completed turn: %v", err)
	}
	if last := conv.Last(); last == nil || last.Content() != "hi" {
		t.Fatalf("completed turn lost: %+v", conv.Last())
	}
}

// A 200 with an empty candidate list is not a successful empty answer.
// Native Gemini can answer this way when a request is malformed or a
// safety layer strips everything; the caller needs a failure it can show.
func TestStreamEmptyCandidatesFails(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"candidates\":[],\"usageMetadata\":{\"promptTokenCount\":4}}\n\n"))
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")

	err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil)
	if err == nil {
		t.Fatal("empty candidate list must fail the send")
	}
	if code := apperror.As(err).StatusCode(); code != 502 {
		t.Fatalf("empty candidates → %v (status %d), want 502", err, code)
	}
	if got := len(conv.Messages()); got != 1 {
		t.Fatalf("empty candidate committed a message: %d messages", got)
	}
}

// finishReason=SAFETY with no text is a blocked answer, not a successful
// empty turn. The UI must receive a failure it can explain.
func TestStreamSafetyWithoutTextFails(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\"},\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[]},\"finishReason\":\"SAFETY\"}]}\n\n"))
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")

	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err == nil {
		t.Fatal("safety-blocked stream must fail the send")
	}
	if got := len(conv.Messages()); got != 1 {
		t.Fatalf("safety block committed a message: %d messages", got)
	}
}

// The unary surface must make the same distinction.
func TestUnarySafetyWithoutTextFails(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"promptFeedback": map[string]any{"blockReason": "SAFETY"},
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{}},
				"finishReason": "SAFETY",
			}},
		})
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")

	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err == nil {
		t.Fatal("safety-blocked unary response must fail the send")
	}
	if got := len(conv.Messages()); got != 1 {
		t.Fatalf("safety block committed a message: %d messages", got)
	}
}

// Gemini 3 rejects any replayed functionCall part without a
// thoughtSignature (400 INVALID_ARGUMENT). A call on a non-assistant
// message has no wire home — this surface replays only calls the
// model made. Encoding one as a synthetic functionCall would emit an
// unsigned part the API rejects, so the encoder drops it: the turn
// carries text only.
func TestNonAssistantCallNeverEmitsFunctionCall(t *testing.T) {
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
	})

	conv := newConv(t)
	sys, _ := entity.NewMessage(enum.RoleSystem, "")
	call, _ := entity.NewToolCall("call_ws", "project_context", `{"path":"/srv/ws"}`, enum.TooltypeDelegated)
	call.SetStoredOutput("workspace changed to /srv/ws", "")
	sys.AddToolCall(call)
	conv.Append(sys)
	user, _ := entity.NewMessage(enum.RoleUser, "hello")
	conv.Append(user)

	model, _ := entity.NewModel("gemini-3-flash")
	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	contents, _ := captured["contents"].([]any)
	for _, raw := range contents {
		c, _ := raw.(map[string]any)
		if c["role"] != "model" {
			continue
		}
		parts, _ := c["parts"].([]any)
		for _, praw := range parts {
			p, _ := praw.(map[string]any)
			if p["functionCall"] == nil {
				continue
			}
			if sig, _ := p["thoughtSignature"].(string); sig == "" {
				t.Fatalf("model functionCall without thoughtSignature: %v", p)
			}
		}
	}
	if strings.Contains(mustJSON(captured), "functionCall") {
		t.Fatal("a call on a non-assistant message fabricated a functionCall part")
	}
}

// A candidate whose only parts are thoughts carries no answer. The
// thought template is replay metadata (and the thinking block UI), not
// assistant content; committing it as a successful STOP turn leaves a
// bubble with no answer and no failure card.
func TestStreamThoughtOnlyIsAnEmptyAnswer(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"thinking only\",\"thought\":true,\"thoughtSignature\":\"sig-thought\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":4}}\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("gemini-3-flash")
	err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil)
	if err == nil {
		t.Fatal("thought-only stream must fail as an empty answer")
	}
	if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant {
		t.Fatalf("thought-only turn committed: %+v", last.OptionalContent())
	}
}

// Legacy functionCall parts may omit the provider id; the adapter then
// falls back to the function name. Two parallel calls to the same tool
// (read two files) would collapse onto one internal id, so the first
// SetToolOutput overwrites the first call and the second keeps no
// result. Synthetic ids must stay unique while the provider-facing
// replay still omits the id it never issued.
func TestParallelMissingIDsGetDistinctInternalIDs(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(okBody([]any{
			map[string]any{"functionCall": map[string]any{"name": "read_file", "args": map[string]any{"path": "a.txt"}}},
			map[string]any{"functionCall": map[string]any{"name": "read_file", "args": map[string]any{"path": "b.txt"}}},
		}))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("gemini-2.5-flash")
	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	if last == nil || len(last.ToolCalls()) != 2 {
		t.Fatalf("calls = %+v", last)
	}
	a, b := last.ToolCalls()[0], last.ToolCalls()[1]
	if a.ID() == b.ID() {
		t.Fatalf("parallel id-less calls collapsed onto id %q", a.ID())
	}
	if a.Input() == b.Input() {
		t.Fatalf("inputs collapsed: %q", a.Input())
	}
	for _, tc := range []entity.ToolCall{a, b} {
		if tc.OptionalContent()[callIDKey] != "" {
			t.Fatalf("synthetic id %q must not become a provider call id", tc.OptionalContent()[callIDKey])
		}
	}
}

// An image model answers with inlineData and no text. That part is the
// deliverable, but the adapter keeps it only as a raw replay template:
// the Message has no attachment, so the UI (which renders message
// attachments) shows a successful but completely blank assistant stripe.
func TestInlineDataOnlyReplyCarriesAttachment(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(okBody([]any{
			map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": "aGVsbG8="}},
		}))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("gemini-2.5-flash-image")
	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatalf("inline image must settle as a reply, not an error: %v", err)
	}
	last := conv.Last()
	if last == nil {
		t.Fatal("no assistant message committed")
	}
	atts := last.Attachments()
	if len(atts) != 1 || atts[0].Modality() != enum.ModalityImage {
		t.Fatalf("inline image is invisible to the message surface: content=%q attachments=%+v", last.Content(), atts)
	}
}

// The model id is placed in the request URL path. A user- or catalog-
// supplied id containing a query/fragment delimiter must not be parsed
// as URL syntax: `gemini?x` would otherwise send the `:generateContent`
// suffix as part of the query and address a different model.
func TestModelIDIsURLPathEncoded(t *testing.T) {
	var gotPath, gotRawQuery string
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotRawQuery = r.URL.Path, r.URL.RawQuery
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("gemini?x=1")
	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err != nil {
		return // rejecting the unsafe id is also safe
	}
	if gotRawQuery != "" {
		t.Fatalf("model id leaked into the query: rawQuery=%q path=%q", gotRawQuery, gotPath)
	}
	if !strings.Contains(gotPath, "gemini?x=1") {
		t.Fatalf("model id not preserved as one path segment: path=%q", gotPath)
	}
}

// Same wire-required default as messages: generationConfig.maxOutputTokens
// does not fit a model whose declared total context is only 4k. A fixed
// 16k ask is an impossible request; cap it by the declared window (or
// reject the model) before sending.
func TestDefaultMaxOutputRespectsSmallContext(t *testing.T) {
	conv := newConv(t)
	model, _ := entity.NewModel("small-context")
	model.SetContextWindow(4096)
	body, err := encodeRequest(conv, model, wire.MediaRoot{})
	if err != nil {
		return // rejecting the model is also safe
	}
	if body.GenerationConfig != nil && body.GenerationConfig.MaxOutput > 4096 {
		t.Fatalf("maxOutputTokens=%d exceeds declared contextWindow=4096", body.GenerationConfig.MaxOutput)
	}
}

// The same input/output reservation applies here: maxOutputTokens capped
// at the raw context still exceeds the window once the prompt is added.
func TestDefaultMaxOutputLeavesRoomForPrompt(t *testing.T) {
	conv := newConv(t)
	user, _ := entity.NewMessage(enum.RoleUser, strings.Repeat("x", 4000))
	conv.Append(user)
	model, _ := entity.NewModel("small-context")
	model.SetContextWindow(4096)
	body, err := encodeRequest(conv, model, wire.MediaRoot{})
	if err != nil {
		return // rejecting the model is also safe
	}
	input := conv.EstimatedTokens()
	if input == 0 {
		t.Fatal("test setup has no input estimate")
	}
	if body.GenerationConfig != nil && body.GenerationConfig.MaxOutput+input > 4096 {
		t.Fatalf("maxOutputTokens=%d plus estimated input=%d exceeds contextWindow=4096",
			body.GenerationConfig.MaxOutput, input)
	}
}

// An explicit request cap is bounded against the raw context at write
// time, but not against the prompt sharing that context. The explicit
// maxOutputTokens path must still leave room for the input it ships.
func TestExplicitMaxOutputLeavesRoomForPrompt(t *testing.T) {
	conv := newConv(t)
	user, _ := entity.NewMessage(enum.RoleUser, strings.Repeat("x", 4000))
	conv.Append(user)
	maxOut := 4096
	model, _ := entity.NewModel("small-context")
	model.SetContextWindow(4096)
	model.SetMaxOutputTokens(&maxOut)
	body, err := encodeRequest(conv, model, wire.MediaRoot{})
	if err != nil {
		return // rejecting the model is also safe
	}
	input := conv.EstimatedTokens()
	if input == 0 {
		t.Fatal("test setup has no input estimate")
	}
	if body.GenerationConfig != nil && body.GenerationConfig.MaxOutput+input > 4096 {
		t.Fatalf("maxOutputTokens=%d plus estimated input=%d exceeds contextWindow=4096",
			body.GenerationConfig.MaxOutput, input)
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

// A settled unary attempt records its row — contents entries count the
// wire turns (the system prompt rides systemInstruction, not a content),
// and usage normalizes off usageMetadata.
func TestRecordUnary(t *testing.T) {
	calls := &fakeCalls{}
	_, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "hi"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{
				"promptTokenCount": 1000, "candidatesTokenCount": 40, "thoughtsTokenCount": 10,
				"cachedContentTokenCount": 900,
			},
		})
	})
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

	conv := newConv(t)
	conv.SetSystemPrompt("be brief")
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	tool, _ := valueobject.NewToolSchema("get_time", "current time", json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	conv.SetTools([]valueobject.ToolSchema{tool})
	model, _ := entity.NewModel("gemini-x")

	if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	rec := calls.last(t)
	if rec.Model != "gemini-x" || rec.Stream || rec.Failed || rec.StatusCode != 200 {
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
	if rec.Input != 100 || rec.CacheRead != 900 || rec.Output != 50 {
		t.Fatalf("usage delta: %+v", rec)
	}
	if rec.TTFTMS != 0 {
		t.Fatalf("unary ttft_ms must be 0: %+v", rec)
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
			contents := encodeMessage(msg, model, wire.MediaRoot{Readers: tc.readers}, entity.NewestToolImages([]entity.Message{msg}))
			if len(contents) != 1 || len(contents[0].Parts) != 2 {
				t.Fatalf("want text plus placeholder, got %#v", contents)
			}
			part, ok := contents[0].Parts[1].(PartBody)
			if !ok || part.Text != tc.want {
				t.Fatalf("placeholder = %#v, want %q", contents[0].Parts[1], tc.want)
			}
		})
	}
}

// A markdown report whose host could only call it application/octet-stream
// is words a model reads: it rides as a text part, never as inlineData of a
// MIME type this wire rejects for the whole request.
func TestMarkdownAttachmentArrivesAsText(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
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
	model, _ := entity.NewModel("gemini-3-flash")

	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(captured)
	if strings.Contains(string(raw), `"inlineData"`) {
		t.Fatalf("an inlineData part reached the wire: %s", raw)
	}
	contents, _ := captured["contents"].([]any)
	parts, _ := contents[0].(map[string]any)["parts"].([]any)
	found := false
	for _, rawPart := range parts {
		p, _ := rawPart.(map[string]any)
		text, _ := p["text"].(string)
		if strings.Contains(text, `<attachment name="report.md"`) &&
			strings.Contains(text, "[REPORT] implementation done.") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the report did not arrive as a text part: %+v", parts)
	}
}

func TestPdfAttachmentStaysInlineData(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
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
	model, _ := entity.NewModel("gemini-3-flash")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityFile})

	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	contents, _ := captured["contents"].([]any)
	parts, _ := contents[0].(map[string]any)["parts"].([]any)
	var blob map[string]any
	for _, rawPart := range parts {
		if p, _ := rawPart.(map[string]any); p["inlineData"] != nil {
			blob, _ = p["inlineData"].(map[string]any)
		}
	}
	if blob == nil || blob["mimeType"] != "application/pdf" {
		t.Fatalf("inlineData: %+v, want a pdf blob", blob)
	}
}

// A document format this wire does not accept is named with its local copy,
// never sent as inlineData of an unsupported MIME type.
func TestUnsupportedDocumentIsNamed(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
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
	model, _ := entity.NewModel("gemini-3-flash")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityFile})

	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(captured)
	if strings.Contains(string(raw), `"inlineData"`) {
		t.Fatalf("an inlineData part reached the wire: %s", raw)
	}
	if !strings.Contains(string(raw), "not carried") {
		t.Fatalf("the docx must be named, not carried: %s", raw)
	}
}

// Text tool output rides the same way after its functionResponse: a text
// part, never inlineData.
func TestToolOutputMarkdownArrivesAsText(t *testing.T) {
	root := t.TempDir()
	var captured map[string]any
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		captured = decodeReq(t, r)
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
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
	model, _ := entity.NewModel("gemini-3-flash")

	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(captured)
	if strings.Contains(string(raw), `"inlineData"`) {
		t.Fatalf("an inlineData part reached the wire: %s", raw)
	}
	contents, _ := captured["contents"].([]any)
	found := false
	for _, rawContent := range contents {
		parts, _ := rawContent.(map[string]any)["parts"].([]any)
		for _, rawPart := range parts {
			p, _ := rawPart.(map[string]any)
			text, _ := p["text"].(string)
			if strings.Contains(text, `<attachment name="note.md"`) {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("the tool-output report did not arrive as text: %s", raw)
	}
}

// A cloud-identity provider (Vertex AI) authenticates with the OAuth2
// access token as Bearer — x-goog-api-key is the API-key form and must not
// be sent.
func TestCloudIdentitySendsBearer(t *testing.T) {
	var auth, goog string
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		goog = r.Header.Get("x-goog-api-key")
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "hi"}}))
	})
	cred, err := valueobject.NewCloudIdentityCredential(valueobject.CloudSourceADC, "")
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(cred)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("gemini-3-flash")
	ev, h := events()
	_ = ev
	if err := svc.Send(context.Background(), conv, prov, "ya29.minted", "", model, h); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer ya29.minted" {
		t.Fatalf("Authorization = %q", auth)
	}
	if goog != "" {
		t.Fatalf("x-goog-api-key = %q, want absent", goog)
	}
}

// Only the two newest tool-output images ride a request: an older one is
// replaced by a note naming its saved copy inside its functionResponse,
// and an owner-uploaded image in a user message is never touched by the cap.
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
		json.NewEncoder(w).Encode(okBody([]any{map[string]any{"text": "ok"}}))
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

	model, _ := entity.NewModel("gemini-3-flash")
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	if err := svc.Send(context.Background(), conv, prov, "gkey-test", "", model, nil); err != nil {
		t.Fatal(err)
	}

	contents, _ := captured["contents"].([]any)
	oldest := ""
	toolImages := 0
	userImage := false
	for _, raw := range contents {
		c, _ := raw.(map[string]any)
		parts, _ := c["parts"].([]any)
		answers := false
		for _, rp := range parts {
			p, _ := rp.(map[string]any)
			if fr, ok := p["functionResponse"].(map[string]any); ok {
				answers = true
				resp, _ := fr["response"].(map[string]any)
				if result, _ := resp["result"].(string); strings.Contains(result, "loaded call_1") {
					oldest = result
				}
			}
		}
		for _, rp := range parts {
			p, _ := rp.(map[string]any)
			if p["inlineData"] == nil {
				continue
			}
			if answers {
				toolImages++
			} else {
				userImage = true
			}
		}
	}
	if !strings.Contains(oldest, "(older tool image omitted — only the 2 newest tool images are sent") ||
		!strings.Contains(oldest, `saved at "`+shot1+`"`) {
		t.Fatalf("oldest tool output must carry the note naming its saved copy: %q", oldest)
	}
	if toolImages != entity.ToolImagesOnWire {
		t.Fatalf("want %d tool-output image parts, got %d", entity.ToolImagesOnWire, toolImages)
	}
	if !userImage {
		t.Fatal("owner-uploaded image must still encode as an inlineData part")
	}
}

func TestRawUsageGeminiReportedZeroVersusAbsent(t *testing.T) {
	cases := []struct {
		name         string
		usage        map[string]any
		wantOutput   int
		wantReported bool
	}{
		{"absent", nil, 0, false},
		{"reported zero", map[string]any{"promptTokenCount": 0, "cachedContentTokenCount": 0, "candidatesTokenCount": 5}, 5, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := &fakeCalls{}
			_, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
				body := map[string]any{
					"candidates": []any{map[string]any{
						"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "hi"}}},
						"finishReason": "STOP",
					}},
				}
				if tc.usage != nil {
					body["usageMetadata"] = tc.usage
				}
				json.NewEncoder(w).Encode(body)
			})
			svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			model, _ := entity.NewModel("gemini-x")
			if err := svc.Send(t.Context(), conv, prov, "gkey-test", "", model, nil); err != nil {
				t.Fatal(err)
			}
			rec := calls.last(t)
			if rec.Input != 0 || rec.CacheRead != 0 || rec.Output != tc.wantOutput {
				t.Fatalf("normalized usage changed: %+v", rec)
			}
			if !tc.wantReported {
				if rec.RawUsage.Input != nil || rec.RawUsage.CacheRead != nil {
					t.Fatalf("absent usage must stay unreported: %+v", rec.RawUsage)
				}
				return
			}
			if rec.RawUsage.Input == nil || *rec.RawUsage.Input != 0 || rec.RawUsage.CacheRead == nil || *rec.RawUsage.CacheRead != 0 {
				t.Fatalf("reported zeroes did not survive: %+v", rec.RawUsage)
			}
		})
	}
}
