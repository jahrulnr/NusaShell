package appcontrol

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// spawnWorker runs a lifecycle=worker spawn against c_self and returns the
// result or the refusal.
func spawnWorker(t *testing.T, app *App, in SpawnInput) (map[string]any, error) {
	t.Helper()
	in.Lifecycle = "worker"
	return app.Spawn(context.Background(), "c_self", in)
}

func TestSpawnWorkerMarksTheRoomAndItsTurn(t *testing.T) {
	app, rooms, turns := setup(t)
	out, err := spawnWorker(t, app, SpawnInput{Prompt: "scan the repo", Group: "audit", Notify: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	id := out["threadId"].(string)
	// The room's own record carries the worker relation.
	info, err := rooms.Info(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if info.WorkerOf != "c_self" || info.WorkerGroup != "audit" || info.WorkerEnvelope != enum.WorkerEnvelopeRead || !info.WorkerNotify {
		t.Fatalf("worker info = %+v", info)
	}
	// The first turn ran under the worker options.
	select {
	case r := <-turns.runs:
		if r.opts.WorkerOf != "c_self" || r.opts.WorkerGroup != "audit" || r.opts.WorkerEnvelope != enum.WorkerEnvelopeRead || !r.opts.WorkerNotify {
			t.Fatalf("turn opts = %+v", r.opts)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the worker's first turn never ran")
	}
}

// The relay flag marks a parent→worker prompt as the task: a worker spawn's
// first prompt carries it, an ordinary thread spawn's does not, and of the
// parent's later sends only the ones aimed at its own worker carry it.
func TestWorkerRelayMarksTheParentsPrompt(t *testing.T) {
	app, rooms, turns := setup(t)
	ctx := context.Background()

	out, err := spawnWorker(t, app, SpawnInput{Prompt: "scan the repo"})
	if err != nil {
		t.Fatal(err)
	}
	if out["threadId"] == "" {
		t.Fatalf("worker spawn = %+v", out)
	}
	select {
	case r := <-turns.runs:
		if r.relay == nil || !r.relay.Worker || r.relay.ID != "c_self" {
			t.Fatalf("worker spawn relay = %+v, want the parent's task record", r.relay)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the worker's first turn never ran")
	}

	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "just chat"}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-turns.runs:
		if r.relay == nil || r.relay.Worker {
			t.Fatalf("thread spawn relay = %+v, want Worker clear", r.relay)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the thread's first turn never ran")
	}

	rooms.infos = append(rooms.infos, repository.ConversationInfo{ID: "w_task", WorkerOf: "c_self"})
	if _, err := app.Send(ctx, "c_self", SendInput{Thread: "w_task", Text: "also check the tests"}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-turns.runs:
		if r.conv != "w_task" || r.relay == nil || !r.relay.Worker {
			t.Fatalf("parent send ran %+v, want a worker relay", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the parent's send never ran")
	}
	if _, err := app.Send(ctx, "c_other", SendInput{Thread: "w_task", Text: "unrelated room"}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-turns.runs:
		if r.conv != "w_task" || r.relay == nil || r.relay.Worker {
			t.Fatalf("unrelated send ran %+v, want Worker clear", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the unrelated send never ran")
	}
}

// A successful worker spawn tells the parent's open tab through the
// roomChanged hook — once, with the parent's id. A thread spawn and a
// refused worker spawn notify nothing.
func TestWorkerSpawnNotifiesTheParentRoom(t *testing.T) {
	app, _, _ := setup(t)
	var changed []string
	app.OnRoomChanged(func(convID string) { changed = append(changed, convID) })

	if _, err := app.Spawn(context.Background(), "c_self", SpawnInput{Prompt: "plain thread"}); err != nil {
		t.Fatal(err)
	}
	if len(changed) != 0 {
		t.Fatalf("a thread spawn notified %v", changed)
	}

	if _, err := spawnWorker(t, app, SpawnInput{Prompt: "scan the repo"}); err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || changed[0] != "c_self" {
		t.Fatalf("worker spawn notified %v, want exactly [c_self]", changed)
	}
}

func TestRefusedWorkerSpawnDoesNotNotify(t *testing.T) {
	app, rooms, turns := setupSteer(t, nil, nil, &fakeSteers{})
	app.workers = WorkerCaps{MaxConcurrent: 1}
	rooms.infos = append(rooms.infos, repository.ConversationInfo{ID: "w_live", WorkerOf: "c_self"})
	turns.setBusy("w_live")
	var changed []string
	app.OnRoomChanged(func(convID string) { changed = append(changed, convID) })

	if _, err := spawnWorker(t, app, SpawnInput{Prompt: "x"}); err == nil {
		t.Fatal("an over-cap worker spawn succeeded")
	}
	if len(changed) != 0 {
		t.Fatalf("a refused spawn notified %v", changed)
	}
}

func TestSpawnWorkerRefusesAgentRuntime(t *testing.T) {
	app, _, _ := setup(t)
	if _, err := spawnWorker(t, app, SpawnInput{Prompt: "x", Agent: "claude"}); err == nil || !strings.Contains(err.Error(), "provider runtime") {
		t.Fatalf("agent worker err = %v", err)
	}
}

func TestSpawnWorkerValidatesLifecycleAndEnvelope(t *testing.T) {
	app, _, _ := setup(t)
	if _, err := app.Spawn(context.Background(), "c_self", SpawnInput{Prompt: "x", Lifecycle: "swarm"}); err == nil || !strings.Contains(err.Error(), "lifecycle") {
		t.Fatalf("bad lifecycle err = %v", err)
	}
	if _, err := spawnWorker(t, app, SpawnInput{Prompt: "x", Envelope: "admin"}); err == nil || !strings.Contains(err.Error(), "envelope") {
		t.Fatalf("bad envelope err = %v", err)
	}
}

func TestWorkerCapsPerTurn(t *testing.T) {
	app, _, turns := setupSteer(t, nil, nil, &fakeSteers{})
	app.workers = WorkerCaps{MaxPerTurn: 1}
	turns.active = map[string][2]string{"c_self": {"turn-1", "send"}}
	if _, err := spawnWorker(t, app, SpawnInput{Prompt: "one"}); err != nil {
		t.Fatal(err)
	}
	if _, err := spawnWorker(t, app, SpawnInput{Prompt: "two"}); err == nil || !strings.Contains(err.Error(), "workers.max_per_turn") {
		t.Fatalf("second spawn err = %v", err)
	}
	// A new turn budgets fresh.
	turns.active["c_self"] = [2]string{"turn-2", "send"}
	if _, err := spawnWorker(t, app, SpawnInput{Prompt: "three"}); err != nil {
		t.Fatalf("spawn under a new turn = %v", err)
	}
}

func TestWorkerCapsConcurrent(t *testing.T) {
	app, rooms, turns := setupSteer(t, nil, nil, &fakeSteers{})
	app.workers = WorkerCaps{MaxConcurrent: 1}
	rooms.infos = append(rooms.infos, repository.ConversationInfo{ID: "w_live", WorkerOf: "c_self"})
	turns.setBusy("w_live")
	if _, err := spawnWorker(t, app, SpawnInput{Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "workers.max_concurrent") {
		t.Fatalf("over-cap spawn err = %v", err)
	}
}

func TestWorkerSettledDeliversOnceWithOutcomeAndClosing(t *testing.T) {
	q := &fakeQueue{}
	app, rooms, _ := setupWith(t, q, nil)
	rooms.infos = append(rooms.infos, repository.ConversationInfo{ID: "w_done", Title: "Scanner", WorkerOf: "c_self", WorkerGroup: "audit"})
	rooms.add("w_done", enum.RoleUser, "scan it")
	rooms.add("w_done", enum.RoleAssistant, "scan complete: 3 findings")

	app.WorkerSettled("w_done", nil, false)
	app.WorkerSettled("w_done", nil, false) // a repeated hook must not deliver twice
	deadline := time.After(2 * time.Second)
	for {
		q.mu.Lock()
		n := len(q.enqueued)
		q.mu.Unlock()
		if n > 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("no settlement reached the parent")
		case <-time.After(5 * time.Millisecond):
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.enqueued) != 1 {
		t.Fatalf("settlements = %d, want exactly 1: %v", len(q.enqueued), q.enqueued)
	}
	text := q.enqueued[0]
	if !strings.Contains(text, "Worker \"Scanner\" (id w_done, lifecycle worker, group audit) settled: completed") || !strings.Contains(text, "scan complete") {
		t.Fatalf("settlement text = %q", text)
	}
	if !q.seenInputs["worker:w_done:settled"] {
		t.Fatal("the settlement did not ride the durable input id")
	}
}

// A worker reports by the fusion report's rule: a textless last reply does not
// hide the text the same work wrote before it, and text from before the latest
// input is never this work's report.
func TestWorkerClosingFollowsTheHandoffReportRule(t *testing.T) {
	app, rooms, _ := setupWith(t, &fakeQueue{}, nil)
	rooms.infos = append(rooms.infos, repository.ConversationInfo{ID: "w_rule", WorkerOf: "c_self"})
	rooms.add("w_rule", enum.RoleUser, "first task")
	rooms.add("w_rule", enum.RoleAssistant, "first report")
	rooms.add("w_rule", enum.RoleUser, "second task")
	if got := app.workerClosing(t.Context(), "w_rule"); got != "(the worker left no closing text)" {
		t.Fatalf("closing = %q, want none before the second task wrote anything", got)
	}
	rooms.add("w_rule", enum.RoleAssistant, "partial result")
	rooms.add("w_rule", enum.RoleAssistant, "")
	if last := rooms.msgs["w_rule"][4]; last.Role() != enum.RoleAssistant || last.Closing() != "" {
		t.Fatalf("fixture: last message = %q %q, want a textless reply", last.Role(), last.Closing())
	}
	if got := app.workerClosing(t.Context(), "w_rule"); got != "partial result" {
		t.Fatalf("closing = %q, want the last text the work wrote", got)
	}
}

func TestWorkerSettledReportsFailureAndCancellation(t *testing.T) {
	q := &fakeQueue{}
	app, rooms, _ := setupWith(t, q, nil)
	rooms.infos = append(rooms.infos,
		repository.ConversationInfo{ID: "w_fail", WorkerOf: "c_self"},
		repository.ConversationInfo{ID: "w_stop", WorkerOf: "c_self"},
	)
	rooms.add("w_fail", enum.RoleAssistant, "partial")
	rooms.add("w_stop", enum.RoleAssistant, "partial")

	app.WorkerSettled("w_fail", errors.New("boom"), false)
	app.WorkerSettled("w_stop", context.Canceled, false)
	deadline := time.After(2 * time.Second)
	for {
		q.mu.Lock()
		n := len(q.enqueued)
		q.mu.Unlock()
		if n >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("settlements = %d, want 2", n)
		case <-time.After(5 * time.Millisecond):
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	var failed, cancelled bool
	for _, e := range q.enqueued {
		failed = failed || strings.Contains(e, "w_fail") || strings.Contains(e, "settled: failed")
		cancelled = cancelled || strings.Contains(e, "settled: cancelled")
	}
	if !failed || !cancelled {
		t.Fatalf("enqueued = %v", q.enqueued)
	}
}

func TestWorkerSettledIgnoresOrdinaryRooms(t *testing.T) {
	q := &fakeQueue{}
	app, _, _ := setupWith(t, q, nil)
	app.WorkerSettled("c_self", nil, false)
	time.Sleep(50 * time.Millisecond)
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.enqueued) != 0 {
		t.Fatalf("an ordinary room settled: %v", q.enqueued)
	}
}

func TestWorkerSettledAfterContinuationSettlesDespitePendingMark(t *testing.T) {
	q := &fakeQueue{}
	app, rooms, _ := setupWith(t, q, nil)
	rooms.infos = append(rooms.infos, repository.ConversationInfo{ID: "w_resumed", WorkerOf: "c_self"})
	rooms.add("w_resumed", enum.RoleAssistant, "resumed report")
	// The attempt is spent but its cleanup has not run yet: the live mark
	// still says continuing while the durable record owes nothing. The
	// continuation's own end must settle now — waiting on the mark would
	// lose the report forever, because no later turn end re-fires the hook.
	rooms.continuing = true

	app.WorkerSettled("w_resumed", nil, true)
	// A non-continuation finish in the same window must still wait on the
	// mark — only the attempt's own end bypasses it.
	app.WorkerSettled("w_resumed", nil, false)

	deadline := time.After(2 * time.Second)
	for {
		q.mu.Lock()
		n := len(q.enqueued)
		q.mu.Unlock()
		if n > 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the continuation's settlement never reached the parent")
		case <-time.After(5 * time.Millisecond):
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.enqueued) != 1 {
		t.Fatalf("settlements = %d, want exactly 1: %v", len(q.enqueued), q.enqueued)
	}
	if !strings.Contains(q.enqueued[0], "settled: completed") {
		t.Fatalf("settlement text = %q", q.enqueued[0])
	}
}

func TestWorkerSettledContinuationStillWaitsWhenOwed(t *testing.T) {
	q := &fakeQueue{}
	app, rooms, _ := setupWith(t, q, nil)
	rooms.infos = append(rooms.infos, repository.ConversationInfo{ID: "w_cutagain", WorkerOf: "c_self"})
	rooms.add("w_cutagain", enum.RoleAssistant, "partial")
	// The attempt's own turn was cut again mid-resume: the stored record
	// owes a fresh continuation, so its end must not settle — the next
	// attempt's end carries the real outcome.
	rooms.owed = true

	app.WorkerSettled("w_cutagain", context.Canceled, true)
	time.Sleep(50 * time.Millisecond)
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.enqueued) != 0 {
		t.Fatalf("a still-owed continuation settled early: %v", q.enqueued)
	}
}
