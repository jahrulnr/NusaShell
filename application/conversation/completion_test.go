package appconversation

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// completionReminder finds the harness reminder a turn rendered the
// room's pending finishes as — the record's new carrier.
func completionReminder(t *testing.T, app *ConversationApp, convID string) string {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness &&
			strings.Contains(m.Content(), `Context record "completions"`) {
			return m.Content()
		}
	}
	return ""
}

// recordsInHistory counts the messages a wake turn wrote.
func recordsInHistory(t *testing.T, app *ConversationApp, convID string) int {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeSystem &&
			strings.Contains(m.Content(), "Background completions") {
			n++
		}
	}
	return n
}

// An exit reported while the room is idle becomes a turn that reads it: the record
// lands in history as a system-typed message, and the pending list empties.
func TestCompletionWakesAnIdleRoom(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_wake", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	app.OnCompletion("c_wake", dservice.Completion{Source: "session", ID: "4242", Status: "exited", Detail: "exit 0\nall done"})
	// The record's line lands when the wake turn starts; the pending entry
	// clears only after the turn saved (or its hydration rendered it). Wait
	// for the later of the two, or the assert below races the turn.
	waitFor(t, "the wake turn landing the record", func() bool {
		return recordsInHistory(t, app, "c_wake") == 1 && len(app.PendingCompletions("c_wake")) == 0
	})
	if got := app.PendingCompletions("c_wake"); len(got) != 0 {
		t.Fatalf("the record stayed pending after it was read: %+v", got)
	}
	// The data the model read is a reminder, not the message: the wake
	// turn's step carries it as one harness reminder with the detail the
	// line in history leaves out.
	if reminder := completionReminder(t, app, "c_wake"); !strings.Contains(reminder, "exit 0") {
		t.Fatalf("the wake turn carried no completion reminder: %q", reminder)
	}
	// One exit, one record, ever: the same completion reported again is a no-op.
	app.OnCompletion("c_wake", dservice.Completion{Source: "session", ID: "4242", Status: "exited", Detail: "exit 0\nall done"})
	time.Sleep(200 * time.Millisecond)
	if n := recordsInHistory(t, app, "c_wake"); n != 1 {
		t.Fatalf("a repeated report rendered %d records", n)
	}
}

// A quiet record spends no turn of its own, neither when it lands nor when the
// room settles after a turn. The next finish that does wake the room brings
// both to the model.
func TestQuietCompletionWaitsForTheNextTurn(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "c_quiet", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	app.OnCompletion("c_quiet", dservice.Completion{Source: "critic", ID: "c_side", Occurrence: "turn:t_1", Status: "stopped", Quiet: true})
	app.wakeFor("c_quiet")
	time.Sleep(300 * time.Millisecond) // the batch window is 100 ms
	if n := recordsInHistory(t, app, "c_quiet"); n != 0 || app.QueueDepth("c_quiet") != 0 {
		t.Fatalf("a quiet record woke the room: %d records, %d queued", n, app.QueueDepth("c_quiet"))
	}
	if got := app.PendingCompletions("c_quiet"); len(got) != 1 || !got[0].Quiet {
		t.Fatalf("pending = %+v, want the quiet record kept", got)
	}
	app.OnCompletion("c_quiet", dservice.Completion{Source: "session", ID: "4242", Status: "exited", Detail: "exit 0"})
	waitFor(t, "the wake reading both records", func() bool {
		return recordsInHistory(t, app, "c_quiet") == 1 && len(app.PendingCompletions("c_quiet")) == 0
	})
	reminder := completionReminder(t, app, "c_quiet")
	if !strings.Contains(reminder, "critic c_side: stopped") || !strings.Contains(reminder, "4242") {
		t.Fatalf("the wake did not carry both records: %q", reminder)
	}
}

// A busy room keeps the record and spends no turn: the running turn reads it on
// its next hydration step, and nothing is queued behind it.
func TestCompletionDoesNotWakeABusyRoom(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_busy", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	hold := newWedgeJob()
	app.post("c_busy", hold)
	select {
	case <-hold.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the holding job never started")
	}
	app.OnCompletion("c_busy", dservice.Completion{Source: "session", ID: "77", Status: "exited", Detail: "exit 0"})
	if got := app.PendingCompletions("c_busy"); len(got) != 1 {
		t.Fatalf("a busy room lost the record: %+v", got)
	}
	if depth := app.QueueDepth("c_busy"); depth != 0 {
		t.Fatalf("a busy room queued %d wake turns, want none", depth)
	}
	close(hold.release)
	waitIdle(t, app, "c_busy")
}

