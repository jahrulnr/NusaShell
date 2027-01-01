package textcompletion

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"io"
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
	textwire "github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// newService spins an httptest server and a fake provider pointing at it.
func newService(t *testing.T, stream bool, handler http.HandlerFunc) (*Service, *aggregate.Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	prov, err := aggregate.NewProvider("test", "t", srv.URL, enum.StyleCompletion)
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

func TestUnaryRoundtrip(t *testing.T) {
	var captured RequestBody
	var raw map[string]json.RawMessage
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Error("missing auth header")
		}
		if got := r.Header.Get("User-Agent"); got != textwire.UserAgent() {
			t.Errorf("User-Agent = %q, want %q", got, textwire.UserAgent())
		}
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &captured)
		json.Unmarshal(body, &raw)
		w.Header().Set("x-request-id", "req-1")
		json.NewEncoder(w).Encode(map[string]any{
			"model": "m", "choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": "hello there"},
				"finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 50,
				"total_tokens": 1050, "prompt_tokens_details": map[string]any{"cached_tokens": 900}},
		})
	})

	conv := newConv(t)
	conv.SetSystemPrompt("be brief")
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	tool, _ := valueobject.NewToolSchema("get_time", "current time", json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	hidden, _ := valueobject.NewToolSchema("sys", "", nil, true, enum.ToolPermissionSystem)
	conv.SetTools([]valueobject.ToolSchema{tool, hidden})

	model, _ := entity.NewModel("m")
	half := 0.5
	model.SetTemperature(&half)

	ev, h := events()
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, h)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}

	// Wire request shape.
	if captured.Model != "m" || captured.Temperature == nil || *captured.Temperature != 0.5 {
		t.Fatalf("params: %+v", captured)
	}
	if captured.PromptCacheKey != conv.ID() {
		t.Fatalf("prompt cache key: %+v", captured)
	}
	// The option's presence is the contract matrix in prompt_cache_test.go:
	// nothing declares it for this model, so its absence here is one row of it.
	if captured.Messages[0].Role != "system" || captured.Messages[1].Role != "user" {
		t.Fatalf("message order: %+v", captured.Messages)
	}
	if len(captured.Tools) != 1 || captured.Tools[0].Function.Name != "get_time" {
		t.Fatal("system-permission tool leaked onto wire")
	}

	// Domain effects.
	last := conv.Last()
	if last == nil || last.Content() != "hello there" || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("message: %+v", last)
	}
	if conv.Usage().TotalInput() != 1000 || conv.Usage().InputTokens() != 100 {
		t.Fatalf("usage not normalized: %+v", conv.Usage())
	}
	// Uniform event contract: delta + finished.
	if len(*ev) != 2 || (*ev)[0].Kind() != enum.TurnEventDelta || (*ev)[1].Kind() != enum.TurnEventFinished {
		t.Fatalf("events: %+v", *ev)
	}
}

func TestImageFileAttachmentBecomesDataURI(t *testing.T) {
	img, readErr := os.ReadFile("../../../../../test/media/image.png")
	if readErr != nil {
		t.Fatal(readErr)
	}
	path := filepath.Join(t.TempDir(), "x.png")
	os.WriteFile(path, img, 0o644)

	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		})
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "see this")
	a, _ := valueobject.NewAttachment("file://"+path, "image/png")
	a.SetName("x.png")
	m.AddAttachment(a)
	conv.Append(m)

	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	parts, ok := captured.Messages[0].Content.([]any)
	if !ok || len(parts) != 3 {
		t.Fatalf("expected text+note+image parts, got %v", captured.Messages[0].Content)
	}
	wantNote := `(attachment "x.png" saved at "` + path + `")`
	if parts[1].(map[string]any)["text"] != wantNote {
		t.Fatalf("location note = %q, want %q", parts[1].(map[string]any)["text"], wantNote)
	}
	imgPart := parts[2].(map[string]any)
	url := imgPart["image_url"].(map[string]any)["url"].(string)
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(img)
	if url != want {
		t.Fatalf("image_url = %q", url)
	}
}

func TestToolCallsRoundtrip(t *testing.T) {
	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0, "finish_reason": "tool_calls",
				"message": map[string]any{"role": "assistant", "content": nil,
					"tool_calls": []any{map[string]any{"id": "call_1", "type": "function",
						"function": map[string]any{"name": "get_time", "arguments": `{"tz":"utc"}`}}}}}},
		})
	})

	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "time?")
	conv.Append(u)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	if len(last.ToolCalls()) != 1 || last.ToolCalls()[0].Name() != "get_time" ||
		last.ToolCalls()[0].Input() != `{"tz":"utc"}` ||
		last.ToolCalls()[0].Type() != enum.TooltypeOrigin {
		t.Fatalf("tool call: %+v", last.ToolCalls())
	}

	// Execute + re-send: wire must carry assistant tool_calls + tool message.
	last.SetToolOutput("call_1", "12:00")
	reply, err = svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	var sawAssistant, sawTool bool
	for _, m := range captured.Messages {
		if m.Role == "assistant" && len(m.ToolCalls) == 1 && m.ToolCalls[0].ID == "call_1" {
			sawAssistant = true
		}
		if m.Role == "tool" && m.ToolCallID == "call_1" {
			sawTool = true
			content, ok := m.Content.(string)
			if !ok || !strings.Contains(content, `<untrusted_tool latency="`) || !strings.Contains(content, "12:00") || !strings.HasSuffix(content, "</untrusted_tool>") {
				t.Fatalf("provider tool output lost evidence envelope: %#v", m.Content)
			}
		}
	}
	if !sawAssistant || !sawTool {
		t.Fatalf("tool roundtrip broken: %+v", captured.Messages)
	}
}

// Tool output attachments leave history as a synthetic user message right
// after the tool message — the tool role itself stays text-only.
func TestToolOutputAttachmentsBecomeUserParts(t *testing.T) {
	img, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvAkAAAAcQ/Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "shot.webp")
	if err := os.WriteFile(path, img, 0o644); err != nil {
		t.Fatal(err)
	}

	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		})
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, _ := entity.NewToolCall("call_1", "read_media", `{"path":"shot.webp"}`, enum.TooltypeOrigin)
	m.AddToolCall(tc)
	m.SetToolOutput("call_1", "loaded image shot.webp")
	att, _ := valueobject.NewAttachment("file://"+path, "image/webp")
	att.SetName("shot.webp")
	if err := m.SetToolOutputAttachments("call_1", []valueobject.Attachment{att}); err != nil {
		t.Fatal(err)
	}
	conv.Append(m)

	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if len(captured.Messages) != 3 {
		t.Fatalf("want assistant+tool+user, got %+v", captured.Messages)
	}
	tool := captured.Messages[1]
	if tool.Role != "tool" || tool.ToolCallID != "call_1" {
		t.Fatalf("tool message malformed: %+v", tool)
	}
	media := captured.Messages[2]
	if media.Role != "user" {
		t.Fatalf("attachment carrier must be a user message, got %+v", media)
	}
	parts, ok := media.Content.([]any)
	if !ok || len(parts) != 3 {
		t.Fatalf("expected label+note+image parts, got %v", media.Content)
	}
	wantNote := `(attachment "shot.webp" saved at "` + path + `")`
	if parts[1].(map[string]any)["text"] != wantNote {
		t.Fatalf("location note = %q, want %q", parts[1].(map[string]any)["text"], wantNote)
	}
	url := parts[2].(map[string]any)["image_url"].(map[string]any)["url"].(string)
	payload, ok := strings.CutPrefix(url, "data:image/jpeg;base64,")
	if !ok {
		t.Fatalf("a WebP must travel as JPEG, got %.40s", url)
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	got, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if b := got.Bounds(); b.Dx() != 3 || b.Dy() != 2 {
		t.Fatalf("decoded %dx%d, want 3x2", b.Dx(), b.Dy())
	}
}

