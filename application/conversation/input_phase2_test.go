package appconversation

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// webSend is the owner-live origin a socket turn.send carries — the only
// kind that releases failure holds and queues behind them.
func webSend() appjob.SendOptions {
	return appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}
}

func inputRecord(t *testing.T, app *ConversationApp, inputID string) (enum.InputStatus, enum.InputHoldReason) {
	t.Helper()
	rec, err := app.deps.Inputs.Get(context.Background(), inputID)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Status(), rec.HoldReason()
}

func waitInputState(t *testing.T, app *ConversationApp, inputID string, status enum.InputStatus, reason enum.InputHoldReason) {
	t.Helper()
	waitForWithin(t, 20*time.Second, "input "+inputID+" reaching "+status.String(), func() bool {
		s, r := inputRecord(t, app, inputID)
		return s == status && r == reason
	})
}

// userLineOrder reads the room's user-authored lines in history order —
// the FIFO proof the drain promises.
func userLineOrder(t *testing.T, app *ConversationApp, convID string) []string {
	t.Helper()
	conv, err := app.deps.Convs.Load(context.Background(), convID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType().OwnerInput() {
			out = append(out, m.Content())
		}
	}
	return out
}

// (a) A turn that ends failed holds the room's waiting inputs with reason
// failed; the job already posted for one of them ends Deferred — no turn,
// no failure, the record stays held for the owner's decision.
func TestFailedTurnHoldsInputAndDefersItsJob(t *testing.T) {
	var fail atomic.Bool
	app, _, _ := durableFixtureAt(t, t.TempDir(), func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		okHandler(w, r)
	})
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_failhold", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	release := holdRoom(t, app, "c_failhold")
	if _, err := app.Enqueue(ctx, "c_failhold", "", "", "doomed turn", nil, appjob.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	victim := acceptRecord(t, app, "c_failhold", "held by the failure", time.Now())
	var mu sync.Mutex
	fired := 0
	app.OnQueueChanged(func(string) {
		mu.Lock()
		fired++
		mu.Unlock()
	})
	announced := func() int {
		mu.Lock()
		defer mu.Unlock()
		return fired
	}
	before := announced()
	fail.Store(true)
	release()

	// The doomed job's turn fails; the settle holds the waiting record —
	// and announces the queue move (f).
	waitInputState(t, app, victim, enum.InputStatusHeld, enum.InputHoldReasonFailed)
	waitForWithin(t, 10*time.Second, "the hold announced", func() bool { return announced() > before })
	fail.Store(false)

	// A job posted for a record that is no longer claimable ends quietly:
	// Deferred, no turn, no user-visible failure, record untouched.
	j := &appjob.Send{
		Deps:    app.depsSnapshot(),
		Ctx:     context.Background(),
		Receipt: appjob.NewPersistenceReceipt(),
		Message: "never runs",
		InputID: victim,
		Result:  make(chan error, 1),
	}
	app.post("c_failhold", j)
	select {
	case err := <-j.Result:
		if err != nil {
			t.Fatalf("the deferred job returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the job never finished")
	}
	if !j.Deferred {
		t.Fatal("the job ran a turn instead of deferring")
	}
	if rows := userRowsWithText(t, app, "c_failhold", "never runs"); len(rows) != 0 {
		t.Fatalf("a deferred job wrote %d user rows", len(rows))
	}
	if s, r := inputRecord(t, app, victim); s != enum.InputStatusHeld || r != enum.InputHoldReasonFailed {
		t.Fatalf("record after deferred job = %s/%s, want held/failed", s, r)
	}
}

// (a) Owner Stop is the same hold: an interrupted turn with cause user
// holds the room's waiting inputs exactly like a failure does.
func TestOwnerStopHoldsWaitingInput(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	block := atomic.Bool{}
	block.Store(true)
	app, _, _ := durableFixtureAt(t, t.TempDir(), func(w http.ResponseWriter, r *http.Request) {
		if !block.Load() {
			okHandler(w, r)
			return
		}
		once.Do(func() { close(entered) })
		select {
		case <-r.Context().Done():
		case <-release:
		case <-time.After(10 * time.Second):
		}
		http.Error(w, "stopped", http.StatusInternalServerError)
	})
	ctx := t.Context()
	// Seed with the handler passing, then wedge the room busy for real.
	block.Store(false)
	if _, err := app.Send(ctx, "c_stop", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	block.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "c_stop", "gw1", "m1", "the turn to stop", nil, appjob.SendOptions{}, nil)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never reached the provider")
	}
	victim := acceptRecord(t, app, "c_stop", "waits behind the stop", time.Now())
	if err := app.Cancel(ctx, "c_stop"); err != nil {
		t.Fatal(err)
	}
	<-done
	close(release)
	waitInputState(t, app, victim, enum.InputStatusHeld, enum.InputHoldReasonFailed)
}

