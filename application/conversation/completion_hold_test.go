package appconversation

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// completionReminders counts every harness reminder that rendered the
// room's pending finishes — the carrier a delivered completion leaves.
func completionReminders(t *testing.T, app *ConversationApp, convID string) int {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness &&
			strings.Contains(m.Content(), `Context record "completions"`) &&
			strings.Contains(m.Content(), "sidekick c_side") {
			n++
		}
	}
	return n
}

// contactEventOpts is a non-owner machine event: a verified channel
// contact's message delivered into the room. Durable accepted input,
// never the owner's live send — the room must admit the sender first.
func contactEventOpts() appjob.SendOptions {
	return appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginChannel},
		Chat:   contactChat(),
	}
}

func ownerWebOpts() appjob.SendOptions {
	return appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}
}

// Case 1 — a lead that failed 5xx holds its pending completions against
// every turn but the owner's. A non-owner event turn that runs to
// completion must not spend the record, must not write its reminder, and
// must not lift the hold; the owner's next message then delivers it once.
func TestHeldCompletionSurvivesANonOwnerTurn(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	handler := func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
			return
		}
		okHandler(w, r)
	}
	app, _ := fixture(t, handler)
	admitEverySender(t, app)
	ctx := t.Context()

	// The owner's turn fails upstream: the room records the 500 outcome
	// the wake gate reads as held.
	if _, err := app.Send(ctx, "c_hold1", "gw1", "m1", "work", nil, ownerWebOpts(), nil); err == nil {
		t.Fatal("the 500 turn did not fail")
	}
	waitIdle(t, app, "c_hold1")

	// A distinct sidekick completion parks behind the failure.
	app.OnCompletion("c_hold1", dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 4",
	})
	time.Sleep(300 * time.Millisecond)

	// The provider recovers; a non-owner relayed event runs a full turn.
	fail.Store(false)
	if _, err := app.Send(ctx, "c_hold1", "gw1", "m1", "event: side work landed", nil, contactEventOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, "c_hold1")

	// The event turn answered, but it is not the owner: the record must
	// still be pending, unwritten, and the hold must still stand.
	if pending := app.PendingCompletions("c_hold1"); len(pending) != 1 {
		t.Errorf("pending after the non-owner turn = %+v, want the sidekick record kept — the event turn consumed it", pending)
	}
	if n := completionReminders(t, app, "c_hold1"); n != 0 {
		t.Errorf("the non-owner turn wrote %d completion reminders, want 0", n)
	}
	info, err := app.deps.Convs.Info(ctx, "c_hold1")
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Errorf("the successful event turn lifted the hold: terminal %q failure %+v", info.Terminal, info.Failure)
	}

	// The owner's next accepted input is the carrier: it renders the
	// finish once, as the usual reminder.
	if _, err := app.Send(ctx, "c_hold1", "gw1", "m1", "status?", nil, ownerWebOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the owner turn reading the completion", func() bool {
		return len(app.PendingCompletions("c_hold1")) == 0
	})
	if n := completionReminders(t, app, "c_hold1"); n != 1 {
		t.Errorf("completion reminders after owner delivery = %d, want exactly 1", n)
	}
}

