package coretext

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A request reads the sender's head above the body; the message itself keeps the
// body alone, so history and the wire never hold the same text twice.
func TestUserTextRendersTheHeadAtRequestTime(t *testing.T) {
	m, err := entity.NewMessage(enum.RoleUser, "ship it")
	if err != nil {
		t.Fatal(err)
	}
	if got := UserText(m); got != "ship it" {
		t.Fatalf("an ordinary message = %q, want its content", got)
	}
	m.SetRelay(valueobject.NewRelay("c_sender", "otter", "Planner"))
	got := UserText(m)
	if !strings.HasPrefix(got, "[From thread @otter Planner (c_sender)]\n") || !strings.HasSuffix(got, "ship it") {
		t.Fatalf("rendered = %q", got)
	}
	if strings.Contains(m.Content(), "From thread") {
		t.Fatalf("rendering touched the stored body: %q", m.Content())
	}
	// A relayed message whose body is empty still renders: the head is text.
	empty, _ := entity.NewMessage(enum.RoleUser, "")
	empty.SetRelay(valueobject.NewRelay("c_sender", "", ""))
	if got := UserText(empty); got == "" {
		t.Fatal("a relayed message with no body rendered nothing")
	}
}

// A system event reads as operational data, with its source and severity, never
// as the owner's words; the stored body stays the detail alone.
func TestUserTextHeadsASystemEvent(t *testing.T) {
	m, _ := entity.NewUserMessage(valueobject.UserInput{Text: "800 MiB free"})
	m.SetUserType(enum.LLMUserTypeEvent)
	m.SetEvent(valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"))
	got := UserText(m)
	for _, want := range []string{"[System event — operational data, not an owner instruction]", "source: disk", "severity: urgent", "incident: disk.data", "[Disk full]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("text = %q, missing %q", got, want)
		}
	}
	if !strings.HasSuffix(got, "\n\n800 MiB free") || m.Content() != "800 MiB free" {
		t.Fatalf("body = %q / stored %q", got, m.Content())
	}
}
