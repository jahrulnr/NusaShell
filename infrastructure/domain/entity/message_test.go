package entity

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestNewMessage(t *testing.T) {
	if _, err := NewMessage("", "x"); err == nil {
		t.Fatal("expected error for empty role")
	}
	m, err := NewMessage(enum.RoleUser, "hi")
	if err != nil {
		t.Fatalf("NewMessage: %v", err)
	}
	if m.Role() != enum.RoleUser || m.Content() != "hi" {
		t.Fatalf("unexpected message: %+v", m)
	}
}

// The store hydrates role through ParseRole and refuses unknown values —
// the constructor cannot accept a value the record layer would reject:
// one bogus role persisted makes the whole room unloadable.
func TestNewMessageRejectsUnknownRole(t *testing.T) {
	if _, err := NewMessage(enum.Role("bogus"), "x"); err == nil {
		t.Fatal("constructor accepted a role hydration rejects")
	}
}

func TestMessageSetToolOutput(t *testing.T) {
	m, _ := NewMessage(enum.RoleAssistant, "")
	tc, _ := NewToolCall("call-1", "search", "{}", enum.TooltypeOrigin)
	m.AddToolCall(tc)

	if err := m.SetToolOutput("call-1", "ok"); err != nil {
		t.Fatalf("SetToolOutput: %v", err)
	}
	if got := m.ToolCalls()[0].Output(); !strings.Contains(got, "ok") {
		t.Fatalf("output not recorded: %q", got)
	}
	if err := m.SetToolOutput("missing", "x"); err == nil {
		t.Fatal("expected error for unknown call id")
	}
}

// SetToolOutput retains raw results; the budget applies to provider context.
func TestMessageSetToolOutputKeepsOverBudgetRawResult(t *testing.T) {
	m, _ := NewMessage(enum.RoleAssistant, "")
	tc, _ := NewToolCall("c", "n", "{}", enum.TooltypeOrigin)
	tc.SetOutputBudget(1)
	m.AddToolCall(tc)
	if err := m.SetToolOutput("c", "too long"); err != nil {
		t.Fatal(err)
	}
	got := m.ToolCalls()[0]
	if !got.NeedTruncate() || got.Output() != "too long" {
		t.Fatalf("raw output was rejected: %q", got.Output())
	}
}

// The call id is the only correlation key between a call and its
// output; two entries sharing one id make SetToolOutput ambiguous.
func TestMessageRejectsDuplicateToolCallID(t *testing.T) {
	m, _ := NewMessage(enum.RoleAssistant, "")
	tc, _ := NewToolCall("call-1", "search", "{}", enum.TooltypeOrigin)
	if err := m.AddToolCall(tc); err != nil {
		t.Fatalf("first call: %v", err)
	}
	dup, _ := NewToolCall("call-1", "other", "{}", enum.TooltypeOrigin)
	if err := m.AddToolCall(dup); err == nil {
		t.Fatal("duplicate tool call id accepted")
	}
	if len(m.ToolCalls()) != 1 {
		t.Fatalf("calls = %d, want 1", len(m.ToolCalls()))
	}
}

func TestMessageAttachments(t *testing.T) {
	m, _ := NewMessage(enum.RoleUser, "look")
	a, _ := valueobject.NewAttachment("https://x/i.png", "image/png")
	m.AddAttachment(a)
	if len(m.Attachments()) != 1 || m.Attachments()[0].Modality() != enum.ModalityImage {
		t.Fatalf("unexpected attachments: %+v", m.Attachments())
	}
}