// One record is claimed by one wake: callers that race for it — a completion
// arriving from another goroutine and the room going idle — spend a single turn,
// not one each. A second claim used to charge the budget for a wake that read
// nothing, and the record behind it waited for a turn that never came.
func TestOneRecordIsClaimedByOneWake(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_claim", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, "c_claim")
	// The record is parked in the store, not reported through OnCompletion: the
	// test wants several callers racing for a record that is already waiting.
	recorded, err := app.depsSnapshot().Convs.SaveCompletions(ctx, "c_claim",
		[]dservice.Completion{{Source: "session", ID: "1", Status: "exited", Detail: "exit 0"}})
	if err != nil || !recorded {
		t.Fatalf("parking the record = %v, %v", recorded, err)
	}
	// The room's worker is the one that went idle: whichever it is now — still
	// mapped or already evicted — its identity is what the wake may settle for.
	app.mu.Lock()
	idle := app.workers["c_claim"]
	app.mu.Unlock()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			app.wake("c_claim", idle)
		})
	}
	wg.Wait()
	app.mu.Lock()
	claimed := app.machineTurns["c_claim"]
	app.mu.Unlock()
	if claimed != 1 {
		t.Fatalf("one record claimed %d wake turns, want 1", claimed)
	}
	waitFor(t, "the claimed wake reading its record", func() bool {
		return len(app.PendingCompletions("c_claim")) == 0
	})
	if n := recordsInHistory(t, app, "c_claim"); n != 1 {
		t.Fatalf("the record was read in %d wake messages, want 1", n)
	}
	waitIdle(t, app, "c_claim")
}

// A stale OnIdle must not spend a wake behind the worker that replaced it. Worker
// A went idle and evicted itself; worker B was then spawned by a new post and is
// running a job with an empty queue. A's wake, arriving late with the pending
// record already saved, used to see B, skip its Running check because the caller
// said "settled", and queue a Wake that only duplicated what B's hydration reads —
// one of the room's three machine turns spent on nothing.
func TestStaleIdleWakeDoesNotQueueBehindTheNewWorker(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_stale", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, "c_stale")
	// A new post replaces the room's worker; B runs the hold job, its queue empty.
	hold := newWedgeJob()
	app.post("c_stale", hold)
	select {
	case <-hold.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the replacement worker never started the job")
	}
	// The record lands while B works: pending, with nothing queued on B.
	if _, err := app.depsSnapshot().Convs.SaveCompletions(ctx, "c_stale",
		[]dservice.Completion{{Source: "session", ID: "1", Status: "exited", Detail: "exit 0"}}); err != nil {
		t.Fatal(err)
	}
	if got := app.PendingCompletions("c_stale"); len(got) != 1 {
		t.Fatalf("the record did not park: %+v", got)
	}
	// Worker A — the one that went idle — reports its wake now, after B started.
	// A fresh worker stands in for it: the wake settles only for the worker the
	// map still holds, and this is not it.
	stale := worker.New(worker.Options{QueueCap: 1})
	t.Cleanup(func() { stale.Terminate() })
	app.wakeIfPending("c_stale", stale)
	if depth := app.QueueDepth("c_stale"); depth != 0 {
		t.Fatalf("the stale idle wake queued %d jobs behind the running worker, want 0", depth)
	}
	app.mu.Lock()
	claimed := app.machineTurns["c_stale"]
	app.mu.Unlock()
	if claimed != 0 {
		t.Fatalf("the stale idle wake claimed %d turns, want 0", claimed)
	}
	// The record still lands through the real path: releasing the hold lets B
	// finish, its own OnIdle wakes on the pending record, and the turn reads it.
	close(hold.release)
	waitFor(t, "the record read after the room really went idle", func() bool {
		return len(app.PendingCompletions("c_stale")) == 0
	})
	if n := recordsInHistory(t, app, "c_stale"); n != 1 {
		t.Fatalf("the record was read in %d wake messages, want 1", n)
	}
}

// The wake budget is three consecutive machine turns: the fourth completion keeps
// its record and spends no turn.
func TestCompletionStopsWakingAtTheCap(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_cap", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	// One record at a time, each read before the next arrives: a wake reads every
	// record pending at that moment, so batching them would land one message for
	// several records and say nothing about the cap.
	for i, id := range []string{"1", "2", "3"} {
		app.OnCompletion("c_cap", dservice.Completion{Source: "session", ID: id, Status: "exited", Detail: "exit 0"})
		waitFor(t, "the wake turn reading "+id, func() bool {
			return len(app.PendingCompletions("c_cap")) == 0
		})
		if n := recordsInHistory(t, app, "c_cap"); n != i+1 {
			t.Fatalf("after %d records the room read %d wake messages, want %d", i+1, n, i+1)
		}
	}
	// The cap is reached: the next record waits, and no turn is spent on it.
	app.OnCompletion("c_cap", dservice.Completion{Source: "session", ID: "4", Status: "exited", Detail: "exit 0"})
	time.Sleep(300 * time.Millisecond)
	if n := recordsInHistory(t, app, "c_cap"); n != maxMachineTurns {
		t.Fatalf("a capped room ran %d wake turns, want %d", n, maxMachineTurns)
	}
	if got := app.PendingCompletions("c_cap"); len(got) != 1 || got[0].ID != "4" {
		t.Fatalf("the capped record was lost: %+v", got)
	}
	// An owner turn intervenes: it reads the waiting record as its own hydration —
	// no wake is spent on it — and resets the budget, so a later finish may wake.
	if _, err := app.Send(ctx, "c_cap", "gw1", "m1", "carry on", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if pending := app.PendingCompletions("c_cap"); len(pending) != 0 {
		t.Fatalf("the owner turn did not read the capped record: %+v", pending)
	}
	app.OnCompletion("c_cap", dservice.Completion{Source: "session", ID: "5", Status: "exited", Detail: "exit 0"})
	// The line reaches history first: the wake clears the record it rendered only
	// after that turn saved, so a failed turn can retry it. Waiting on the message
	// alone would read the book mid-turn and call a good wake unread.
	waitFor(t, "the wake after the owner turn reading its record", func() bool {
		return recordsInHistory(t, app, "c_cap") == maxMachineTurns+1 &&
			len(app.PendingCompletions("c_cap")) == 0
	})
	waitIdle(t, app, "c_cap")
}

// cappedRoom sends the owner turn a room needs, then parks the wake budget
// at the cap — the state a room is in when its third consecutive machine
// turn just ran.
func cappedRoom(t *testing.T, room string) *ConversationApp {
	t.Helper()
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), room, "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.machineTurns[room] = maxMachineTurns
	app.mu.Unlock()
	return app
}

