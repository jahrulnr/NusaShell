package job

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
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
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Convs: repoconversation.NewConversationRepository(dir), Inputs: repoinputqueue.New(db)}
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

// sendHoldDeps is hydrationDeps plus the durable acceptance queue — the
// surface a Send carrying InputID needs for the pre-claim hold rule.
func sendHoldDeps(t *testing.T, svc dservice.TextModelService) Deps {
	t.Helper()
	d := hydrationDeps(t, svc)
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	d.Inputs = repoinputqueue.New(db)
	return d
}

// claimSpy counts Claim calls on the real queue — a pre-claim failure
// must never reach it.
type claimSpy struct {
	drepo.InputQueue
	claims int
}

func (s *claimSpy) Claim(ctx context.Context, inputID, claimID string, now time.Time) (entity.AcceptedInput, error) {
	s.claims++
	return s.InputQueue.Claim(ctx, inputID, claimID, now)
}

// queueSend is the job a waiting acceptance runs when the drain offers
// it: the record's inputId on the job, the payload's route picks on it.
func queueSend(d Deps, convID, providerID, modelID, inputID string) *Send {
	j := &Send{Deps: d, Ctx: context.Background(), Receipt: NewPersistenceReceipt(),
		ProviderID: providerID, ModelID: modelID, Message: "queued words", InputID: inputID}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	return j
}

// seedBoundRoom saves a room bound to gw1/m1 with one user line — the
// binding a pre-dispatch failure must leave untouched.
func seedBoundRoom(t *testing.T, convs drepo.Conversation, convID, text string) {
	t.Helper()
	conv := seedRoom(t, convs, convID, text)
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := convs.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
}

// ADR-0006 §5 as amended 2026-12-19: a queued send that fails before its
// claim — a provider or model that no longer resolves — holds its
// acceptance failed instead of leaving it waiting for every idle's
// replay. No claim ran, nothing dispatched, the room's binding is
// unchanged.
func TestSendHoldsInputWhenRouteFailsBeforeClaim(t *testing.T) {
	for _, tc := range []struct{ name, providerID, modelID string }{
		{"provider gone", "gone", "m1"},
		{"model gone", "gw1", "gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &scriptedTurn{}
			d := sendHoldDeps(t, svc)
			seedBoundRoom(t, d.Convs, "room", "hi")
			inputs := &claimSpy{InputQueue: d.Inputs}
			d.Inputs = inputs
			var notified []string
			d.InputQueueChanged = func(convID string) { notified = append(notified, convID) }
			inputID := waitingInput(t, d, "room", "queued words")

			j := queueSend(d, "room", tc.providerID, tc.modelID, inputID)
			if err := j.Execute(context.Background()); err == nil {
				t.Fatal("a send on an unresolvable route succeeded")
			}
			if inputs.claims != 0 {
				t.Fatalf("claim ran %d times before dispatch", inputs.claims)
			}
			if svc.calls != 0 {
				t.Fatalf("provider service called %d times", svc.calls)
			}
			status, reason := inputState(t, d, inputID)
			if status != enum.InputStatusHeld || reason != enum.InputHoldReasonFailed {
				t.Fatalf("record = %s/%s, want held/failed", status, reason)
			}
			if len(notified) != 1 || notified[0] != "room" {
				t.Fatalf("queue notices = %v, want one for room", notified)
			}
			conv, err := d.Convs.Load(context.Background(), "room")
			if err != nil {
				t.Fatal(err)
			}
			if conv.ProviderID() != "gw1" || conv.ModelID() != "m1" {
				t.Fatalf("binding = %s/%s, want unchanged gw1/m1", conv.ProviderID(), conv.ModelID())
			}
			if len(conv.Messages()) != 1 {
				t.Fatalf("history = %d messages, want the seeded line only", len(conv.Messages()))
			}
		})
	}
}

// loadFailConvs fails every Load with a storage error — the transient
// read failure a pre-claim turn holds rather than redrains.
type loadFailConvs struct{ drepo.Conversation }

func (r *loadFailConvs) Load(context.Context, string) (*aggregate.Conversation, error) {
	return nil, apperror.New(500, "conversation store unavailable", errors.New("disk on fire"))
}

// A storage failure reading the room before the claim holds the
// acceptance the same way — transient or not, the alternative is the
// idle replay loop.
func TestSendHoldsInputOnPreClaimStorageError(t *testing.T) {
	svc := &scriptedTurn{}
	d := sendHoldDeps(t, svc)
	seedBoundRoom(t, d.Convs, "room", "hi")
	inputs := &claimSpy{InputQueue: d.Inputs}
	d.Inputs = inputs
	inputID := waitingInput(t, d, "room", "queued words")
	d.Convs = &loadFailConvs{Conversation: d.Convs}

	j := queueSend(d, "room", "gw1", "m1", inputID)
	if err := j.Execute(context.Background()); err == nil {
		t.Fatal("a send over a failing store succeeded")
	}
	if inputs.claims != 0 {
		t.Fatalf("claim ran %d times", inputs.claims)
	}
	if svc.calls != 0 {
		t.Fatalf("provider service called %d times", svc.calls)
	}
	status, reason := inputState(t, d, inputID)
	if status != enum.InputStatusHeld || reason != enum.InputHoldReasonFailed {
		t.Fatalf("record = %s/%s, want held/failed", status, reason)
	}
}

// A caller gone before the claim is not a failure: the acceptance stays
// waiting for the boot or idle drain (ADR-0005), never held.
func TestSendLeavesInputWaitingOnCallerCancel(t *testing.T) {
	svc := &scriptedTurn{}
	d := sendHoldDeps(t, svc)
	seedBoundRoom(t, d.Convs, "room", "hi")
	inputs := &claimSpy{InputQueue: d.Inputs}
	d.Inputs = inputs
	inputID := waitingInput(t, d, "room", "queued words")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	j := queueSend(d, "room", "gw1", "m1", inputID)
	j.Ctx = ctx
	if err := j.Execute(context.Background()); err == nil {
		t.Fatal("a canceled send ran a turn")
	}
	if inputs.claims != 0 {
		t.Fatalf("claim ran %d times", inputs.claims)
	}
	if svc.calls != 0 {
		t.Fatalf("provider service called %d times", svc.calls)
	}
	status, _ := inputState(t, d, inputID)
	if status != enum.InputStatusWaiting {
		t.Fatalf("record = %s, want still waiting", status)
	}
}