func TestMediaPartRoundTrips(t *testing.T) {
	a, err := valueobject.NewAttachment("file:///data/uploads/u_1/chart.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	a.SetName("chart.png")
	a.SetSHA256("abc123")
	text := MessagePart{Kind: MessagePartText, Text: "here:"}
	m, _ := NewMessage(enum.RoleAssistant, "here:")
	m.SetParts([]MessagePart{text, NewMediaPart(a), {Kind: MessagePartMedia, Text: "not json"}})
	got := m.Media()
	if len(got) != 1 || got[0].URI() != a.URI() || got[0].Name() != "chart.png" || got[0].MediaType() != "image/png" || got[0].SHA256() != "abc123" {
		t.Fatalf("media = %+v", got)
	}
	if _, ok := text.Media(); ok {
		t.Fatal("a text part read as media")
	}
}

// An elicitation part keeps the request, its resolution, and — for an
// accept — what the owner answered; a question also keeps its contract.
func TestElicitationPart(t *testing.T) {
	o1, _ := valueobject.NewElicitationOption("a", "Alpha", "first")
	o2, _ := valueobject.NewElicitationOption("b", "Beta", "")
	q, err := valueobject.NewQuestionElicitation("eli_q", "Pick one", enum.AnswerTypeSingleSelect,
		[]valueobject.ElicitationOption{o1, o2}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	p := NewElicitationPart(q, valueobject.ElicitationAnswer{Action: "accept", ResolvedBy: "owner",
		Content: json.RawMessage(`{"selected":["a"]}`)})
	for _, want := range []string{`"id":"eli_q"`, `"mode":"question"`, `"answerType":"single_select"`,
		`"allowCustom":true`, `"blocking":false`, `"content":{"selected":["a"]}`, `"resolvedBy":"owner"`,
		`"options":[{"id":"a","label":"Alpha","description":"first"},{"id":"b","label":"Beta"}]`} {
		if !strings.Contains(p.Text, want) {
			t.Fatalf("part = %s, want %s", p.Text, want)
		}
	}
	d := NewElicitationPart(q, valueobject.ElicitationAnswer{Action: "decline", ResolvedBy: "owner"})
	if strings.Contains(d.Text, "content") {
		t.Fatalf("a decline carries no content: %s", d.Text)
	}
	f, _ := valueobject.NewElicitation("eli_f", "form", "m", json.RawMessage(`{"type":"object"}`), "")
	fp := NewElicitationPart(f, valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "expired"})
	if strings.Contains(fp.Text, "answerType") || strings.Contains(fp.Text, "options") || strings.Contains(fp.Text, "content") {
		t.Fatalf("a form part carries no question fields: %s", fp.Text)
	}
}

// A user message's recording rides on the entity and replays as a
// context note, not user text.
func TestUserMessageRecordingReplay(t *testing.T) {
	m, err := NewUserMessage(valueobject.UserInput{Text: "what happened",
		Recording: &valueobject.RecordingRef{ID: "rec_9", Status: "completed", Summary: "clicked through checkout"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Recording() == nil || m.Recording().ID != "rec_9" {
		t.Fatalf("recording = %+v", m.Recording())
	}
	replay := m.AsModelReplay()
	if !strings.Contains(replay.Content(), "<recording-context>") ||
		!strings.Contains(replay.Content(), "clicked through checkout") ||
		!strings.Contains(replay.Content(), "browser_get_timeline") {
		t.Fatalf("replay = %q", replay.Content())
	}
	if !strings.Contains(replay.Content(), "what happened") {
		t.Fatalf("text lost: %q", replay.Content())
	}
}

// A reply an external agent wrote replays under its author's name, in the
// text and in the ordered parts; a provider model's own reply is untouched.
func TestAgentReplyReplaysUnderItsAuthor(t *testing.T) {
	const label = "[written by the agent devin · swe-2.1, not by you]"
	reply, err := NewMessage(enum.RoleAssistant, "the answer")
	if err != nil {
		t.Fatal(err)
	}
	reply.SetParts([]MessagePart{{Kind: MessagePartText, Text: "the answer"}})
	reply.SetAuthor(valueobject.Author{AgentID: "devin", ModelID: "swe-2.1"})
	got := reply.AsModelReplay()
	if got.Content() != label+"\n\nthe answer" {
		t.Fatalf("content = %q", got.Content())
	}
	if parts := got.Parts(); len(parts) != 2 || !strings.HasPrefix(parts[0].Text, label) || parts[1].Text != "the answer" {
		t.Fatalf("parts = %+v", parts)
	}

	own, err := NewMessage(enum.RoleAssistant, "mine")
	if err != nil {
		t.Fatal(err)
	}
	own.SetAuthor(valueobject.Author{ProviderID: "prov", ModelID: "m1"})
	if got := own.AsModelReplay(); got.Content() != "mine" {
		t.Fatalf("a provider reply was relabeled: %q", got.Content())
	}
}

// A delegated call replays as its machine name with the agent's own title
// beside it — never only the title (an older record's name), and never the
// activity projection, which is a display line rather than a call's identity.
func TestDelegatedReplayNamesTheCallAndItsTitle(t *testing.T) {
	reply, err := NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	run, err := NewToolCall("call-1", "read", `{"file_path":"/a/b.go"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	run.SetTitle("Read file")
	run.SetOutput("package a")
	if err := reply.AddToolCall(run); err != nil {
		t.Fatal(err)
	}
	reply.SetParts([]MessagePart{{Kind: MessagePartToolCall, ToolCallID: "call-1"}})
	got := reply.AsModelReplay()
	if !strings.Contains(got.Content(), "[agent tool: read (Read file)]") {
		t.Fatalf("replay = %q", got.Content())
	}
	if strings.Contains(got.Content(), "[agent tool: Read file]") {
		t.Fatalf("replay used the title as the identity: %q", got.Content())
	}
}

// Only the owner's own words are editable: the empty type is an old
// record's owner line, "origin" the explicit mark, and every other type —
// payload, relay, or harness — is not the owner's words in this room.
func TestEditableMessageOwnerInputOnly(t *testing.T) {
	for _, tc := range []struct {
		userType enum.LLMUserType
		want     bool
	}{
		{"", true},
		{enum.LLMUserTypeOrigin, true},
		{enum.LLMUserTypeSystem, false},
		{enum.LLMUserTypeCompaction, false},
		{enum.LLMUserTypeEvent, false},
		{enum.LLMUserTypeRelay, false},
		{enum.LLMUserTypeHarness, false},
	} {
		if got := EditableMessage(enum.RoleUser, tc.userType, false); got != tc.want {
			t.Fatalf("EditableMessage(user, %q) = %v, want %v", tc.userType, got, tc.want)
		}
	}
	if EditableMessage(enum.RoleAssistant, "", false) {
		t.Fatal("an assistant line is never editable")
	}
	if EditableMessage(enum.RoleUser, enum.LLMUserTypeOrigin, true) {
		t.Fatal("a verified channel contact's line is never the owner's to edit")
	}
}

// The cause the harness cut a reply with rides the message like its finish
// reason — unset until an interruption stamps it.
func TestMessageInterruptCause(t *testing.T) {
	m, err := NewMessage(enum.RoleAssistant, "half an answer")
	if err != nil {
		t.Fatal(err)
	}
	if m.InterruptCause() != "" {
		t.Fatalf("fresh message cause = %q", m.InterruptCause())
	}
	m.SetInterruptCause(enum.InterruptCauseUser)
	if m.InterruptCause() != enum.InterruptCauseUser {
		t.Fatalf("cause = %q", m.InterruptCause())
	}
}

// A refused chat is recorded on the reply itself: each failure appends in
// order, and a later refusal of the same channel and chat replaces the
// earlier reason instead of duplicating the row.
func TestMessageRecordDeliveryFailure(t *testing.T) {
	m, err := NewMessage(enum.RoleAssistant, "the reply")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.DeliveryFailures(); len(got) != 0 {
		t.Fatalf("fresh failures = %v", got)
	}
	m.RecordDeliveryFailure(valueobject.DeliveryFailure{Channel: "telegram", Chat: "42", Reason: "rate limited"})
	m.RecordDeliveryFailure(valueobject.DeliveryFailure{Channel: "whatsapp", Chat: "", Reason: "connection reset"})
	m.RecordDeliveryFailure(valueobject.DeliveryFailure{Channel: "telegram", Chat: "42", Reason: "blocked"})
	got := m.DeliveryFailures()
	if len(got) != 2 {
		t.Fatalf("failures = %v", got)
	}
	if got[0].Channel != "telegram" || got[0].Chat != "42" || got[0].Reason != "blocked" {
		t.Fatalf("first failure = %+v", got[0])
	}
	if got[1].Channel != "whatsapp" || got[1].Reason != "connection reset" {
		t.Fatalf("second failure = %+v", got[1])
	}
	// The getter hands out a copy: mutating it cannot reach the message.
	got[0].Reason = "tampered"
	if m.DeliveryFailures()[0].Reason != "blocked" {
		t.Fatal("DeliveryFailures returned the message's own slice")
	}
}
