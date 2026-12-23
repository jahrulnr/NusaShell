package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func chatOf(channel string, owner bool, chatID string, group bool) *valueobject.ChatSource {
	return &valueobject.ChatSource{
		Channel: channel,
		Owner:   owner,
		Actor:   &valueobject.ChannelActor{ChatID: chatID, Group: group},
	}
}

func submitRun(t *testing.T, box *SteeringInput, inputs ...valueobject.UserInput) {
	t.Helper()
	// Channel-sourced inputs must pass the turn's fold gate; admit them all.
	box.bindGate(func(valueobject.UserInput) bool { return true })
	for _, in := range inputs {
		if _, err := box.SubmitBefore(in, 0, nil); err != nil {
			t.Fatalf("submit %q: %v", in.Text, err)
		}
	}
}

func runTexts(run []steeringEntry) []string {
	out := make([]string, len(run))
	for i, e := range run {
		out[i] = e.input.Text
	}
	return out
}

// Two web steers — no chat on either — are one sender's run: the
// follow-up joins them into a single line.
func TestClaimRunWebInputsJoin(t *testing.T) {
	box := NewSteeringInput()
	submitRun(t, box,
		valueobject.UserInput{Text: "first", Origin: enum.TurnOriginWeb},
		valueobject.UserInput{Text: "second", Origin: enum.TurnOriginWeb},
	)
	run := box.claimRun()
	if got := runTexts(run); len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("run = %v", got)
	}
	if run2 := box.claimRun(); len(run2) != 0 {
		t.Fatalf("second claimRun took %v", runTexts(run2))
	}
}

// Two contacts are two senders: the mailbox splits the run between
// them, and a later message from the first contact starts a new run —
// never merges into the second contact's line.
func TestClaimRunSplitsSenders(t *testing.T) {
	box := NewSteeringInput()
	contactA := chatOf("telegram", false, "a1", false)
	contactB := chatOf("telegram", false, "b2", false)
	submitRun(t, box,
		valueobject.UserInput{Text: "a one", Chat: contactA},
		valueobject.UserInput{Text: "b one", Chat: contactB},
		valueobject.UserInput{Text: "a two", Chat: contactA},
	)
	want := [][]string{{"a one"}, {"b one"}, {"a two"}}
	for i, w := range want {
		run := box.claimRun()
		if got := runTexts(run); len(got) != len(w) || got[0] != w[0] {
			t.Fatalf("run %d = %v, want %v", i, got, w)
		}
	}
	if run := box.claimRun(); len(run) != 0 {
		t.Fatalf("leftover run %v", runTexts(run))
	}
}

// The same contact twice is one run — same channel, owner flag, sender,
// and actor identity.
func TestClaimRunSameContactTwiceJoins(t *testing.T) {
	box := NewSteeringInput()
	c := chatOf("whatsapp", true, "owner1", false)
	submitRun(t, box,
		valueobject.UserInput{Text: "hi", Chat: c, Origin: enum.TurnOriginChannel},
		valueobject.UserInput{Text: "there", Chat: c, Origin: enum.TurnOriginChannel},
	)
	run := box.claimRun()
	if got := runTexts(run); len(got) != 2 {
		t.Fatalf("same contact split into %v", got)
	}
}

// A web line and a channel line never share a run: one has no chat, the
// other does.
func TestClaimRunWebAndChannelSplit(t *testing.T) {
	box := NewSteeringInput()
	submitRun(t, box,
		valueobject.UserInput{Text: "web words", Origin: enum.TurnOriginWeb},
		valueobject.UserInput{Text: "channel words", Chat: chatOf("telegram", false, "c1", false)},
	)
	if run := box.claimRun(); len(run) != 1 || run[0].input.Text != "web words" {
		t.Fatalf("first run = %v", runTexts(run))
	}
	if run := box.claimRun(); len(run) != 1 || run[0].input.Text != "channel words" {
		t.Fatalf("second run = %v", runTexts(run))
	}
}

