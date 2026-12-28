package appconversation

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// importHistoryAt is the one instant every fixture shares, so a case that
// moves its own field cannot move the key by a timestamp instead.
var importHistoryAt = time.Date(2026, 2, 3, 10, 0, 0, 0, time.UTC)

func importHistoryKeyOf(t *testing.T, msgs ...entity.Message) string {
	t.Helper()
	key, err := importHistoryKey(msgs)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// historyAttachment is one stored reference: the URI the export carries,
// its display name, and the content pin the export never carries.
func historyAttachment(t *testing.T, name, pin string) valueobject.Attachment {
	t.Helper()
	a, err := valueobject.NewAttachment("file:///w/"+name, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	a.SetName(name)
	a.SetSHA256(pin)
	return a
}

func historyReference(t *testing.T, label string) valueobject.Reference {
	t.Helper()
	ref, err := valueobject.NewReference("file", "/w/"+label, label, "", 8, 13)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// historyUser is one user line carrying every user-side field an export
// restores: chat provenance, an attachment, a tool call with its output, a
// reference, and an annotation.
func historyUser(t *testing.T) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleUser, "look at a.png now")
	if err != nil {
		t.Fatal(err)
	}
	m.SetID("m_user")
	m.SetCreatedAt(importHistoryAt)
	m.SetInputID("in_1")
	m.SetSteer(true)
	m.SetUserType(enum.LLMUserTypeOrigin)
	m.SetChat(valueobject.NewChatSource("whatsapp", "s_1", false, "the quoted line", 0))
	m.AddAttachment(historyAttachment(t, "a.png", "pin-a"))
	call, err := entity.NewToolCall("call_1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	call.SetCallAt(importHistoryAt)
	call.SetStoredOutput("total 0", "")
	if err := m.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	if err := m.SetReferences([]valueobject.Reference{historyReference(t, "a.png")}); err != nil {
		t.Fatal(err)
	}
	m.SetAnnotations([]valueobject.Annotation{{
		Marker: 1, Comment: "look here",
		Descriptor: valueobject.AnnotationDescriptor{Kind: enum.AnnotationElement},
	}})
	return m
}

// historyAssistant is one assistant reply carrying the assistant-only fields
// an export restores: finish reason, author, and turn stats.
func historyAssistant(t *testing.T) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	m.SetID("m_reply")
	m.SetCreatedAt(importHistoryAt)
	m.SetFinishReason(enum.FinishReasonStop)
	m.SetAuthor(valueobject.Author{ProviderID: "prov", ModelID: "model-a"})
	m.SetTurnStats(valueobject.TurnStats{DurationMS: 120, OutputTokens: 30, ModelMS: 90})
	return m
}

// The same message stored at two instants equal in different zones keeps one
// key: the rule compares instants, not the zone they were written in.
func TestImportHistoryKeyComparesCreatedAtAsInstants(t *testing.T) {
	plus7 := time.FixedZone("UTC+7", 7*3600)
	a := historyUser(t)
	a.SetCreatedAt(time.Date(2026, 1, 2, 10, 0, 0, 0, plus7)) // 03:00Z
	b := historyUser(t)
	b.SetCreatedAt(time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC))
	if importHistoryKeyOf(t, a) != importHistoryKeyOf(t, b) {
		t.Fatal("the same instant in two zones must give one key")
	}
}

// An absent annotation list and an empty one are one message.
func TestImportHistoryKeyTreatsAbsentAndEmptyAnnotationsAlike(t *testing.T) {
	a := historyUser(t)
	a.SetAnnotations(nil)
	b := historyUser(t)
	b.SetAnnotations([]valueobject.Annotation{})
	if importHistoryKeyOf(t, a) != importHistoryKeyOf(t, b) {
		t.Fatal("nil annotations and an empty list must give one key")
	}
}

// A tool call's time is an instant too: two zones naming the same moment
// keep one key.
func TestImportHistoryKeyComparesToolCallTimeAsInstant(t *testing.T) {
	plus7 := time.FixedZone("UTC+7", 7*3600)
	build := func(at time.Time) entity.Message {
		m, err := entity.NewMessage(enum.RoleAssistant, "ran it")
		if err != nil {
			t.Fatal(err)
		}
		m.SetID("m_call")
		m.SetCreatedAt(importHistoryAt)
		call, err := entity.NewToolCall("call_1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		call.SetCallAt(at)
		call.SetStoredOutput("total 0", "")
		if err := m.AddToolCall(call); err != nil {
			t.Fatal(err)
		}
		return m
	}
	a := build(time.Date(2026, 1, 2, 10, 0, 0, 0, plus7))
	b := build(time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC))
	if importHistoryKeyOf(t, a) != importHistoryKeyOf(t, b) {
		t.Fatal("the same call instant in two zones must give one key")
	}
}

// A delegated call's activity line is derived from the stored title and kind
// the export never carries: a different line alone keeps one key.
func TestImportHistoryKeyIgnoresTheDerivedToolActivity(t *testing.T) {
	build := func(title string) entity.Message {
		m, err := entity.NewMessage(enum.RoleAssistant, "run it")
		if err != nil {
			t.Fatal(err)
		}
		m.SetID("m_activity")
		m.SetCreatedAt(importHistoryAt)
		call, err := entity.NewToolCall("call_1", "read_file", `{"path":"/w/a.go"}`, enum.TooltypeDelegated)
		if err != nil {
			t.Fatal(err)
		}
		call.SetCallAt(importHistoryAt)
		call.SetStoredOutput("package w", "")
		call.SetTitle(title)
		if err := m.AddToolCall(call); err != nil {
			t.Fatal(err)
		}
		return m
	}
	a, b := build("Read /w/a.go"), build("Read the build script")
	if a.ToolCalls()[0].Activity() == b.ToolCalls()[0].Activity() {
		t.Fatal("fixture: the two activity lines must differ")
	}
	if importHistoryKeyOf(t, a) != importHistoryKeyOf(t, b) {
		t.Fatal("a derived activity line alone must give one key")
	}
}

