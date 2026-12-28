package entity

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func handoffUser(t *testing.T, in valueobject.UserInput) Message {
	t.Helper()
	m, err := NewUserMessage(in)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func handoffAssistant(t *testing.T, text string, parts ...MessagePart) Message {
	t.Helper()
	m, err := NewMessage(enum.RoleAssistant, text)
	if err != nil {
		t.Fatal(err)
	}
	if parts != nil {
		m.SetParts(parts)
	}
	return m
}

// HandoffStart names the index after the last input someone wrote: owner
// lines, relays, dispatches, and handoff briefs all count; the server
// payloads a room accumulates — reminders, nudges, checkpoints, events,
// harness lines — never move it.
func TestHandoffStart(t *testing.T) {
	brief := valueobject.UserInput{Text: "the brief", Handoff: &valueobject.Handoff{Kind: enum.HandoffFirst}}
	note := handoffUser(t, valueobject.UserInput{Text: "a reminder", SystemPayload: true})
	harness := handoffUser(t, valueobject.UserInput{Text: "continue"})
	harness.SetUserType(enum.LLMUserTypeHarness)
	checkpoint := handoffUser(t, valueobject.UserInput{Text: "fold"})
	checkpoint.SetUserType(enum.LLMUserTypeCompaction)
	event := handoffUser(t, valueobject.UserInput{Text: "disk full"})
	event.SetUserType(enum.LLMUserTypeEvent)
	steer := handoffUser(t, valueobject.UserInput{Text: "also check the logs"})
	steer.SetSteer(true)

	for _, tc := range []struct {
		name string
		msgs []Message
		want int
	}{
		{"no messages", nil, 0},
		{"no input at all", []Message{
			handoffAssistant(t, "an answer"),
			note,
		}, 0},
		{"owner input then work", []Message{
			handoffUser(t, valueobject.UserInput{Text: "hi"}),
			handoffAssistant(t, "hello"),
		}, 1},
		{"server payloads after the brief do not move it", []Message{
			handoffUser(t, brief),
			note,
			harness,
			checkpoint,
			event,
			handoffAssistant(t, "the report"),
		}, 1},
		{"two inputs, the second unanswered", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "first report"),
			handoffUser(t, valueobject.UserInput{Text: "next brief", Handoff: &valueobject.Handoff{Kind: enum.HandoffNext}}),
			handoffAssistant(t, "second report"),
		}, 3},
		{"a steer is input someone wrote", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "partial"),
			steer,
		}, 3},
		{"input at the tail", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "report"),
			handoffUser(t, valueobject.UserInput{Text: "another"}),
		}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := HandoffStart(tc.msgs); got != tc.want {
				t.Fatalf("HandoffStart = %d, want %d", got, tc.want)
			}
		})
	}
}

// HandoffReport names the last assistant line since the latest input that
// closes with text — the report a completed turn wrote and the last words a
// broken-off one managed. A turn that left no text reports nothing.
func TestHandoffReport(t *testing.T) {
	brief := valueobject.UserInput{Text: "the brief", Handoff: &valueobject.Handoff{Kind: enum.HandoffFirst}}
	tool := MessagePart{Kind: MessagePartToolCall, ToolCallID: "c1"}
	text := func(s string) MessagePart { return MessagePart{Kind: MessagePartText, Text: s} }

	for _, tc := range []struct {
		name    string
		msgs    []Message
		wantIdx int
		wantOK  bool
	}{
		{"no input: the last closing reply reports", []Message{
			handoffAssistant(t, "first"),
			handoffAssistant(t, "second"),
		}, 1, true},
		{"a server payload after the brief changes nothing", []Message{
			handoffUser(t, brief),
			handoffUser(t, valueobject.UserInput{Text: "reminder", SystemPayload: true}),
			handoffAssistant(t, "the report"),
		}, 2, true},
		{"two briefs with only the first answered", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "first report"),
			handoffUser(t, valueobject.UserInput{Text: "next", Handoff: &valueobject.Handoff{Kind: enum.HandoffNext}}),
		}, 0, false},
		{"a reply with only tool calls still closes on its earlier text", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "", text("worked so far"), tool),
		}, 1, true},
		{"a reply with tool calls and no text at all reports nothing", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "", tool),
		}, 0, false},
		{"a broken-off reply reports its partial text", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "partial ans"),
		}, 1, true},
		{"a textless assistant does not shadow an earlier report", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "the report"),
			handoffAssistant(t, "", tool),
		}, 1, true},
		{"the newest closing reply wins", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "draft"),
			handoffAssistant(t, "final"),
		}, 2, true},
		{"a steer after the reply leaves the work unanswered", []Message{
			handoffUser(t, brief),
			handoffAssistant(t, "the report"),
			func() Message {
				m := handoffUser(t, valueobject.UserInput{Text: "one more thing"})
				m.SetSteer(true)
				return m
			}(),
		}, 0, false},
		{"a steer before the reply still reports it", []Message{
			handoffUser(t, brief),
			func() Message {
				m := handoffUser(t, valueobject.UserInput{Text: "one more thing"})
				m.SetSteer(true)
				return m
			}(),
			handoffAssistant(t, "the report"),
		}, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idx, ok := HandoffReport(tc.msgs)
			if ok != tc.wantOK || (ok && idx != tc.wantIdx) {
				t.Fatalf("HandoffReport = (%d, %v), want (%d, %v)", idx, ok, tc.wantIdx, tc.wantOK)
			}
		})
	}
}
