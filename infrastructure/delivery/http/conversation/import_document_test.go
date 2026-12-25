package conversation

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/mediacodec"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

var importTestTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// importDoc marshals one export document the way GET
// /api/conversations/{id}/export serves it.
func importDoc(t *testing.T, exportedAt time.Time, conv conversationDTO, msgs []messageDTO) []byte {
	t.Helper()
	raw, err := json.Marshal(struct {
		ExportedAt   time.Time       `json:"exportedAt"`
		Conversation conversationDTO `json:"conversation"`
		Messages     []messageDTO    `json:"messages"`
	}{exportedAt, conv, msgs})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// importConvDTO is a fully projected conversation row: every field the
// export writes, including the live-state projections an import must
// ignore — lifecycle, pending picks, counts, resident/worker/fusion links,
// session options, and turn outcomes.
func importConvDTO() conversationDTO {
	usage, _ := valueobject.NewUsage(11, 22, 33, 44)
	return conversationDTO{
		ID:          "c_import1",
		Title:       "Imported room",
		Label:       "imported",
		ProviderID:  "gw-1",
		ModelID:     "m-1",
		ProjectID:   "p_1",
		Workspace:   "/tmp/ws",
		Environment: enum.EnvironmentSSH,
		Runtime:     enum.RuntimeHarness,
		Pinned:      true,
		Routing: &valueobject.Routing{
			ReplyToOrigin:   true,
			MirrorFinal:     false,
			NotifyApprovals: true,
		},
		Usage:           transport.MarshalUsage(usage),
		Lifecycle:       "running",
		TurnActive:      true,
		ActiveTurnID:    "turn_1",
		ActiveTurnKind:  "chat",
		Waiting:         3,
		MessageCount:    99,
		ActiveCount:     98,
		SealedSegments:  7,
		CanCompact:      new(true),
		Pending:         &pendingDTO{Runtime: "harness", AcceptedAt: importTestTime},
		Resident:        true,
		MemoryOff:       true,
		WorkerOf:        "c_parent",
		WorkerGroup:     "grp",
		FusionID:        "f_1",
		SidekickOf:      "c_lead",
		SidekickID:      "c_side",
		ReviewOf:        "skill-x",
		AgentOptions:    &agentOptionsDTO{Status: "ready", Source: "agent", Data: []agentOptionDTO{{ID: "o", Name: "n", Value: "v"}}},
		AgentClass:      "rate-limit",
		Retry:           "auto",
		RetryAt:         new(int64(123)),
		AgentMessage:    "agent said",
		Continuing:      true,
		Failure:         &failureDTO{Status: 500, Code: "boom", Message: "failed", At: importTestTime},
		Interruption:    &interruptionDTO{Cause: "user", At: importTestTime},
		BindingStatus:   enum.BindingMissingProvider,
		BindingFallback: &valueobject.BindingFallbackPreview{Role: "threads", ProviderID: "gw-fb", ModelID: "m-fb"},
		Links:           []linkDTO{{Channel: "telegram", ChatID: "chat_1", Key: "tg:chat_1", Display: "chat", Since: importTestTime}},
		CreatedAt:       importTestTime,
		UpdatedAt:       importTestTime.Add(time.Hour),
	}
}

// importMessages builds the wire DTOs for a rich two-message thread through
// the same toMessage projection the export handler uses.
func importMessages(t *testing.T) []messageDTO {
	t.Helper()

	user, err := entity.NewMessage(enum.RoleUser, "please check a.png now")
	if err != nil {
		t.Fatal(err)
	}
	user.SetID("m_u1")
	user.SetCreatedAt(importTestTime)
	user.SetUserType(enum.LLMUserTypeOrigin)
	user.SetInputID("req-1")
	user.SetSteer(true)
	user.SetRelay(valueobject.NewRelay("r_1", "label", "title"))
	user.SetEvent(valueobject.NewSystemEvent("ev_1", "watcher", enum.EventRoutine, "event title"))
	user.SetHeartbeat(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_1", Routine: true})
	user.SetHandoff(valueobject.Handoff{Kind: enum.HandoffFirst})
	user.SetChat(valueobject.NewChatSource("telegram", "sender", true, "quoted", 2))
	user.SetBindingFallback(valueobject.BindingFallbackNotice{
		Reason: enum.BindingMissingProvider,
		Role:   "threads",
		From:   valueobject.BindingEndpoint{ProviderID: "gw-old", ModelID: "m-old"},
		To:     valueobject.BindingEndpoint{ProviderID: "gw-new", ModelID: "m-new"},
	})
	user.SetGuardFeedback(valueobject.GuardFeedback{
		Checkpoint: enum.GuardInput,
		Verdict:    enum.GuardDeny,
		Reason:     "policy",
		Withheld:   true,
	})
	upload, err := valueobject.NewAttachment("file:///data/uploads/a.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	upload.SetName("a.png")
	user.AddAttachment(upload)
	ref, err := valueobject.NewReference("file", "f_1", "a.png", "", 13, 18)
	if err != nil {
		t.Fatal(err)
	}
	if err := user.SetReferences([]valueobject.Reference{ref}); err != nil {
		t.Fatal(err)
	}
	user.SetAnnotations([]valueobject.Annotation{{
		Marker:  1,
		Comment: "look here",
		Descriptor: valueobject.AnnotationDescriptor{
			Kind:     enum.AnnotationElement,
			Selector: "#target",
		},
	}})

	assistant, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	assistant.SetID("m_a1")
	assistant.SetCreatedAt(importTestTime.Add(time.Minute))
	media, err := valueobject.NewAttachment("file:///data/out/chart.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	media.SetName("chart.png")
	assistant.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "done"},
		{Kind: entity.MessagePartReasoning, Text: "thinking"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "tc_1"},
		entity.NewMediaPart(media),
		{Kind: entity.MessagePartSteer, Text: "steer text", SteerAttachments: []valueobject.Attachment{upload}, SteerInput: "m_u1"},
	})

	calledAt := importTestTime.Add(30 * time.Second)
	origin, err := entity.NewToolCall("tc_1", "Ran command", `{"cmd":"ls"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	origin.SetCallAt(calledAt)
	origin.SetStoredOutput("file1\nfile2", "1ms")
	report, err := valueobject.NewAttachment("file:///data/out/report.txt", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	report.SetName("report.txt")
	origin.SetOutputAttachments([]valueobject.Attachment{report})
	origin.SetOptionalContent("acp.subagent.parent", "m_a1")
	origin.SetOptionalContent("gemini.thought_signature", "sig-not-on-wire")

	pending, err := entity.NewToolCall("tc_2", "Pending call", `{}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	delegated, err := entity.NewToolCall("tc_3", "Delegated work", `{}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	delegated.SetFailed(true)
	delegated.SetStoredOutput("partial failure", "")

	for _, tc := range []entity.ToolCall{origin, pending, delegated} {
		if err := assistant.AddToolCall(tc); err != nil {
			t.Fatal(err)
		}
	}
	assistant.SetFinishReason(enum.FinishReasonToolCalls)
	assistant.SetInterruptCause(enum.InterruptCauseUser)
	assistant.SetTurnStats(valueobject.NewTurnStats(time.Minute, 40, 2500))
	assistant.SetHeartbeat(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_2"})
	sent, err := valueobject.NewAttachment("file:///data/out/report.txt", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	sent.SetName("report.txt")
	assistant.RecordDelivery([]valueobject.Attachment{sent}, valueobject.ReceiptRead)
	assistant.RecordDeliveryFailure(valueobject.DeliveryFailure{Channel: "telegram", Chat: "chat_9", Reason: "blocked"})

	return []messageDTO{toMessage(user, nil), toMessage(assistant, nil)}
}

func TestDecodeImportDocumentCurrentShape(t *testing.T) {
	exportedAt := importTestTime.Add(-2 * time.Hour)
	doc, err := decodeImportDocument(bytes.NewReader(importDoc(t, exportedAt, importConvDTO(), importMessages(t))))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	if !doc.ExportedAt.Equal(exportedAt) {
		t.Fatalf("ExportedAt = %v, want %v", doc.ExportedAt, exportedAt)
	}
	if doc.ID != "c_import1" || doc.Title != "Imported room" || doc.Label != "imported" {
		t.Fatalf("meta = %+v", doc)
	}
	if doc.ProviderID != "gw-1" || doc.ModelID != "m-1" || doc.ProjectID != "p_1" || doc.Workspace != "/tmp/ws" {
		t.Fatalf("bindings = %+v", doc)
	}
	if doc.Environment != enum.EnvironmentSSH || doc.Runtime != enum.RuntimeHarness || !doc.Pinned {
		t.Fatalf("kind = env %q runtime %q pinned %v", doc.Environment, doc.Runtime, doc.Pinned)
	}
	if doc.Routing == nil || !doc.Routing.ReplyToOrigin || doc.Routing.MirrorFinal || !doc.Routing.NotifyApprovals {
		t.Fatalf("routing = %+v", doc.Routing)
	}
	if doc.Usage.InputTokens() != 11 || doc.Usage.CacheReadTokens() != 22 ||
		doc.Usage.CacheWriteTokens() != 33 || doc.Usage.OutputTokens() != 44 {
		t.Fatalf("usage = %+v", doc.Usage)
	}
	if !doc.CreatedAt.Equal(importTestTime) || !doc.UpdatedAt.Equal(importTestTime.Add(time.Hour)) {
		t.Fatalf("timestamps = %v %v", doc.CreatedAt, doc.UpdatedAt)
	}

	if len(doc.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(doc.Messages))
	}

	u := doc.Messages[0]
	if u.ID() != "m_u1" || u.Role() != enum.RoleUser || u.Content() != "please check a.png now" {
		t.Fatalf("user head = %q %q %q", u.ID(), u.Role(), u.Content())
	}
	if !u.CreatedAt().Equal(importTestTime) {
		t.Fatalf("user createdAt = %v, want the message's own stamp", u.CreatedAt())
	}
	if u.UserType() != enum.LLMUserTypeOrigin || u.InputID() != "req-1" || !u.Steer() {
		t.Fatalf("user provenance = %q %q steer %v", u.UserType(), u.InputID(), u.Steer())
	}
	if r := u.Relay(); r.ID != "r_1" || r.Label != "label" || r.Title != "title" {
		t.Fatalf("relay = %+v", r)
	}
	if e := u.Event(); !e.Set() || e.Key != "ev_1" || e.Severity != enum.EventRoutine {
		t.Fatalf("event = %+v", e)
	}
	if hb := u.Heartbeat(); !hb.IsRoutine() || hb.Room != "c_watch" || hb.Run != "run_1" {
		t.Fatalf("heartbeat = %+v", hb)
	}
	if h := u.Handoff(); !h.Set() || h.Kind != enum.HandoffFirst {
		t.Fatalf("handoff = %+v", h)
	}
	if c := u.Chat(); !c.Set() || c.Channel != "telegram" || c.Sender != "sender" || !c.Owner || c.Quote != "quoted" || c.Lost != 2 {
		t.Fatalf("chat = %+v", c)
	}
	if f, ok := u.BindingFallback(); !ok || f.Reason != enum.BindingMissingProvider || f.Role != "threads" ||
		f.From.ProviderID != "gw-old" || f.To.ModelID != "m-new" {
		t.Fatalf("bindingFallback = %+v ok %v", f, ok)
	}
	if g, ok := u.GuardFeedback(); !ok || g.Checkpoint != enum.GuardInput || g.Verdict != enum.GuardDeny || !g.Withheld {
		t.Fatalf("guard = %+v ok %v", g, ok)
	}
	if len(u.Attachments()) != 1 || u.Attachments()[0].URI() != "file:///data/uploads/a.png" || u.Attachments()[0].Name() != "a.png" {
		t.Fatalf("attachments = %+v", u.Attachments())
	}
	if len(u.References()) != 1 || u.References()[0].Kind() != enum.ReferenceFile || u.References()[0].Start() != 13 || u.References()[0].End() != 18 {
		t.Fatalf("references = %+v", u.References())
	}
	if len(u.Annotations()) != 1 || u.Annotations()[0].Marker != 1 || u.Annotations()[0].Descriptor.Selector != "#target" {
		t.Fatalf("annotations = %+v", u.Annotations())
	}
	a := doc.Messages[1]
	if a.ID() != "m_a1" || a.Role() != enum.RoleAssistant {
		t.Fatalf("assistant head = %q %q", a.ID(), a.Role())
	}
	if a.FinishReason() != enum.FinishReasonToolCalls || a.InterruptCause() != enum.InterruptCauseUser {
		t.Fatalf("finish = %q cause = %q", a.FinishReason(), a.InterruptCause())
	}
	if stats := a.TurnStats(); stats != (valueobject.TurnStats{DurationMS: 60000, AnswerTokens: 10, OutputSpanMS: 2500}) {
		t.Fatalf("turnStats = %+v, want duration 60000, tokens 10, span 2500", stats)
	}
	if hb := a.Heartbeat(); !hb.Set() || hb.Routine || hb.Room != "c_watch" || hb.Run != "run_2" {
		t.Fatalf("assistant heartbeat = %+v, want the finding ref with routine clear", hb)
	}
	parts := a.Parts()
	if len(parts) != 5 {
		t.Fatalf("parts = %d, want 5", len(parts))
	}
	kinds := []string{parts[0].Kind, parts[1].Kind, parts[2].Kind, parts[3].Kind, parts[4].Kind}
	want := []string{entity.MessagePartText, entity.MessagePartReasoning, entity.MessagePartToolCall, entity.MessagePartMedia, entity.MessagePartSteer}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("part[%d].kind = %q, want %q", i, kinds[i], want[i])
		}
	}
	if parts[2].ToolCallID != "tc_1" {
		t.Fatalf("tool_call part id = %q", parts[2].ToolCallID)
	}
	if media, ok := parts[3].Media(); !ok || media.URI() != "file:///data/out/chart.png" || media.Name() != "chart.png" {
		t.Fatalf("media part = %+v ok %v", media, ok)
	}
	if len(parts[4].SteerAttachments) != 1 || parts[4].SteerAttachments[0].URI() != "file:///data/uploads/a.png" {
		t.Fatalf("steer attachments = %+v", parts[4].SteerAttachments)
	}
	if parts[4].SteerInput != "m_u1" {
		t.Fatalf("steerInput = %q, want the folded record's id m_u1", parts[4].SteerInput)
	}

	calls := a.ToolCalls()
	if len(calls) != 3 {
		t.Fatalf("toolCalls = %d, want 3", len(calls))
	}
	if calls[0].ID() != "tc_1" || calls[0].Type() != enum.TooltypeOrigin || calls[0].Name() != "Ran command" {
		t.Fatalf("call[0] = %+v", calls[0])
	}
	wantCalledAt := importTestTime.Add(30 * time.Second)
	if !calls[0].CallAt().Equal(wantCalledAt) {
		t.Fatalf("call[0] calledAt = %v, want %v", calls[0].CallAt(), wantCalledAt)
	}
	if !calls[0].HasOutput() || calls[0].Output() != "file1\nfile2" || calls[0].Failed() {
		t.Fatalf("call[0] output = %q failed %v", calls[0].Output(), calls[0].Failed())
	}
	if len(calls[0].OutputAttachments()) != 1 || calls[0].OutputAttachments()[0].URI() != "file:///data/out/report.txt" {
		t.Fatalf("call[0] output attachments = %+v", calls[0].OutputAttachments())
	}
	if got := calls[0].OptionalContent(); got["acp.subagent.parent"] != "m_a1" {
		t.Fatalf("call[0] optionalContent = %+v, want the subagent family only", got)
	}
	if _, leaked := calls[0].OptionalContent()["gemini.thought_signature"]; leaked {
		t.Fatal("non-subagent optionalContent key crossed the wire boundary")
	}
	if calls[1].ID() != "tc_2" || calls[1].Type() != enum.TooltypeOrigin || calls[1].HasOutput() {
		t.Fatalf("call[1] = %+v hasOutput %v", calls[1], calls[1].HasOutput())
	}
	if calls[2].ID() != "tc_3" || calls[2].Type() != enum.TooltypeDelegated || !calls[2].Failed() || calls[2].Output() != "partial failure" {
		t.Fatalf("call[2] = %+v", calls[2])
	}

	if len(a.SentFiles()) != 1 || a.SentFiles()[0].URI() != "file:///data/out/report.txt" {
		t.Fatalf("sentFiles = %+v", a.SentFiles())
	}
	if a.Receipt() != valueobject.ReceiptRead {
		t.Fatalf("receipt = %q", a.Receipt())
	}
	if len(a.DeliveryFailures()) != 1 || a.DeliveryFailures()[0].Channel != "telegram" || a.DeliveryFailures()[0].Reason != "blocked" {
		t.Fatalf("deliveryFailures = %+v", a.DeliveryFailures())
	}
}

// TestDecodeImportDocumentV019Shape feeds the decoder a document in the
// shape the released 0.1.9 export wrote: no steer, guard,
// interruptCause, or deliveryFailures fields; tool calls without a
// description; nested storage-only fields an export may still carry.
func TestDecodeImportDocumentV019Shape(t *testing.T) {
	doc := `{
		"exportedAt": "2025-06-01T10:00:00Z",
		"conversation": {
			"id": "c_old",
			"title": "old room",
			"providerId": "gw",
			"modelId": "m",
			"personaId": "default",
			"runtime": "harness",
			"bindingStatus": "ok",
			"projectId": "p_old",
			"environment": "local",
			"usage": {"inputTokens": 5, "cacheReadTokens": 1, "cacheWriteTokens": 0, "outputTokens": 7, "totalInputTokens": 6, "totalTokens": 13},
			"createdAt": "2025-05-01T00:00:00Z",
			"updatedAt": "2025-05-02T00:00:00Z",
			"messageCount": 2,
			"activeCount": 2,
			"sealedSegments": 0,
			"pending": null,
			"lifecycle": "idle",
			"failure": null
		},
		"messages": [
			{"id": "m1", "role": "user", "content": "hi", "userType": "origin", "createdAt": "2025-05-01T01:00:00Z",
			 "author": {"agentId": "a"}, "optionalContent": {"internal": "x"}},
			{"id": "m2", "role": "assistant", "content": "hello", "finishReason": "stop",
			 "toolCalls": [{"id": "t1", "name": "exec", "type": "origin", "status": "completed", "input": "{}", "calledAt": "2025-05-01T01:00:01Z", "output": "ok"}],
			 "createdAt": "2025-05-01T01:00:02Z"}
		]
	}`
	got, err := decodeImportDocument(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("0.1.9 doc rejected: %v", err)
	}
	if got.ID != "c_old" || got.Runtime != enum.RuntimeHarness || got.Environment != enum.EnvironmentLocal {
		t.Fatalf("meta = %+v", got)
	}
	if got.Usage.InputTokens() != 5 || got.Usage.OutputTokens() != 7 {
		t.Fatalf("usage = %+v", got.Usage)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("messages = %d", len(got.Messages))
	}
	if got.Messages[0].Steer() || got.Messages[0].InputID() != "" {
		t.Fatal("absent 0.1.9 fields must not be invented")
	}
	call := got.Messages[1].ToolCalls()[0]
	if call.Output() != "ok" || call.Name() != "exec" || !call.HasOutput() {
		t.Fatalf("call = %+v", call)
	}
}

// A studio room's released shape — runtime "studio" with the media kind,
// generation options, and call-owned params — decodes into the document
// the app plans from, through the same mediacodec shapes the export
// writes.
func TestDecodeImportDocumentStudio(t *testing.T) {
	conv := importConvDTO()
	conv.Runtime = enum.RuntimeStudio
	conv.AgentID = ""
	conv.Studio = "image"
	conv.StudioOptions = &mediacodec.Options{
		Endpoint:        "up-a",
		Options:         map[string]any{"resolution": "2K"},
		ProviderOptions: map[string]map[string]any{"up-a": {"seed": 7}},
	}
	conv.StudioParams = &mediacodec.Params{AspectRatio: "16:9", Count: 2}

	doc, err := decodeImportDocument(bytes.NewReader(importDoc(t, importTestTime, conv, []messageDTO{})))
	if err != nil {
		t.Fatalf("studio doc rejected: %v", err)
	}
	if doc.Runtime != enum.RuntimeStudio || doc.Studio != enum.ModelTypeImage {
		t.Fatalf("runtime/kind = %s/%s", doc.Runtime, doc.Studio)
	}
	if doc.StudioOptions.Endpoint() != "up-a" || doc.StudioOptions.Values()["resolution"] != "2K" {
		t.Fatalf("options = %+v", doc.StudioOptions)
	}
	if doc.StudioOptions.ProviderOptions()["up-a"]["seed"] != 7.0 {
		t.Fatalf("providerOptions = %+v", doc.StudioOptions.ProviderOptions())
	}
	if doc.StudioParams.AspectRatio() != "16:9" || doc.StudioParams.Count() != 2 {
		t.Fatalf("params = %+v", doc.StudioParams)
	}
}

func TestDecodeImportDocumentEmptyMessages(t *testing.T) {
	doc, err := decodeImportDocument(bytes.NewReader(importDoc(t, importTestTime, importConvDTO(), []messageDTO{})))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if doc.Messages == nil || len(doc.Messages) != 0 {
		t.Fatalf("messages = %#v, want an empty non-nil slice", doc.Messages)
	}
}

func TestDecodeImportDocumentRejects(t *testing.T) {
	valid := importDoc(t, importTestTime, importConvDTO(), importMessages(t))

	badMessage := func(m messageDTO) []byte {
		return importDoc(t, importTestTime, importConvDTO(), []messageDTO{m})
	}
	baseMsg := messageDTO{ID: "m1", Role: "user", Content: "hi", CreatedAt: importTestTime}

	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"empty", []byte(""), "import document"},
		{"whitespace", []byte("   \n\t "), "import document"},
		{"not an object", []byte(`[1,2,3]`), "expected a JSON object"},
		{"json null", []byte(`null`), "expected a JSON object"},
		{"empty object", []byte(`{}`), `missing field "exportedAt"`},
		{"missing conversation", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","messages":[]}`), `missing field "conversation"`},
		{"missing messages", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"harness","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}}`), `missing field "messages"`},
		{"messages null", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"harness","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":null}`), "messages must be an array"},
		{"unknown top field", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{},"messages":[],"extra":1}`), `unknown field "extra"`},
		{"duplicate exportedAt", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","exportedAt":"2026-01-02T03:04:05Z","conversation":{},"messages":[]}`), `duplicate field "exportedAt"`},
		{"two documents", append(append([]byte{}, valid...), append([]byte("\n"), valid...)...), "extra data"},
		{"trailing garbage", append(append([]byte{}, valid...), []byte(" x")...), "extra data"},
		{"jsonl stream", []byte("{\"exportedAt\":\"2026-01-02T03:04:05Z\"}\n{\"exportedAt\":\"2026-01-02T03:04:05Z\"}"), "extra data"},
		{"bad exportedAt", mustRaw(t, `{"exportedAt":"soon","conversation":{},"messages":[]}`), "exportedAt"},
		{"zero exportedAt", mustRaw(t, `{"exportedAt":"0001-01-01T00:00:00Z","conversation":{},"messages":[]}`), "exportedAt"},
		{"unsafe conv id", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"../evil","runtime":"harness","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "conversation.id"},
		{"conv id with slash", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"a/b","runtime":"harness","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "conversation.id"},
		{"conv missing timestamps", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"harness","environment":"local"},"messages":[]}`), "createdAt"},
		{"bad environment", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"harness","environment":"plan9","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "environment"},
		{"bad runtime", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"wizard","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "runtime"},
		{"agent runtime without agentId", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"agent","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "agentId"},
		{"harness runtime with agentId", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"harness","agentId":"ag_1","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "agentId"},
		{"bad role", badMessage(messageDTO{ID: "m1", Role: "robot", Content: "x", CreatedAt: importTestTime}), "role"},
		{"duplicate message ids", importDoc(t, importTestTime, importConvDTO(), []messageDTO{baseMsg, {ID: "m1", Role: "assistant", Content: "y", CreatedAt: importTestTime}}), "duplicate message id"},
		{"unsafe message id", badMessage(messageDTO{ID: "../m", Role: "user", Content: "x", CreatedAt: importTestTime}), "id"},
		{"message missing createdAt", badMessage(messageDTO{ID: "m1", Role: "user", Content: "x"}), "createdAt"},
		{"bad userType", badMessage(messageDTO{ID: "m1", Role: "user", Content: "x", UserType: "wizard", CreatedAt: importTestTime}), "userType"},
		{"bad finishReason", badMessage(messageDTO{ID: "m1", Role: "assistant", Content: "x", Finish: "explode", CreatedAt: importTestTime}), "finishReason"},
		{"bad interruptCause", badMessage(messageDTO{ID: "m1", Role: "assistant", Content: "x", InterruptCause: "vibes", CreatedAt: importTestTime}), "interruptCause"},
		{"bad handoff kind", badMessage(messageDTO{ID: "m1", Role: "user", Content: "x", UserType: "relay", Handoff: &handoffDTO{Kind: "bogus"}, CreatedAt: importTestTime}), "handoff"},
		{"guard verdict not deny", badMessage(messageDTO{ID: "m1", Role: "user", Content: "x", UserType: "system", Guard: &valueobject.GuardFeedback{Checkpoint: enum.GuardInput, Verdict: enum.GuardAllow, Reason: "r"}, CreatedAt: importTestTime}), "guard"},
		{"bad tool type", badMessage(messageDTO{ID: "m1", Role: "assistant", Content: "x", ToolCalls: []toolCallDTO{{ID: "t", Name: "n", Type: "magic", Status: "pending", Input: "{}"}}, CreatedAt: importTestTime}), "type"},
		{"bad tool status", badMessage(messageDTO{ID: "m1", Role: "assistant", Content: "x", ToolCalls: []toolCallDTO{{ID: "t", Name: "n", Type: "origin", Status: "done", Input: "{}"}}, CreatedAt: importTestTime}), "status"},
		{"bad attachment mediaType", badMessage(messageDTO{ID: "m1", Role: "user", Content: "x", Attachments: []attachmentDTO{{URI: "file:///x", MediaType: "not a mime"}}, CreatedAt: importTestTime}), "attachment"},
		{"bad reference kind", badMessage(messageDTO{ID: "m1", Role: "user", Content: "x", References: []referenceDTO{{Kind: "spaceship", ID: "s", Label: "x", Start: 0, End: 1}}, CreatedAt: importTestTime}), "reference"},
		{"bad receipt", badMessage(messageDTO{ID: "m1", Role: "assistant", Content: "x", Receipt: "smoke-signal", SentFiles: []attachmentDTO{{URI: "file:///x", MediaType: "text/plain"}}, CreatedAt: importTestTime}), "receipt"},
		{"bad bindingFallback reason", badMessage(messageDTO{ID: "m1", Role: "user", Content: "x", UserType: "system", BindingFallback: &valueobject.BindingFallbackNotice{Reason: enum.BindingStatus("bogus"), Role: "threads"}, CreatedAt: importTestTime}), "bindingFallback"},
		{"studio runtime without kind", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"studio","providerId":"gw","modelId":"m","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "studio"},
		{"studio runtime with agentId", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"studio","agentId":"ag_1","studio":"image","providerId":"gw","modelId":"m","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "agentId"},
		{"studio kind outside the model types", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"studio","studio":"hologram","providerId":"gw","modelId":"m","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "studio"},
		{"studio fields on harness", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"harness","studio":"image","providerId":"gw","modelId":"m","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "studio"},
		{"studio options on agent", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"agent","agentId":"ag_1","studioOptions":{"endpoint":"","options":{},"providerOptions":{}},"environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "studio"},
		{"bad studio option key", mustRaw(t, `{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"studio","studio":"image","providerId":"gw","modelId":"m","studioOptions":{"endpoint":"","options":{"bad key!":"x"},"providerOptions":{}},"environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[]}`), "studioOptions"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeImportDocument(bytes.NewReader(tc.raw))
			if err == nil {
				t.Fatalf("decode succeeded, want error containing %q", tc.want)
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want it to name %q", err, tc.want)
			}
		})
	}
}

