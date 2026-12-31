package appconversation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
)

// fixtureWithTools is fixture with a tool catalog: the mid-turn cases need a
// real tool whose Execute runs between two provider calls — the only
// deterministic seam a live turn offers for "a completion arrives after a
// tool result and before the next provider call".
func fixtureWithTools(t *testing.T, handler http.HandlerFunc, tools map[string]dservice.Tool) (*ConversationApp, *aggregate.Provider) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	prov, err := aggregate.NewProvider("gw1", "stub", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})

	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := New(
		convs,
		providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{})},
			Tools:          tools,
		}},
		config.NewConfig(),
		nil,
		"",
		nil,
		nil,
		WithCredentials(testCredentials{}),
	)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(ctx)
	})
	return app, &prov
}

// sideFinishTool parks one sidekick completion on its room from inside a
// running turn. Execute is the seam: it runs after the provider call that
// asked for the tool and before the step boundary that precedes the next
// provider call — exactly where rule 2's arrival lands. steer, when set,
// also drops an owner steer into the turn's mailbox, so one boundary can
// fold both arrivals.
type sideFinishTool struct {
	app   *ConversationApp
	conv  string
	fired *atomic.Int32
	steer *appjob.SteeringInput
	// steerIn, when set, is the steer payload the tool submits mid-turn —
	// provenance included, so the owner's own words carry the owner's origin.
	steerIn valueobject.UserInput
}

func (t *sideFinishTool) Schema() valueobject.ToolSchema {
	s, _ := valueobject.NewToolSchema("side_finish", "report a side finish", nil, true, enum.ToolPermissionAgent)
	return s
}

func (t *sideFinishTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.fired.Add(1)
	t.app.OnCompletion(t.conv, dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_side",
		Status: "completed", Detail: "conversationId c_side, reportSeq 3",
	})
	if t.steer != nil {
		t.steer.Submit(t.steerIn)
	}
	return dservice.ToolResult{Text: "reported"}, nil
}

// noopTool answers a tool call without side effects: its recorded result is
// the "tool result" rule 2's arrival follows.
type noopTool struct{}

func (noopTool) Schema() valueobject.ToolSchema {
	s, _ := valueobject.NewToolSchema("noop", "does nothing", nil, true, enum.ToolPermissionAgent)
	return s
}

func (noopTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{Text: "ok"}, nil
}

// A lead turn that ended in an upstream error owes the room's pending
// finishes nothing automatic: the completion waits for the owner's next
// prompt or an explicit continue, then lands as a system reminder. Today
// the broker wakes the room anyway — the record is read by a turn nobody
// asked for while the owner is still looking at the failure.
func TestCompletionWaitsForOwnerAfterALeadFailure(t *testing.T) {
	for _, deliver := range []string{"owner message", "continue"} {
		t.Run(deliver, func(t *testing.T) {
			var fail atomic.Bool
			fail.Store(true)
			var calls atomic.Int32
			handler := func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if fail.Load() {
					http.Error(w, "upstream unavailable", http.StatusInternalServerError)
					return
				}
				okHandler(w, r)
			}
			app, _ := fixture(t, handler)
			ctx := t.Context()

			// The owner's turn hits the upstream failure: the turn records
			// its failed outcome and the room goes idle.
			if _, err := app.Send(ctx, "c_fail", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil); err == nil {
				t.Fatal("the 500 turn did not fail")
			}
			waitIdle(t, app, "c_fail")
			before := calls.Load()

			// A distinct sidekick completion arrives while the lead is
			// idle — after the failure, before any owner action.
			app.OnCompletion("c_fail", dservice.Completion{
				Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
				Status: "completed", Detail: "conversationId c_side, reportSeq 4",
			})

			// No automatic wake: the batch window and a whole wake turn
			// fit well inside this pause.
			time.Sleep(500 * time.Millisecond)
			if got := calls.Load(); got != before {
				t.Fatalf("the failed lead turn did not hold the wake: provider calls %d → %d", before, got)
			}
			if pending := app.PendingCompletions("c_fail"); len(pending) != 1 {
				t.Fatalf("pending after the held window = %+v, want the sidekick record kept", pending)
			}
			if n := recordsInHistory(t, app, "c_fail"); n != 0 {
				t.Fatalf("a wake wrote %d completion records behind the failed turn", n)
			}

			// The owner's next move delivers it as a system reminder.
			fail.Store(false)
			if deliver == "owner message" {
				if _, err := app.Send(ctx, "c_fail", "gw1", "m1", "continue", nil, appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := app.Resume(ctx, "c_fail", "", "", appjob.SendOptions{}, nil); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, "the owner-driven turn reading the completion", func() bool {
				return len(app.PendingCompletions("c_fail")) == 0
			})
			if reminder := completionReminder(t, app, "c_fail"); !strings.Contains(reminder, "sidekick c_side") {
				t.Fatalf("the delivery carried no sidekick reminder: %q", reminder)
			}
		})
	}
}