// assertWakeWaiting sleeps out the batch window and checks that the room
// spent no turn: no record in history, nothing queued, the finish still
// pending where the next natural turn will read it.
func assertWakeWaiting(t *testing.T, app *ConversationApp, room string) {
	t.Helper()
	time.Sleep(300 * time.Millisecond) // the batch window is 100 ms
	if n := recordsInHistory(t, app, room); n != 0 {
		t.Fatalf("a capped room ran %d wake turns, want 0", n)
	}
	if depth := app.QueueDepth(room); depth != 0 {
		t.Fatalf("a capped room queued %d turns, want 0", depth)
	}
	if got := app.PendingCompletions(room); len(got) != 1 {
		t.Fatalf("the waiting record was lost: %+v", got)
	}
}

// At the machine-turn cap a fusion side's finish still spends a wake: the
// lead parked that room's work, so its report is the lead's own answer to
// read. The sidekick's and the critic's records both qualify.
func TestFusionCompletionWakesPastTheCap(t *testing.T) {
	for _, source := range []string{"sidekick", "critic"} {
		t.Run(source, func(t *testing.T) {
			room := "c_cap_" + source
			app := cappedRoom(t, room)
			app.OnCompletion(room, dservice.Completion{
				Source: source, ID: "c_side", Occurrence: "turn:t_1",
				Status: "completed", Detail: "conversationId c_side, reportSeq 9",
			})
			waitFor(t, "the capped room's "+source+" wake", func() bool {
				return recordsInHistory(t, app, room) == 1 && len(app.PendingCompletions(room)) == 0
			})
			if reminder := completionReminder(t, app, room); !strings.Contains(reminder, source+" c_side: completed") {
				t.Fatalf("the wake did not carry the %s record: %q", source, reminder)
			}
		})
	}
}

// The cap still holds every finish that is not a fresh fusion side's: a
// session exit, a quiet side record, and a side record whose wake already
// failed all keep waiting for a turn with a message from outside.
func TestCappedRoomHoldsNonFusionAndStaleFinishes(t *testing.T) {
	t.Run("session exit", func(t *testing.T) {
		room := "c_cap_sess"
		app := cappedRoom(t, room)
		app.OnCompletion(room, dservice.Completion{Source: "session", ID: "7", Status: "exited", Detail: "exit 0"})
		assertWakeWaiting(t, app, room)
	})
	t.Run("quiet sidekick", func(t *testing.T) {
		room := "c_cap_quiet"
		app := cappedRoom(t, room)
		app.OnCompletion(room, dservice.Completion{
			Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
			Status: "stopped", Quiet: true,
		})
		// A quiet record arms no timer; the idle retry must refuse it too.
		app.wakeFor(room)
		assertWakeWaiting(t, app, room)
	})
	t.Run("failed wake", func(t *testing.T) {
		room := "c_cap_failed"
		app := cappedRoom(t, room)
		c := dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1", Status: "completed"}
		app.OnCompletion(room, c)
		// The wake this record already spent failed: the batch stays unread
		// and cannot spend another turn by itself — at the cap or under it.
		app.WakeDone(room, []dservice.Completion{c})
		app.wakeFor(room)
		assertWakeWaiting(t, app, room)
	})
}