// A model that never declared image input gets an honest placeholder
// instead of a dead payload — the gate lives at send time, not record time.
func TestToolOutputAttachmentGatedByModality(t *testing.T) {
	root := t.TempDir()
	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		})
	})
	svc.fileRoot = root

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, _ := entity.NewToolCall("call_1", "read_media", `{}`, enum.TooltypeOrigin)
	m.AddToolCall(tc)
	m.SetToolOutput("call_1", "loaded")
	missing, _ := valueobject.NewAttachment("file://"+filepath.Join(root, "nonexistent.png"), "image/png")
	m.SetToolOutputAttachments("call_1", []valueobject.Attachment{missing})
	conv.Append(m)

	// text-only model: the note degrades into the tool output itself —
	// no media parts survive, so no synthesized user message at all.
	model, _ := entity.NewModel("m")
	model.SetInputModalities([]enum.Modality{enum.ModalityText})
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if len(captured.Messages) != 2 {
		t.Fatalf("expected assistant+tool only, got %d messages", len(captured.Messages))
	}
	text, _ := captured.Messages[1].Content.(string)
	if !strings.Contains(text, "omitted") {
		t.Fatalf("expected omitted note in tool output, got %q", text)
	}

	// vision-capable model but the file is gone: same — the note rides in
	// the tool output, never a fake user turn. (The first reply appended
	// an assistant message, so the count is three, not two.)
	model, _ = entity.NewModel("m")
	reply, err = svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	for _, mm := range captured.Messages {
		if mm.Role == enum.RoleUser.String() {
			t.Fatalf("no user message may be synthesized, got %+v", mm.Content)
		}
	}
	text, _ = captured.Messages[1].Content.(string)
	if !strings.Contains(text, "unavailable") {
		t.Fatalf("expected unavailable note in tool output, got %q", text)
	}
}

// With multiple origin calls the tool results must stay one contiguous
// block — a media-bearing earlier call pushes its synthetic user message
// after the whole run, never between two tool messages. Strict providers
// reject interleaved orders, and a persisted poisoned history would fail
// every subsequent send.
func TestToolOutputAttachmentsKeepToolBlockContiguous(t *testing.T) {
	img, readErr := os.ReadFile("../../../../../test/media/image.png")
	if readErr != nil {
		t.Fatal(readErr)
	}
	path := filepath.Join(t.TempDir(), "shot.png")
	os.WriteFile(path, img, 0o644)

	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		})
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc1, _ := entity.NewToolCall("call_1", "read_media", `{"path":"shot.png"}`, enum.TooltypeOrigin)
	tc2, _ := entity.NewToolCall("call_2", "read_file", `{"path":"x.txt"}`, enum.TooltypeOrigin)
	m.AddToolCall(tc1)
	m.AddToolCall(tc2)
	m.SetToolOutput("call_1", "loaded image")
	m.SetToolOutput("call_2", "file content")
	att, _ := valueobject.NewAttachment("file://"+path, "image/png")
	m.SetToolOutputAttachments("call_1", []valueobject.Attachment{att})
	conv.Append(m)

	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if len(captured.Messages) != 4 {
		t.Fatalf("want assistant+tool+tool+user, got %+v", captured.Messages)
	}
	if captured.Messages[1].Role != "tool" || captured.Messages[1].ToolCallID != "call_1" ||
		captured.Messages[2].Role != "tool" || captured.Messages[2].ToolCallID != "call_2" ||
		captured.Messages[3].Role != "user" {
		t.Fatalf("tool block must stay contiguous, got %+v", captured.Messages)
	}
	parts, _ := captured.Messages[3].Content.([]any)
	label, _ := parts[0].(map[string]any)["text"].(string)
	if !strings.Contains(label, "call_1") {
		t.Fatalf("detached carrier must name its call, got %q", label)
	}
}

// A pinned attachment whose bytes changed since the tool checked them
// degrades to the same unavailable placeholder as a missing file — never
// a different payload than what was sniffed.
func TestToolOutputAttachmentPinMismatchDegrades(t *testing.T) {
	img := []byte{0x89, 0x50, 0x4e, 0x47}
	path := filepath.Join(t.TempDir(), "shot.png")
	os.WriteFile(path, img, 0o644)

	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		})
	})
	svc.fileRoot = filepath.Dir(path)

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, _ := entity.NewToolCall("call_1", "read_media", `{}`, enum.TooltypeOrigin)
	m.AddToolCall(tc)
	m.SetToolOutput("call_1", "loaded")
	att, _ := valueobject.NewAttachment("file://"+path, "image/png")
	att.SetSHA256("0bad") // any digest ≠ the file's
	m.SetToolOutputAttachments("call_1", []valueobject.Attachment{att})
	conv.Append(m)

	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := captured.Messages[1].Content.(string)
	if !strings.Contains(text, "unavailable") {
		t.Fatalf("pin mismatch must degrade in the tool output, got %q", text)
	}
	if !strings.Contains(text, `saved at "`+path+`"`) {
		t.Fatalf("placeholder must name the stored copy path, got %q", text)
	}
}

func TestUserAttachmentUnavailableDegradesToPlaceholder(t *testing.T) {
	root := t.TempDir()
	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		}); err != nil {
			t.Errorf("encode response: %v", err)
		}
	})
	svc.fileRoot = root

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "inspect this image")
	missing, _ := valueobject.NewAttachment("file://"+filepath.Join(root, "gone", "shot.png"), "image/png")
	missing.SetName("/secret/project/shot.png")
	m.AddAttachment(missing)
	conv.Append(m)
	model, _ := entity.NewModel("m")

	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)

	if err != nil {
		t.Fatalf("missing attachment must not fail the provider request: %v", err)
	}
	parts, ok := captured.Messages[0].Content.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("want text plus unavailable placeholder, got %#v", captured.Messages[0].Content)
	}
	text, _ := parts[1].(map[string]any)["text"].(string)
	missingPath := filepath.Join(root, "gone", "shot.png")
	want := `(media attachment unavailable: shot.png; saved at "` + missingPath + `")`
	if text != want || strings.Contains(text, "/secret/") {
		t.Fatalf("unsafe or missing placeholder: %q, want %q without the original secret path", text, want)
	}
}

func TestUserAttachmentGatedByModality(t *testing.T) {
	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		}); err != nil {
			t.Errorf("encode response: %v", err)
		}
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "inspect this image")
	missing, _ := valueobject.NewAttachment("file:///not-resolved.png", "image/png")
	m.AddAttachment(missing)
	conv.Append(m)
	model, _ := entity.NewModel("m")
	model.SetInputModalities([]enum.Modality{enum.ModalityText})

	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)

	if err != nil {
		t.Fatalf("unsupported attachment must degrade instead of failing: %v", err)
	}
	parts, ok := captured.Messages[0].Content.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("want text plus omitted placeholder, got %#v", captured.Messages[0].Content)
	}
	text, _ := parts[1].(map[string]any)["text"].(string)
	if !strings.Contains(text, "omitted") {
		t.Fatalf("want modality placeholder, got %q", text)
	}
}

func TestUserAttachmentOutsideConfiguredRootDegrades(t *testing.T) {
	img := []byte{0x89, 0x50, 0x4e, 0x47}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(outside, img, 0o600); err != nil {
		t.Fatal(err)
	}
	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		}); err != nil {
			t.Errorf("encode response: %v", err)
		}
	})
	svc.fileRoot = root

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "inspect this image")
	att, _ := valueobject.NewAttachment("file://"+outside, "image/png")
	att.SetName("shot.png")
	m.AddAttachment(att)
	conv.Append(m)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatalf("out-of-root attachment must degrade rather than abort: %v", err)
	}
	parts, ok := captured.Messages[0].Content.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("want text plus unavailable placeholder, got %#v", captured.Messages[0].Content)
	}
	placeholder, _ := parts[1].(map[string]any)["text"].(string)
	want := `(media attachment unavailable: shot.png; saved at "` + outside + `")`
	if placeholder != want {
		t.Fatalf("out-of-root placeholder = %q, want %q", placeholder, want)
	}
}

