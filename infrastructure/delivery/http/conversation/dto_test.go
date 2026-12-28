package conversation

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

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
	if got := toMessage(checkpoint, nil).UserType; got != "compaction" {
		t.Fatalf("checkpoint userType = %q, want compaction", got)
	}
	note, err := entity.NewMessage(enum.RoleUser, "a system note")
	if err != nil {
		t.Fatal(err)
	}
	note.SetUserType(enum.LLMUserTypeSystem)
	if got := toMessage(note, nil).UserType; got != "system" {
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
	dto := toMessage(m, nil)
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

// A steer part's steerInput crosses the wire on a keyed part and is
// omitted when empty — it is the join key a reloaded client pairs the
// part with the folded input's record.
func TestSteerPartCarriesItsInputID(t *testing.T) {
	m, err := entity.NewMessage(enum.RoleAssistant, "reply")
	if err != nil {
		t.Fatal(err)
	}
	m.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "reply"},
		{Kind: entity.MessagePartSteer, Text: "folded", SteerInput: "m_folded_1"},
		{Kind: entity.MessagePartSteer, Text: "older fold"},
	})
	dto := toMessage(m, nil)
	if len(dto.Parts) != 3 || dto.Parts[1].SteerInput != "m_folded_1" || dto.Parts[2].SteerInput != "" {
		t.Fatalf("part steerInput = %+v", dto.Parts)
	}
	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Parts []map[string]json.RawMessage `json:"parts"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := json.Unmarshal(body.Parts[1]["steerInput"], &id); err != nil || id != "m_folded_1" {
		t.Fatalf("keyed part steerInput = %s (%v)", body.Parts[1]["steerInput"], err)
	}
	if _, ok := body.Parts[2]["steerInput"]; ok {
		t.Fatalf("unkeyed part wrote steerInput: %s", raw)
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
	raw, err := json.Marshal(toMessage(msg, nil))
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
	dto := toMessage(notice, nil)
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

// A heartbeat copy is an assistant line in the resident room: the ref —
// watch room, run id, and the routine flag — crosses on the wire for
// assistant and user lines alike, routine always present once set.
func TestHeartbeatWireShape(t *testing.T) {
	assistant, err := entity.NewMessage(enum.RoleAssistant, valueobject.QuietReply)
	if err != nil {
		t.Fatal(err)
	}
	assistant.SetHeartbeat(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_1", Routine: true})
	user, err := entity.NewMessage(enum.RoleUser, "event line")
	if err != nil {
		t.Fatal(err)
	}
	user.SetHeartbeat(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_2"})

	for _, m := range []entity.Message{assistant, user} {
		dto := toMessage(m, nil)
		if dto.Heartbeat == nil {
			t.Fatalf("%s message lost its heartbeat ref", m.Role())
		}
	}
	raw, err := json.Marshal(toMessage(assistant, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"heartbeat":{"room":"c_watch","run":"run_1","routine":true}`) {
		t.Fatalf("routine heartbeat wire = %s", raw)
	}
	raw, err = json.Marshal(toMessage(user, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"heartbeat":{"room":"c_watch","run":"run_2","routine":false}`) {
		t.Fatalf("finding heartbeat wire = %s", raw)
	}
	// A message with no ref emits no heartbeat object at all.
	plain, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	if toMessage(plain, nil).Heartbeat != nil {
		t.Fatal("a plain assistant line gained a heartbeat ref")
	}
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
	if got := toMessage(reply, nil).InterruptCause; got != "transient" {
		t.Fatalf("interruptCause = %q, want transient", got)
	}
	plain, err := entity.NewMessage(enum.RoleAssistant, "a whole answer")
	if err != nil {
		t.Fatal(err)
	}
	if got := toMessage(plain, nil).InterruptCause; got != "" {
		t.Fatalf("unstamped reply cause = %q, want empty", got)
	}
}

// A guard denial whose check failed says so on the wire: checkFailed
// crosses beside the other flags, and misconfigured stays absent — the
// two are never both true.
func TestGuardFeedbackCheckFailedOnTheWire(t *testing.T) {
	m, err := entity.NewMessage(enum.RoleUser, "<guard_feedback checkpoint=\"reply\" verdict=\"deny\" withheld=\"true\">\nbody\n</guard_feedback>")
	if err != nil {
		t.Fatal(err)
	}
	m.SetUserType(enum.LLMUserTypeSystem)
	m.SetGuardFeedback(valueobject.GuardFeedback{
		DecisionID: "guard_2", Checkpoint: enum.GuardReply, Verdict: enum.GuardDeny,
		Reason: "the guard model refused to judge", Withheld: true, CheckFailed: true,
	})
	raw, err := json.Marshal(toMessage(m, nil))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Guard map[string]json.RawMessage `json:"guard"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	var failed bool
	if err := json.Unmarshal(body.Guard["checkFailed"], &failed); err != nil || !failed {
		t.Fatalf("checkFailed = %s (%v)", body.Guard["checkFailed"], err)
	}
	if _, ok := body.Guard["misconfigured"]; ok {
		t.Fatalf("misconfigured key present on a checkFailed record: %s", raw)
	}
}

// The owner's rating rides the wire on assistant messages only: the object
// when rated, an explicit null when not — a user line never carries the
// key at all, so a client reads one shape per role.
func TestFeedbackWireShape(t *testing.T) {
	assistant, err := entity.NewMessage(enum.RoleAssistant, "the answer")
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "the question")
	if err != nil {
		t.Fatal(err)
	}
	rated, err := valueobject.NewMessageFeedback("like", "clear", time.UnixMilli(1_700_000_000_000))
	if err != nil {
		t.Fatal(err)
	}
	ratings := map[string]valueobject.MessageFeedback{assistant.ID(): rated}

	raw, err := json.Marshal(toMessage(assistant, ratings))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"feedback":{"verdict":"like","reason":"clear","updatedAt":1700000000000}`) {
		t.Fatalf("rated wire = %s", raw)
	}

	// Unrated assistant lines carry the key as null — present, not absent.
	raw, err = json.Marshal(toMessage(assistant, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"feedback":null`) {
		t.Fatalf("unrated wire = %s", raw)
	}

	// A user line omits the key entirely.
	raw, err = json.Marshal(toMessage(user, ratings))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"feedback"`) {
		t.Fatalf("user wire carries feedback: %s", raw)
	}
}

// The reply footer's two facts ride the wire on assistant messages only:
// who answered and what the completed turn measured. A user line carries
func TestNoReplyWireShape(t *testing.T) {
	reply, err := entity.NewMessage(enum.RoleAssistant, valueobject.NoReply)
	if err != nil {
		t.Fatal(err)
	}
	reply.SetNoReply(true)
	raw, err := json.Marshal(toMessage(reply, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"noReply":true`) {
		t.Fatalf("wire = %s", raw)
	}
}