func mustRaw(t *testing.T, s string) []byte {
	t.Helper()
	if !json.Valid([]byte(s)) {
		t.Fatalf("fixture is not JSON: %s", s)
	}
	return []byte(s)
}

// Live projections in the document — lifecycle, pending picks, counts,
// links — describe what the exporting install was doing, not what an
// import may claim. They decode as nothing: ImportDocument has no field
// for them, so they cannot round-trip as runtime configuration.
func TestDecodeImportDocumentIgnoresLiveProjections(t *testing.T) {
	doc, err := decodeImportDocument(bytes.NewReader(importDoc(t, importTestTime, importConvDTO(), importMessages(t))))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	var _ appconversation.ImportDocument = doc
	if doc.ID != "c_import1" || doc.Runtime != enum.RuntimeHarness || !doc.Pinned {
		t.Fatalf("subset = %+v", doc)
	}
	if len(doc.Messages) != 2 {
		t.Fatalf("messages = %d", len(doc.Messages))
	}
}

// A sandboxed room imports only in the shape its confinement was bound
// to (#395): the harness runtime and a project. The mark beside an
// agent runtime or without a project is a document no room can honor.
func TestDecodeImportDocumentSandboxed(t *testing.T) {
	base := importConvDTO()
	base.Sandboxed = true

	doc, err := decodeImportDocument(bytes.NewReader(importDoc(t, importTestTime, base, importMessages(t))))
	if err != nil {
		t.Fatalf("sandboxed harness+project decode: %v", err)
	}
	if !doc.Sandboxed {
		t.Fatal("sandboxed mark not carried into the document")
	}

	for name, mutate := range map[string]func(*conversationDTO){
		"agent runtime": func(c *conversationDTO) { c.Runtime = enum.RuntimeAgent; c.AgentID = "claude" },
		"no project":    func(c *conversationDTO) { c.ProjectID = "" },
	} {
		bad := importConvDTO()
		bad.Sandboxed = true
		mutate(&bad)
		if _, err := decodeImportDocument(bytes.NewReader(importDoc(t, importTestTime, bad, importMessages(t)))); err == nil ||
			!strings.Contains(err.Error(), "sandboxed") {
			t.Fatalf("%s: decode err = %v, want the sandboxed refusal", name, err)
		}
	}
}
