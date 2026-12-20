package browser

import (
	"strings"
	"testing"
)

// KeyEvents is the DOM-name → key_event translation both keyboard paths
// share: the same kb.Encode run Session.Key dispatches, field for field.
func TestKeyEvents(t *testing.T) {
	// A printable character encodes down/char/up carrying its text.
	events, err := KeyEvents("a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) < 2 {
		t.Fatalf("'a' events = %+v", events)
	}
	var sawChar bool
	for _, ev := range events {
		if ev.Type == "char" && ev.Text == "a" {
			sawChar = true
		}
	}
	if !sawChar {
		t.Fatalf("'a' events lack the char event: %+v", events)
	}

	// A named key resolves through the DOM table like Session.Key.
	enter, err := KeyEvents("Enter", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(enter) == 0 || enter[len(enter)-1].Type != "keyUp" {
		t.Fatalf("Enter events = %+v", enter)
	}

	// The modifier mask applies to every event, as Session.Key ORs it in.
	mod, err := KeyEvents("a", 8)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range mod {
		if ev.Modifiers != 8 {
			t.Fatalf("modifier event = %+v", ev)
		}
	}

	// An unknown name is Session.Key's own error.
	if _, err := KeyEvents("NoSuchKey", 0); err == nil || !strings.Contains(err.Error(), `unknown key "NoSuchKey"`) {
		t.Fatalf("unknown key = %v", err)
	}
}