// A mixed batch at the cap wakes only because it holds a fresh fusion
// finish, and the one wake reads every record the sidecar kept — the
// session's exit rides beside the sidekick's report. A quiet side record
// does not qualify the batch.
func TestCappedMixedBatchNeedsAnEligibleFusionFinish(t *testing.T) {
	session := dservice.Completion{Source: "session", ID: "7", Status: "exited", Detail: "exit 0"}
	side := dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1", Status: "completed"}
	quietSide := dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1", Status: "stopped", Quiet: true}

	t.Run("fresh side finish", func(t *testing.T) {
		room := "c_cap_mix"
		app := cappedRoom(t, room)
		// Park both records without arming the batch timer, the way records
		// that waited under a busy room do.
		if _, err := app.depsSnapshot().Convs.SaveCompletions(t.Context(), room, []dservice.Completion{session, side}); err != nil {
			t.Fatal(err)
		}
		app.wakeFor(room)
		waitFor(t, "the mixed batch's one wake", func() bool {
			return recordsInHistory(t, app, room) == 1 && len(app.PendingCompletions(room)) == 0
		})
		conv, err := app.deps.Convs.Load(t.Context(), room)
		if err != nil {
			t.Fatal(err)
		}
		var record string
		for _, m := range conv.Messages() {
			if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeSystem &&
				strings.Contains(m.Content(), "Background completions") {
				record = m.Content()
			}
		}
		for _, want := range []string{"session 7: exited", "sidekick c_side: completed"} {
			if !strings.Contains(record, want) {
				t.Fatalf("the one wake's record lacks %q: %q", want, record)
			}
		}
	})

	t.Run("only a quiet side finish", func(t *testing.T) {
		room := "c_cap_mixq"
		app := cappedRoom(t, room)
		if _, err := app.depsSnapshot().Convs.SaveCompletions(t.Context(), room, []dservice.Completion{session, quietSide}); err != nil {
			t.Fatal(err)
		}
		app.wakeFor(room)
		// Two records wait — neither is an eligible fusion finish — so the
		// room spends nothing. The quiet record alone would not have armed
		// a timer either; the wake retry is what must refuse the batch.
		time.Sleep(300 * time.Millisecond)
		if n := recordsInHistory(t, app, room); n != 0 {
			t.Fatalf("a capped room ran %d wake turns, want 0", n)
		}
		if got := app.PendingCompletions(room); len(got) != 2 {
			t.Fatalf("the waiting records were lost: %+v", got)
		}
	})
}

// A repeated report of the same fusion finish is the same record: at the
// cap it neither re-parks nor spends a second wake.
func TestDuplicateFusionCompletionSpendsNoExtraWakeAtTheCap(t *testing.T) {
	room := "c_cap_dup"
	app := cappedRoom(t, room)
	c := dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1", Status: "completed"}
	app.OnCompletion(room, c)
	app.OnCompletion(room, c)
	waitFor(t, "the one wake for the duplicated finish", func() bool {
		return recordsInHistory(t, app, room) == 1 && len(app.PendingCompletions(room)) == 0
	})
	// And once the wake read it, a replay is still the same record — the
	// sidecar remembers the key, so nothing parks or wakes again.
	app.OnCompletion(room, c)
	time.Sleep(300 * time.Millisecond)
	if n := recordsInHistory(t, app, room); n != 1 {
		t.Fatalf("a replayed finish woke the room again: %d records", n)
	}
}

// Four distinct side finishes with no owner turn between them: each spends
// its own wake past the cap — the #549 shape, where the fourth report used
// to wait for the owner's next message. The budget still counts every
// machine turn; it just no longer holds a fusion side's finish.
func TestFusionCompletionsKeepWakingWithoutAnOwnerTurn(t *testing.T) {
	room := "c_cap_four"
	app := cappedRoom(t, room)
	steps := []struct{ source, id, occ string }{
		{"sidekick", "c_side", "turn:t_1"},
		{"critic", "c_crit", "turn:t_c1"},
		{"sidekick", "c_side", "turn:t_2"},
		{"critic", "c_crit", "turn:t_c2"},
	}
	for i, s := range steps {
		app.OnCompletion(room, dservice.Completion{
			Source: s.source, ID: s.id, Occurrence: s.occ, Status: "completed",
		})
		waitFor(t, "the wake for "+s.occ, func() bool {
			return recordsInHistory(t, app, room) == i+1 && len(app.PendingCompletions(room)) == 0
		})
	}
	app.mu.Lock()
	budget := app.machineTurns[room]
	app.mu.Unlock()
	if want := maxMachineTurns + len(steps); budget != want {
		t.Fatalf("the wake budget counted %d turns, want %d", budget, want)
	}
}

// A deleted room takes its records and dedup keys with it.
func TestDeletedRoomDropsItsCompletions(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_del", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	app.OnCompletion("c_del", dservice.Completion{Source: "session", ID: "9", Status: "exited", Detail: "exit 0"})
	if got := app.PendingCompletions("c_del"); len(got) != 1 {
		t.Fatalf("the room never parked the record: %+v", got)
	}
	if err := app.Delete(ctx, "c_del"); err != nil {
		t.Fatal(err)
	}
	// The book lives inside the room's directory: deleting the room takes it, and
	// the store answers "no such room" rather than "nothing pending" — a deleted
	// room must never read as a room at peace.
	if _, err := app.deps.Convs.PendingCompletions(ctx, "c_del"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("a deleted room answered %v, want not found", err)
	}
	// And a finish reported after the delete has nowhere to land: it is refused,
	// not written into a directory nobody owns.
	app.OnCompletion("c_del", dservice.Completion{Source: "session", ID: "10", Status: "exited"})
	if _, err := app.deps.Convs.PendingCompletions(ctx, "c_del"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("a report resurrected the room's book: %v", err)
	}
}