func TestStreamAssemblesMessage(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hel\"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lo\"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"f\",\"arguments\":\"{}\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	})

	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(u)
	model, _ := entity.NewModel("m")

	ev, h := events()
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, h)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	if last.Content() != "Hello" || last.FinishReason() != enum.FinishReasonToolCalls {
		t.Fatalf("assembled: %+v", last)
	}
	if len(last.ToolCalls()) != 1 || last.ToolCalls()[0].ID() != "c1" {
		t.Fatalf("streamed call: %+v", last.ToolCalls())
	}
	if conv.Usage().TotalInput() != 10 {
		t.Fatal("stream usage lost")
	}
	var deltas, finished int
	for _, e := range *ev {
		switch e.Kind() {
		case enum.TurnEventDelta:
			deltas++
		case enum.TurnEventFinished:
			finished++
		}
	}
	if deltas != 2 || finished != 1 {
		t.Fatalf("events: %+v", *ev)
	}
}

// A call with no arguments is complete the moment the provider's
// finish_reason lands — "arguments" empty or absent is the zero-arg
// form, not an unfinished stream. Dropping it commits a turn that
// reports finish_reason=tool_calls with zero calls: a 502 where the
// provider answered.
func TestStreamKeepsZeroArgumentCall(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"noop\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	})
	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(u)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatalf("zero-arg call turn failed: %v", err)
	}
	calls := conv.Last().ToolCalls()
	if len(calls) != 1 || calls[0].Name() != "noop" {
		t.Fatalf("zero-arg call dropped: %+v", calls)
	}
}

// Fragments of one call repeat id+name on some providers — the merge
// must be idempotent, not cumulative: a resent head that concatenates
// the name turns "exec" into "execexec" and the tool dispatch misses.
func TestStreamToolCallNameIsIdempotentOnResend(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"exec\",\"arguments\":\"\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"exec\",\"arguments\":\"{}\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	})
	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(u)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	calls := conv.Last().ToolCalls()
	if len(calls) != 1 || calls[0].Name() != "exec" {
		t.Fatalf("resent name corrupted the call: %+v", calls)
	}
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   int
	}{
		{429, `{"error":{"message":"slow down","type":"rate_limit_exceeded"}}`, 429},
		{401, `{"error":{"message":"bad key"}}`, 401},
		{400, `{"error":{"message":"bad","code":"context_length_exceeded"}}`, 413}, // remap: compact, not retry
		{500, `{"error":{"message":"oops"}}`, 500},
	} {
		svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.body))
		})
		conv := newConv(t)
		model, _ := entity.NewModel("m")
		reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
		conv.ApplyReply(reply)
		if got := apperror.As(err).StatusCode(); got != tc.want {
			t.Fatalf("status %d → %d, want %d", tc.status, got, tc.want)
		}
	}
}

// A rejection body with no error.message still tells the user something —
// the shared fallback in wire.StatusError names the HTTP status, and a
// code-only body names the code.
func TestStatusErrorFallbackMessage(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"no error object", `{"model":"x"}`, "provider rejected the request (HTTP 400)"},
		{"code only", `{"error":{"code":"MissingSessionID"}}`, "provider rejected the request (MissingSessionID)"},
		{"provider message", `{"error":{"message":"bad model"}}`, "bad model"},
	} {
		svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(tc.body))
		})
		conv := newConv(t)
		model, _ := entity.NewModel("m")
		reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
		conv.ApplyReply(reply)
		if err == nil {
			t.Fatalf("%s: expected send to fail", tc.name)
		}
		if got := apperror.As(err).Error(); got != tc.want {
			t.Fatalf("%s: message = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestStreamSendsIncludeUsage(t *testing.T) {
	var captured RequestBody
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"x\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if captured.StreamOptions == nil || !captured.StreamOptions.IncludeUsage {
		t.Fatal("stream_options.include_usage missing — usage would silently zero")
	}
}

func TestStreamMidStreamError(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hel\"}}]}\n\n"))
		w.Write([]byte("data: {\"error\":{\"message\":\"slow down\",\"type\":\"rate_limit_error\"}}\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if got := apperror.As(err).StatusCode(); got != 429 {
		t.Fatalf("mid-stream rate_limit_error → %d, want 429", got)
	}
	if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant {
		t.Fatal("failed stream must not commit the partial message")
	}
}

func TestStreamHostileIndex(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":-1,\"function\":{\"arguments\":\"x\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":9999999,\"function\":{\"arguments\":\"x\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil { // must not panic/OOM
		t.Fatal(err)
	}
	if len(conv.Last().ToolCalls()) != 0 { // Last() non-nil — turn committed
		t.Fatal("hostile indexes must be dropped, not committed")
	}
}

func TestStreamTruncatedEOF(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n"))
		// EOF without finish_reason or [DONE] — a cut connection, not a turn
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if got := apperror.As(err).StatusCode(); err == nil || got != 502 {
		t.Fatalf("truncated stream → %v, want 502", err)
	}
	if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant {
		t.Fatal("truncated stream must not commit")
	}
}

