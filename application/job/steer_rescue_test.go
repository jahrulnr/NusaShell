package job

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// recallErrQueue answers the rescue's withdrawal with one scripted
// failure — the seam between "this turn withdrew its own acceptance"
// and "the owner already withdrew it".
type recallErrQueue struct {
	drepo.InputQueue
	err error
}

func (q recallErrQueue) Recall(_ context.Context, _ string, _ time.Time) error {
	return q.err
}

// The rescue withdraws the steer acceptance it hands onward. When that
// withdrawal refuses because the acceptance is already gone — recalled
// by the owner or consumed elsewhere — the words are dropped, never
// re-accepted as the next turn, and the receipt says recalled. A storage
// failure withdraws nothing, so the rescue still hands the words on; a
// successful withdrawal is this turn's own, and the rescue contract is
// unchanged.
func TestRescueDropsAWithdrawnSteer(t *testing.T) {
	run := func(t *testing.T, recallErr error) ([]valueobject.UserInput, *SteeringReceipt) {
		t.Helper()
		var calls []valueobject.UserInput
		d := Deps{Credentials: testCredentials{},
			Inputs: recallErrQueue{err: recallErr},
			NextTurn: func(_ string, in valueobject.UserInput, _ valueobject.TurnOrigin) error {
				calls = append(calls, in)
				return nil
			},
		}
		box := NewSteeringInput()
		receipt := box.Submit(valueobject.UserInput{Text: "rescue me", InputID: "in-rescue"})
		d.rescueSteers("room", box, valueobject.TurnOrigin{}, false)
		return calls, receipt
	}

	calls, receipt := run(t, fmt.Errorf("%w: waiting -> recalled", entity.ErrInputTransition))
	if len(calls) != 0 {
		t.Fatalf("NextTurn called %d times for a withdrawn acceptance, want never — cancelled words must not run as the next turn", len(calls))
	}
	if receipt.State() != SteeringRecalled {
		t.Fatalf("receipt = %v, want recalled", receipt.State())
	}

	calls, receipt = run(t, errors.New("boom"))
	if len(calls) != 1 || calls[0].InputID != "in-rescue" {
		t.Fatalf("NextTurn calls = %+v, want one carrying in-rescue — a storage failure still rescues", calls)
	}
	if receipt.State() != SteeringPending {
		t.Fatalf("receipt = %v, want pending — a storage failure withdraws nothing", receipt.State())
	}

	calls, _ = run(t, nil)
	if len(calls) != 1 || calls[0].InputID != "in-rescue" {
		t.Fatalf("NextTurn calls = %+v, want one carrying in-rescue — the rescue contract after this turn's own withdrawal", calls)
	}
}
