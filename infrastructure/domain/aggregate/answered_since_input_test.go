package aggregate

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func inputLine(t *testing.T, userType enum.LLMUserType) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleUser, "input")
	if err != nil {
		t.Fatal(err)
	}
	m.SetUserType(userType)
	return m
}

func assistantLine(t *testing.T, content string, parts ...entity.MessagePart) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, content)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) > 0 {
		m.SetParts(parts)
	}
	return m
}

// AnsweredSinceInput reads the room's latest real input line — origin, relay
// and event all count; system and compaction are the server's own rows — and
// asks whether an assistant message with text follows it.
func TestAnsweredSinceInput(t *testing.T) {
	toolOnly := entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: "c1"}
	textPart := entity.MessagePart{Kind: entity.MessagePartText, Text: "partial"}
	cases := []struct {
		name string
		msgs []entity.Message
		want bool
	}{
		{"empty room", nil, false},
		{"assistant only", []entity.Message{assistantLine(t, "hi")}, false},
		{"input unanswered", []entity.Message{inputLine(t, enum.LLMUserTypeOrigin)}, false},
		{"text after origin", []entity.Message{
			inputLine(t, enum.LLMUserTypeOrigin), assistantLine(t, "answer"),
		}, true},
		{"tool-only step is not an answer", []entity.Message{
			inputLine(t, enum.LLMUserTypeOrigin), assistantLine(t, "", toolOnly),
		}, false},
		{"text part counts as text", []entity.Message{
			inputLine(t, enum.LLMUserTypeOrigin), assistantLine(t, "", textPart),
		}, true},
		{"blank content is not text", []entity.Message{
			inputLine(t, enum.LLMUserTypeOrigin), assistantLine(t, "   "),
		}, false},
		{"event line is an input", []entity.Message{
			inputLine(t, enum.LLMUserTypeEvent), assistantLine(t, "noted"),
		}, true},
		{"unanswered event line", []entity.Message{
			inputLine(t, enum.LLMUserTypeEvent),
		}, false},
		{"relay line is an input", []entity.Message{
			inputLine(t, enum.LLMUserTypeRelay), assistantLine(t, "on it"),
		}, true},
		{"system line is not an input", []entity.Message{
			inputLine(t, enum.LLMUserTypeSystem), assistantLine(t, "note answer"),
		}, false},
		{"compaction line is not an input", []entity.Message{
			inputLine(t, enum.LLMUserTypeCompaction), assistantLine(t, "sealed"),
		}, false},
		{"latest input decides", []entity.Message{
			inputLine(t, enum.LLMUserTypeOrigin), assistantLine(t, "first answer"),
			inputLine(t, enum.LLMUserTypeOrigin),
		}, false},
		{"answer before a synthetic tail still counts", []entity.Message{
			inputLine(t, enum.LLMUserTypeOrigin), assistantLine(t, "done"),
			inputLine(t, enum.LLMUserTypeCompaction),
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := mustConv(t)
			for _, m := range tc.msgs {
				c.Append(m)
			}
			if got := c.AnsweredSinceInput(); got != tc.want {
				t.Fatalf("AnsweredSinceInput = %v, want %v", got, tc.want)
			}
		})
	}
}