func TestStreamCancelIsNotUpstreamError(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"x\"}}]}\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done() // hold open — cancel must unblock the client
	})
	ctx, cancel := context.WithCancel(t.Context())
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	done := make(chan error, 1)
	go func() {
		reply, err := svc.Send(ctx, conv, prov, "sk-test", "", model, nil)
		conv.ApplyReply(reply)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if got := apperror.As(err).StatusCode(); got != 408 {
			t.Fatalf("cancel → %d, want 408", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not unblock Send")
	}
	if last := conv.Last(); last == nil || last.Role() != enum.RoleAssistant || last.Content() != "x" {
		t.Fatalf("canceled stream dropped the delta: %+v", conv.Last())
	}
}

func TestStreamSuccessDropsPartialTool(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"exec\",\"arguments\":\"{\\\"command\\\":\\\"ok.sh\\\"}\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"c2\",\"type\":\"function\",\"function\":{\"name\":\"exec\",\"arguments\":\"{\\\"cmd\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"finish_reason\":\"tool_calls\"}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	last := conv.Last()
	calls := last.ToolCalls()
	if len(calls) != 1 || calls[0].ID() != "c1" {
		t.Fatalf("partial tool call must be dropped: %+v", calls)
	}
}

func TestStreamCancelKeepsCompleteToolDropsPartial(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"think\",\"content\":\"hello\"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"exec\",\"arguments\":\"{\\\"command\\\":\\\"somecode.sh\\\"}\"}}]}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"c2\",\"type\":\"function\",\"function\":{\"name\":\"exec\",\"arguments\":\"{\\\"command\\\":\\\"tail\"}}]}}]}\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	done := make(chan error, 1)
	go func() {
		reply, err := svc.Send(ctx, conv, prov, "sk-test", "", model, nil)
		conv.ApplyReply(reply)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if got := apperror.As(err).StatusCode(); got != 408 {
			t.Fatalf("cancel → %d, want 408", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not unblock Send")
	}
	last := conv.Last()
	if last == nil || last.Content() != "hello" {
		t.Fatalf("partial text: %+v", last)
	}
	if got := last.OptionalContent()["completion.reasoning_content"]; got != "think" {
		t.Fatalf("reasoning: %q", got)
	}
	calls := last.ToolCalls()
	if len(calls) != 1 || calls[0].ID() != "c1" || calls[0].Name() != "exec" {
		t.Fatalf("tools: %+v", calls)
	}
	if calls[0].Input() != `{"command":"somecode.sh"}` {
		t.Fatalf("complete command: %s", calls[0].Input())
	}
}

func TestSanitizeCompactedTailDropsReasoningDetails(t *testing.T) {
	m, _ := entity.NewMessage(enum.RoleAssistant, "answer")
	m.SetOptionalContent(reasoningDetailsKey, `[{"type":"reasoning.text","text":"think","signature":"SIG"}]`)
	m.SetOptionalContent("completion.reasoning_content", "think")

	svc := &Service{}
	got := svc.SanitizeCompactedTail([]entity.Message{m})
	if len(got) != 1 || got[0].ID() != m.ID() {
		t.Fatalf("sanitizer changed the tail: %+v", got)
	}
	if _, ok := got[0].OptionalContent()[reasoningDetailsKey]; ok {
		t.Fatalf("reasoning details survived compaction: %+v", got[0].OptionalContent())
	}
	if got[0].OptionalContent()["completion.reasoning_content"] != "think" {
		t.Fatal("plaintext reasoning fallback must survive")
	}
	if m.OptionalContent()[reasoningDetailsKey] == "" {
		t.Fatal("sanitizer mutated the input message")
	}
}

// Context records are harness user lines now: an origin change and a
// completion reminder reach the wire as ordinary user text — never a
// fabricated tool_calls/tool-role pair the model could answer.
func TestSystemReminderEmitsUserText(t *testing.T) {
	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		json.NewEncoder(w).Encode(map[string]any{
			"model": "m", "choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": "ok"},
				"finish_reason": "stop"}},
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

	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	var userTexts []string
	for i := range captured.Messages {
		m := &captured.Messages[i]
		if m.Role == "system" && i > 0 {
			t.Fatalf("reminder must not emit a mid-list system message: %+v", captured.Messages)
		}
		if len(m.ToolCalls) > 0 || m.Role == "tool" {
			t.Fatalf("context reminder fabricated a tool message: %+v", captured.Messages)
		}
		if m.Role == "user" {
			if s, ok := m.Content.(string); ok {
				userTexts = append(userTexts, s)
			}
		}
	}
	joined := strings.Join(userTexts, "\n")
	if strings.Count(joined, "turn origin: the project board") != 1 ||
		strings.Count(joined, "Background completions the room has not read yet.") != 1 {
		t.Fatalf("reminder text missing or duplicated in user turns: %v", userTexts)
	}
}

// OpenAI proper answers context overflow with code
// "context_length_exceeded" (remapped 400→413, the compact+retry
// trigger). OpenAI-compatible providers (llama.cpp, vLLM, LM Studio…)
// routinely send a message-only 400 — e.g. "This model's maximum
// context length is 8192 tokens" — and that phrasing must still remap
// to 413 the way the messages/responses adapters do.
func TestContextLengthMessageMapsTo413(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"This model's maximum context length is 8192 tokens. However, your messages resulted in 9000 tokens.","type":"invalid_request_error"}}`))
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err == nil {
		t.Fatal("expected send to fail")
	}
	if got := apperror.As(err).StatusCode(); got != 413 {
		t.Fatalf("context-overflow 400 → status %d, want 413 (compact+retry); "+
			"the turn loop treats 400 as a definitive payload failure", got)
	}
}

// A stalled unary body (headers sent, body never completes) parks the
// read: the transport only sets ResponseHeaderTimeout and the stream
// idle timer is a streamResponse concept. With an idle deadline
// configured the read cuts at the deadline — a dead-but-open
// connection cannot park the turn forever.
func TestStalledUnaryBodyHonorsIdleDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"model":"m","choices":`)) // partial body, then silence
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	prov, err := aggregate.NewProvider("test", "t", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), IdleTimeout: 100 * time.Millisecond})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")
	start := time.Now()
	reply, err := svc.Send(t.Context(), conv, &prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err == nil {
		t.Fatal("stalled body must fail")
	}
	if got := apperror.As(err).StatusCode(); got != 502 {
		t.Fatalf("idle body → %d, want 502", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("idle deadline did not fire promptly")
	}
}

// With no idle deadline configured, a stalled unary body blocks until
// the caller's context ends — and the cancel classifies as 408
// (request canceled), not 502 "unreadable upstream body".
func TestStalledUnaryBodyCancelMaps408(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"model":"m","choices":`)) // partial body, then silence
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		reply, err := svc.Send(ctx, conv, prov, "sk-test", "", model, nil)
		conv.ApplyReply(reply)
		done <- err
	}()

	select {
	case err := <-done:
		t.Fatalf("stalled unary body returned early without an idle deadline: %v", err)
	case <-time.After(400 * time.Millisecond):
		// still parked — caller cancel is the only exit
	}
	cancel()
	select {
	case err := <-done:
		if apperror.As(err).StatusCode() != 408 {
			t.Fatalf("cancel mid-body → %d, want 408", apperror.As(err).StatusCode())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not unblock Send")
	}
}

// A transport reset after [DONE] must still commit: readSSE stops at
// the sentinel and never reads again, so a post-terminal transport
// error can never reach errs.
func TestStreamResetAfterDoneCommits(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		payload := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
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
		time.Sleep(100 * time.Millisecond) // let the client consume the events
		if tc, ok := conn.(*net.TCPConn); ok {
			tc.SetLinger(0) // force RST — a flaky network's tail failure
		}
		conn.Close()
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatalf("post-[DONE] reset must not fail a completed turn: %v", err)
	}
	if last := conv.Last(); last == nil || last.Content() != "hi" {
		t.Fatalf("completed turn lost: %+v", conv.Last())
	}
}

// A reset between finish_reason and [DONE] — providers that omit the
// sentinel, or a connection dying in the tail gap — still commits: the
// finish reason already proves the turn ended, so the pump treats a
// post-finish transport error as a flaky tail, not a truncated
// response.
func TestStreamResetAfterFinishReasonCommits(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		payload := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n"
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
		time.Sleep(100 * time.Millisecond)
		if tc, ok := conn.(*net.TCPConn); ok {
			tc.SetLinger(0) // RST — no [DONE] ever arrives
		}
		conn.Close()
	})
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatalf("reset after finish_reason must not fail a completed turn: %v", err)
	}
	if last := conv.Last(); last == nil || last.Content() != "hi" {
		t.Fatalf("completed turn lost: %+v", conv.Last())
	}
}

// The per-chunk idle timer fires mid-stream when chunks stop — the
// streaming counterpart of the unary idle deadline.
func TestStreamIdleTimeoutFires(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"x\"}}]}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done() // silent forever — idle must cut it
	}))
	t.Cleanup(srv.Close)
	prov, err := aggregate.NewProvider("test", "t", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.EnableStream()
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), IdleTimeout: 100 * time.Millisecond})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")
	start := time.Now()
	reply, err := svc.Send(t.Context(), conv, &prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err == nil {
		t.Fatal("silent stream must fail")
	}
	if got := apperror.As(err).StatusCode(); got != 502 {
		t.Fatalf("stream idle → %d, want 502", got)
	}
	if got := apperror.TelemetryKind(err); got != "stream_idle_timeout" {
		t.Fatalf("stream idle kind = %q, want stream_idle_timeout", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("idle timeout did not fire promptly")
	}
}

// A refusal is the provider's answer, not an empty message. The OpenAI
// chat-completions wire carries it beside content in `refusal` on both
// the unary message and stream deltas.
func TestUnaryRefusalIsSurfaced(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"model": "m",
			"choices": []any{map[string]any{
				"index": 0,
				"message": map[string]any{
					"role": "assistant", "content": nil,
					"refusal": "I'm sorry, but I can't help with that request.",
				},
				"finish_reason": "stop",
			}},
		})
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")

	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)

	if err != nil {
		t.Fatal(err)
	}
	if got, want := conv.Last().Content(), "I'm sorry, but I can't help with that request."; got != want {
		t.Fatalf("refusal dropped: content = %q, want %q", got, want)
	}
}

// The streamed shape must surface refusal deltas as display text, and
// emit them as delta events so the application's ordered parts are not
// left holding reasoning alone.
func TestStreamRefusalIsSurfaced(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"refusal\":\"I'm sorry, \"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"refusal\":\"I can't help.\"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")

	var deltas strings.Builder
	onEvent := func(e event.TurnEvent) {
		if e.Kind() == enum.TurnEventDelta {
			deltas.WriteString(e.Delta())
		}
	}
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, onEvent)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	const want = "I'm sorry, I can't help."
	if got := conv.Last().Content(); got != want {
		t.Fatalf("refusal dropped: content = %q, want %q", got, want)
	}
	if got := deltas.String(); got != want {
		t.Fatalf("refusal delta not streamed: deltas = %q, want %q", got, want)
	}
}

// A stream that only produced reasoning never produced an answer. The
// thinking block is display metadata, not assistant content, and no tool
// call asked for work — committing it as a successful turn leaves a
// bubble with no answer and no failure card.
func TestStreamReasoningOnlyIsAnEmptyAnswer(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking only\"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err == nil {
		t.Fatal("reasoning-only stream must fail as an empty answer")
	}
	if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant {
		t.Fatalf("reasoning-only turn committed: %+v", last.OptionalContent())
	}
}

// SSE comments are keepalives, not payload. OpenRouter sends
// ": OPENROUTER PROCESSING" while a slow model is still thinking; those
// bytes prove the connection is alive. Dropping them before the idle
// timer sees them aborts a live stream at the idle deadline even though
// the provider kept answering.
func TestStreamKeepaliveCommentsResetIdle(t *testing.T) {
	const idle = 250 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("test server cannot flush")
			return
		}
		write := func(s string) {
			_, _ = w.Write([]byte(s))
			flusher.Flush()
		}
		write(": OPENROUTER PROCESSING\n\n")
		// Longer than the idle deadline in total, but never idle for one
		// full deadline: each comment is real traffic.
		for range 9 {
			time.Sleep(40 * time.Millisecond)
			write(": OPENROUTER PROCESSING\n\n")
		}
		write("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"alive\"},\"finish_reason\":\"stop\"}]}\n\n")
		write("data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	prov, err := aggregate.NewProvider("test", "t", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.EnableStream()
	svc := New(coretext.Options{IdleTimeout: idle, FileStore: repoworkspace.NewLocal()})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, &prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatalf("keepalive comments must keep the stream alive: %v", err)
	}
	if last := conv.Last(); last == nil || last.Content() != "alive" {
		t.Fatalf("live stream did not commit: %+v", last)
	}
}

// Whitespace is not an answer either. A provider that returns only a
// newline or spaces with finish=stop must fail as an empty reply instead
// of committing a visually blank assistant stripe.
func TestStreamWhitespaceOnlyIsAnEmptyAnswer(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\" \\n\\t \"},\"finish_reason\":\"stop\"}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err == nil {
		t.Fatal("whitespace-only stream must fail as an empty answer")
	}
	if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant {
		t.Fatalf("whitespace-only turn committed: %q", last.Content())
	}
}

// A 429 response may name the wait in Retry-After. The adapter is the
// only layer that sees the header, so it must carry the delay on the
// error it returns; the turn loop cannot invent it later.
func TestRateLimitExposesRetryAfter(t *testing.T) {
	svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`))
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err == nil || apperror.As(err).StatusCode() != 429 {
		t.Fatalf("429 → %v", err)
	}
	withDelay, ok := apperror.As(err).(interface{ RetryAfter() time.Duration })
	if !ok {
		t.Fatal("429 error must expose the provider's Retry-After")
	}
	if got := withDelay.RetryAfter(); got != 7*time.Second {
		t.Fatalf("Retry-After = %v, want 7s", got)
	}
}

