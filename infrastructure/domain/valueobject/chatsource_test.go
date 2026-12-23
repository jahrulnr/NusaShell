package valueobject

import (
	"strings"
	"testing"
)

// The chat browser profile is one per channel, chat, and topic: stable on
// every turn, distinct when any of the three changes, and a valid profile
// name. A source without a verified chat names none.
func TestChatSourceBrowserProfile(t *testing.T) {
	source := ChatSource{
		Channel: "telegram",
		Actor:   &ChannelActor{ChatID: "42", Thread: "topic-1"},
	}
	name := source.BrowserProfile()
	if name == "" {
		t.Fatal("a verified chat named no browser profile")
	}
	if !strings.HasPrefix(name, "chat-") {
		t.Fatalf("profile %q lacks the chat- prefix", name)
	}
	if len(name) != 31 {
		t.Fatalf("profile %q is %d chars, want 31", name, len(name))
	}
	if !ValidBrowserProfileName(name) {
		t.Fatalf("profile %q fails ValidBrowserProfileName", name)
	}
	if again := source.BrowserProfile(); again != name {
		t.Fatalf("the same source named %q then %q", name, again)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*ChatSource)
	}{
		{"channel", func(c *ChatSource) { c.Channel = "whatsapp" }},
		{"chat id", func(c *ChatSource) { c.Actor.ChatID = "43" }},
		{"thread", func(c *ChatSource) { c.Actor.Thread = "topic-2" }},
	} {
		other := source
		actor := *source.Actor
		other.Actor = &actor
		tc.mutate(&other)
		if got := other.BrowserProfile(); got == name || got == "" {
			t.Errorf("changing the %s gave %q, want a different non-empty name", tc.name, got)
		}
	}

	for _, tc := range []struct {
		name   string
		source ChatSource
	}{
		{"no channel", ChatSource{Actor: &ChannelActor{ChatID: "42"}}},
		{"no actor", ChatSource{Channel: "telegram"}},
		{"no chat id", ChatSource{Channel: "telegram", Actor: &ChannelActor{Thread: "t"}}},
	} {
		if got := tc.source.BrowserProfile(); got != "" {
			t.Errorf("%s: BrowserProfile = %q, want \"\"", tc.name, got)
		}
	}
}
