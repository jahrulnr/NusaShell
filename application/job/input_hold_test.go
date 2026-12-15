package job

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoinputqueue "github.com/jahrulnr/nusashell/infrastructure/repository/inputqueue"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// holdDeps wires the two stores settleOutcome's hold decision reads:
// the room repository for the generation and the durable queue itself.
func holdDeps(t *testing.T) Deps {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return Deps{Credentials: testCredentials{}, Convs: repoconversation.NewConversationRepository(dir), Inputs: repoinputqueue.New(db)}
}

// seedHoldRoom saves a provider-bound room and returns its id — the
// generation RoomGeneration resolves for the hold.
func seedHoldRoom(t *testing.T, convs drepo.Conversation, convID string) {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := convs.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
}

// waitingInput commits one durable acceptance against the room's live
// generation — the record a failed or stopped turn must hold.
func waitingInput(t *testing.T, d Deps, convID, text string) string {
	t.Helper()
	ctx := context.Background()
	gen, err := d.Convs.RoomGeneration(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.NewID("in", "")
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(InputDoc{Kind: "send"})
	rec, err := entity.NewAcceptedInput(id.String(), convID, gen, "app", "", text, string(payload), nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Inputs.Accept(ctx, rec); err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func inputState(t *testing.T, d Deps, inputID string) (enum.InputStatus, enum.InputHoldReason) {
	t.Helper()
	rec, err := d.Inputs.Get(context.Background(), inputID)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Status(), rec.HoldReason()
}

// ADR-0006 §5 as amended: a turn that ends failed, or that the owner
// stopped, holds the room's waiting inputs with reason failed — every
// other ending leaves them waiting for the drain.
func TestSettleOutcomeHoldsOnlyFailedAndUserOutcomes(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		outcome func(*aggregate.Conversation)
		held    bool
	}{
		{"failed", func(c *aggregate.Conversation) {
			c.Fail(valueobject.TurnFailure{Status: 500, Message: "boom", At: time.Now()})
		}, true},
		{"owner stop", func(c *aggregate.Conversation) {
			c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseUser, At: time.Now()})
		}, true},
		{"restart", func(c *aggregate.Conversation) {
			c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: time.Now()})
		}, false},
		{"transient", func(c *aggregate.Conversation) {
			c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseTransient, At: time.Now()})
		}, false},
		{"caller gone", func(c *aggregate.Conversation) {
			c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseCallerGone, At: time.Now()})
		}, false},
		{"clean finish", func(c *aggregate.Conversation) {}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := holdDeps(t)
			seedHoldRoom(t, d.Convs, "c_hold")
			inputID := waitingInput(t, d, "c_hold", "queued words")
			conv, err := d.Convs.Load(ctx, "c_hold")
			if err != nil {
				t.Fatal(err)
			}
			tc.outcome(conv)
			// err=nil: the outcome is already on the aggregate — this is
			// the turn that recorded its own, settleOutcome only judges.
			d.settleOutcome(ctx, "c_hold", conv, nil)
			status, reason := inputState(t, d, inputID)
			if tc.held {
				if status != enum.InputStatusHeld || reason != enum.InputHoldReasonFailed {
					t.Fatalf("record = %s/%s, want held/failed", status, reason)
				}
				return
			}
			if status != enum.InputStatusWaiting {
				t.Fatalf("record = %s, want still waiting", status)
			}
		})
	}
}