// finish_reason already proves the turn ended; a provider/proxy that
// leaves the connection open afterwards must not turn the idle timer
// into data loss. The transport-error path commits after finish, so the
// idle path must too — otherwise a complete answer becomes a 502.
func TestStreamIdleAfterFinishCommits(t *testing.T) {
	const idle = 80 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("test server cannot flush")
			return
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n"))
		flusher.Flush()
		time.Sleep(300 * time.Millisecond) // no [DONE], no close
	}))
	t.Cleanup(srv.Close)
	prov, err := aggregate.NewProvider("test", "t", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.EnableStream()
	svc := New(coretext.Options{IdleTimeout: idle, FileStore: repoworkspace.NewLocal()})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, &prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatalf("finish_reason must survive a stalled tail: %v", err)
	}
	if last := conv.Last(); last == nil || last.Content() != "hi" {
		t.Fatalf("completed turn lost: %+v", last)
	}
}

// Provider tool call ids are the only correlation key between a call and
// its output on every wire. Two calls with the same id make SetToolOutput
// target the first one twice: the second result overwrites the first and
// the second call stays unresolved. Reject the malformed turn instead of
// committing corrupt history.
func TestDuplicateToolCallIDsFailTurn(t *testing.T) {
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"model": "m",
			"choices": []any{map[string]any{
				"index": 0,
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []any{
						map[string]any{"id": "dup", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"a"}`}},
						map[string]any{"id": "dup", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"b"}`}},
					},
				},
				"finish_reason": "tool_calls",
			}},
		})
	})
	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err == nil {
		t.Fatalf("duplicate tool ids committed: calls=%+v", conv.Last().ToolCalls())
	}
}

// URL hosts are case-insensitive. The OpenRouter-only upstream pin is
// selected by a substring check on the endpoint, so an endpoint typed
// as HTTPS://OPENROUTER.AI/API silently loses the pin and lets the
// aggregator fall back to a different backend — the exact behavior the
// pin exists to prevent.
func TestOpenRouterUpstreamPinIsCaseInsensitive(t *testing.T) {
	conv, _ := aggregate.NewConversation("c1")
	model, _ := entity.NewModel("m1")
	model.SetUpstream("anthropic")
	body, err := encodeRequest(conv, model, false, textwire.MediaRoot{}, "https://OPENROUTER.AI/api")
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := body.Extra["provider"]
	if !ok {
		t.Fatalf("uppercase OpenRouter host dropped the upstream pin: extra=%v", body.Extra)
	}
	var pref struct {
		Order          []string `json:"order"`
		AllowFallbacks bool     `json:"allow_fallbacks"`
	}
	if err := json.Unmarshal(raw, &pref); err != nil {
		t.Fatal(err)
	}
	if len(pref.Order) != 1 || pref.Order[0] != "anthropic" || pref.AllowFallbacks {
		t.Fatalf("provider preference = %+v, want anthropic/no-fallbacks", pref)
	}
}

