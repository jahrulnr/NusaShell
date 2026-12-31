package appconversation

import (
	"context"
	"encoding/json"
	"io"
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
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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

// restartBlockTool is the running tool a restart cuts: it starts, produces
// nothing, and returns the cancellation its caller imposed.
type restartBlockTool struct {
	schema  valueobject.ToolSchema
	started chan struct{}
	once    sync.Once
}

func newRestartBlockTool(t *testing.T) *restartBlockTool {
	t.Helper()
	schema, err := valueobject.NewToolSchema("exec", "run a command",
		json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`),
		true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return &restartBlockTool{schema: schema, started: make(chan struct{})}
}

func (tool *restartBlockTool) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *restartBlockTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	tool.once.Do(func() { close(tool.started) })
	<-ctx.Done()
	return dservice.ToolResult{}, ctx.Err()
}

// seedToolCutInterruptedRoom writes the restart shape a turn leaves when the
// cut lands while a tool is running: the assistant step keeps the provider's
// tool_calls finish reason, and the terminal interrupted output arrives as a
// later patch record.
func seedToolCutInterruptedRoom(t *testing.T, app *ConversationApp, convID string, cause enum.InterruptCause, at time.Time) {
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
	reply, err := entity.NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	reply.SetFinishReason(enum.FinishReasonToolCalls)
	call, err := entity.NewToolCall("call_1", "exec", `{"command":"sleep 30"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := reply.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	conv.Append(reply)
	conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: at})
	conv.SetAutoContinue(enum.AutoContinueOn)
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	persistMessages(t, app, convID, conv)
	call.SetOutput("interrupted by a nusashell restart")
	call.SetFailed(true)
	if err := app.deps.Convs.UpdateToolCallOutput(t.Context(), convID, call); err != nil {
		t.Fatal(err)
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

// A reply that settled with no answer still owes a continuation — the
// budget was spent before the answer, not refused — and the nudge says so
// instead of borrowing the network's words.
func TestContinueNoAnswerNudgeNamesTheMissingAnswer(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedInterruptedRoom(t, app, "c_noanswer", enum.InterruptCauseNoAnswer, time.Now().Add(-time.Minute), "reply")

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation turn", func() bool { return hits.Load() == 1 })

	nudges := harnessNudges(t, app, "c_noanswer")
	if len(nudges) != 1 || !strings.Contains(nudges[0], "after the model gave no answer") || !strings.HasPrefix(nudges[0], "[Continued by NusaShell") {
		t.Fatalf("nudge = %v", nudges)
	}
	for _, nudge := range nudges {
		if strings.Contains(nudge, "network drop") {
			t.Fatalf("no-answer nudge blames the network: %q", nudge)
		}
	}
}

// A death-cut reply nudges with the same word the tool stamps carry — died,
// not a guess at crash or power loss.
func TestContinueDiedNudgeNamesTheDeath(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedInterruptedRoom(t, app, "c_diednudge", enum.InterruptCauseDied, time.Now().Add(-time.Minute), "reply")

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation turn", func() bool { return hits.Load() == 1 })

	nudges := harnessNudges(t, app, "c_diednudge")
	if len(nudges) != 1 || !strings.Contains(nudges[0], "after the server died") {
		t.Fatalf("nudge = %v", nudges)
	}
}

// No clock reads anywhere in the predicate: a cut days old still owes its
// continuation — downtime the harness was dead for is not staleness. The
// crash-loop budget, not a window, is the bound.
func TestContinueIgnoresCutAge(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))

	seedInterruptedRoom(t, app, "c_old", enum.InterruptCauseRestart, time.Now().Add(-7*24*time.Hour), "reply")
	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation of a week-old cut", func() bool { return hits.Load() == 1 })
}

// The crash-loop budget is the only bound: a chain that already spent its
// ten automatic continuations is refused, however the interruption reads.
func TestContinueChainBudgetRefuses(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))

	conv, err := aggregate.NewConversation("c_spent")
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
	reply, err := entity.NewMessage(enum.RoleAssistant, "half an ans")
	if err != nil {
		t.Fatal(err)
	}
	reply.SetFinishReason(enum.FinishReasonInterrupted)
	conv.Append(reply)
	conv.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseDied, At: time.Now().Add(-time.Minute)})
	conv.SetAutoContinue(enum.AutoContinueOn)
	conv.SetContinueChain(aggregate.ContinueChainLimit)
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	persistMessages(t, app, "c_spent", conv)

	app.ContinueSweep(t.Context())
	time.Sleep(300 * time.Millisecond)
	if got := hits.Load(); got != 0 {
		t.Fatalf("a budget-spent chain posted %d turns", got)
	}

	// One below the limit still continues: the gate is the limit itself.
	conv2, err := aggregate.NewConversation("c_almost")
	if err != nil {
		t.Fatal(err)
	}
	conv2.SetProviderID("gw1")
	conv2.SetModelID("m1")
	u2, _ := entity.NewMessage(enum.RoleUser, "the prompt")
	conv2.Append(u2)
	r2, _ := entity.NewMessage(enum.RoleAssistant, "half")
	r2.SetFinishReason(enum.FinishReasonInterrupted)
	conv2.Append(r2)
	conv2.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseDied, At: time.Now().Add(-time.Minute)})
	conv2.SetAutoContinue(enum.AutoContinueOn)
	conv2.SetContinueChain(aggregate.ContinueChainLimit - 1)
	if err := app.deps.Convs.Save(t.Context(), conv2); err != nil {
		t.Fatal(err)
	}
	persistMessages(t, app, "c_almost", conv2)

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation one below the limit", func() bool { return hits.Load() == 1 })
}

