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
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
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
				if _, err := app.Send(ctx, room, "", "", "continue", nil, appjob.SendOptions{}, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				c.Occurrence = "turn:t_2"
				app.OnCompletion(room, c)
			}
			waitFor(t, "the next turn acknowledging the completion", func() bool {
				return len(app.PendingCompletions(room)) == 0
			})
		})
	}
}

// A finish reported while a turn runs rides that turn's next hydration step: no
// job is queued behind the running turn, and the record the model reads is the
// same shape every other system record takes.
func TestCompletionWhileATurnRunsRidesItsHydration(t *testing.T) {
	var app *ConversationApp
	var step atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		if step.Add(1) == 1 {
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
			return
		}
		okHandler(w, r)
	}
	app, _ = fixture(t, handler)
	if _, err := app.Send(t.Context(), "c_ride", "gw1", "m1", "go", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if depth := app.QueueDepth("c_ride"); depth != 0 {
		t.Fatalf("a busy room queued %d jobs behind its turn, want none", depth)
	}
	if n := recordsInHistory(t, app, "c_ride"); n != 0 {
		t.Fatalf("the record spent %d wake turns, want none", n)
	}
	if pending := app.PendingCompletions("c_ride"); len(pending) != 0 {
		t.Fatalf("the running turn did not read the record: %+v", pending)
	}
	reminder := completionReminder(t, app, "c_ride")
	if reminder == "" {
		t.Fatal("the running turn's hydration carried no completion reminder")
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
