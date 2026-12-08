package conversation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The wire tells a fold's checkpoint apart from every other system payload:
// both are user-role notes the owner never typed, but only the checkpoint is a
// boundary, and the UI needs the string to draw it.
func TestCompactionCheckpointCarriesItsOwnUserType(t *testing.T) {
	checkpoint, err := entity.NewMessage(enum.RoleUser, "CHECKPOINT: the handoff")
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.SetUserType(enum.LLMUserTypeCompaction)
	if got := toMessage(checkpoint).UserType; got != "compaction" {
		t.Fatalf("checkpoint userType = %q, want compaction", got)
	}
	note, err := entity.NewMessage(enum.RoleUser, "a system note")
	if err != nil {
		t.Fatal(err)
	}
	note.SetUserType(enum.LLMUserTypeSystem)
	if got := toMessage(note).UserType; got != "system" {
		t.Fatalf("system note userType = %q, want system", got)
	}
}

// A file an agent put in its reply is served like any attachment: by
// reference, without the content pin the server keeps to itself.
func TestMediaPartIsServedWithoutItsPin(t *testing.T) {
	a, err := valueobject.NewAttachment("file:///data/uploads/u_1/chart.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	a.SetName("chart.png")
	a.SetSHA256("0123456789abcdef")
	m, _ := entity.NewMessage(enum.RoleAssistant, "here it is")
	m.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "here it is"},
		entity.NewMediaPart(a),
		{Kind: entity.MessagePartMedia, Text: "not a record"},
	})
	dto := toMessage(m)
	if len(dto.Parts) != 2 {
		t.Fatalf("parts = %+v (an unreadable media record must be dropped)", dto.Parts)
	}
	got := dto.Parts[1]
	if got.Kind != "media" || strings.Contains(got.Text, "sha256") || strings.Contains(got.Text, "0123456789abcdef") {
		t.Fatalf("media part leaked its pin: %+v", got)
	}
	want := `{"mediaType":"image/png","modality":"image","uri":"file:///data/uploads/u_1/chart.png","name":"chart.png"}`
	if got.Text != want {
		t.Fatalf("media part = %s\nwant        %s", got.Text, want)
	}
}

// History toolCalls carry the acp.subagent family and nothing else.
// success false is omitted. An ordinary call omits keys.
func TestHistoryToolCallsCarryOnlyTheSubagentFamily(t *testing.T) {
	run, err := entity.NewToolCall("run-b", "Ran explore", `{"title":"Beta"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	run.SetOutput("the report")
	run.SetOptionalContent("acp.subagent.id", "agent-beta")
	run.SetOptionalContent("acp.subagent.success", "false")
	run.SetOptionalContent("acp.subagent.summary", "done")
	run.SetOptionalContent("acp.subagent.extra", "nope")
	run.SetOptionalContent("cognition.ai/subagent_started", "nope")
	member, err := entity.NewToolCall("member-1", "Read file", `{}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	member.SetOptionalContent("acp.subagent.parent", "agent-beta")
	ordinary, err := entity.NewToolCall("ordinary", "exec", `{}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []entity.ToolCall{run, member, ordinary} {
		if err := msg.AddToolCall(tc); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(toMessage(msg))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ToolCalls []map[string]json.RawMessage `json:"toolCalls"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]json.RawMessage{}
	for _, row := range body.ToolCalls {
		var id string
		_ = json.Unmarshal(row["id"], &id)
		byID[id] = row
	}
	var keys map[string]string
	if json.Unmarshal(byID["run-b"]["keys"], &keys) != nil {
		t.Fatalf("run keys = %s", byID["run-b"]["keys"])
	}
	if keys["acp.subagent.id"] != "agent-beta" || keys["acp.subagent.summary"] != "done" {
		t.Fatalf("keys = %+v", keys)
	}
	if _, ok := keys["acp.subagent.success"]; ok {
		t.Fatalf("success false crossed: %+v", keys)
	}
	if _, ok := keys["acp.subagent.extra"]; ok {
		t.Fatalf("a key outside the family crossed: %+v", keys)
	}
	if _, ok := keys["cognition.ai/subagent_started"]; ok {
		t.Fatal("cognition.ai crossed")
	}
	var output string
	if json.Unmarshal(byID["run-b"]["output"], &output) != nil || output != "the report" {
		t.Fatalf("output = %s", byID["run-b"]["output"])
	}
	var parent map[string]string
	if json.Unmarshal(byID["member-1"]["keys"], &parent) != nil || parent["acp.subagent.parent"] != "agent-beta" {
		t.Fatalf("member keys = %s", byID["member-1"]["keys"])
	}
	if _, ok := byID["ordinary"]["keys"]; ok {
		t.Fatalf("ordinary call wrote keys: %s", byID["ordinary"]["keys"])
	}
}

// Binding health and fallback provenance cross as typed wire fields, not as
// text a client has to parse.
func TestBindingHealthAndFallbackWireShape(t *testing.T) {
	preview := &valueobject.BindingFallbackPreview{Role: "threads", ProviderID: "gw-fallback", ModelID: "m-fallback"}
	conv := toConversation(drepoConversationInfoForBindingTest(preview))
	if conv.BindingStatus != enum.BindingMissingProvider || conv.BindingFallback != preview {
		t.Fatalf("conversation binding fields = %s %+v", conv.BindingStatus, conv.BindingFallback)
	}

	notice, _ := entity.NewMessage(enum.RoleUser, "fallback notice")
	notice.SetUserType(enum.LLMUserTypeSystem)
	record := valueobject.BindingFallbackNotice{
		Reason: enum.BindingMissingProvider,
		Role:   "threads",
		From:   valueobject.BindingEndpoint{ProviderID: "gw-old", ModelID: "m-old"},
		To:     valueobject.BindingEndpoint{ProviderID: "gw-fallback", ModelID: "m-fallback"},
	}
	notice.SetBindingFallback(record)
	dto := toMessage(notice)
	if dto.BindingFallback == nil || *dto.BindingFallback != record {
		t.Fatalf("message fallback record = %+v", dto.BindingFallback)
	}
	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"bindingFallback"`, `"reason":"missing_provider"`, `"role":"threads"`, `"from":{"providerId":"gw-old","modelId":"m-old"}`, `"to":{"providerId":"gw-fallback","modelId":"m-fallback"}`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("wire %s missing %s", raw, want)
		}
	}
}

func drepoConversationInfoForBindingTest(preview *valueobject.BindingFallbackPreview) drepo.ConversationInfo {
	return drepo.ConversationInfo{ID: "c_room", ProviderID: "gw-old", ModelID: "m-old", BindingStatus: enum.BindingMissingProvider, BindingFallback: preview}
}

// The cause the harness cut a reply with rides the message on the wire —
// a reloaded client learns why the partial answer stopped without
// replaying frames.
func TestInterruptedReplyCarriesItsCause(t *testing.T) {
	reply, err := entity.NewMessage(enum.RoleAssistant, "half an answer")
	if err != nil {
		t.Fatal(err)
	}
	reply.SetInterruptCause(enum.InterruptCauseTransient)
	if got := toMessage(reply).InterruptCause; got != "transient" {
		t.Fatalf("interruptCause = %q, want transient", got)
	}
	plain, err := entity.NewMessage(enum.RoleAssistant, "a whole answer")
	if err != nil {
		t.Fatal(err)
	}
	if got := toMessage(plain).InterruptCause; got != "" {
		t.Fatalf("unstamped reply cause = %q, want empty", got)
	}
}
