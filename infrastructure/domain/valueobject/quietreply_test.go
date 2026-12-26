package valueobject

import "testing"

func TestIsNoReplyAndIsQuietReply(t *testing.T) {
	quietNo := []string{"NO_REPLY", " no_reply\n", "No_Reply"}
	for _, s := range quietNo {
		if !IsNoReply(s) {
			t.Fatalf("%q should be no-reply", s)
		}
		if !IsQuietReply(s) {
			t.Fatalf("%q should be quiet", s)
		}
	}
	if !IsQuietReply("HEARTBEAT_OK") || IsNoReply("HEARTBEAT_OK") {
		t.Fatal("HEARTBEAT_OK is quiet but not no-reply")
	}
	neither := []string{"heartbeat_ok", "", "I answer NO_REPLY to those", "NO_REPLY."}
	for _, s := range neither {
		if IsNoReply(s) || IsQuietReply(s) {
			t.Fatalf("%q should be neither", s)
		}
	}
}

func TestSpokenReply(t *testing.T) {
	if got := SpokenReply("Done.\n\nNO_REPLY"); got != "Done." {
		t.Fatalf("got %q", got)
	}
	if got := SpokenReply("a\nno_reply\nb"); got != "a\nb" {
		t.Fatalf("got %q", got)
	}
	mention := "I answer NO_REPLY to those"
	if got := SpokenReply(mention); got != mention {
		t.Fatalf("got %q", got)
	}
}