// neither key, and an assistant line without them omits both.
func TestReplyMetaWireShape(t *testing.T) {
	author := valueobject.Author{AgentID: "agent-1", ProviderID: "prov-1", ModelID: "model-1"}
	assistant, err := entity.NewMessage(enum.RoleAssistant, "the answer")
	if err != nil {
		t.Fatal(err)
	}
	assistant.SetAuthor(author)
	assistant.SetTurnStats(valueobject.NewTurnStats(42*time.Second, 840, 4000))
	noSpan, err := entity.NewMessage(enum.RoleAssistant, "unspanned")
	if err != nil {
		t.Fatal(err)
	}
	noSpan.SetTurnStats(valueobject.NewTurnStats(42*time.Second, 840, 0))
	user, err := entity.NewMessage(enum.RoleUser, "the question")
	if err != nil {
		t.Fatal(err)
	}
	bare, err := entity.NewMessage(enum.RoleAssistant, "no meta")
	if err != nil {
		t.Fatal(err)
	}

	raw, err := json.Marshal(toMessage(assistant, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"author":{"agentId":"agent-1","providerId":"prov-1","modelId":"model-1"}`) ||
		!strings.Contains(string(raw), `"turnStats":{"durationMs":42000,"outputTokens":840,"modelMs":4000}`) {
		t.Fatalf("assistant wire = %s", raw)
	}

	// A turn whose answer had no measurable stream span omits the key —
	// older clients read duration and tokens exactly as before.
	raw, err = json.Marshal(toMessage(noSpan, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"turnStats":{"durationMs":42000,"outputTokens":840}`) ||
		strings.Contains(string(raw), "modelMs") {
		t.Fatalf("unspanned wire = %s", raw)
	}

	raw, err = json.Marshal(toMessage(user, nil))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"author"`) || strings.Contains(string(raw), `"turnStats"`) {
		t.Fatalf("user wire carries reply meta: %s", raw)
	}

	raw, err = json.Marshal(toMessage(bare, nil))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"author"`) || strings.Contains(string(raw), `"turnStats"`) {
		t.Fatalf("bare assistant wire carries reply meta: %s", raw)
	}
}

