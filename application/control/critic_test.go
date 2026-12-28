package appcontrol

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeCritic is a scripted Critic: every review is recorded, and run answers
// it (a canned review when run is nil).
type fakeCritic struct {
	mu   sync.Mutex
	reqs []appconversation.CritiqueRequest
	run  func(ctx context.Context, req appconversation.CritiqueRequest) (string, error)
}

func (f *fakeCritic) Critique(ctx context.Context, req appconversation.CritiqueRequest) (string, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	run := f.run
	f.mu.Unlock()
	if run == nil {
		return "No findings.", nil
	}
	return run(ctx, req)
}

func (f *fakeCritic) requests() []appconversation.CritiqueRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appconversation.CritiqueRequest(nil), f.reqs...)
}

func (f *fakeCritic) setRun(run func(ctx context.Context, req appconversation.CritiqueRequest) (string, error)) {
	f.mu.Lock()
	f.run = run
	f.mu.Unlock()
}

// setupCriticFusion is setupFusionAggregate with the fusion's critic set
// (provider prov/m2 at effort high) and the fake review use case wired.
func setupCriticFusion(t *testing.T, steers Steers, critic Critic) (*App, *fakeRooms, *fakeTurns, roomSidekicks, *aggregate.Fusion) {
	t.Helper()
	app, rooms, turns, sidekicks, f := setupFusionAggregate(t, steers)
	b, err := valueobject.NewHarnessBinding("prov", "m2")
	if err != nil {
		t.Fatal(err)
	}
	side, err := valueobject.NewFusionSide(b, "high", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.SetCritic(side)
	app.UseCritic(critic)
	return app, rooms, turns, sidekicks, f
}

const criticRuntimeName = "model prov/m2 · effort high"

// plan and result each complete with the critique, the checkpoint, and the
// critic's runtime; a critique over the 32000-byte bound is cut and says so.
func TestCriticCompletesPlanAndResult(t *testing.T) {
	critic := &fakeCritic{}
	app, _, _, _, f := setupCriticFusion(t, &fakeSteers{}, critic)
	ctx := t.Context()

	out, err := app.Critic(ctx, "c_self", CriticInput{Checkpoint: "plan", Message: "review the plan"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "completed" || out["checkpoint"] != "plan" || out["runtime"] != criticRuntimeName || out["critique"] != "No findings." {
		t.Fatalf("plan result = %v", out)
	}
	if _, cut := out["critiqueCut"]; cut {
		t.Fatalf("a short critique carried critiqueCut: %v", out)
	}
	out, err = app.Critic(ctx, "c_self", CriticInput{Checkpoint: "result", Message: "review the diff"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "completed" || out["checkpoint"] != "result" || out["critique"] != "No findings." {
		t.Fatalf("result = %v", out)
	}
	reqs := critic.requests()
	if len(reqs) != 2 {
		t.Fatalf("reviews = %d, want one per checkpoint", len(reqs))
	}
	wantSide := f.Lead()
	_ = wantSide
	criticSide, _ := f.Critic()
	for i, want := range []struct{ checkpoint, message string }{{"plan", "review the plan"}, {"result", "review the diff"}} {
		if reqs[i].Checkpoint != want.checkpoint || reqs[i].Message != want.message ||
			reqs[i].LeadConversationID != "c_self" || reqs[i].Side.Binding() != criticSide.Binding() || reqs[i].Side.Effort() != "high" {
			t.Fatalf("review %d request = %+v, want %s %q of c_self on the critic side", i, reqs[i], want.checkpoint, want.message)
		}
	}

	// A critique past the bound is cut at 32000 bytes on a rune boundary.
	critic.setRun(func(context.Context, appconversation.CritiqueRequest) (string, error) {
		return "a" + strings.Repeat("é", maxCriticCritique), nil
	})
	out, err = app.Critic(ctx, "c_self", CriticInput{Checkpoint: "plan", Message: "a long one"}, false)
	if err != nil {
		t.Fatal(err)
	}
	critique, _ := out["critique"].(string)
	if out["critiqueCut"] != true || len(critique) > maxCriticCritique || len(critique) < maxCriticCritique-4 {
		t.Fatalf("long critique = %d bytes cut=%v, want a cut at the 32000-byte bound", len(critique), out["critiqueCut"])
	}
	for _, r := range critique {
		if r == utf8.RuneError {
			t.Fatalf("the cut split a rune: %q", critique[len(critique)-8:])
		}
	}
}

// A failed review is a result with status failed — never a tool error — so
// the lead's turn goes on with the reason and what to do next.
func TestCriticFailureIsAFailedResult(t *testing.T) {
	critic := &fakeCritic{}
	critic.setRun(func(context.Context, appconversation.CritiqueRequest) (string, error) {
		return "", apperror.New(409, "This agent cannot be a critic: it offers no read-only mode.", nil)
	})
	app, _, _, _, _ := setupCriticFusion(t, &fakeSteers{}, critic)

	out, err := app.Critic(t.Context(), "c_self", CriticInput{Checkpoint: "plan", Message: "review"}, false)
	if err != nil {
		t.Fatalf("a failed review must be a result, not a tool error: %v", err)
	}
	if out["status"] != "failed" || out["checkpoint"] != "plan" || out["runtime"] != criticRuntimeName {
		t.Fatalf("failed result = %v", out)
	}
	if out["error"] != "This agent cannot be a critic: it offers no read-only mode." {
		t.Fatalf("error = %v", out["error"])
	}
	if out["next"] != "Go on without this review and tell the owner that it did not happen, and why." {
		t.Fatalf("next = %v", out["next"])
	}
	if _, ok := out["critique"]; ok {
		t.Fatalf("a failed result carried a critique: %v", out)
	}
}

// A room that leads no fusion and a fusion without a critic both answer the
// same 400; a message needs a valid checkpoint, and a call without a message
// needs a review to wait for.
func TestCriticRefusesAPlainRoomAMessageWithoutCheckpointAndAnEmptyWait(t *testing.T) {
	critic := &fakeCritic{}
	app, _, _, _, _ := setupCriticFusion(t, &fakeSteers{}, critic)
	ctx := t.Context()

	_, err := app.Critic(ctx, "c_other", CriticInput{Checkpoint: "plan", Message: "review"}, false)
	if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Error() != "this fusion has no critic — the owner adds one in Settings → Fusions" {
		t.Fatalf("plain room err = %v", err)
	}

	// A fusion without a critic gets the same refusal.
	noCritic := &fakeCritic{}
	app2, _, _, _, _ := setupFusionAggregate(t, &fakeSteers{})
	app2.UseCritic(noCritic)
	_, err = app2.Critic(ctx, "c_self", CriticInput{Checkpoint: "plan", Message: "review"}, false)
	if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Error() != "this fusion has no critic — the owner adds one in Settings → Fusions" {
		t.Fatalf("no-critic fusion err = %v", err)
	}
	if has, err := app2.FusionHasCritic(ctx, "c_self"); err != nil || has {
		t.Fatalf("FusionHasCritic without a critic = %v, %v", has, err)
	}

	for _, checkpoint := range []string{"", "bogus"} {
		_, err = app.Critic(ctx, "c_self", CriticInput{Checkpoint: checkpoint, Message: "review"}, false)
		if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Error() != "checkpoint is required with a message: plan or result" {
			t.Fatalf("checkpoint %q err = %v", checkpoint, err)
		}
	}
	for _, in := range []CriticInput{{}, {Checkpoint: "plan"}} {
		_, err = app.Critic(ctx, "c_self", in, false)
		if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Error() != "there is no review to wait for — send checkpoint and message to start one" {
			t.Fatalf("empty wait %+v err = %v", in, err)
		}
	}
	if len(critic.requests()) != 0 {
		t.Fatalf("refused calls ran reviews: %+v", critic.requests())
	}
	if has, err := app.FusionHasCritic(ctx, "c_self"); err != nil || !has {
		t.Fatalf("FusionHasCritic = %v, %v, want true", has, err)
	}
}

// One review per lead: a different message while it runs is a 409, and a call
// without a message or repeating the same request joins the running review —
// one review, one answer to every waiter.
func TestCriticJoinsTheRunningReviewAndRefusesADifferentMessage(t *testing.T) {
	critic := &fakeCritic{}
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	critic.setRun(func(_ context.Context, req appconversation.CritiqueRequest) (string, error) {
		started <- struct{}{}
		<-gate
		return "review of " + req.Message, nil
	})
	app, _, _, _, _ := setupCriticFusion(t, &fakeSteers{}, critic)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	type result struct {
		out map[string]any
		err error
	}
	first := make(chan result, 1)
	go func() {
		out, err := app.Critic(ctx, "c_self", CriticInput{Checkpoint: "plan", Message: "one"}, false)
		first <- result{out, err}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first review never started")
	}

	_, err := app.Critic(ctx, "c_self", CriticInput{Checkpoint: "plan", Message: "two"}, false)
	if ae := apperror.As(err); ae.StatusCode() != 409 ||
		ae.Error() != "a review of the plan is still running — call critic without a message to wait for it" {
		t.Fatalf("different message err = %v", err)
	}

	same := make(chan result, 1)
	go func() {
		out, err := app.Critic(ctx, "c_self", CriticInput{Checkpoint: "plan", Message: "one"}, false)
		same <- result{out, err}
	}()
	wait := make(chan result, 1)
	go func() {
		out, err := app.Critic(ctx, "c_self", CriticInput{}, false)
		wait <- result{out, err}
	}()
	// Give the two joining calls their wait before the review finishes: only
	// a call that arrives after the one answer was read finds nothing.
	time.Sleep(150 * time.Millisecond)
	close(gate)

	for name, ch := range map[string]chan result{"first": first, "same request": same, "no message": wait} {
		select {
		case r := <-ch:
			if r.err != nil || r.out["status"] != "completed" || r.out["critique"] != "review of one" {
				t.Fatalf("%s = %v, %v — every waiter reads the one review", name, r.out, r.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s never returned", name)
		}
	}
	if reqs := critic.requests(); len(reqs) != 1 {
		t.Fatalf("reviews = %d, want exactly one", len(reqs))
	}
}

// waitCriticFinished waits for the lead's review to finish while no call
// waits — the state a dropped call leaves behind.
func waitCriticFinished(t *testing.T, app *App, lead string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		app.mu.Lock()
		rev := app.critics[lead]
		finished := rev != nil && rev.finished
		app.mu.Unlock()
		if finished {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the review never finished")
}

// A call the client drops leaves the review running; its finished answer is
// kept and read by the next call that would have joined it, and a different
// message starts a new review and drops the old answer.
func TestCriticDroppedCallIsPickedUpByTheNextCall(t *testing.T) {
	critic := &fakeCritic{}
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	critic.setRun(func(_ context.Context, req appconversation.CritiqueRequest) (string, error) {
		started <- struct{}{}
		<-gate
		return "first review", nil
	})
	app, _, _, _, _ := setupCriticFusion(t, &fakeSteers{}, critic)

	dropCtx, drop := context.WithCancel(t.Context())
	dropped := make(chan error, 1)
	go func() {
		_, err := app.Critic(dropCtx, "c_self", CriticInput{Checkpoint: "plan", Message: "one"}, false)
		dropped <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the review never started")
	}
	drop()
	if err := <-dropped; err == nil {
		t.Fatal("a dropped call returned no error")
	}
	// The review is still running — dropping the call did not kill it.
	if reqs := critic.requests(); len(reqs) != 1 {
		t.Fatalf("reviews = %d, want the one still running", len(reqs))
	}
	close(gate)
	waitCriticFinished(t, app, "c_self")

	// The next call repeating the request reads the kept answer, no re-run.
	out, err := app.Critic(t.Context(), "c_self", CriticInput{Checkpoint: "plan", Message: "one"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "completed" || out["critique"] != "first review" {
		t.Fatalf("kept answer = %v", out)
	}
	if reqs := critic.requests(); len(reqs) != 1 {
		t.Fatalf("reviews = %d, want the kept answer, no second review", len(reqs))
	}

	// A review finishing unread is dropped by a different message, which
	// starts a new review.
	critic.setRun(func(_ context.Context, req appconversation.CritiqueRequest) (string, error) {
		return "answer for " + req.Message, nil
	})
	if out, err := app.Critic(t.Context(), "c_self", CriticInput{Checkpoint: "plan", Message: "kept"}, false); err != nil || out["critique"] != "answer for kept" {
		t.Fatalf("review = %v, %v", out, err)
	}
	// The last call consumed its answer directly; finish one unread by
	// dropping the call.
	dropCtx2, drop2 := context.WithCancel(t.Context())
	go func() {
		_, _ = app.Critic(dropCtx2, "c_self", CriticInput{Checkpoint: "plan", Message: "unread"}, false)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		app.mu.Lock()
		rev := app.critics["c_self"]
		finished := rev != nil && rev.finished
		app.mu.Unlock()
		if finished {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Cancel the dropped waiter (it may already have read the answer).
	drop2()
	out, err = app.Critic(t.Context(), "c_self", CriticInput{Checkpoint: "result", Message: "different"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["critique"] != "answer for different" {
		t.Fatalf("a different message read the old answer: %v", out)
	}
}

// A wait_window release answers "running" with the checkpoint, runtime, the
// waited seconds and the next text; the review keeps running and the next
// call without a message completes it.
func TestCriticReleasesOnItsWindowThenTheNextCallCompletes(t *testing.T) {
	oldWait := criticWait
	criticWait = func(*aggregate.Fusion, bool) (time.Duration, bool) { return 60 * time.Millisecond, false }
	t.Cleanup(func() { criticWait = oldWait })

	critic := &fakeCritic{}
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	critic.setRun(func(context.Context, appconversation.CritiqueRequest) (string, error) {
		started <- struct{}{}
		<-gate
		return "finished after the release", nil
	})
	app, _, _, _, _ := setupCriticFusion(t, &fakeSteers{}, critic)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	out, err := app.Critic(ctx, "c_self", CriticInput{Checkpoint: "plan", Message: "slow review"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "running" || out["released"] != "wait_window" || out["checkpoint"] != "plan" || out["runtime"] != criticRuntimeName {
		t.Fatalf("released = %v, want a running wait_window", out)
	}
	if _, ok := out["waitedSeconds"].(int); !ok {
		t.Fatalf("waitedSeconds missing: %v", out)
	}
	if out["next"] != "The critic is still working. Call critic without a message to keep waiting; the review stops if you end your turn." {
		t.Fatalf("next = %v", out["next"])
	}
	select {
	case <-started:
	default:
		t.Fatal("the review never started")
	}

	close(gate)
	done, err := app.Critic(ctx, "c_self", CriticInput{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if done["status"] != "completed" || done["critique"] != "finished after the release" {
		t.Fatalf("next call = %v, want the completed review", done)
	}
}

// New input reaching the lead releases a critic wait with the same input
// object a sidekick release carries; the review keeps running.
func TestCriticReleasesOnNewInput(t *testing.T) {
	critic := &fakeCritic{}
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	critic.setRun(func(context.Context, appconversation.CritiqueRequest) (string, error) {
		started <- struct{}{}
		<-gate
		return "done", nil
	})
	app, _, _, side, _ := setupCriticFusion(t, &fakeSteers{}, critic)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	time.AfterFunc(250*time.Millisecond, func() { side.arrive("c_self") })
	out, err := app.Critic(ctx, "c_self", CriticInput{Checkpoint: "plan", Message: "review"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "running" || out["released"] != "new_input" {
		t.Fatalf("released = %v, want a running new_input", out)
	}
	input, ok := out["input"].(map[string]any)
	if !ok || input["source"] != "owner" || input["via"] != "queued" || input["count"] != uint64(1) {
		t.Fatalf("input = %v, want the sidekick release's input object", out["input"])
	}
	if out["next"] != "New input from owner reached this thread. Handle it, then call critic without a message to keep waiting; the review stops if you end your turn." {
		t.Fatalf("next = %v", out["next"])
	}
	close(gate)
	if done, err := app.Critic(ctx, "c_self", CriticInput{}, false); err != nil || done["status"] != "completed" {
		t.Fatalf("next call = %v, %v", done, err)
	}
}

// Ending the lead's turn cancels a running review and forgets an unread
// answer: nothing is left to collect.
func TestCriticTurnEndedCancelsAndForgets(t *testing.T) {
	critic := &fakeCritic{}
	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	critic.setRun(func(ctx context.Context, _ appconversation.CritiqueRequest) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		canceled <- struct{}{}
		return "", ctx.Err()
	})
	app, _, _, _, _ := setupCriticFusion(t, &fakeSteers{}, critic)

	waiting := make(chan map[string]any, 1)
	go func() {
		out, _ := app.Critic(t.Context(), "c_self", CriticInput{Checkpoint: "plan", Message: "slow"}, false)
		waiting <- out
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the review never started")
	}
	app.TurnEnded("c_self", nil)
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("TurnEnded did not cancel the review")
	}
	<-waiting
	// Nothing left to collect: a call without a message has no review.
	_, err := app.Critic(t.Context(), "c_self", CriticInput{}, false)
	if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Error() != "there is no review to wait for — send checkpoint and message to start one" {
		t.Fatalf("wait after TurnEnded err = %v", err)
	}

	// A finished answer nobody read is forgotten too: the call was dropped
	// while the review ran, so its answer sat unread until TurnEnded.
	gate := make(chan struct{})
	critic.setRun(func(ctx context.Context, _ appconversation.CritiqueRequest) (string, error) {
		started <- struct{}{}
		select {
		case <-gate:
			return "unread answer", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	dropCtx, drop := context.WithCancel(t.Context())
	droppedCall := make(chan struct{})
	go func() {
		_, _ = app.Critic(dropCtx, "c_self", CriticInput{Checkpoint: "plan", Message: "one"}, false)
		close(droppedCall)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the second review never started")
	}
	drop()
	<-droppedCall
	close(gate)
	waitCriticFinished(t, app, "c_self")
	app.TurnEnded("c_self", nil)
	// The unread answer is gone: a call without a message has nothing.
	_, err = app.Critic(t.Context(), "c_self", CriticInput{}, false)
	if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Error() != "there is no review to wait for — send checkpoint and message to start one" {
		t.Fatalf("wait after TurnEnded err = %v, want nothing to collect", err)
	}
}

// A review still running at the cap fails with the cap's message; the limit
// defaults to twenty minutes.
func TestCriticReviewCapFailsAtTwentyMinutes(t *testing.T) {
	if criticReviewLimit != 20*time.Minute {
		t.Fatalf("criticReviewLimit = %v, want 20 minutes", criticReviewLimit)
	}
	old := criticReviewLimit
	criticReviewLimit = 40 * time.Millisecond
	t.Cleanup(func() { criticReviewLimit = old })

	critic := &fakeCritic{}
	critic.setRun(func(ctx context.Context, _ appconversation.CritiqueRequest) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	app, _, _, _, _ := setupCriticFusion(t, &fakeSteers{}, critic)
	out, err := app.Critic(t.Context(), "c_self", CriticInput{Checkpoint: "plan", Message: "never ends"}, false)
	if err != nil {
		t.Fatalf("a capped review is a failed result, not a tool error: %v", err)
	}
	if out["status"] != "failed" || out["error"] != "the review took longer than 20 minutes" {
		t.Fatalf("capped review = %v", out)
	}
	if out["next"] != "Go on without this review and tell the owner that it did not happen, and why." {
		t.Fatalf("next = %v", out["next"])
	}
}