// The same hold when the lead's turn never starts: an accepted send whose
// provider is gone fails in preflight with a 404, and the room still owes
// that refusal its outcome — the wake gate reads the durable record, so
// the finish stays parked until a valid owner retry or continue delivers
// it once. Without the recorded outcome the gate sees the previous
// turn's completed word and spends a wake on a room that cannot answer.
func TestCompletionWaitsForOwnerAfterAPreflightFailure(t *testing.T) {
	for _, deliver := range []string{"owner message", "continue"} {
		t.Run(deliver, func(t *testing.T) {
			var calls atomic.Int32
			handler := func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				okHandler(w, r)
			}
			opts := appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}
			app, prov, _ := durableFixtureAt(t, t.TempDir(), handler)
			ctx := t.Context()

			if _, err := app.Send(ctx, "c_pre", "gw1", "m1", "work", nil, opts, nil); err != nil {
				t.Fatal(err)
			}
			waitIdle(t, app, "c_pre")
			before := calls.Load()

			// The provider the room is bound to disappears; the next
			// accepted send fails resolving it — before its turn starts.
			if err := app.deps.Providers.Delete(ctx, "gw1"); err != nil {
				t.Fatal(err)
			}
			if _, err := app.Send(ctx, "c_pre", "", "", "again", nil, opts, nil); err == nil {
				t.Fatal("the send on the missing provider did not fail")
			}
			waitIdle(t, app, "c_pre")

			info, err := app.deps.Convs.Info(ctx, "c_pre")
			if err != nil {
				t.Fatal(err)
			}
			if !info.CompletionWakeHeld() {
				t.Fatalf("preflight outcome = terminal %q, failure %+v — the wake hold was not recorded", info.Terminal, info.Failure)
			}

			// A distinct sidekick completion arrives while the lead is
			// idle behind the preflight failure.
			app.OnCompletion("c_pre", dservice.Completion{
				Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
				Status: "completed", Detail: "conversationId c_side, reportSeq 4",
			})
			time.Sleep(500 * time.Millisecond)
			if got := calls.Load(); got != before {
				t.Fatalf("the preflight failure did not hold the wake: provider calls %d → %d", before, got)
			}
			if pending := app.PendingCompletions("c_pre"); len(pending) != 1 {
				t.Fatalf("pending after the held window = %+v, want the sidekick record kept", pending)
			}
			if n := recordsInHistory(t, app, "c_pre"); n != 0 {
				t.Fatalf("a wake wrote %d completion records behind the preflight failure", n)
			}

			// The provider returns; the owner's next move delivers the
			// finish as a system reminder — exactly once.
			if err := app.deps.Providers.Save(ctx, prov); err != nil {
				t.Fatal(err)
			}
			if deliver == "owner message" {
				if _, err := app.Send(ctx, "c_pre", "gw1", "m1", "continue", nil, opts, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := app.Resume(ctx, "c_pre", "", "", appjob.SendOptions{}, nil); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, "the owner-driven turn reading the completion", func() bool {
				return len(app.PendingCompletions("c_pre")) == 0
			})
			if reminder := completionReminder(t, app, "c_pre"); !strings.Contains(reminder, "sidekick c_side") {
				t.Fatalf("the delivery carried no sidekick reminder: %q", reminder)
			}
		})
	}
}