// A record reported while the room works is read as soon as that turn ends: the
// record waited, and the room going idle is what retries the wake.
func TestCompletionReportedWhileBusyIsReadWhenIdle(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_later", "", "", "hi", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	release := busyTurn(t, app, rt, "c_later")
	app.OnCompletion("c_later", dservice.Completion{Source: "session", ID: "5", Status: "exited", Detail: "exit 0"})
	if got := app.PendingCompletions("c_later"); len(got) != 1 {
		t.Fatalf("the record was lost while the turn ran: %+v", got)
	}
	release()
	waitIdle(t, app, "c_later")
	waitFor(t, "the record landing once the turn ended", func() bool {
		return recordsInHistory(t, app, "c_later") == 1
	})
	waitIdle(t, app, "c_later")
}

func TestFailedCompletionWakeWaitsForNewWork(t *testing.T) {
	for _, trigger := range []string{"owner", "new completion"} {
		t.Run(trigger, func(t *testing.T) {
			app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
			ctx := t.Context()
			const room = "c_wake_quota"
			if _, err := app.Send(ctx, room, "", "", "hi", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
				t.Fatal(err)
			}
			var failed atomic.Int32
			rt.mu.Lock()
			rt.beforePrompt = func(_ context.Context) error {
				failed.Add(1)
				rt.mu.Lock()
				prompt := rt.prompts[len(rt.prompts)-1]
				rt.mu.Unlock()
				if prompt.Completions == nil || !strings.Contains(prompt.Completions(), "sidekick c_side: completed") {
					t.Error("the failed wake did not render the completion")
				}
				return apperror.NewAgentFailure(apperror.AgentClassQuotaExhausted, 429, "quota", "usage limit", nil, 0)
			}
			rt.mu.Unlock()

			c := dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1", Status: "completed"}
			app.OnCompletion(room, c)
			waitFor(t, "the failing wake reaching the agent", func() bool { return failed.Load() > 0 })
			waitIdle(t, app, room)
			app.OnCompletion(room, c)
			time.Sleep(2 * completionBatch)
			if attempts := failed.Load(); attempts != 1 {
				t.Fatalf("wake attempts for one unread batch = %d, want 1", attempts)
			}
			if pending := app.PendingCompletions(room); len(pending) != 1 || pending[0].Key() != c.Key() {
				t.Fatalf("pending after the failed wake = %+v, want the original occurrence", pending)
			}

			rt.mu.Lock()
			rt.beforePrompt = func(_ context.Context) error {
				rt.mu.Lock()
				prompt := rt.prompts[len(rt.prompts)-1]
				rt.mu.Unlock()
				if prompt.Completions == nil || !strings.Contains(prompt.Completions(), "sidekick c_side: completed") {
					t.Error("the next prompt did not render the pending completion")
				}
				return nil
			}
			rt.mu.Unlock()
			if trigger == "owner" {
				if _, err := app.Send(ctx, room, "", "", "continue", nil, appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				// A fresh finish does not bypass the failure hold: the room's
				// last outcome is still the failed wake, so nothing wakes until
				// the owner acts — which then reads the whole pending batch.
				c.Occurrence = "turn:t_2"
				app.OnCompletion(room, c)
				time.Sleep(2 * completionBatch)
				if attempts := failed.Load(); attempts != 1 {
					t.Fatalf("wake attempts while the room is held = %d, want 1", attempts)
				}
				if _, err := app.Send(ctx, room, "", "", "continue", nil, appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}, nil); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, "the next turn acknowledging the completion", func() bool {
				return len(app.PendingCompletions(room)) == 0
			})
		})
	}
}

// A finish reported while a turn runs is not spent on the turn's remaining
// steps: it stays durable through them and the wake after the turn reads it,
// so a call that can still fail never consumes it. No job is queued behind
// the running turn, and the record the model reads is the same shape every
// other system record takes.
func TestCompletionWhileATurnRunsRidesItsHydration(t *testing.T) {
	var app *ConversationApp
	var step, pendingAtSecond atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch step.Add(1) {
		case 1:
			// The exit is reported in the middle of the turn: after the first
			// hydration step, before the second.
			app.OnCompletion("c_ride", dservice.Completion{Source: "session", ID: "77", Status: "exited", Detail: "exit 0"})
			if err := json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
						map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "probe", "arguments": "{}"}},
					}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			}); err != nil {
				http.Error(w, "fixture", http.StatusInternalServerError)
			}
		case 2:
			// The turn's last provider call: what the boundary left pending.
			pendingAtSecond.Store(int32(len(app.PendingCompletions("c_ride"))))
			okHandler(w, r)
		default:
			okHandler(w, r)
		}
	}
	app, _ = fixture(t, handler)
	if _, err := app.Send(t.Context(), "c_ride", "gw1", "m1", "go", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if depth := app.QueueDepth("c_ride"); depth != 0 {
		t.Fatalf("a busy room queued %d jobs behind its turn, want none", depth)
	}
	if got := pendingAtSecond.Load(); got != 1 {
		t.Fatalf("completion pending at the turn's last provider call = %d, want 1 — a mid-turn finish stays durable", got)
	}
	// The turn ended clean: the wake spends the record once.
	waitFor(t, "the post-turn wake reading the record", func() bool {
		return recordsInHistory(t, app, "c_ride") == 1 && len(app.PendingCompletions("c_ride")) == 0
	})
	reminder := completionReminder(t, app, "c_ride")
	if reminder == "" {
		t.Fatal("no turn's hydration carried a completion reminder")
	}
	if !strings.Contains(reminder, "exit 0") || !strings.Contains(reminder, "session 77: exited") {
		t.Fatalf("reminder shape: %s", reminder)
	}
}

