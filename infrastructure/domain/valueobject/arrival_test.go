package valueobject

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestNewInputArrivalSourcePrecedence(t *testing.T) {
	event := &SystemEvent{Source: "disk"}
	handoff := &Handoff{Kind: enum.HandoffNext}
	relay := &Relay{ID: "c_sender"}
	chat := &ChatSource{Channel: "whatsapp"}
	tests := []struct {
		name string
		in   UserInput
		want string
	}{
		{"event beats every other provenance", UserInput{Event: event, Handoff: handoff, Relay: relay, Chat: chat}, "event"},
		{"handoff beats relay and chat", UserInput{Handoff: handoff, Relay: relay, Chat: chat}, "lead"},
		{"relay beats chat", UserInput{Relay: relay, Chat: chat}, "thread"},
		{"chat beats a plain send", UserInput{Chat: chat}, "chat"},
		{"plain input is the owner's", UserInput{}, "owner"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NewInputArrival(tt.in, "queued").Source; got != tt.want {
				t.Fatalf("source = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNewInputArrivalPreviewCollapsesAndCuts(t *testing.T) {
	in := UserInput{Text: " first line\n\tsecond   line  ", InputID: "in_1"}
	got := NewInputArrival(in, "steer")
	if got.Preview != "first line second line" {
		t.Fatalf("collapsed preview = %q", got.Preview)
	}
	if got.InputID != "in_1" || got.Via != "steer" || got.Seq != 0 {
		t.Fatalf("arrival metadata = %+v", got)
	}

	long := NewInputArrival(UserInput{Text: strings.Repeat("x", inputPreviewRunes+20)}, "queued")
	if utf8Len := len([]rune(long.Preview)); utf8Len != inputPreviewRunes {
		t.Fatalf("cut preview length = %d, want %d", utf8Len, inputPreviewRunes)
	}
	if !strings.HasSuffix(long.Preview, "…") {
		t.Fatalf("cut preview has no ellipsis: %q", long.Preview)
	}
}

func TestNewInputArrivalPreviewNamesAttachmentsOnlyWhenTextIsEmpty(t *testing.T) {
	one, _ := NewAttachment("file:///tmp/one.txt", "text/plain")
	two, _ := NewAttachment("file:///tmp/two.txt", "text/plain")
	if got := NewInputArrival(UserInput{Attachments: []Attachment{one}}, "queued").Preview; got != "(1 attachment)" {
		t.Fatalf("one attachment preview = %q", got)
	}
	if got := NewInputArrival(UserInput{Attachments: []Attachment{one, two}}, "queued").Preview; got != "(2 attachments)" {
		t.Fatalf("two attachments preview = %q", got)
	}
	if got := NewInputArrival(UserInput{Text: "use these", Attachments: []Attachment{one, two}}, "queued").Preview; got != "use these" {
		t.Fatalf("text plus attachments preview = %q", got)
	}
	if got := NewInputArrival(UserInput{}, "queued").Preview; got != "" {
		t.Fatalf("empty input preview = %q", got)
	}
}
