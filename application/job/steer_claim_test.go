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
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// claimErrQueue answers every durable claim with one scripted failure —
// the fold's claim seam, isolated from any store.
type claimErrQueue struct {
	drepo.InputQueue
	err error
}

func (q claimErrQueue) Claim(_ context.Context, _, _ string, _ time.Time) (entity.AcceptedInput, error) {
	return entity.AcceptedInput{}, q.err
}

// A steer whose durable record was withdrawn between the mailbox claim
// and the fold's claim is never delivered, and its receipt says recalled
// instead of staying claimed with nothing in history. A storage failure
// is not a withdrawal: the record still waits, so the receipt stays
// claimed and the two answers stay distinguishable.
func TestSteerWhoseRecordWasWithdrawnReportsRecalled(t *testing.T) {
	run := func(t *testing.T, claimErr error) (*SteeringReceipt, []entity.Message) {
		t.Helper()
		conv, d := seedSteerRoom(t, repoconversation.NewConversationRepository(t.TempDir()))
		d.SummaryTool = mustSummaryTool(t)
		d.Inputs = claimErrQueue{err: claimErr}
		steers := NewSteeringInput()
		receipt := steers.Submit(valueobject.UserInput{Text: "withdrawn words", InputID: "in-withdrawn"})
		if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, doneSvc{}, nil, steers, valueobject.TurnOrigin{}); err != nil {
			t.Fatal(err)
		}
		return receipt, conv.Messages()
	}
	steeredLines := func(msgs []entity.Message) int {
		n := 0
		for _, m := range msgs {
			if m.Content() == "withdrawn words" {
				n++
			}
		}
		return n
	}

	receipt, msgs := run(t, fmt.Errorf("%w: waiting -> claimed", entity.ErrInputTransition))
	if receipt.State() != SteeringRecalled {
		t.Fatalf("receipt = %v, want recalled — the record left the turn's hands for good", receipt.State())
	}
	if n := steeredLines(msgs); n != 0 {
		t.Fatalf("withdrawn words entered history %d times, want never delivered", n)
	}

	receipt, msgs = run(t, errors.New("boom"))
	if receipt.State() != SteeringClaimed {
		t.Fatalf("receipt = %v, want claimed — a storage failure withdraws nothing", receipt.State())
	}
	if n := steeredLines(msgs); n != 0 {
		t.Fatalf("undelivered words entered history %d times on a storage failure", n)
	}
}
