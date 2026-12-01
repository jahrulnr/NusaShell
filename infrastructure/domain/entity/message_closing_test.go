package entity

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestMessageClosing(t *testing.T) {
	text := func(s string) MessagePart { return MessagePart{Kind: MessagePartText, Text: s} }
	reasoning := func(s string) MessagePart { return MessagePart{Kind: MessagePartReasoning, Text: s} }
	tool := MessagePart{Kind: MessagePartToolCall, ToolCallID: "c1"}
	cases := []struct {
		name    string
		content string
		parts   []MessagePart
		want    string
	}{
		{name: "no parts closes with the content", content: "the whole reply", want: "the whole reply"},
		{name: "text after the last tool call", parts: []MessagePart{text("Starting."), tool, text("FINAL")}, want: "FINAL"},
		{name: "several text parts after the last tool call are joined", parts: []MessagePart{text("progress"), tool, text("B"), text("C")}, want: "B\n\nC"},
		{name: "a turn that ends on a tool call answers what it last said", parts: []MessagePart{text("A"), tool}, want: "A"},
		{name: "reasoning after the last tool call is ignored", parts: []MessagePart{text("A"), tool, reasoning("thinking")}, want: "A"},
		{name: "reasoning between closing text parts does not end the text", parts: []MessagePart{tool, text("B"), reasoning("r"), text("C")}, want: "B\n\nC"},
		{name: "a steer is a boundary", parts: []MessagePart{text("A"), {Kind: MessagePartSteer, Text: "owner"}, text("B")}, want: "B"},
		{name: "a plan is a boundary", parts: []MessagePart{text("A"), {Kind: MessagePartPlan, Text: "[]"}, text("B")}, want: "B"},
		{name: "an approval is a boundary", parts: []MessagePart{text("A"), {Kind: MessagePartApproval, Text: "{}"}, text("B")}, want: "B"},
		{name: "an elicitation is a boundary", parts: []MessagePart{text("A"), {Kind: MessagePartElicitation, Text: "{}"}, text("B")}, want: "B"},
		{name: "a media file is a boundary", parts: []MessagePart{text("A"), {Kind: MessagePartMedia, Text: "{}"}, text("B")}, want: "B"},
		{name: "only reasoning closes with nothing", parts: []MessagePart{reasoning("thinking")}, want: ""},
		{name: "blank text is not closing text", parts: []MessagePart{text("A"), tool, text("  ")}, want: "A"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := NewMessage(enum.RoleAssistant, tc.content)
			if err != nil {
				t.Fatal(err)
			}
			m.SetParts(tc.parts)
			if got := m.Closing(); got != tc.want {
				t.Fatalf("Closing() = %q, want %q", got, tc.want)
			}
		})
	}
}