// The sha256 pin is an adapter integrity detail the export never carries:
// the same reference with and without it is one message.
func TestImportHistoryKeyIgnoresTheAttachmentPin(t *testing.T) {
	a := historyUser(t)
	b := historyUser(t)
	b.SetAttachments([]valueobject.Attachment{historyAttachment(t, "a.png", "")})
	if importHistoryKeyOf(t, a) != importHistoryKeyOf(t, b) {
		t.Fatal("an attachment pin must give one key")
	}
}

// A relay's Worker and Resident marks are not part of the export: a message
// that differs only in them is one message.
func TestImportHistoryKeyIgnoresRelayResident(t *testing.T) {
	withRelay := func(r valueobject.Relay) entity.Message {
		m := historyUser(t)
		m.SetRelay(r)
		return m
	}
	base := valueobject.NewRelay("t_1", "@lead", "Lead thread")
	resident := base
	resident.Resident = true
	key := importHistoryKeyOf(t, withRelay(base))
	if key != importHistoryKeyOf(t, withRelay(resident)) {
		t.Fatal("the resident mark alone must give one key")
	}
}

// Every field an export restores moves the key on its own, and the order of
// the messages is part of the history.
func TestImportHistoryKeyMovesOnEveryRestorableDifference(t *testing.T) {
	base := importHistoryKeyOf(t, historyUser(t), historyAssistant(t))

	cases := []struct {
		name string
		make func(t *testing.T) []entity.Message
	}{
		{"content", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.SetContent("read at a.png now")
			if err := u.SetReferences([]valueobject.Reference{historyReference(t, "a.png")}); err != nil {
				t.Fatal(err)
			}
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"message id", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.SetID("m_other")
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"finish reason", func(t *testing.T) []entity.Message {
			a := historyAssistant(t)
			a.SetFinishReason(enum.FinishReasonLength)
			return []entity.Message{historyUser(t), a}
		}},
		{"inputId", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.SetInputID("in_2")
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"steer flag", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.SetSteer(false)
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"chat quote", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.SetChat(valueobject.NewChatSource("whatsapp", "s_1", false, "another quoted line", 0))
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"tool output", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			if err := u.SetStoredToolOutput("call_1", "total 4", ""); err != nil {
				t.Fatal(err)
			}
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"tool failed flag", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			if err := u.SetToolFailed("call_1", true); err != nil {
				t.Fatal(err)
			}
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"attachment name", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.SetAttachments([]valueobject.Attachment{historyAttachment(t, "b.png", "pin-a")})
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"reference label", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.SetContent("look at b.png now")
			if err := u.SetReferences([]valueobject.Reference{historyReference(t, "b.png")}); err != nil {
				t.Fatal(err)
			}
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"annotation comment", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.SetAnnotations([]valueobject.Annotation{{
				Marker: 1, Comment: "elsewhere",
				Descriptor: valueobject.AnnotationDescriptor{Kind: enum.AnnotationElement},
			}})
			return []entity.Message{u, historyAssistant(t)}
		}},
		{"turn stats", func(t *testing.T) []entity.Message {
			a := historyAssistant(t)
			a.SetTurnStats(valueobject.TurnStats{DurationMS: 240, OutputTokens: 30, ModelMS: 90})
			return []entity.Message{historyUser(t), a}
		}},
		{"author model", func(t *testing.T) []entity.Message {
			a := historyAssistant(t)
			a.SetAuthor(valueobject.Author{ProviderID: "prov", ModelID: "model-b"})
			return []entity.Message{historyUser(t), a}
		}},
		{"noReply", func(t *testing.T) []entity.Message {
			a := historyAssistant(t)
			a.SetNoReply(true)
			return []entity.Message{historyUser(t), a}
		}},
		{"delivery failure", func(t *testing.T) []entity.Message {
			u := historyUser(t)
			u.RecordDeliveryFailure(valueobject.DeliveryFailure{Channel: "whatsapp", Chat: "s_1", Reason: "timeout"})
			return []entity.Message{u, historyAssistant(t)}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := importHistoryKeyOf(t, tc.make(t)...); got == base {
				t.Fatalf("%s alone must move the key", tc.name)
			}
		})
	}

	if importHistoryKeyOf(t, historyUser(t), historyAssistant(t)) ==
		importHistoryKeyOf(t, historyAssistant(t), historyUser(t)) {
		t.Fatal("message order must move the key")
	}
}

// userType marks user-role provenance; an assistant line's stored value is
// not something the export carries, so it cannot make the same reply two.
func TestImportHistoryKeyIgnoresAnAssistantLinesUserType(t *testing.T) {
	a := historyAssistant(t)
	b := historyAssistant(t)
	b.SetUserType(enum.LLMUserTypeOrigin)
	if importHistoryKeyOf(t, a) != importHistoryKeyOf(t, b) {
		t.Fatal("a stored userType on an assistant line must give one key")
	}
}