// The unary idle deadline is meant to catch a body that stops sending,
// not a body that is merely slow in total. A large response streamed in
// regular chunks over a connection slower than idle is alive; cutting it
// at a fixed wall-clock deadline turns a valid answer into "upstream
// body idle". Each chunk must reset the deadline, exactly like the
// streaming path's per-chunk timer.
func TestUnaryBodyChunksResetTheIdleDeadline(t *testing.T) {
	body := `{"model":"m","choices":[{"message":{"role":"assistant","content":"slow but alive"},"finish_reason":"stop"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		f, _ := w.(http.Flusher)
		const step = 30 * time.Millisecond
		for i := 0; i < len(body); i += 12 {
			end := min(i+12, len(body))
			if _, err := w.Write([]byte(body[i:end])); err != nil {
				return
			}
			if f != nil {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(step):
			}
		}
	}))
	t.Cleanup(srv.Close)
	prov, err := aggregate.NewProvider("test", "t", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	// Total body ~11 chunks * 30ms = 330ms, far past idle; each gap is
	// well under it.
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), IdleTimeout: 100 * time.Millisecond})

	conv := newConv(t)
	model, _ := entity.NewModel("m")
	reply, err := svc.Send(t.Context(), conv, &prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatalf("a steadily arriving body was cut as idle: %v", err)
	}
	if last := conv.Last(); last == nil || last.Content() != "slow but alive" {
		t.Fatalf("answer lost: %+v", conv.Last())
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

// A settled unary attempt records one model_calls row carrying the
// request shape, the attempt's usage delta, and the finish verdict.
func TestRecordUnary(t *testing.T) {
	calls := &fakeCalls{}
	_, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"model": "m", "choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": "hi"},
				"finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 50,
				"total_tokens": 1050, "prompt_tokens_details": map[string]any{"cached_tokens": 900}},
		})
	})
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

	conv := newConv(t)
	conv.SetSystemPrompt("be brief")
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	tool, _ := valueobject.NewToolSchema("get_time", "current time", json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	conv.SetTools([]valueobject.ToolSchema{tool})
	model, _ := entity.NewModel("m")

	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)

	if err != nil {
		t.Fatal(err)
	}
	if len(calls.recs) != 1 {
		t.Fatalf("recorded rows = %d, want exactly one per attempt", len(calls.recs))
	}
	rec := calls.last(t)
	if rec.Runtime != enum.RuntimeHarness || rec.RuntimeID != "test" || rec.Model != "m" || rec.Stream || rec.Failed {
		t.Fatalf("identity fields: %+v", rec)
	}
	if rec.ConversationID != "c1" || rec.Purpose != enum.CallPurposeUtility {
		t.Fatalf("conversation/purpose: %+v", rec)
	}
	if rec.StatusCode != 200 || rec.FinishReason != "stop" {
		t.Fatalf("outcome fields: %+v", rec)
	}
	if rec.Messages != 2 || rec.Tools != 1 {
		t.Fatalf("request shape: %+v", rec)
	}
	if rec.RequestBytes <= 0 || rec.ToolSchemaBytes <= 0 {
		t.Fatalf("request bytes: %+v", rec)
	}
	// Inclusive usage normalizes: uncached input, cached read, output.
	if rec.Input != 100 || rec.CacheRead != 900 || rec.Output != 50 {
		t.Fatalf("usage delta: %+v", rec)
	}
	if rec.TTFTMS != 0 {
		t.Fatalf("unary ttft must be 0: %+v", rec)
	}
	if rec.DurationMS < 0 {
		t.Fatalf("duration negative: %+v", rec)
	}
	if rec.CostUSD != nil {
		t.Fatalf("unpriced model cost = %v, want nil", *rec.CostUSD)
	}
}

// A failed attempt still records its row — with status/error_kind and no
// finish verdict.
func TestRecordError(t *testing.T) {
	calls := &fakeCalls{}
	_, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":{"message":"slow down","type":"rate_limit_error"}}`))
	})
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	model, _ := entity.NewModel("m")

	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)

	if err == nil {
		t.Fatal("expected a 429 failure")
	}
	rec := calls.last(t)
	if !rec.Failed || rec.StatusCode != 429 || rec.ErrorKind != "too_many_requests" {
		t.Fatalf("error fields: %+v", rec)
	}
	if rec.FinishReason != "" || rec.Input != 0 {
		t.Fatalf("failed attempt must report no verdict or usage: %+v", rec)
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
	readers := textwire.Readers{Image: "read_media", Audio: "transcribe"}

	cases := []struct {
		name      string
		mediaType string
		fileName  string
		readers   textwire.Readers
		want      string
	}{
		{"image", "image/png", "screenshot.png", readers,
			`(image "screenshot.png" omitted: model does not accept images; saved at "/tmp/screenshot.png"; read_media can read it)`},
		{"image without a reader", "image/png", "screenshot.png", textwire.Readers{},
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
			msgs, err := encodeMessage(msg, model, textwire.MediaRoot{Readers: tc.readers})
			if err != nil {
				t.Fatal(err)
			}
			parts, ok := msgs[0].Content.([]any)
			if !ok || len(parts) != 2 {
				t.Fatalf("want text plus placeholder, got %#v", msgs[0].Content)
			}
			text, _ := parts[1].(map[string]any)["text"].(string)
			if text != tc.want {
				t.Fatalf("placeholder = %q, want %q", text, tc.want)
			}
		})
	}
}