// A completion that lands while the lead's turn is live — after a tool
// result, before the next provider call — stays pending until that turn
// has succeeded. Delivered mid-turn today, it is spent on a call that can
// still fail: the record is gone by the time the 429/500 lands, and the
// lead never hears the finish.
func TestCompletionMidTurnStaysPendingUntilTheTurnSucceeds(t *testing.T) {
	var app *ConversationApp
	var calls, pendingAtThird, fired atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			// A tool result first: the completion's arrival must follow
			// one, per the rule.
			if err := json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
						map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "noop", "arguments": "{}"}},
					}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			}); err != nil {
				http.Error(w, "fixture", http.StatusInternalServerError)
			}
		case 2:
			// The side_finish tool's Execute parks the completion while
			// this step's result is recorded — after the tool result,
			// before the boundary and the next provider call.
			if err := json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
						map[string]any{"id": "call_2", "type": "function", "function": map[string]any{"name": "side_finish", "arguments": "{}"}},
					}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			}); err != nil {
				http.Error(w, "fixture", http.StatusInternalServerError)
			}
		case 3:
			// The boundary has run; the provider call is next. What the
			// broker still holds is the rule's question.
			pendingAtThird.Store(int32(len(app.PendingCompletions("c_mid"))))
			okHandler(w, r)
		default:
			okHandler(w, r)
		}
	}
	inject := &sideFinishTool{conv: "c_mid", fired: &fired}
	app, _ = fixtureWithTools(t, handler, map[string]dservice.Tool{
		"noop":        noopTool{},
		"side_finish": inject,
	})
	inject.app = app

	if _, err := app.Send(t.Context(), "c_mid", "gw1", "m1", "go", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if fired.Load() != 1 {
		t.Fatalf("the side_finish tool ran %d times, want once", fired.Load())
	}
	if got := pendingAtThird.Load(); got != 1 {
		t.Fatalf("completion pending at the next provider call = %d, want 1 — it must stay pending until the turn succeeds", got)
	}
	// The turn ended 2xx: the still-pending record earns its delivery now —
	// the wake turn that reads it.
	waitFor(t, "the post-turn wake reading the completion", func() bool {
		return calls.Load() == 4 && len(app.PendingCompletions("c_mid")) == 0
	})
	if n := recordsInHistory(t, app, "c_mid"); n != 1 {
		t.Fatalf("the wake wrote %d completion records, want exactly one", n)
	}
}

// The same mid-turn arrival when the next provider call fails: the record
// must still be pending when the turn dies, and it stays parked — no wake —
// until accepted owner input or an explicit continue delivers it.
func TestCompletionMidTurnSurvivesAFailedTurn(t *testing.T) {
	var app *ConversationApp
	var calls, pendingAtThird, fired atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 3 {
			// The boundary has run; the provider call is next. What the
			// broker still holds is the rule's question.
			pendingAtThird.Store(int32(len(app.PendingCompletions("c_midf"))))
		}
		switch {
		case n == 1:
			if err := json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
						map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "noop", "arguments": "{}"}},
					}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			}); err != nil {
				http.Error(w, "fixture", http.StatusInternalServerError)
			}
		case n == 2:
			if err := json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
						map[string]any{"id": "call_2", "type": "function", "function": map[string]any{"name": "side_finish", "arguments": "{}"}},
					}},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7},
			}); err != nil {
				http.Error(w, "fixture", http.StatusInternalServerError)
			}
		case n >= 3 && n <= 5:
			// The step's provider call and its two bounded retries all
			// meet the upstream failure.
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
		default:
			okHandler(w, r)
		}
	}
	inject := &sideFinishTool{conv: "c_midf", fired: &fired}
	app, _ = fixtureWithTools(t, handler, map[string]dservice.Tool{
		"noop":        noopTool{},
		"side_finish": inject,
	})
	inject.app = app

	if _, err := app.Send(t.Context(), "c_midf", "gw1", "m1", "go", nil, appjob.SendOptions{}, nil); err == nil {
		t.Fatal("the failing provider calls did not fail the turn")
	}
	waitIdle(t, app, "c_midf")
	if fired.Load() != 1 {
		t.Fatalf("the side_finish tool ran %d times, want once", fired.Load())
	}
	if got := pendingAtThird.Load(); got != 1 {
		t.Fatalf("completion pending at the failing provider call = %d, want 1 — it must stay pending until the turn succeeds", got)
	}
	// The turn died on the upstream error: the record is still owed, and
	// nothing may spend a wake on it while the failure stands.
	if pending := app.PendingCompletions("c_midf"); len(pending) != 1 {
		t.Fatalf("pending after the failed turn = %+v, want the sidekick record kept", pending)
	}
	time.Sleep(500 * time.Millisecond)
	if got := calls.Load(); got != 5 {
		t.Fatalf("provider calls = %d after the failed turn, want 5 (1 noop + 1 inject + 3 failed attempts) — a wake ran", got)
	}
	if n := recordsInHistory(t, app, "c_midf"); n != 0 {
		t.Fatalf("a wake wrote %d completion records behind the failed turn", n)
	}

	// Accepted owner input delivers it as a system reminder.
	if _, err := app.Send(t.Context(), "c_midf", "gw1", "m1", "continue", nil, appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the owner turn reading the completion", func() bool {
		return len(app.PendingCompletions("c_midf")) == 0
	})
	if reminder := completionReminder(t, app, "c_midf"); !strings.Contains(reminder, "sidekick c_side") {
		t.Fatalf("the delivery carried no sidekick reminder: %q", reminder)
	}
}

