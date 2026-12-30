package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestDispatchHeads(t *testing.T) {
	full := NewAutomationDispatch("au_1", "WEC CVE watch")
	if got := full.Head(); got != "[From automation \"WEC CVE watch\" (au_1)]\n[The automation sent this prompt by itself; the owner did not type it now.]\n\n" {
		t.Fatalf("automation full = %q", got)
	}
	if got := NewAutomationDispatch("", "").Head(); got != "[From an automation]\n[The automation sent this prompt by itself; the owner did not type it now.]\n\n" {
		t.Fatalf("automation neither = %q", got)
	}
	if got := NewAutomationDispatch("au_1", "").Head(); got != "[From automation (au_1)]\n[The automation sent this prompt by itself; the owner did not type it now.]\n\n" {
		t.Fatalf("automation no name = %q", got)
	}
	byThread := NewBoardDispatch("tk_1", "#448", "Title", "p1", ThreadActor("c_h", "hornet", "Hornet"))
	want := "[From the project board: ticket #448 \"Title\" (tk_1), assigned by @hornet (c_h)]\n[The board opened this thread for the ticket; the owner did not type this message.]\n\n"
	if got := byThread.Head(); got != want {
		t.Fatalf("board thread = %q", got)
	}
	byOwner := NewBoardDispatch("tk_1", "#448", "Title", "p1", OwnerActor())
	want = "[From the project board: ticket #448 \"Title\" (tk_1), assigned by the owner]\n[The board opened this thread for the ticket; the owner did not type this message.]\n\n"
	if got := byOwner.Head(); got != want {
		t.Fatalf("board owner = %q", got)
	}
	unknown := NewBoardDispatch("", "", "", "", BoardActor{})
	if got := unknown.Head(); got != "[From the project board]\n[The board opened this thread for the ticket; the owner did not type this message.]\n\n" {
		t.Fatalf("board unknown = %q", got)
	}
}

func TestHandoffHeadLeadLine(t *testing.T) {
	plain := Handoff{Kind: enum.HandoffFirst}
	if got := plain.Head(); got != "This is your first handoff from the lead. Work it to completion, then end your final message with a concise report of what you did, the evidence (diffs, test output, paths), and anything you need from the lead.\n\n<lead_handoff>\n" {
		t.Fatalf("plain first = %q", got)
	}
	lead := NewHandoff(enum.HandoffNext, "c_d", "dragonfly", "Title")
	if got := lead.Head(); got != "[From lead thread @dragonfly Title (c_d)]\nThis is your next handoff from the lead. You continue from your previous context.\n\n<lead_handoff>\n" {
		t.Fatalf("lead next = %q", got)
	}
	upd := NewHandoff(enum.HandoffUpdate, "c_d", "dragonfly", "Title")
	if got := upd.Head(); got[:len("[From lead thread @dragonfly Title (c_d)]\n")] != "[From lead thread @dragonfly Title (c_d)]\n" {
		t.Fatalf("lead update = %q", got)
	}
}

func TestUserInputUserType(t *testing.T) {
	relay := NewRelay("c_1", "a", "t")
	ev := NewSystemEvent("k", "disk", enum.EventRoutine, "Disk")
	handoff := NewHandoff(enum.HandoffFirst, "", "", "")
	dispatch := NewAutomationDispatch("au_1", "watch")
	cases := []struct {
		in   UserInput
		want string
	}{
		{UserInput{Text: "hi"}, ""},
		{UserInput{Relay: &relay}, "relay"},
		{UserInput{Handoff: &handoff}, "relay"},
		{UserInput{Event: &ev}, "event"},
		{UserInput{Dispatch: &dispatch}, "dispatch"},
		{UserInput{SystemPayload: true}, "system"},
	}
	for _, c := range cases {
		if got := c.in.UserType().String(); got != c.want {
			t.Fatalf("UserType(%+v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A review handoff renders its own frame: the checkpoint names what the
// critic reviews, a next review reminds that earlier ones stay in the
// thread, and the lead line still leads when the handoff carries one.
func TestHandoffReviewHeads(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind       enum.HandoffKind
		checkpoint enum.Checkpoint
		wantHead   string
		wantTail   string
	}{
		{"first plan", enum.HandoffFirst, enum.CheckpointPlan,
			"The lead asks for your review of the plan, before the work starts. Your final message is the review: use the reply format of your instructions.\n\n<lead_review checkpoint=\"plan\">\n",
			"\n</lead_review>"},
		{"first result", enum.HandoffFirst, enum.CheckpointResult,
			"The lead asks for your review of the finished change. Your final message is the review: use the reply format of your instructions.\n\n<lead_review checkpoint=\"result\">\n",
			"\n</lead_review>"},
		{"next plan", enum.HandoffNext, enum.CheckpointPlan,
			"The lead asks for your review of the plan, before the work starts. Your earlier reviews are still in this thread. Your final message is the review: use the reply format of your instructions.\n\n<lead_review checkpoint=\"plan\">\n",
			"\n</lead_review>"},
		{"next result", enum.HandoffNext, enum.CheckpointResult,
			"The lead asks for your review of the finished change. Your earlier reviews are still in this thread. Your final message is the review: use the reply format of your instructions.\n\n<lead_review checkpoint=\"result\">\n",
			"\n</lead_review>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandoff(tc.kind, "", "", "").ForReview(tc.checkpoint)
			if got := h.Head(); got != tc.wantHead {
				t.Fatalf("Head() = %q, want %q", got, tc.wantHead)
			}
			if got := h.Tail(); got != tc.wantTail {
				t.Fatalf("Tail() = %q, want %q", got, tc.wantTail)
			}
		})
	}
	// The lead line still leads a review head, and an update handoff keeps
	// its own frame even when a checkpoint rides it.
	lead := NewHandoff(enum.HandoffNext, "c_d", "dragonfly", "Title").ForReview(enum.CheckpointPlan)
	want := "[From lead thread @dragonfly Title (c_d)]\nThe lead asks for your review of the plan, before the work starts. Your earlier reviews are still in this thread. Your final message is the review: use the reply format of your instructions.\n\n<lead_review checkpoint=\"plan\">\n"
	if got := lead.Head(); got != want {
		t.Fatalf("lead review Head() = %q, want %q", got, want)
	}
	upd := NewHandoff(enum.HandoffUpdate, "", "", "").ForReview(enum.CheckpointResult)
	if got := upd.Head(); got != "The lead asks for your review of the finished change. Your final message is the review: use the reply format of your instructions.\n\n<lead_review checkpoint=\"result\">\n" {
		t.Fatalf("update review Head() = %q", got)
	}
}
