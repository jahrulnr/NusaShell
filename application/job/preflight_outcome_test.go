package job

import (
	"context"
	"errors"
	"testing"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// acceptedPreflightSend runs one accepted send — InputID marks the durable
// acceptance the app committed — against a provider pick that cannot
// resolve, and returns the job's error.
func acceptedPreflightSend(t *testing.T, d Deps, convID string) error {
	t.Helper()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		ProviderID: "ghost", ModelID: "m9", Message: "hi", InputID: "in_pre"}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	_ = j.Execute(t.Context())
	return <-j.Result
}

// roomOutcomeState reads the stored outcome triple back from the repo —
// what the completion wake gate and a reopened app would see.
func roomOutcomeState(t *testing.T, d Deps, convID string) (string, bool) {
	t.Helper()
	conv, err := d.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	_, failed := conv.Failure()
	return conv.Terminal(), failed
}

// An accepted send on an existing room that dies in provider preflight —
// before any turn starts — still records the public failure outcome: the
// completion wake gate reads the durable record, and an unrecorded 404
// would let a wake spend a turn nobody asked for.
func TestAcceptedPreflightFailureRecordsOutcome(t *testing.T) {
	d := hydrationDeps(t, &headRecordingSvc{})
	seedRoom(t, d.Convs, "room", "hi")

	if err := acceptedPreflightSend(t, d, "room"); err == nil {
		t.Fatal("a send on a missing provider succeeded")
	}
	terminal, failed := roomOutcomeState(t, d, "room")
	if terminal != "failed" || !failed {
		t.Fatalf("stored outcome = terminal %q failed=%v, want the preflight 404 recorded as failed", terminal, failed)
	}
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	f, _ := conv.Failure()
	if f.Status != 404 {
		t.Fatalf("failure status = %d, want the provider refusal's 404", f.Status)
	}
}

// The same refusal on a send nobody accepted records nothing: the room's
// outcome still belongs to its last real turn.
func TestUnacceptedPreflightFailureRecordsNoOutcome(t *testing.T) {
	d := hydrationDeps(t, &headRecordingSvc{})
	seedRoom(t, d.Convs, "room", "hi")

	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		ProviderID: "ghost", ModelID: "m9", Message: "hi"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(t.Context())
	if err := <-j.Result; err == nil {
		t.Fatal("a send on a missing provider succeeded")
	}
	terminal, failed := roomOutcomeState(t, d, "room")
	if terminal == "failed" || failed {
		t.Fatalf("stored outcome = terminal %q failed=%v, want nothing recorded for an unaccepted send", terminal, failed)
	}
}

// A canceled accepted send is an interruption, not a failure: no outcome
// is recorded for it.
func TestCanceledPreflightSendRecordsNoOutcome(t *testing.T) {
	d := hydrationDeps(t, &headRecordingSvc{})
	seedRoom(t, d.Convs, "room", "hi")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	j := &Send{Deps: d, Ctx: ctx, Receipt: NewPersistenceReceipt(),
		ProviderID: "ghost", ModelID: "m9", Message: "hi", InputID: "in_pre"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(ctx)
	if err := <-j.Result; err == nil {
		t.Fatal("a canceled send succeeded")
	}
	terminal, failed := roomOutcomeState(t, d, "room")
	if terminal == "failed" || failed {
		t.Fatalf("stored outcome = terminal %q failed=%v, want nothing recorded for a canceled send", terminal, failed)
	}
}

// A genuine preflight failure records the room outcome the wake gate
// reads, but it does not bulk-hold the room's waiting inputs — the send's
// own acceptance defer settles the failed head, and unrelated queued
// records keep waiting for the drain.
func TestPreflightFailureHoldsNoUnrelatedInputs(t *testing.T) {
	d := holdDeps(t)
	seedHoldRoom(t, d.Convs, "room")
	inputID := waitingInput(t, d, "room", "queued words")
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}

	d.settlePreflightOutcome(t.Context(), conv,
		apperror.New(404, "provider not found", errors.New("not_found")), false)

	terminal, failed := roomOutcomeState(t, d, "room")
	if terminal != "failed" || !failed {
		t.Fatalf("stored outcome = terminal %q failed=%v, want the 404 recorded", terminal, failed)
	}
	status, _ := inputState(t, d, inputID)
	if status != enum.InputStatusWaiting {
		t.Fatalf("queued record = %s, want still waiting — the preflight failure holds no unrelated input", status)
	}
}

// A refused contact sender is not the room's failure: no outcome is
// stamped for the wake gate or a reopened room to misread, and the
// sender's own record is the acceptance defer's to recall — this
// recorder leaves every waiting input alone.
func TestSenderRefusedPreflightRecordsNothing(t *testing.T) {
	d := holdDeps(t)
	seedHoldRoom(t, d.Convs, "room")
	inputID := waitingInput(t, d, "room", "queued words")
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}

	refused := apperror.NewCoded(403, appcontact.CodeSenderRefused,
		"channel contact is no longer admitted", nil)
	d.settlePreflightOutcome(t.Context(), conv, refused, false)

	terminal, failed := roomOutcomeState(t, d, "room")
	if terminal == "failed" || failed {
		t.Fatalf("stored outcome = terminal %q failed=%v, want nothing recorded for a refused sender", terminal, failed)
	}
	status, _ := inputState(t, d, inputID)
	if status != enum.InputStatusWaiting {
		t.Fatalf("queued record = %s, want untouched", status)
	}
}

// The preflight recorder's disarm is the outcome snapshot: a room whose
// triple moved since the job armed it — a turn that ran and settled its
// own verdict — reads as changed, while an untouched room reads as the
// same. This is what keeps a completed or turn-failed outcome from being
// overwritten by the job's closing defer.
func TestRoomOutcomeSnapshotDetectsSettlement(t *testing.T) {
	d := hydrationDeps(t, &headRecordingSvc{})
	conv := seedRoom(t, d.Convs, "room", "hi")

	before := outcomeOf(conv)
	if !before.same(conv) {
		t.Fatal("an untouched room reads as changed")
	}
	conv.SetTerminal("completed")
	if before.same(conv) {
		t.Fatal("a completed outcome reads as unchanged")
	}
	failConversation(conv, apperror.New(500, "upstream unavailable", errors.New("server_error")))
	if before.same(conv) {
		t.Fatal("a failed outcome reads as unchanged")
	}
}