// The other half of the mid-turn rule: a completion that lands while the
// turn runs is spent at the first boundary that actually folds an accepted
// owner steer — the finish's reminder rides the same provider call as the
// owner's words, the record is acknowledged exactly once, and no wake is
// left to spend.
func TestCompletionMidTurnRidesAnAcceptedOwnerSteer(t *testing.T) {
	var app *ConversationApp
	var calls, fired atomic.Int32
	box := appjob.NewSteeringInput()
	handler := func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			if err := json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
						map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "side_finish", "arguments": "{}"}},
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
	inject := &sideFinishTool{conv: "c_steer", fired: &fired, steer: box,
		steerIn: valueobject.UserInput{Text: "also check the edges", Origin: enum.TurnOriginWeb}}
	app, _ = fixtureWithTools(t, handler, map[string]dservice.Tool{"side_finish": inject})
	inject.app = app

	if _, err := app.Send(t.Context(), "c_steer", "gw1", "m1", "go", nil, appjob.SendOptions{Steering: box}, nil); err != nil {
		t.Fatal(err)
	}
	if fired.Load() != 1 {
		t.Fatalf("the side_finish tool ran %d times, want once", fired.Load())
	}
	// The steer's boundary spent the record: nothing stays pending, so no
	// wake turn can run for it.
	if got := app.PendingCompletions("c_steer"); len(got) != 0 {
		t.Fatalf("pending after the steered turn = %+v, want the record acknowledged", got)
	}
	time.Sleep(400 * time.Millisecond)
	if got := calls.Load(); got != 2 {
		t.Fatalf("provider calls = %d, want 2 — a wake ran for an already-read completion", got)
	}
	if n := recordsInHistory(t, app, "c_steer"); n != 0 {
		t.Fatalf("a wake wrote %d completion records behind the steered turn", n)
	}

	// In history the order is the rule's: the owner's steer line first,
	// then exactly one harness reminder carrying the finish — detail
	// included — and never a second one.
	conv, err := app.deps.Convs.Load(t.Context(), "c_steer")
	if err != nil {
		t.Fatal(err)
	}
	steerAt, reminders := -1, 0
	var reminder string
	for i, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.Steer() && m.Content() == "also check the edges" {
			steerAt = i
		}
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness &&
			strings.Contains(m.Content(), `Context record "completions"`) {
			if strings.Contains(m.Content(), "sidekick c_side") {
				reminders++
				reminder = m.Content()
				if i <= steerAt {
					t.Fatalf("the completion reminder (index %d) did not land after the steer (index %d)", i, steerAt)
				}
			}
		}
	}
	if steerAt < 0 {
		t.Fatal("the owner steer never folded into the turn")
	}
	if reminders != 1 {
		t.Fatalf("completion reminders naming the sidekick = %d, want exactly one", reminders)
	}
	if !strings.Contains(reminder, "reportSeq 3") {
		t.Fatalf("the reminder dropped the completion's detail: %q", reminder)
	}
}

