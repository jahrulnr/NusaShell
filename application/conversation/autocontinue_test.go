package appconversation

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
)

// countingHandler answers every turn request and counts them — a posted
// Resume is observable as one more hit.
func countingHandler(hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}
}

// seedInterruptedRoom writes a provider-bound room whose last turn was cut:
// a user line, then a tail chosen by kind — "reply" is an interrupted
// assistant reply (nudge), "input" an unanswered owner line (plain resume).
func seedInterruptedRoom(t *testing.T, app *ConversationApp, convID string, cause enum.InterruptCause, at time.Time, tail string) {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	user, err := entity.NewMessage(enum.RoleUser, "the prompt")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if tail == "reply" {
		reply, err := entity.NewMessage(enum.RoleAssistant, "half an ans")
		if err != nil {
			t.Fatal(err)
		}
		reply.SetFinishReason(enum.FinishReasonInterrupted)
		conv.Append(reply)
	} else {
		input, err := entity.NewMessage(enum.RoleUser, "the unanswered line")
		if err != nil {
			t.Fatal(err)
		}
		input.SetUserType(enum.LLMUserTypeOrigin)
		conv.Append(input)
	}
	conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: at})
	conv.SetAutoContinue(enum.AutoContinueOn)
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	// Save writes the record; messages land through AppendMessage, the
	// same path a turn uses.
	persistMessages(t, app, convID, conv)
}

func persistMessages(t *testing.T, app *ConversationApp, convID string, conv *aggregate.Conversation) {
	t.Helper()
	for _, m := range conv.Messages() {
		if _, err := app.deps.Convs.AppendMessage(t.Context(), convID, m); err != nil {
			t.Fatal(err)
		}
	}
}

func harnessNudges(t *testing.T, app *ConversationApp, convID string) []string {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness && !strings.HasPrefix(m.Content(), "<system-reminder>") {
			out = append(out, m.Content())
		}
	}
	return out
}

// The boot sweep finds an eligible room, spends the attempt before the
// resume posts, and lands the nudge on an interrupted-reply tail.
func TestContinueSweepContinuesWithNudge(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedInterruptedRoom(t, app, "c_cont", enum.InterruptCauseRestart, time.Now().Add(-time.Minute), "reply")

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation turn", func() bool { return hits.Load() == 1 })

	// The attempt's Attempted flag is spent before the post (the ordering
	// test pins that); a completed continue then clears the interruption
	// record with the rest of the outcome — at-most-once is the hits count.
	nudges := harnessNudges(t, app, "c_cont")
	if len(nudges) != 1 || !strings.Contains(nudges[0], "after a restart") || !strings.HasPrefix(nudges[0], "[Continued by NusaShell") {
		t.Fatalf("nudge = %v", nudges)
	}
	// At-most-once: a second sweep finds the attempt spent.
	app.ContinueSweep(t.Context())
	time.Sleep(200 * time.Millisecond)
	if got := hits.Load(); got != 1 {
		t.Fatalf("second sweep posted %d more turns", got-1)
	}
}

