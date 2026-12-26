package valueobject

import "testing"

func TestChannelTurnFactSilent(t *testing.T) {
	silent := ChannelTurnFact{ReplyID: "m1", ReplyText: ""}
	if !silent.Silent() {
		t.Fatal("empty reply text with id should be silent")
	}
	withText := ChannelTurnFact{ReplyID: "m1", ReplyText: "hi"}
	if withText.Silent() {
		t.Fatal("text should not be silent")
	}
	declined := ChannelTurnFact{ReplyID: "m1", Declined: true}
	if declined.Silent() {
		t.Fatal("declined should not be silent")
	}
}