// (b)+(c) An owner send releases the room's failed holds in sequence —
// they drain ahead of it — while an aged hold is untouched: the send
// queues behind it like any older record and only an explicit resume
// moves it.
func TestOwnerSendReleasesFailedHoldsThenDrainsInOrder(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_release", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	gen, err := app.deps.Convs.RoomGeneration(ctx, "c_release")
	if err != nil {
		t.Fatal(err)
	}
	first := acceptRecord(t, app, "c_release", "first held", time.Now())
	second := acceptRecord(t, app, "c_release", "second held", time.Now())
	if _, err := app.deps.Inputs.HoldRoom(ctx, "c_release", gen, enum.InputHoldReasonFailed, time.Now()); err != nil {
		t.Fatal(err)
	}
	aged := acceptRecord(t, app, "c_release", "aged out", time.Now().Add(-13*time.Hour))
	// The aged record flips on the queue's own evaluation.
	if _, err := app.AcceptedInputs(ctx, "c_release"); err != nil {
		t.Fatal(err)
	}
	if s, r := inputRecord(t, app, aged); s != enum.InputStatusHeld || r != enum.InputHoldReasonAged {
		t.Fatalf("aged record = %s/%s, want held/aged", s, r)
	}

	res, err := app.Send(ctx, "c_release", "gw1", "m1", "owner words", nil, webSend(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Queued {
		t.Fatal("the owner send reported running while older records waited")
	}
	// The failed holds released and drained in sequence; the aged hold
	// did not — and it blocks the owner send behind it, strict FIFO.
	waitInputState(t, app, first, enum.InputStatusPersisted, "")
	waitInputState(t, app, second, enum.InputStatusPersisted, "")
	if s, r := inputRecord(t, app, aged); s != enum.InputStatusHeld || r != enum.InputHoldReasonAged {
		t.Fatalf("aged record after send = %s/%s, want still held/aged", s, r)
	}
	open, err := app.AcceptedInputs(ctx, "c_release")
	if err != nil {
		t.Fatal(err)
	}
	var ownerWaiting bool
	for _, rec := range open {
		if rec.Text() == "owner words" && rec.Status() == enum.InputStatusWaiting {
			ownerWaiting = true
		}
	}
	if !ownerWaiting {
		t.Fatalf("owner send did not wait behind the aged hold: %+v", open)
	}

	// The owner's explicit resume releases the aged head; everything then
	// drains in sequence order.
	if err := app.ResumeAcceptedInput(ctx, "c_release", aged); err != nil {
		t.Fatal(err)
	}
	waitInputState(t, app, aged, enum.InputStatusPersisted, "")
	waitForWithin(t, 20*time.Second, "the owner send persisting", func() bool {
		open, err := app.AcceptedInputs(ctx, "c_release")
		return err == nil && len(open) == 0
	})
	conv, err := app.deps.Convs.Load(ctx, "c_release")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"seed", "first held", "second held", "aged out", "owner words"}
	got := userLineOrder(t, app, "c_release")
	if len(got) != len(want) {
		t.Fatalf("user lines = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("user lines = %v, want %v", got, want)
		}
	}
	_ = conv
}

// (f) Every durable-queue transition announces the room's queue through
// the one hook the delivery surface listens on — app-side paths call
// notifyQueue directly, job-side ones arrive as deps.InputQueueChanged,
// which is the same function. The ws frame test proves the payload;
// this proves each transition fires it.
func TestQueueTransitionsAnnounce(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_ann", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	fired := 0
	app.OnQueueChanged(func(string) {
		mu.Lock()
		fired++
		mu.Unlock()
	})
	mark := func() int {
		mu.Lock()
		defer mu.Unlock()
		return fired
	}
	waitBump := func(what string, before int) {
		t.Helper()
		waitForWithin(t, 10*time.Second, what+" announced", func() bool { return mark() > before })
	}

	// The wedge keeps the room busy so no fabricated record drains while
	// the test sets up; it releases idempotently at cleanup.
	release := holdRoom(t, app, "c_ann")

	// recall — a fabricated waiting record withdrawn by the owner.
	recalled := acceptRecord(t, app, "c_ann", "to recall", time.Now())
	before := mark()
	if err := app.RecallAcceptedInput(ctx, "c_ann", recalled); err != nil {
		t.Fatal(err)
	}
	waitBump("recall", before)

	// resume — a fabricated held record returned to waiting; the drain
	// offer refuses on the wedge, so it waits. HoldRoom runs while it is
	// the only open record, so nothing else is held by it.
	resumed := acceptRecord(t, app, "c_ann", "to resume", time.Now())
	gen, err := app.deps.Convs.RoomGeneration(ctx, "c_ann")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.deps.Inputs.HoldRoom(ctx, "c_ann", gen, enum.InputHoldReasonAged, time.Now()); err != nil {
		t.Fatal(err)
	}
	before = mark()
	if err := app.ResumeAcceptedInput(ctx, "c_ann", resumed); err != nil {
		t.Fatal(err)
	}
	waitBump("resume", before)

	// accept — a queued send commits its record and announces before
	// returning; the resumed record still waits, so this one queues
	// behind it rather than posting.
	before = mark()
	if _, err := app.Enqueue(ctx, "c_ann", "", "", "announced words", nil, appjob.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	waitBump("accept", before)

	// persisted — releasing the wedge lets the drain run the waiting
	// records; each job-side claim/persist announces through the same
	// hook, so the counter climbs past the app-side bumps.
	before = mark()
	release()
	waitForWithin(t, 20*time.Second, "the queue draining", func() bool {
		open, err := app.AcceptedInputs(ctx, "c_ann")
		return err == nil && len(open) == 0
	})
	waitBump("persisted", before)
}

// (c) A new acceptance never overtakes an older waiting record: the send
// reports queued and its turn runs only after the older input's.
func TestNewSendWaitsBehindOlderWaitingRecord(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_overtake", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	// The seed turn's worker offers the queue once more as it goes idle, so
	// the room is held until the newer send has found the older one waiting.
	release := holdRoom(t, app, "c_overtake")
	older := acceptRecord(t, app, "c_overtake", "the older words", time.Now())

	res, err := app.Send(ctx, "c_overtake", "gw1", "m1", "the newer words", nil, webSend(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Queued {
		t.Fatal("the send ran while an older record waited")
	}
	release()
	waitInputState(t, app, older, enum.InputStatusPersisted, "")
	waitForWithin(t, 20*time.Second, "the newer send persisting", func() bool {
		open, err := app.AcceptedInputs(ctx, "c_overtake")
		return err == nil && len(open) == 0
	})
	want := []string{"seed", "the older words", "the newer words"}
	if got := userLineOrder(t, app, "c_overtake"); len(got) != len(want) {
		t.Fatalf("user lines = %v, want %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("user lines = %v, want %v", got, want)
			}
		}
	}
}