// The budget cannot be dodged: the chain is spent durably before the
// continuation's first response arrives, so a death inside the continued
// turn is already counted. The next turn start clears the interruption
// record by design (running replaces interrupted), and the fresh record a
// later death synthesizes carries attempted=false — the persisted chain is
// the only memory the loop cannot shed. The same run sees the honest end:
// a continuation that completes resets the chain to zero.
func TestContinueChainSpentBeforeReply(t *testing.T) {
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
	seedInterruptedRoom(t, app, "c_loop", enum.InterruptCauseDied, time.Now().Add(-time.Minute), "reply")
	// The crash loop so far: one continuation short of the limit.
	seeded, err := app.deps.Convs.Load(t.Context(), "c_loop")
	if err != nil {
		t.Fatal(err)
	}
	seeded.SetContinueChain(aggregate.ContinueChainLimit - 1)
	if err := app.deps.Convs.Save(t.Context(), seeded); err != nil {
		t.Fatal(err)
	}

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation post", func() bool { return hits.Load() == 1 })

	// Mid-flight — the model has not answered, the turn could still die
	// right here — the stored chain already counts this continuation.
	stored, err := app.deps.Convs.Load(t.Context(), "c_loop")
	if err != nil {
		t.Fatal(err)
	}
	if stored.ContinueChain() != aggregate.ContinueChainLimit {
		t.Fatalf("chain mid-flight = %d, want %d spent before the reply", stored.ContinueChain(), aggregate.ContinueChainLimit)
	}

	close(gate)
	waitFor(t, "the continuation outcome", func() bool {
		conv, err := app.deps.Convs.Load(t.Context(), "c_loop")
		return err == nil && conv.Terminal() == "completed"
	})
	done, err := app.deps.Convs.Load(t.Context(), "c_loop")
	if err != nil {
		t.Fatal(err)
	}
	if done.ContinueChain() != 0 {
		t.Fatalf("chain after completion = %d, want the reset to 0", done.ContinueChain())
	}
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

// A turn cut while its tool ran is continuable once every origin call has a
// terminal output: Resume cannot implicitly execute that call again, so the
// boot sweep may spend the room's one continuation. The tail needs no nudge —
// the model has not answered after the tool results it can already read.
func TestContinueSweepToolCutTailContinuesWithoutNudge(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedToolCutInterruptedRoom(t, app, "c_toolcut", enum.InterruptCauseRestart, time.Now().Add(-time.Minute))

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation turn", func() bool { return hits.Load() == 1 })
	if n := harnessNudges(t, app, "c_toolcut"); len(n) != 0 {
		t.Fatalf("tool-cut tail got a nudge: %v", n)
	}
}

// End-to-end restart shape: the first process's worker is terminated while
// its tool blocks, the store keeps the interrupted output, and a fresh app
// over the same directory spends the automatic continuation on its boot
// sweep. The second provider call is the proof — the interrupted tool is
// evidence in history, not work the harness executes again.
func TestRestartedToolCutTurnAutoContinuesAfterReboot(t *testing.T) {
	dir := t.TempDir()
	var hits atomic.Int32
	var bodiesMu sync.Mutex
	var bodies []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodiesMu.Lock()
		bodies = append(bodies, string(body))
		n := len(bodies)
		bodiesMu.Unlock()
		hits.Add(1)
		if n == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
						map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "exec", "arguments": `{"command":"sleep 30"}`}},
					}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "continued"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}
	first, _ := fixtureAt(t, dir, handler, nil)
	tool := newRestartBlockTool(t)
	first.mu.Lock()
	bundle, ok := first.deps.Environments[enum.EnvironmentLocal].(appjob.EnvironmentBundle)
	if !ok {
		first.mu.Unlock()
		t.Fatal("the local fixture driver is not an EnvironmentBundle")
	}
	if bundle.Tools == nil {
		bundle.Tools = map[string]dservice.Tool{}
	}
	bundle.Tools["exec"] = tool
	first.deps.Environments[enum.EnvironmentLocal] = bundle
	first.mu.Unlock()

	sendResult := make(chan error, 1)
	go func() {
		_, err := first.Send(t.Context(), "c_reboot", "gw1", "m1", "run it", nil, appjob.SendOptions{}, nil)
		sendResult <- err
	}()
	select {
	case <-tool.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the tool never started")
	}
	shutdownCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := first.Shutdown(shutdownCtx); err != nil {
		t.Fatal(err)
	}
	if err := <-sendResult; err == nil {
		t.Fatal("the restart-cut send returned nil")
	}

	conv, err := first.deps.Convs.Load(t.Context(), "c_reboot")
	if err != nil {
		t.Fatal(err)
	}
	last := conv.Last()
	if last == nil || last.FinishReason() != enum.FinishReasonToolCalls || len(last.ToolCalls()) != 1 {
		t.Fatalf("stored tail = %+v, want one tool-call step", last)
	}
	if got := last.ToolCalls()[0].Output(); got != "interrupted by a nusashell restart" {
		t.Fatalf("stored tool output = %q, want the restart marker", got)
	}
	interruption, ok := conv.Interruption()
	if !ok || interruption.Cause != enum.InterruptCauseRestart {
		t.Fatalf("interruption = %+v, %v; want restart", interruption, ok)
	}
	conv.SetAutoContinue(enum.AutoContinueOn)
	if err := first.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	second, _ := fixtureAt(t, dir, handler, nil)
	second.ContinueSweep(t.Context())
	waitFor(t, "the automatic continuation after reboot", func() bool { return hits.Load() == 2 })
	waitFor(t, "the continuation outcome settling", func() bool {
		conv, err := second.deps.Convs.Load(t.Context(), "c_reboot")
		return err == nil && conv.Terminal() == "completed"
	})
	if n := harnessNudges(t, second, "c_reboot"); len(n) != 0 {
		t.Fatalf("tool-cut continuation wrote a nudge: %v", n)
	}
	bodiesMu.Lock()
	defer bodiesMu.Unlock()
	if len(bodies) != 2 || !strings.Contains(bodies[1], "interrupted by a nusashell restart") {
		t.Fatalf("continuation request did not carry the interrupted tool evidence: %v", bodies)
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
// orphan tool call on a recorded interruption, missing provider, permission off.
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