// Finishes that land inside the batch window park side by side and spend one
// wake between them: two near exits are one record message naming both, not
// two turns racing each other.
func TestNearCompletionsShareOneWake(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_batch", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	app.OnCompletion("c_batch", dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9"})
	app.OnCompletion("c_batch", dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t2",
		Status: "failed", Detail: "conversationId c_side, no written report"})
	waitFor(t, "the batched wake landing both records", func() bool {
		return recordsInHistory(t, app, "c_batch") == 1 && len(app.PendingCompletions("c_batch")) == 0
	})
	conv, err := app.deps.Convs.Load(ctx, "c_batch")
	if err != nil {
		t.Fatal(err)
	}
	var record string
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeSystem &&
			strings.Contains(m.Content(), "Background completions") {
			record = m.Content()
		}
	}
	for _, want := range []string{"sidekick c_side: completed", "sidekick c_side: failed"} {
		if !strings.Contains(record, want) {
			t.Fatalf("the one wake's record lacks %q: %q", want, record)
		}
	}
	// The detail each finish carries rides the hydration reminder, where the
	// model reads it: both reports' pointers are there, once.
	reminder := completionReminder(t, app, "c_batch")
	for _, want := range []string{"reportSeq 9", "no written report"} {
		if !strings.Contains(reminder, want) {
			t.Fatalf("the wake's reminder lacks %q: %q", want, reminder)
		}
	}
	// And the window is spent: a later finish wakes on its own again.
	app.OnCompletion("c_batch", dservice.Completion{Source: "session", ID: "3", Status: "exited", Detail: "exit 0"})
	waitFor(t, "the next finish's own wake", func() bool {
		return recordsInHistory(t, app, "c_batch") == 2 && len(app.PendingCompletions("c_batch")) == 0
	})
}

// A repeated settlement under the same occurrence is the same record: the
// sidecar's dedupe keeps one, so a replayed finish never spends a second wake.
func TestRepeatedOccurrenceIsOneRecord(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_dedupe", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	c := dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"}
	app.OnCompletion("c_dedupe", c)
	app.OnCompletion("c_dedupe", c)
	app.OnCompletion("c_dedupe", dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t2", Status: "failed"})
	waitFor(t, "the wake landing the distinct records", func() bool {
		return recordsInHistory(t, app, "c_dedupe") == 1 && len(app.PendingCompletions("c_dedupe")) == 0
	})
	conv, err := app.deps.Convs.Load(ctx, "c_dedupe")
	if err != nil {
		t.Fatal(err)
	}
	var record string
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeSystem &&
			strings.Contains(m.Content(), "Background completions") {
			record = m.Content()
		}
	}
	// The replayed turn:t1 parked once; turn:t2 is the second line — two
	// records, not three.
	if n := strings.Count(record, "sidekick c_side:"); n != 2 {
		t.Fatalf("record lines = %d, want the two distinct finishes: %q", n, record)
	}
}

// assertNoWake waits out the batch window and checks that the room kept no
// pending finish, wrote no completions record, and queued no turn.
func assertNoWake(t *testing.T, app *ConversationApp, convID string) {
	t.Helper()
	time.Sleep(300 * time.Millisecond) // the batch window is 100 ms
	if got := app.PendingCompletions(convID); len(got) != 0 {
		t.Fatalf("an acknowledged finish is still pending: %+v", got)
	}
	if n := recordsInHistory(t, app, convID); n != 0 {
		t.Fatalf("an acknowledged finish woke the room: %d records", n)
	}
	if depth := app.QueueDepth(convID); depth != 0 {
		t.Fatalf("an acknowledged finish queued %d turns", depth)
	}
}