// A builder room's projection carries its build marker; an ordinary room
// omits the key entirely.
func TestConversationProjectionCarriesBuild(t *testing.T) {
	builder := toConversation(drepo.ConversationInfo{
		ID: "c_build",
		Build: valueobject.SkillBuild{
			Source:  valueobject.SkillBuildOwner,
			Project: "p_ref",
		},
	})
	raw, err := json.Marshal(builder)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	build, ok := doc["build"].(map[string]any)
	if !ok {
		t.Fatalf("builder projection lacks build: %s", raw)
	}
	if build["source"] != "owner" || build["project"] != "p_ref" {
		t.Fatalf("build = %v", build)
	}

	raw, err = json.Marshal(toConversation(drepo.ConversationInfo{ID: "c_plain"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"build"`) {
		t.Fatalf("an ordinary room's projection carries build: %s", raw)
	}
}

// Case 13: the conversation DTO carries sidekickFusionId and omits it when empty.
func TestConversationDTOCarriesSidekickFusionID(t *testing.T) {
	raw, err := json.Marshal(toConversation(drepo.ConversationInfo{ID: "c_side", SidekickFusionID: "fusion_t"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"sidekickFusionId":"fusion_t"`) {
		t.Fatalf("dto = %s, want sidekickFusionId", raw)
	}
	raw, err = json.Marshal(toConversation(drepo.ConversationInfo{ID: "c_plain"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"sidekickFusionId"`) {
		t.Fatalf("empty sidekickFusionId leaked: %s", raw)
	}
}

// Editable is the domain's own answer on the wire: true only where turn.edit
// accepts the line as its target, absent everywhere else.
func TestEditableWireShape(t *testing.T) {
	build := func(role enum.Role, content string) entity.Message {
		t.Helper()
		m, err := entity.NewMessage(role, content)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	owner := build(enum.RoleUser, "typed here")
	owner.SetUserType(enum.LLMUserTypeOrigin)
	chatOwn := build(enum.RoleUser, "from my own chat")
	chatOwn.SetChat(valueobject.NewChatSource("whatsapp", "", true, "", 0))
	chatGuest := build(enum.RoleUser, "from a contact")
	chatGuest.SetChat(valueobject.NewChatSource("whatsapp", "Ana", false, "", 0))
	relay := build(enum.RoleUser, "another thread's words")
	relay.SetUserType(enum.LLMUserTypeRelay)
	relay.SetRelay(valueobject.NewRelay("c_other", "otter", "Planner"))
	dispatch := build(enum.RoleUser, "run the watch")
	dispatch.SetUserType(enum.LLMUserTypeDispatch)
	event := build(enum.RoleUser, "a system event")
	event.SetUserType(enum.LLMUserTypeEvent)
	compaction := build(enum.RoleUser, "checkpoint")
	compaction.SetUserType(enum.LLMUserTypeCompaction)
	system := build(enum.RoleUser, "a note")
	system.SetUserType(enum.LLMUserTypeSystem)
	assistant := build(enum.RoleAssistant, "the answer")

	cases := []struct {
		name     string
		msg      entity.Message
		editable bool
	}{
		{"owner text", owner, true},
		{"whatsapp line from the owner's own chat", chatOwn, false},
		{"whatsapp line from a contact", chatGuest, false},
		{"relay", relay, false},
		{"dispatch", dispatch, false},
		{"event", event, false},
		{"compaction checkpoint", compaction, false},
		{"system note", system, false},
		{"assistant reply", assistant, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(toMessage(tc.msg, nil))
			if err != nil {
				t.Fatal(err)
			}
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(raw, &wire); err != nil {
				t.Fatal(err)
			}
			got, present := wire["editable"]
			if !tc.editable {
				if present {
					t.Fatalf("editable = %s on %s, want the key absent", got, tc.name)
				}
				return
			}
			if !present || string(got) != "true" {
				t.Fatalf("editable = %s (present %v) on %s, want true", got, present, tc.name)
			}
		})
	}
}