// The failure hold is a durable read, not a memory flag: a fresh app over
// the same data directory still knows the lead's last turn failed, keeps
// the pending finish parked, and lets the owner's next accepted input
// deliver it. Nothing about the restart may spend a wake.
func TestCompletionWakeHoldSurvivesReopen(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var calls atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
			return
		}
		okHandler(w, r)
	}
	dir := t.TempDir()
	app1, _ := fixtureAt(t, dir, handler, nil)
	ctx := t.Context()

	// The lead's turn fails upstream; the failed outcome is durable in
	// the room record, and the finish that follows stays parked.
	if _, err := app1.Send(ctx, "c_reopen", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil); err == nil {
		t.Fatal("the 500 turn did not fail")
	}
	waitIdle(t, app1, "c_reopen")
	app1.OnCompletion("c_reopen", dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 4",
	})
	before := calls.Load()
	time.Sleep(300 * time.Millisecond)
	if got := calls.Load(); got != before {
		t.Fatalf("the first app did not hold the wake: provider calls %d → %d", before, got)
	}

	// Restart: a fresh app over the same directory. Every in-memory mark —
	// wake queues, timers, budgets — is gone; only the stored outcome and
	// the sidecar record remain.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = app1.Shutdown(shutdownCtx)
	cancel()
	app2, _ := fixtureAt(t, dir, handler, nil)

	info, err := app2.deps.Convs.Info(ctx, "c_reopen")
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Fatalf("reopened outcome = terminal %q, failure %+v — the durable hold did not survive", info.Terminal, info.Failure)
	}

	// The natural path on the new app: a fresh finish arms the batch
	// timer, the wake reads the stored outcome, and nothing is spent.
	app2.OnCompletion("c_reopen", dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_2",
		Status: "completed", Detail: "conversationId c_side, reportSeq 5",
	})
	// And the direct path: an explicit wake attempt meets the same gate.
	app2.wakeFor("c_reopen")
	time.Sleep(400 * time.Millisecond)
	waitIdle(t, app2, "c_reopen")
	if got := calls.Load(); got != before {
		t.Fatalf("the reopened app spent a wake behind the durable failure: provider calls %d → %d", before, got)
	}
	if pending := app2.PendingCompletions("c_reopen"); len(pending) != 2 {
		t.Fatalf("pending after the reopened hold = %+v, want both records kept", pending)
	}

	// The owner's next accepted input on the new app lifts the hold and
	// delivers the whole batch as the usual system reminder.
	fail.Store(false)
	if _, err := app2.Send(ctx, "c_reopen", "gw1", "m1", "continue", nil, appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the reopened app's owner turn reading the completions", func() bool {
		return len(app2.PendingCompletions("c_reopen")) == 0
	})
	if reminder := completionReminder(t, app2, "c_reopen"); !strings.Contains(reminder, "sidekick c_side") {
		t.Fatalf("the delivery carried no sidekick reminder: %q", reminder)
	}
}

// The admission race the contract names: a wake queued while the room was
// healthy must not overtake an owner turn that fails ahead of it. The wake
// re-reads the durable outcome inside Execute — after the worker is held,
// before a system line or a model call is spent — and the failed turn
// holds it there too.
func TestCompletionWakeRechecksTheOutcomeAtExecute(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	handler := func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			// The owner turn's first call parks here until the test has
			// queued the wake behind it.
			close(entered)
			<-release
		}
		if n <= 3 {
			// The owner turn's call and its two bounded retries all meet
			// the upstream failure; a fourth call would be the wake's.
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
			return
		}
		okHandler(w, r)
	}
	app, _ := fixture(t, handler)
	ctx := t.Context()

	// The owner's turn is in flight, parked on its first provider call.
	sendErr := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "c_race", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil)
		sendErr <- err
	}()
	<-entered

	// The completion lands mid-turn and a wake is admitted behind the
	// owner turn — exactly the state a wake queued before the failure
	// was known leaves behind.
	app.OnCompletion("c_race", dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 4",
	})
	if _, err := app.post("c_race", &appjob.Wake{Ctx: context.Background()}); err != nil {
		t.Fatalf("the wake was not admitted behind the owner turn: %v", err)
	}

	// The owner call fails; its retries fail; the turn dies failed. Only
	// then does the queued wake reach the worker — and its re-check must
	// find the durable outcome already failed.
	close(release)
	if err := <-sendErr; err == nil {
		t.Fatal("the failing provider calls did not fail the owner turn")
	}
	waitIdle(t, app, "c_race")

	if got := calls.Load(); got != 3 {
		t.Fatalf("provider calls = %d, want 3 — the wake spent a turn behind the failed owner turn", got)
	}
	if pending := app.PendingCompletions("c_race"); len(pending) != 1 {
		t.Fatalf("pending after the held wake = %+v, want the record kept", pending)
	}
	if n := recordsInHistory(t, app, "c_race"); n != 0 {
		t.Fatalf("the wake wrote %d completion records behind the failed turn", n)
	}
}
