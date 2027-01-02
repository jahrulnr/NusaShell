package job

import (
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// emptyQueue is an InputQueue with no implementation — any call the
// rescue makes panics, proving it touches nothing.
type emptyQueue struct {
	drepo.InputQueue
}

// #554: a steer whose acceptance already sits in the durable queue keeps
// that record — the rescue writes nothing for it: no recall, no next
// turn, the receipt untouched. The queue's own drain delivers it under
// its original id.
func TestRescueLeavesDurableSteerForTheQueue(t *testing.T) {
	var calls []valueobject.UserInput
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Inputs: emptyQueue{},
		NextTurn: func(_ string, in valueobject.UserInput, _ valueobject.TurnOrigin) error {
			calls = append(calls, in)
			return nil
		},
	}
	box := NewSteeringInput()
	receipt := box.Submit(valueobject.UserInput{Text: "rescue me", InputID: "in-rescue"})
	d.rescueSteers("room", box, valueobject.TurnOrigin{}, false)
	if len(calls) != 0 {
		t.Fatalf("NextTurn calls = %+v, want none — the durable record is the handoff", calls)
	}
	if receipt.State() != SteeringPending {
		t.Fatalf("receipt = %v, want pending — the queue still owes the words", receipt.State())
	}
}

// The same rescue for an input with no durable record — no queue wired,
// or the submission never carried an acceptance — still hands the words
// to the next turn, unchanged.
func TestRescueHandsNondurableSteerToNextTurn(t *testing.T) {
	run := func(t *testing.T, d Deps, in valueobject.UserInput) []valueobject.UserInput {
		t.Helper()
		var calls []valueobject.UserInput
		d.NextTurn = func(_ string, in valueobject.UserInput, _ valueobject.TurnOrigin) error {
			calls = append(calls, in)
			return nil
		}
		box := NewSteeringInput()
		box.Submit(in)
		d.rescueSteers("room", box, valueobject.TurnOrigin{}, false)
		return calls
	}

	// An acceptance id but no queue: nothing durable to keep.
	calls := run(t, Deps{Credentials: testCredentials{}}, valueobject.UserInput{Text: "rescue me", InputID: "in-rescue"})
	if len(calls) != 1 || calls[0].InputID != "in-rescue" {
		t.Fatalf("NextTurn calls = %+v, want one carrying in-rescue", calls)
	}
	// No acceptance id at all: the mailbox entry is the only copy.
	calls = run(t, Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Inputs: emptyQueue{}}, valueobject.UserInput{Text: "rescue me"})
	if len(calls) != 1 || calls[0].InputID != "" {
		t.Fatalf("NextTurn calls = %+v, want one carrying the unaccepted input", calls)
	}
}