// A finish a tool result already returned is acknowledged inside the batch
// window, so no wake spends a turn on it. The same holds whichever side of
// publication the acknowledgement lands on.
func TestAcknowledgedFinishNeverWakesTheRoom(t *testing.T) {
	c := dservice.Completion{Source: "session", ID: "5151", Status: "exited", Detail: "exit 0"}
	t.Run("publication first", func(t *testing.T) {
		app, _ := fixture(t, okHandler)
		if _, err := app.Send(t.Context(), "c_pub", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
		app.OnCompletion("c_pub", c)
		app.AcknowledgeCompletions("c_pub", []dservice.Completion{c})
		assertNoWake(t, app, "c_pub")
	})
	t.Run("acknowledgement first", func(t *testing.T) {
		app, _ := fixture(t, okHandler)
		if _, err := app.Send(t.Context(), "c_ack", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
		app.AcknowledgeCompletions("c_ack", []dservice.Completion{c})
		app.OnCompletion("c_ack", c)
		assertNoWake(t, app, "c_ack")
	})
}

// Every origin kind answers one question at the door: did a message from
// outside start this turn? The harness's own turns — completion wakes,
// system events, automatic continuations, agent runs — leave the wake
// budget and a pending continuation alone; every other kind resets both,
// through Send, Enqueue, and QueueInput alike. The provider reads the
// marks while the turn runs: the idle hook after it clears a continuation
// mark that no longer applies, so a read after the turn would see the
// wrong answer.
func TestMachineTurnOriginsKeepTheWakeBudget(t *testing.T) {
	for _, via := range []string{"send", "enqueue", "queue"} {
		for _, tc := range []struct {
			kind    enum.TurnOriginKind
			machine bool
		}{
			{enum.TurnOriginWeb, false},
			{enum.TurnOriginChannel, false},
			{enum.TurnOriginAutomation, false},
			{enum.TurnOriginConversation, false},
			{enum.TurnOriginBoard, false},
			{enum.TurnOriginCompletion, true},
			{enum.TurnOriginEvent, true},
			{enum.TurnOriginContinue, true},
			{enum.TurnOriginAgent, true},
		} {
			if via == "queue" && tc.kind != enum.TurnOriginWeb {
				// The queue endpoint is the owner's own send; only the
				// web kind goes through it here.
				continue
			}
			t.Run(via+"/"+tc.kind.String(), func(t *testing.T) {
				convID := "c_" + via + "_" + tc.kind.String()
				var app *ConversationApp
				var mu sync.Mutex
				var budget int
				var continuing, ran bool
				handler := func(w http.ResponseWriter, r *http.Request) {
					app.mu.Lock()
					b := app.machineTurns[convID]
					app.mu.Unlock()
					mu.Lock()
					budget, continuing, ran = b, app.Continuing(convID), true
					mu.Unlock()
					okHandler(w, r)
				}
				if via == "queue" {
					app, _, _ = durableFixtureAt(t, t.TempDir(), handler)
				} else {
					app, _ = fixture(t, handler)
				}
				ctx := t.Context()
				// The room already had one finished web turn and is idle.
				// It is seeded in the store rather than by a send, so no
				// worker ever ran for it: an in-flight idle hook from an
				// earlier turn would drop the continuation mark below
				// before the turn under test could read it.
				conv, err := aggregate.NewConversation(convID)
				if err != nil {
					t.Fatal(err)
				}
				conv.SetProviderID("gw1")
				conv.SetModelID("m1")
				seedIn, err := entity.NewUserMessage(valueobject.UserInput{Text: "seed", Origin: enum.TurnOriginWeb})
				if err != nil {
					t.Fatal(err)
				}
				conv.Append(seedIn)
				seedOut, err := entity.NewMessage(enum.RoleAssistant, "pong")
				if err != nil {
					t.Fatal(err)
				}
				seedOut.SetFinishReason(enum.FinishReasonStop)
				conv.Append(seedOut)
				if err := app.deps.Convs.Save(ctx, conv); err != nil {
					t.Fatal(err)
				}
				persistMessages(t, app, convID, conv)
				app.mu.Lock()
				app.machineTurns[convID] = maxMachineTurns
				app.continuePending[convID] = true
				app.mu.Unlock()
				mu.Lock()
				budget, continuing, ran = 0, false, false
				mu.Unlock()

				text := "turn " + tc.kind.String()
				opts := appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: tc.kind}}
				switch tc.kind {
				case enum.TurnOriginChannel:
					admitEverySender(t, app)
					opts.Chat = ownerPrivateChat()
				case enum.TurnOriginAutomation:
					d := valueobject.NewAutomationDispatch("au_1", "nightly")
					opts.Dispatch = &d
					opts.AutomationWorkspace = t.TempDir()
				case enum.TurnOriginBoard:
					d := valueobject.NewBoardDispatch("tk_1", "#1", "Ticket", "p_1", valueobject.OwnerActor())
					opts.Dispatch = &d
				case enum.TurnOriginConversation:
					r := valueobject.NewRelay("c_from", "lion", "ask")
					opts.Relay = &r
					if via == "send" {
						// A relayed send into an existing room must carry the
						// line the accepting path wrote — the same record
						// Enqueue writes for it.
						record, err := app.persistAcceptedLine(ctx, convID, valueobject.UserInput{
							Text: text, Relay: &r, Origin: enum.TurnOriginConversation,
						}, false, "")
						if err != nil {
							t.Fatal(err)
						}
						opts.AcceptedRecord = record
					}
				case enum.TurnOriginEvent:
					ev := valueobject.NewSystemEvent("k1", "disk", enum.EventRoutine, "disk is full")
					opts.Event = &ev
				}
				switch via {
				case "send":
					if _, err := app.Send(ctx, convID, "gw1", "m1", text, nil, opts, nil); err != nil {
						t.Fatal(err)
					}
				case "enqueue":
					if _, err := app.Enqueue(ctx, convID, "gw1", "m1", text, nil, opts); err != nil {
						t.Fatal(err)
					}
				default:
					id, err := valueobject.NewID("in", "")
					if err != nil {
						t.Fatal(err)
					}
					if _, created, err := app.QueueInput(ctx, convID, "gw1", "m1", text, nil, opts, id.String()); err != nil || !created {
						t.Fatalf("QueueInput created=%v err=%v, want a new acceptance", created, err)
					}
				}
				waitIdle(t, app, convID)
				mu.Lock()
				defer mu.Unlock()
				if !ran {
					t.Fatal("the turn never reached the provider")
				}
				wantBudget := 0
				if tc.machine {
					wantBudget = maxMachineTurns
				}
				if budget != wantBudget {
					t.Fatalf("%s turn left wake budget %d, want %d", tc.kind, budget, wantBudget)
				}
				if continuing != tc.machine {
					t.Fatalf("%s turn left a pending continuation %v, want %v", tc.kind, continuing, tc.machine)
				}
			})
		}
	}
}

