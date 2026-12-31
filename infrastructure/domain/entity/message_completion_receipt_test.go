package entity

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The receipts are storage metadata: the setter and the getter each hand
// out their own slice, so neither the caller's list nor a reader's copy
// can mutate what the message holds.
func TestMessageCompletionReceiptsClone(t *testing.T) {
	m, err := NewMessage(enum.RoleUser, "reminder")
	if err != nil {
		t.Fatal(err)
	}
	in := []valueobject.CompletionReceipt{
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1"},
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t2"},
	}
	m.SetCompletionReceipts(in)
	in[0].Occurrence = "mutated-after-set"

	got := m.CompletionReceipts()
	if len(got) != 2 || got[0].Occurrence != "turn:t1" || got[1].Occurrence != "turn:t2" {
		t.Fatalf("receipts = %+v, want the two stored occurrences", got)
	}
	got[0].Occurrence = "mutated-after-get"
	if again := m.CompletionReceipts(); again[0].Occurrence != "turn:t1" {
		t.Fatalf("getter shared the message's slice: %+v", again)
	}

	plain, err := NewMessage(enum.RoleUser, "no receipts")
	if err != nil {
		t.Fatal(err)
	}
	if r := plain.CompletionReceipts(); len(r) != 0 {
		t.Fatalf("a message without receipts answered %+v", r)
	}
}