// A quote belongs to its own message: the same sender's quoted entry
// never joins the plain run ahead of it — it opens the next run, which
// the following plain entry then joins (the rule only splits on the
// later entry's quote).
func TestClaimRunQuoteBreaksRun(t *testing.T) {
	box := NewSteeringInput()
	c := chatOf("telegram", false, "q1", false)
	quoted := chatOf("telegram", false, "q1", false)
	quoted.Quote = "earlier words"
	submitRun(t, box,
		valueobject.UserInput{Text: "plain", Chat: c},
		valueobject.UserInput{Text: "quoted reply", Chat: quoted},
		valueobject.UserInput{Text: "after quote", Chat: c},
	)
	if run := box.claimRun(); len(run) != 1 || run[0].input.Text != "plain" {
		t.Fatalf("first run = %v", runTexts(run))
	}
	if run := box.claimRun(); len(run) != 2 || run[0].input.Text != "quoted reply" || run[1].input.Text != "after quote" {
		t.Fatalf("second run = %v", runTexts(run))
	}
	if run := box.claimRun(); len(run) != 0 {
		t.Fatalf("leftover run %v", runTexts(run))
	}
}

// Entries behind the claimed run stay pending for the next iteration —
// claimRun signals nothing itself.
func TestClaimRunLeavesRestPending(t *testing.T) {
	box := NewSteeringInput()
	submitRun(t, box,
		valueobject.UserInput{Text: "a", Chat: chatOf("telegram", false, "a", false)},
		valueobject.UserInput{Text: "b", Chat: chatOf("telegram", false, "b", false)},
	)
	first := box.claimRun()
	if len(first) != 1 {
		t.Fatalf("first run = %v", runTexts(first))
	}
	second := box.claimRun()
	if len(second) != 1 || second[0].input.Text != "b" {
		t.Fatalf("pending entry lost: %v", runTexts(second))
	}
}

// The joined line carries the first entry's chat source and the common
// origin; differing origins join as "" — unknown, never the owner's.
func TestJoinedInputChatAndOrigin(t *testing.T) {
	chat := chatOf("telegram", true, "owner1", false)
	entries := []steeringEntry{
		{input: valueobject.UserInput{Text: "one", Chat: chat, Origin: enum.TurnOriginChannel}},
		{input: valueobject.UserInput{Text: "two", Chat: chat, Origin: enum.TurnOriginChannel}},
	}
	m, err := joinedInput(entries)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Chat().Set() || m.Chat().Channel != "telegram" || !m.Chat().Owner {
		t.Fatalf("joined message lost its chat: %+v", m.Chat())
	}
	if m.Origin() != enum.TurnOriginChannel {
		t.Fatalf("origin = %q, want channel", m.Origin())
	}

	// Same sender, different origins: the join is unsigned.
	mixed := []steeringEntry{
		{input: valueobject.UserInput{Text: "one", Chat: chat, Origin: enum.TurnOriginChannel}},
		{input: valueobject.UserInput{Text: "two", Chat: chat, Origin: enum.TurnOriginWeb}},
	}
	m, err = joinedInput(mixed)
	if err != nil {
		t.Fatal(err)
	}
	if m.Origin() != "" {
		t.Fatalf("mixed-origin join kept %q, want unknown", m.Origin())
	}

	// Web-only join: no chat, common web origin.
	web := []steeringEntry{
		{input: valueobject.UserInput{Text: "a", Origin: enum.TurnOriginWeb}},
		{input: valueobject.UserInput{Text: "b", Origin: enum.TurnOriginWeb}},
	}
	m, err = joinedInput(web)
	if err != nil {
		t.Fatal(err)
	}
	if m.Chat().Set() || m.Origin() != enum.TurnOriginWeb {
		t.Fatalf("web join = chat %+v origin %q", m.Chat(), m.Origin())
	}
}