// The window the predicate reads is conversation.auto_continue_window from
// the config file: a cut older than a short configured window is refused,
// and a reloaded wider window lets the same room continue.
func TestContinueWindowFollowsConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"conversation":{"auto_continue_window":"2m"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	app.configPath = cfgPath
	app.configStore = repoconfig.NewLocal()

	seedInterruptedRoom(t, app, "c_win", enum.InterruptCauseRestart, time.Now().Add(-3*time.Minute), "reply")
	app.ContinueSweep(t.Context())
	time.Sleep(300 * time.Millisecond)
	if got := hits.Load(); got != 0 {
		t.Fatalf("a 3-minute-old cut continued under a 2m window (%d turns)", got)
	}

	if err := os.WriteFile(cfgPath, []byte(`{"conversation":{"auto_continue_window":"30m"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation under the wider window", func() bool { return hits.Load() == 1 })
}

// An unanswered-input tail resumes without the nudge — the model has
// nothing to conclude from, so a plain continue is correct.
func TestContinueSweepInputTailNoNudge(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedInterruptedRoom(t, app, "c_in", enum.InterruptCauseTransient, time.Now().Add(-time.Minute), "input")

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation turn", func() bool { return hits.Load() == 1 })
	if n := harnessNudges(t, app, "c_in"); len(n) != 0 {
		t.Fatalf("input tail got a nudge: %v", n)
	}
}

// orderRepo records the moment an attempted interruption is saved, next to
// the handler's own hits — the attempt must reach disk before the post.
type orderRepo struct {
	drepo.Conversation
	events *[]string
	mu     *sync.Mutex
}

func (r orderRepo) Save(ctx context.Context, conv *aggregate.Conversation) error {
	if i, ok := conv.Interruption(); ok && i.Attempted {
		r.mu.Lock()
		*r.events = append(*r.events, "attempted")
		r.mu.Unlock()
	}
	return r.Conversation.Save(ctx, conv)
}

func TestContinueAttemptSavedBeforePost(t *testing.T) {
	var hits atomic.Int32
	var events []string
	var mu sync.Mutex
	app, _ := fixtureWith(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		events = append(events, "post")
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}, func(c drepo.Conversation) drepo.Conversation {
		return orderRepo{Conversation: c, events: &events, mu: &mu}
	})
	seedInterruptedRoom(t, app, "c_ord", enum.InterruptCauseRestart, time.Now().Add(-time.Minute), "reply")

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation turn", func() bool { return hits.Load() == 1 })

	mu.Lock()
	defer mu.Unlock()
	att, post := -1, -1
	for i, e := range events {
		if e == "attempted" && att < 0 {
			att = i
		}
		if e == "post" && post < 0 {
			post = i
		}
	}
	if att < 0 || post < 0 || att > post {
		t.Fatalf("order = %v, want attempted save before the post", events)
	}
}

// blockJob occupies a room's worker without touching its history — the
// gate sees a running job while the tail stays exactly as seeded.
type blockJob struct {
	appjob.Base
	release chan struct{}
}

func (j *blockJob) Execute(execCtx context.Context) error {
	ctx := j.Cancellable(execCtx, nil)
	select {
	case <-j.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A busy worker parks the room as pending; the idle that follows runs it.
func TestContinueWaitsForIdleWorker(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedInterruptedRoom(t, app, "c_busy", enum.InterruptCauseRestart, time.Now().Add(-time.Minute), "reply")

	bj := &blockJob{release: make(chan struct{})}
	bj.Result = make(chan error, 1)
	if _, err := app.post("c_busy", bj); err != nil {
		t.Fatal(err)
	}
	app.ContinueSweep(t.Context())
	if !app.Continuing("c_busy") {
		t.Fatal("eligible-but-busy room was not marked pending")
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("posted while the worker was busy: %d hits", got)
	}
	close(bj.release)
	waitFor(t, "the continuation after idle", func() bool { return hits.Load() == 1 })
}

// An owner send and an explicit resume both cancel a pending mark.
func TestContinuePendingCancelled(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedInterruptedRoom(t, app, "c_cancel", enum.InterruptCauseRestart, time.Now().Add(-time.Minute), "reply")

	bj := &blockJob{release: make(chan struct{})}
	bj.Result = make(chan error, 1)
	if _, err := app.post("c_cancel", bj); err != nil {
		t.Fatal(err)
	}
	app.ContinueSweep(t.Context())
	if !app.Continuing("c_cancel") {
		t.Fatal("room was not pending")
	}
	// An owner resume drops the pending mark outright.
	if err := app.Resume(t.Context(), "c_cancel", "", "", appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	close(bj.release)
	time.Sleep(300 * time.Millisecond)
	if app.Continuing("c_cancel") {
		t.Fatal("pending mark survived an owner resume")
	}
}

// Every gate the engine owns refuses silently: wrong runtime, wrong cause,
// orphan tool call, missing provider, stale window, permission off.
func TestContinueSweepSkips(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	old := time.Now().Add(-time.Minute)

	// Agent room.
	agent, err := aggregate.NewConversation("c_agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.BindAgent("fake"); err != nil {
		t.Fatal(err)
	}
	agent.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: old})
	agent.SetTerminal("interrupted")
	if err := app.deps.Convs.Save(t.Context(), agent); err != nil {
		t.Fatal(err)
	}

	// User cause.
	seedInterruptedRoom(t, app, "c_user", enum.InterruptCauseUser, old, "reply")
	// Stale window — past the 5m default.
	seedInterruptedRoom(t, app, "c_old", enum.InterruptCauseRestart, time.Now().Add(-6*time.Minute), "reply")
	// Permission off.
	conv, err := aggregate.NewConversation("c_off")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	conv.SetAutoContinue(enum.AutoContinueOff)
	conv.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: old})
	conv.SetTerminal("interrupted")
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	// Provider gone — a valid tail so the gate, not the predicate, refuses.
	conv2, err := aggregate.NewConversation("c_gone")
	if err != nil {
		t.Fatal(err)
	}
	conv2.SetProviderID("gone")
	conv2.SetModelID("m1")
	conv2.SetAutoContinue(enum.AutoContinueOn)
	u2, _ := entity.NewMessage(enum.RoleUser, "go")
	conv2.Append(u2)
	r2, _ := entity.NewMessage(enum.RoleAssistant, "half")
	r2.SetFinishReason(enum.FinishReasonInterrupted)
	conv2.Append(r2)
	conv2.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: old})
	conv2.SetTerminal("interrupted")
	if err := app.deps.Convs.Save(t.Context(), conv2); err != nil {
		t.Fatal(err)
	}
	persistMessages(t, app, "c_gone", conv2)
	// Orphan origin tool call on the reply tail.
	conv3, err := aggregate.NewConversation("c_orphan")
	if err != nil {
		t.Fatal(err)
	}
	conv3.SetProviderID("gw1")
	conv3.SetModelID("m1")
	conv3.SetAutoContinue(enum.AutoContinueOn)
	u, _ := entity.NewMessage(enum.RoleUser, "go")
	conv3.Append(u)
	reply, _ := entity.NewMessage(enum.RoleAssistant, "")
	reply.SetFinishReason(enum.FinishReasonInterrupted)
	call, _ := entity.NewToolCall("c1", "run", "{}", enum.TooltypeOrigin)
	reply.AddToolCall(call)
	conv3.Append(reply)
	conv3.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: old})
	conv3.SetTerminal("interrupted")
	if err := app.deps.Convs.Save(t.Context(), conv3); err != nil {
		t.Fatal(err)
	}
	persistMessages(t, app, "c_orphan", conv3)

	app.ContinueSweep(t.Context())
	time.Sleep(300 * time.Millisecond)
	if got := hits.Load(); got != 0 {
		t.Fatalf("ineligible rooms posted %d turns", got)
	}
}

// At most two continuations run at once; the third waits for a slot.
func TestContinueCapTwo(t *testing.T) {
	var hits atomic.Int32
	gate := make(chan struct{})
	app, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-gate
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	})
	for _, id := range []string{"c_cap1", "c_cap2", "c_cap3"} {
		seedInterruptedRoom(t, app, id, enum.InterruptCauseRestart, time.Now().Add(-time.Minute), "reply")
	}

	app.ContinueSweep(t.Context())
	waitFor(t, "two continuations running", func() bool { return hits.Load() == 2 })
	time.Sleep(200 * time.Millisecond)
	if got := hits.Load(); got != 2 {
		t.Fatalf("cap held %d running, want 2", got)
	}
	close(gate)
	waitFor(t, "the third continuation", func() bool { return hits.Load() == 3 })
}

// Two evaluators racing one room — the shape OnIdle takes against the
// cap-release sweep — must produce exactly one attempt: one post, one
// nudge. The active claim, not the predicate's freshness, is the gate.
func TestContinueClaimIsOnce(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedInterruptedRoom(t, app, "c_race", enum.InterruptCauseRestart, time.Now().Add(-time.Minute), "reply")

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 2 {
		wg.Go(func() {
			<-start
			app.continueIfEligible("c_race", nil)
		})
	}
	close(start)
	wg.Wait()

	waitFor(t, "the one continuation", func() bool { return hits.Load() == 1 })
	// A duplicate post would land inside this window.
	time.Sleep(300 * time.Millisecond)
	if got := hits.Load(); got != 1 {
		t.Fatalf("racing evaluators posted %d turns", got)
	}
	if n := len(harnessNudges(t, app, "c_race")); n != 1 {
		t.Fatalf("racing evaluators appended %d nudges", n)
	}
}

// The idle path is the runtime trigger: a room going idle with an
// eligible interruption continues without any sweep.
func TestContinueOnIdleTrigger(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedInterruptedRoom(t, app, "c_idle", enum.InterruptCauseTransient, time.Now().Add(-time.Minute), "input")

	bj := &blockJob{release: make(chan struct{})}
	bj.Result = make(chan error, 1)
	if _, err := app.post("c_idle", bj); err != nil {
		t.Fatal(err)
	}
	close(bj.release)
	waitFor(t, "the idle-triggered continuation", func() bool { return hits.Load() == 1 })
}