// An attachment the provider proved it refuses leaves the refused
// placeholder: the same file naming as Omitted, the refusal as the reason,
// and read_media as the reader for every media kind — the one tool that
// routes each modality to a model that can read it. File and remote
// references keep the parts they cannot use: no reader clause without a
// local path, none for a modality read_media does not take.
func TestRefusedAttachmentPlaceholderNamesFileAndReader(t *testing.T) {
	model, err := entity.NewModel("refused")
	if err != nil {
		t.Fatal(err)
	}
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage, enum.ModalityAudio, enum.ModalityVideo, enum.ModalityFile})
	model = model.RefusingInput([]enum.Modality{enum.ModalityAudio, enum.ModalityVideo, enum.ModalityFile})
	readers := textwire.Readers{Image: "read_media"}

	cases := []struct {
		name      string
		uri       string
		mediaType string
		fileName  string
		readers   textwire.Readers
		want      string
	}{
		{"audio", "file:///tmp/tone.wav", "audio/wav", "tone.wav", readers,
			`(audio "tone.wav" omitted: this model's provider refused it; saved at "/tmp/tone.wav"; call read_media on that path to have it read for you)`},
		{"video", "file:///tmp/clip.mp4", "video/mp4", "clip.mp4", readers,
			`(video "clip.mp4" omitted: this model's provider refused it; saved at "/tmp/clip.mp4"; call read_media on that path to have it read for you)`},
		{"file has no reader clause", "file:///tmp/brief.pdf", "application/pdf", "brief.pdf", readers,
			`(file "brief.pdf" omitted: this model's provider refused it; saved at "/tmp/brief.pdf")`},
		{"audio without a reader", "file:///tmp/tone.wav", "audio/wav", "tone.wav", textwire.Readers{},
			`(audio "tone.wav" omitted: this model's provider refused it; saved at "/tmp/tone.wav")`},
		{"remote reference names no path", "https://example.com/tone.wav", "audio/wav", "tone.wav", readers,
			`(audio "tone.wav" omitted: this model's provider refused it)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := entity.NewMessage(enum.RoleUser, "inspect this")
			if err != nil {
				t.Fatal(err)
			}
			att, err := valueobject.NewAttachment(tc.uri, tc.mediaType)
			if err != nil {
				t.Fatal(err)
			}
			att.SetName(tc.fileName)
			msg.AddAttachment(att)
			msgs, err := encodeMessage(msg, model, textwire.MediaRoot{Readers: tc.readers})
			if err != nil {
				t.Fatal(err)
			}
			parts, ok := msgs[0].Content.([]any)
			if !ok || len(parts) != 2 {
				t.Fatalf("want text plus placeholder, got %#v", msgs[0].Content)
			}
			text, _ := parts[1].(map[string]any)["text"].(string)
			if text != tc.want {
				t.Fatalf("placeholder = %q, want %q", text, tc.want)
			}
		})
	}
}

// The readers are wired through Options: a service built with MediaReaders
// names the tool that fits the modality, and one built without it names only
// the file.
func TestSendNamesTheReaderOnlyWhenConfigured(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readers  textwire.Readers
		wantTool bool
	}{
		{"reader configured", textwire.Readers{Image: "read_media"}, true},
		{"reader absent", textwire.Readers{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var captured RequestBody
			_, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
					t.Errorf("decode: %v", err)
				}
				json.NewEncoder(w).Encode(map[string]any{
					"choices": []any{map[string]any{"index": 0,
						"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
				})
			})
			svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), MediaReaders: tc.readers})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "inspect this")
			shot, _ := valueobject.NewAttachment("file:///tmp/screenshot.png", "image/png")
			shot.SetName("screenshot.png")
			m.AddAttachment(shot)
			conv.Append(m)
			model, _ := entity.NewModel("m")
			model.SetInputModalities([]enum.Modality{enum.ModalityText})
			reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
			conv.ApplyReply(reply)
			if err != nil {
				t.Fatal(err)
			}
			parts, _ := captured.Messages[0].Content.([]any)
			if len(parts) != 2 {
				t.Fatalf("want text plus placeholder, got %#v", captured.Messages[0].Content)
			}
			text, _ := parts[1].(map[string]any)["text"].(string)
			if !strings.Contains(text, "screenshot.png") {
				t.Fatalf("placeholder %q does not name the file", text)
			}
			if got := strings.Contains(text, "read_media"); got != tc.wantTool {
				t.Fatalf("placeholder %q names the reader = %v, want %v", text, got, tc.wantTool)
			}
		})
	}
}

// A description arrives as an ordinary tool result: it replays as the tool
// message answering read_media — never as an owner or assistant line — so the
// next turn sees exactly what the vision model said.
func TestReadMediaDescriptionReplaysAsAToolResult(t *testing.T) {
	conv := newConv(t)
	question, err := entity.NewMessage(enum.RoleUser, "what does the screenshot show?")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(question)
	assistant, err := entity.NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	asked, err := entity.NewToolCall("call_media", "read_media", `{"path":"shot.png"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := assistant.AddToolCall(asked); err != nil {
		t.Fatal(err)
	}
	const description = "A terminal shows the failing test and its stack trace."
	if err := assistant.SetToolOutput(asked.ID(), description); err != nil {
		t.Fatal(err)
	}
	assistant.SetFinishReason(enum.FinishReasonToolCalls)
	conv.Append(assistant)

	model, err := entity.NewModel("m")
	if err != nil {
		t.Fatal(err)
	}
	body, err := encodeRequest(conv, model, false, textwire.MediaRoot{}, "http://unused")
	if err != nil {
		t.Fatal(err)
	}
	var tool *MessageBody
	for i := range body.Messages {
		if body.Messages[i].Role == "tool" && body.Messages[i].ToolCallID == asked.ID() {
			tool = &body.Messages[i]
		}
	}
	if tool == nil {
		t.Fatalf("no tool result on the wire: %+v", body.Messages)
	}
	text, _ := tool.Content.(string)
	if !strings.Contains(text, description) {
		t.Fatalf("tool result = %q, want the description", text)
	}
	for _, m := range body.Messages {
		if m.Role == "user" || m.Role == "assistant" {
			if body, _ := m.Content.(string); strings.Contains(body, description) {
				t.Fatalf("the description posed as a %s line: %q", m.Role, body)
			}
		}
	}
}

// A markdown report is words a model reads: it reaches the wire as text under the
// prompt, never as a "file" part — DeepSeek rejects those for the whole turn
// (`file content parts are not supported here`), so one relayed report used to
// kill the turn it arrived in.
func TestMarkdownAttachmentArrivesAsText(t *testing.T) {
	root := t.TempDir()
	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		}); err != nil {
			t.Errorf("encode response: %v", err)
		}
	})
	svc.fileRoot = root

	report := []byte("[REPORT] B-090 — implementation done.\n")
	path := filepath.Join(root, "b090-report.md")
	if err := os.WriteFile(path, report, 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "read this report")
	a, _ := valueobject.NewAttachment("file://"+path, "text/markdown")
	a.SetName("b090-report.md")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("m")

	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)

	if err != nil {
		t.Fatalf("a markdown attachment must not fail the request: %v", err)
	}
	parts, ok := captured.Messages[0].Content.([]any)
	if !ok || len(parts) != 3 {
		t.Fatalf("want the prompt plus location note and one text block, got %#v", captured.Messages[0].Content)
	}
	for _, raw := range parts {
		part, _ := raw.(map[string]any)
		if part["type"] == "file" {
			t.Fatalf("a file part reached the wire: %#v", part)
		}
	}
	wantNote := `(attachment "b090-report.md" saved at "` + path + `")`
	if note, _ := parts[1].(map[string]any)["text"].(string); note != wantNote {
		t.Fatalf("location note = %q, want %q", note, wantNote)
	}
	text, _ := parts[2].(map[string]any)["text"].(string)
	if !strings.HasPrefix(text, `<attachment name="b090-report.md"`) ||
		!strings.Contains(text, "[REPORT] B-090") || !strings.HasSuffix(text, "</attachment>") {
		t.Fatalf("the report did not arrive inline: %q", text)
	}
}

// A file a model cannot read inline is named, not dropped and not sent as a
// part the wire cannot carry.
func TestUnreadableAttachmentIsNamed(t *testing.T) {
	root := t.TempDir()
	var captured RequestBody
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if err := json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0,
				"message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
		}); err != nil {
			t.Errorf("encode response: %v", err)
		}
	})
	svc.fileRoot = root
	path := filepath.Join(root, "scan.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "see attached")
	a, _ := valueobject.NewAttachment("file://"+path, "application/pdf")
	a.SetName("scan.pdf")
	m.AddAttachment(a)
	conv.Append(m)
	model, _ := entity.NewModel("m")

	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)

	if err != nil {
		t.Fatalf("an unreadable attachment must not fail the request: %v", err)
	}
	parts, _ := captured.Messages[0].Content.([]any)
	if len(parts) != 2 {
		t.Fatalf("want prompt plus degraded file placeholder without a successful-delivery note, got %#v", parts)
	}
	for _, raw := range parts {
		part, _ := raw.(map[string]any)
		if part["type"] == "file" {
			t.Fatalf("a file part reached the wire: %#v", part)
		}
	}
}

// On OpenAI the upstream pin is the service tier; a pin left from an
// aggregator names no tier and must not be sent.
func TestOpenAIUpstreamPinIsServiceTier(t *testing.T) {
	conv, _ := aggregate.NewConversation("c1")
	model, _ := entity.NewModel("m1")
	for pin, want := range map[string]string{"flex": `"flex"`, "DeepInfra": "", "": ""} {
		model.SetUpstream(pin)
		body, err := encodeRequest(conv, model, false, textwire.MediaRoot{}, "https://api.openai.com/v1")
		if err != nil {
			t.Fatal(err)
		}
		if got := string(body.Extra["service_tier"]); got != want {
			t.Fatalf("pin %q: service_tier = %s, want %q", pin, got, want)
		}
		if _, ok := body.Extra["provider"]; ok {
			t.Fatalf("pin %q: OpenRouter routing sent to OpenAI", pin)
		}
	}
}