// Case 2 — the hold binds consumption, not admission. An owner input
// accepted while a blocked non-owner turn runs queues behind it; when
// that turn completes it must still not have spent the pending finish.
// The queued owner input receives it when it actually runs.
func TestQueuedOwnerInputOutlivesBlockedNonOwnerTurn(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var calls atomic.Int32
	var mu sync.Mutex
	var bodies [][]byte
	blockArmed := atomic.Bool{}
	blocked := atomic.Int32{}
	entered := make(chan struct{})
	release := make(chan struct{})
	handler := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, body)
		idx := len(bodies) - 1
		mu.Unlock()
		calls.Add(1)
		if fail.Load() {
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
			return
		}
		if blockArmed.CompareAndSwap(true, false) {
			blocked.Store(int32(idx))
			close(entered)
			<-release
		}
		okHandler(w, r)
	}
	app, _, _ := durableFixtureAt(t, t.TempDir(), handler)
	admitEverySender(t, app)
	ctx := t.Context()

	// Lead fails 5xx; the finish parks behind the recorded outcome.
	if _, err := app.Send(ctx, "c_hold2", "gw1", "m1", "work", nil, ownerWebOpts(), nil); err == nil {
		t.Fatal("the 500 turn did not fail")
	}
	waitIdle(t, app, "c_hold2")
	app.OnCompletion("c_hold2", dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 4",
	})
	time.Sleep(200 * time.Millisecond)
	fail.Store(false)

	// The non-owner event turn starts and parks inside its provider call.
	blockArmed.Store(true)
	nonOwnerErr := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "c_hold2", "gw1", "m1", "event: side work landed", nil, contactEventOpts(), nil)
		nonOwnerErr <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the non-owner turn never reached its provider call")
	}

	// The owner's message is accepted while the event turn is blocked:
	// it must sit waiting in the durable queue, not jump the line.
	ownerErr := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "c_hold2", "gw1", "m1", "status?", nil, ownerWebOpts(), nil)
		ownerErr <- err
	}()
	gen, err := app.deps.Convs.RoomGeneration(ctx, "c_hold2")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the owner input accepted and waiting", func() bool {
		q, err := app.deps.Inputs.Queue(ctx, "c_hold2", gen, time.Now())
		if err != nil {
			return false
		}
		for _, rec := range q {
			if rec.Status() == enum.InputStatusWaiting {
				return true
			}
		}
		return false
	})

	// Release the blocked turn; both sends finish.
	close(release)
	if err := <-nonOwnerErr; err != nil {
		t.Fatalf("non-owner send: %v", err)
	}
	if err := <-ownerErr; err != nil {
		t.Fatalf("owner send: %v", err)
	}
	waitFor(t, "the queued owner turn to run", func() bool {
		return len(app.PendingCompletions("c_hold2")) == 0
	})

	// The blocked non-owner call ran before any reminder existed: if its
	// request carries the finish, that turn spent a record it does not
	// own. The owner turn's later call may replay the reminder from
	// history — what matters is which turn rendered and acknowledged it.
	mu.Lock()
	defer mu.Unlock()
	blockedIdx := int(blocked.Load())
	if blockedIdx >= 0 && strings.Contains(string(bodies[blockedIdx]), "reportSeq 4") {
		t.Errorf("the blocked non-owner turn's call (index %d) carried the completion — it consumed a held record", blockedIdx)
	}
	if n := completionReminders(t, app, "c_hold2"); n != 1 {
		t.Errorf("completion reminders = %d, want exactly 1", n)
	}
}

// Case 4 — the same hold across a restart. A non-owner turn that
// completed behind the failure must leave the room held and the finish
// pending; a fresh app over the same data then lets the owner's explicit
// continue deliver it once, without re-accepting the answered event.
func TestHeldCompletionSurvivesReopenAfterNonOwnerTurn(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	handler := func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
			return
		}
		okHandler(w, r)
	}
	dir := t.TempDir()
	app1, _ := fixtureAt(t, dir, handler, nil)
	admitEverySender(t, app1)
	ctx := t.Context()

	if _, err := app1.Send(ctx, "c_hold4", "gw1", "m1", "work", nil, ownerWebOpts(), nil); err == nil {
		t.Fatal("the 500 turn did not fail")
	}
	waitIdle(t, app1, "c_hold4")
	app1.OnCompletion("c_hold4", dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 4",
	})
	fail.Store(false)
	if _, err := app1.Send(ctx, "c_hold4", "gw1", "m1", "event: side work landed", nil, contactEventOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app1, "c_hold4")

	// The event turn answered — and must have left the hold and the
	// pending record exactly where the failure put them.
	if pending := app1.PendingCompletions("c_hold4"); len(pending) != 1 {
		t.Errorf("pending after the non-owner turn = %+v, want the sidekick record kept", pending)
	}
	info, err := app1.deps.Convs.Info(ctx, "c_hold4")
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Errorf("the completed event turn lifted the hold: terminal %q", info.Terminal)
	}

	// Restart over the same directory: only durable state crosses.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = app1.Shutdown(shutdownCtx)
	cancel()
	app2, _ := fixtureAt(t, dir, handler, nil)

	info, err = app2.deps.Convs.Info(ctx, "c_hold4")
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Errorf("reopened room lost the hold: terminal %q failure %+v", info.Terminal, info.Failure)
	}

	// The owner's explicit continue is the release: it delivers the kept
	// finish once — and the already-answered event is not re-accepted.
	if _, err := app2.Send(ctx, "c_hold4", "gw1", "m1", "continue", nil, ownerWebOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the reopened owner turn reading the completion", func() bool {
		return len(app2.PendingCompletions("c_hold4")) == 0
	})
	if n := completionReminders(t, app2, "c_hold4"); n != 1 {
		t.Errorf("completion reminders after reopen+continue = %d, want exactly 1", n)
	}
	if rows := userRowsWithText(t, app2, "c_hold4", "event: side work landed"); len(rows) != 1 {
		t.Errorf("the answered event prompt appears %d times, want its single original line", len(rows))
	}
}