// An event turn the harness started — a NusaBoss heartbeat, say — is a
// machine turn like a completion wake: it must not refill the wake budget
// the cap already spent, and the completion behind it must keep waiting
// for a turn with a message from outside.
func TestEventTurnDoesNotRefillTheWakeBudget(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_event_cap", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	// Three completions spend the budget, one record at a time.
	for i, id := range []string{"1", "2", "3"} {
		app.OnCompletion("c_event_cap", dservice.Completion{Source: "session", ID: id, Status: "exited", Detail: "exit 0"})
		waitFor(t, "the wake turn reading "+id, func() bool {
			return len(app.PendingCompletions("c_event_cap")) == 0
		})
		if n := recordsInHistory(t, app, "c_event_cap"); n != i+1 {
			t.Fatalf("after %d records the room read %d wake messages, want %d", i+1, n, i+1)
		}
	}
	// The event turn goes through Send and finishes; the budget stays spent.
	if _, err := app.Send(ctx, "c_event_cap", "gw1", "m1", "tick", nil, appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "heartbeat"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	// A new completion arrives: it must stay pending, and no wake runs.
	app.OnCompletion("c_event_cap", dservice.Completion{Source: "session", ID: "4", Status: "exited", Detail: "exit 0"})
	time.Sleep(300 * time.Millisecond)
	if n := recordsInHistory(t, app, "c_event_cap"); n != maxMachineTurns {
		t.Fatalf("the event turn refilled the wake budget: %d wake turns, want %d", n, maxMachineTurns)
	}
	if got := app.PendingCompletions("c_event_cap"); len(got) != 1 || got[0].ID != "4" {
		t.Fatalf("the record after the event turn was lost: %+v", got)
	}
	// A web turn reads the waiting record as its own hydration; the
	// completion after that wakes the room again.
	if _, err := app.Send(ctx, "c_event_cap", "gw1", "m1", "carry on", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if pending := app.PendingCompletions("c_event_cap"); len(pending) != 0 {
		t.Fatalf("the owner turn did not read the waiting record: %+v", pending)
	}
	app.OnCompletion("c_event_cap", dservice.Completion{Source: "session", ID: "5", Status: "exited", Detail: "exit 0"})
	waitFor(t, "the wake after the owner turn reading its record", func() bool {
		return recordsInHistory(t, app, "c_event_cap") == maxMachineTurns+1 &&
			len(app.PendingCompletions("c_event_cap")) == 0
	})
	waitIdle(t, app, "c_event_cap")
}

// A retried POST /inputs is a dedupe hit on the input id, not a second
// owner message: the wake budget is noted once, when the acceptance is
// new — the retry answers created=false before that point is reached.
func TestRetriedQueueInputCountsOnce(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_qretry", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, "c_qretry")
	inputID, err := valueobject.NewID("in", "")
	if err != nil {
		t.Fatal(err)
	}
	opts := appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}
	if _, created, err := app.QueueInput(ctx, "c_qretry", "gw1", "m1", "queued words", nil, opts, inputID.String()); err != nil || !created {
		t.Fatalf("QueueInput created=%v err=%v, want a new acceptance", created, err)
	}
	waitIdle(t, app, "c_qretry")
	// The budget is spent; the retried POST must leave it spent.
	app.mu.Lock()
	app.machineTurns["c_qretry"] = maxMachineTurns
	app.mu.Unlock()
	if _, created, err := app.QueueInput(ctx, "c_qretry", "gw1", "m1", "queued words", nil, opts, inputID.String()); err != nil {
		t.Fatal(err)
	} else if created {
		t.Fatal("a retried input id was accepted again")
	}
	app.mu.Lock()
	budget := app.machineTurns["c_qretry"]
	app.mu.Unlock()
	if budget != maxMachineTurns {
		t.Fatalf("the retried input refilled the wake budget: %d, want %d", budget, maxMachineTurns)
	}
}