// When a single SSE transition chunk carries both reasoning and answer deltas,
// emit reasoning first so the tail of a thought never lands mid-word inside
// the answer text.
func TestStreamEmitsReasoningBeforeContentInSameChunk(t *testing.T) {
	cases := []struct {
		name      string
		chunks    []string
		wantOrder []string
		wantText  string
	}{
		{
			name: "reasoning_content and content",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"reasoning_content":"Run scan"}}]}`,
				`{"choices":[{"index":0,"delta":{"reasoning_content":".py --prepare.","content":"Run digest harian — jal"}}]}`,
				`{"choices":[{"index":0,"delta":{"content":"ankan scan:"},"finish_reason":"stop"}]}`,
			},
			wantOrder: []string{
				"reasoning:Run scan",
				"reasoning:.py --prepare.",
				"delta:Run digest harian — jal",
				"delta:ankan scan:",
			},
			wantText: "Run digest harian — jalankan scan:",
		},
		{
			name: "reasoning and refusal",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"reasoning":"policy check.","refusal":"Cannot do that."},"finish_reason":"stop"}]}`,
			},
			wantOrder: []string{
				"reasoning:policy check.",
				"delta:Cannot do that.",
			},
			wantText: "Cannot do that.",
		},
		{
			name: "reasoning_details and content",
			chunks: []string{
				`{"choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.text","text":"final thought"}],"content":"Answer"},"finish_reason":"stop"}]}`,
			},
			wantOrder: []string{
				"reasoning:final thought",
				"delta:Answer",
			},
			wantText: "Answer",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, c := range tc.chunks {
					w.Write([]byte("data: " + c + "\n\n"))
				}
				w.Write([]byte("data: [DONE]\n\n"))
			})
			conv := newConv(t)
			model, _ := entity.NewModel("m")
			var got []string
			reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, func(ev event.TurnEvent) {
				switch ev.Kind() {
				case enum.TurnEventReasoning:
					got = append(got, "reasoning:"+ev.Delta())
				case enum.TurnEventDelta:
					got = append(got, "delta:"+ev.Delta())
				}
			})
			conv.ApplyReply(reply)
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			if len(got) != len(tc.wantOrder) {
				t.Fatalf("events = %#v, want %#v", got, tc.wantOrder)
			}
			for i := range tc.wantOrder {
				if got[i] != tc.wantOrder[i] {
					t.Fatalf("event[%d] = %q, want %q (all: %#v)", i, got[i], tc.wantOrder[i], got)
				}
			}
			if last := conv.Last(); last == nil || last.Content() != tc.wantText {
				t.Fatalf("stored content = %v, want %q", last, tc.wantText)
			}
		})
	}
}

func TestRawUsageStreamAbsenceZeroHitAndWriteAliases(t *testing.T) {
	base := `"prompt_tokens":100,"completion_tokens":5,"total_tokens":105,"prompt_tokens_details":{"cached_tokens":40}`
	cases := []struct {
		name            string
		usage           string
		wantInput       int
		wantCacheRead   int
		wantCacheWrite  int
		wantRawInput    *int
		wantRawRead     *int
		wantRawWrite    *int
		wantRawCreation *int
	}{
		{"reported cache hit", `{` + base + `}`, 60, 40, 0, new(100), new(40), nil, nil},
		{"usage without nested details", `{"prompt_tokens":100,"completion_tokens":15,"total_tokens":115}`, 100, 0, 0, new(100), nil, nil, nil},
		{"omitted counters", `{"completion_tokens":5}`, 0, 0, 0, nil, nil, nil, nil},
		{"reported zero", `{"prompt_tokens":0,"completion_tokens":5,"total_tokens":5,"prompt_tokens_details":{"cached_tokens":0}}`, 0, 0, 0, new(0), new(0), nil, nil},
		{"cache write alias", `{` + base + `,"cache_write_tokens":7}`, 53, 40, 7, new(100), new(40), new(7), nil},
		{"cache creation alias", `{` + base + `,"cache_creation_input_tokens":9}`, 51, 40, 9, new(100), new(40), nil, new(9)},
		{"nested cache write", `{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":40,"cache_write_tokens":7}}`, 53, 40, 7, new(100), new(40), new(7), nil},
		{"nested cache creation", `{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":40,"cache_creation_input_tokens":9}}`, 51, 40, 9, new(100), new(40), nil, new(9)},
		{"one write under every spelling counts once", `{"prompt_tokens":100,"completion_tokens":5,"cache_write_tokens":9,"cache_creation_input_tokens":9,"prompt_tokens_details":{"cached_tokens":40,"cache_write_tokens":9,"cache_creation_input_tokens":9}}`, 51, 40, 9, new(100), new(40), new(9), new(9)},
		{"nested zero keeps the count beside it", `{"prompt_tokens":100,"completion_tokens":5,"cache_creation_input_tokens":9,"prompt_tokens_details":{"cached_tokens":40,"cache_write_tokens":0,"cache_creation_input_tokens":0}}`, 51, 40, 9, new(100), new(40), new(0), new(9)},
		{"write beyond the total keeps the answer", `{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":40,"cache_write_tokens":500}}`, 0, 40, 60, new(100), new(40), new(500), nil},
		{"explicit zero write keeps creation fallback normalized", `{` + base + `,"cache_write_tokens":0,"cache_creation_input_tokens":9}`, 51, 40, 9, new(100), new(40), new(0), new(9)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := &fakeCalls{}
			_, prov, _ := newService(t, true, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n" +
					"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":" + tc.usage + "}\n\n" +
					"data: [DONE]\n\n"))
			})
			svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})
			conv := newConv(t)
			m, _ := entity.NewMessage(enum.RoleUser, "hi")
			conv.Append(m)
			model, _ := entity.NewModel("m")
			reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", model, nil)
			conv.ApplyReply(reply)
			if err != nil {
				t.Fatal(err)
			}
			rec := calls.last(t)
			if rec.Input != tc.wantInput || rec.CacheRead != tc.wantCacheRead || rec.CacheWrite != tc.wantCacheWrite {
				t.Fatalf("normalized usage = in %d read %d write %d, want %d/%d/%d: %+v", rec.Input, rec.CacheRead, rec.CacheWrite, tc.wantInput, tc.wantCacheRead, tc.wantCacheWrite, rec)
			}
			assertRawCounter(t, "input", rec.RawUsage.Input, tc.wantRawInput)
			assertRawCounter(t, "cache read", rec.RawUsage.CacheRead, tc.wantRawRead)
			assertRawCounter(t, "cache write", rec.RawUsage.CacheWrite, tc.wantRawWrite)
			assertRawCounter(t, "cache creation input", rec.RawUsage.CacheCreationInput, tc.wantRawCreation)
			if rec.RawUsage.Output != nil || rec.RawUsage.Total != nil {
				t.Fatalf("completion raw output/total must stay unreported: %+v", rec.RawUsage)
			}
		})
	}
}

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

// An empty choices array is refused as an upstream fault, but the provider
// still reported what the attempt cost — the usage counts.
func TestEmptyChoicesCountUsage(t *testing.T) {
	usage := map[string]any{"prompt_tokens": 1000, "completion_tokens": 7,
		"total_tokens": 1007, "prompt_tokens_details": map[string]any{"cached_tokens": 900}}
	_, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"model": "m", "choices": []any{}, "usage": usage})
	})
	calls := &fakeCalls{}
	svc := New(coretext.Options{FileStore: repoworkspace.NewLocal(), Calls: calls})

	conv := newConv(t)
	m, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(m)
	msgs := len(conv.Messages())
	model, _ := entity.NewModel("m")
	ctx := valueobject.WithCallPurpose(t.Context(), enum.CallPurposeTurn)
	reply, err := svc.Send(ctx, conv, prov, "sk-test", "", model, nil)
	conv.ApplyReply(reply)
	if got := apperror.As(err).StatusCode(); err == nil || got != 502 {
		t.Fatalf("empty choices → %v, want 502", err)
	}
	if got := apperror.As(err).Error(); got != "upstream returned no choices" {
		t.Fatalf("empty choices message = %q", got)
	}
	u := conv.Usage()
	if u.InputTokens() != 100 || u.CacheReadTokens() != 900 || u.OutputTokens() != 7 {
		t.Fatalf("failed call's reported usage not committed: %+v", u)
	}
	if got := len(conv.Messages()); got != msgs {
		t.Fatalf("failed call appended a message: %d → %d", msgs, got)
	}
	rec := calls.last(t)
	if !rec.Failed || rec.Input != 100 || rec.CacheRead != 900 || rec.Output != 7 {
		t.Fatalf("recorded call: %+v", rec)
	}
}
