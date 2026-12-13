package entity

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A step boundary can bundle several changed records into one harness
// message — each block keeps its own <system-reminder> envelope, and the
// message still qualifies as a reminder because the content opens with
// the tag.
func TestReminderMultiBlockHarnessMessage(t *testing.T) {
	text := ReminderText("Context record \"skills\":\n\nAdded:\n- beta [builtin]") + "\n\n" +
		ReminderText("Context record \"memory\":\n\nmem-2")
	if strings.Count(text, ReminderTag) != 2 {
		t.Fatalf("fixture does not carry two envelopes: %q", text)
	}
	m, err := NewUserMessage(valueobject.UserInput{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	m.SetUserType(enum.LLMUserTypeHarness)
	if !m.Reminder() {
		t.Fatal("a two-block harness reminder did not qualify")
	}
}
