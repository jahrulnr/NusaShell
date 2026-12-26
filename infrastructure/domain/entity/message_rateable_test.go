package entity

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Only an assistant reply with text can carry the owner's rating: a user
// line, another role, or an assistant line whose content is blank — a
// tool-only reply included — is not rateable.
func TestMessageRateable(t *testing.T) {
	assistant, err := NewMessage(enum.RoleAssistant, "the answer")
	if err != nil {
		t.Fatal(err)
	}
	if !assistant.Rateable() {
		t.Fatal("assistant reply with text must be rateable")
	}

	user, err := NewMessage(enum.RoleUser, "the question")
	if err != nil {
		t.Fatal(err)
	}
	if user.Rateable() {
		t.Fatal("a user line must not be rateable")
	}

	blank, err := NewMessage(enum.RoleAssistant, "   ")
	if err != nil {
		t.Fatal(err)
	}
	if blank.Rateable() {
		t.Fatal("an assistant line with blank text must not be rateable")
	}

	toolOnly, err := NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	call, err := NewToolCall("call-1", "read_file", "{}", enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := toolOnly.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	if toolOnly.Rateable() {
		t.Fatal("a tool-only assistant line must not be rateable")
	}

	withheld, err := NewMessage(enum.RoleAssistant, "NO_REPLY")
	if err != nil {
		t.Fatal(err)
	}
	withheld.SetNoReply(true)
	if withheld.Rateable() {
		t.Fatal("a withheld reply must not be rateable")
	}
}
