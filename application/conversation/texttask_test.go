package appconversation

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// taskVariant is a variant each task takes in the table: the tasks whose
// prompt depends on what they are asked about need one.
var taskVariant = map[enum.TextTask]string{
	enum.TextTaskEnhance: enum.EnhanceKindPersona.String(),
	enum.TextTaskMemory:  "learn",
}

// Every task and every variant its callers send resolves to a shipped
// prompt: a missing one panics at run time.
func TestTextTaskPromptsExist(t *testing.T) {
	for _, task := range enum.TextTasks {
		variants := []string{""}
		switch task {
		case enum.TextTaskEnhance:
			variants = nil
			for _, kind := range []enum.EnhanceKind{enum.EnhanceKindPersona, enum.EnhanceKindProject, enum.EnhanceKindGuard, enum.EnhanceKindContactBrief, enum.EnhanceKindAutomation} {
				variants = append(variants, kind.String())
			}
		case enum.TextTaskMemory:
			variants = []string{"consolidate", "learn", "feedback", "short"}
		}
		for _, v := range variants {
			if prompt.SystemPrompt(task.Prompt(v)) == "" {
				t.Errorf("%s/%s: empty prompt", task, v)
			}
		}
		if task.Purpose() == enum.CallPurposeUtility {
			t.Errorf("%s records as utility; every task has its own purpose", task)
		}
		if _, ok := enum.ParseCallPurpose(task.Purpose().String()); !ok {
			t.Errorf("%s: purpose %q does not parse", task, task.Purpose())
		}
	}
}

// textCallFor builds the call the table runs: a utility task runs on the
// role the test set, a task that names its runtime names the same one.
func textCallFor(task enum.TextTask, target TextTarget) TextCall {
	call := TextCall{Task: task, Variant: taskVariant[task], ConversationID: "c_task", User: "hello there"}
	if !task.ServedByUtility() {
		call.Target = &target
	}
	return call
}

func shortTaskLimit(t *testing.T) {
	t.Helper()
	old := textTaskTimeout
	textTaskTimeout = func(enum.TextTask) time.Duration { return 50 * time.Millisecond }
	t.Cleanup(func() { textTaskTimeout = old })
}

// The runner on an agent: for every task, a good answer comes back with
// one ok row under the task's purpose against the room; a cut or withheld
// answer is a 502 with a failed row; the task's time limit is a 504 with a
// failed row; the task's own prompt is what the agent reads.
func TestRunTextAgentTable(t *testing.T) {
	for _, task := range enum.TextTasks {
		target := TextTarget{Agent: "util-agent", Model: "util-model"}
		role := func() UtilityRole { return agentRole() }
		cases := []struct {
			name   string
			rt     *utilityAgentRuntime
			limit  bool
			status int
		}{
			{name: "success", rt: &utilityAgentRuntime{model: "served-1"}},
			{name: "cut answer", rt: &utilityAgentRuntime{answer: "half", finish: enum.FinishReasonLength}, status: 502},
			{name: "refusal", rt: &utilityAgentRuntime{answer: "no", finish: enum.FinishReasonContentFilter}, status: 502},
			{name: "time limit", rt: &utilityAgentRuntime{block: true}, limit: true, status: 504},
		}
		for _, tc := range cases {
			t.Run(task.String()+"/"+tc.name, func(t *testing.T) {
				if tc.limit {
					shortTaskLimit(t)
				}
				app, calls, _ := utilityAgentFixture(t, tc.rt)
				app.UseUtility(role)
				answer, err := app.RunText(t.Context(), textCallFor(task, target))
				if tc.status == 0 {
					if err != nil {
						t.Fatal(err)
					}
					if answer.Text != "utility answer" || answer.AgentID != "util-agent" || answer.Model != "served-1" {
						t.Fatalf("answer = %+v", answer)
					}
				} else if got := apperror.As(err).StatusCode(); got != tc.status {
					t.Fatalf("err = %v (status %d), want %d", err, got, tc.status)
				}
				if tc.rt.prompt.Instructions != prompt.SystemPrompt(task.Prompt(taskVariant[task])) {
					t.Fatalf("the agent read another prompt than %s's", task)
				}
				rows := calls.recorded()
				if len(rows) != 1 {
					t.Fatalf("model_calls rows = %d, want 1", len(rows))
				}
				row := rows[0]
				if row.Purpose != task.Purpose() || row.ConversationID != "c_task" || row.RuntimeID != "util-agent" || row.Failed != (tc.status != 0) {
					t.Fatalf("row = %+v, want purpose %s, c_task, failed=%v", row, task.Purpose(), tc.status != 0)
				}
				if tc.status != 0 && row.StatusCode != tc.status {
					t.Fatalf("row status = %d, want %d", row.StatusCode, tc.status)
				}
			})
		}
	}
}

// finishHandler answers "pong" with the given finish reason.
func finishHandler(finish string, hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": finish,
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}
}

// stallHandler never answers: it returns when the client gives up or the
// test releases it (the server's Close waits for every handler).
func stallHandler(release <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}
}

// The same table on an API model: the provider's own row carries the
// task's purpose and the reported usage; the runner judges the finish and
// the limit.
func TestRunTextProviderTable(t *testing.T) {
	for _, task := range enum.TextTasks {
		cases := []struct {
			name    string
			handler func(*atomic.Int32, <-chan struct{}) http.HandlerFunc
			limit   bool
			status  int
		}{
			{name: "success", handler: func(h *atomic.Int32, _ <-chan struct{}) http.HandlerFunc { return finishHandler("stop", h) }},
			{name: "cut answer", handler: func(h *atomic.Int32, _ <-chan struct{}) http.HandlerFunc { return finishHandler("length", h) }, status: 502},
			{name: "refusal", handler: func(h *atomic.Int32, _ <-chan struct{}) http.HandlerFunc { return finishHandler("content_filter", h) }, status: 502},
			{name: "time limit", handler: func(h *atomic.Int32, release <-chan struct{}) http.HandlerFunc {
				stall := stallHandler(release)
				return func(w http.ResponseWriter, r *http.Request) { h.Add(1); stall(w, r) }
			}, limit: true, status: 504},
		}
		for _, tc := range cases {
			t.Run(task.String()+"/"+tc.name, func(t *testing.T) {
				if tc.limit {
					shortTaskLimit(t)
				}
				var roomHits, utilHits atomic.Int32
				release := make(chan struct{})
				app, calls := guaranteeFixtureHandlers(t, countingHandler(&roomHits), tc.handler(&utilHits, release))
				t.Cleanup(func() { close(release) })
				app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw2", Model: "m2"} })
				answer, err := app.RunText(t.Context(), textCallFor(task, TextTarget{Provider: "gw2", Model: "m2"}))
				if tc.status == 0 {
					if err != nil {
						t.Fatal(err)
					}
					if answer.Text != "pong" || answer.Model != "m2" {
						t.Fatalf("answer = %+v", answer)
					}
				} else if got := apperror.As(err).StatusCode(); got != tc.status {
					t.Fatalf("err = %v (status %d), want %d", err, got, tc.status)
				}
				if roomHits.Load() != 0 || utilHits.Load() != 1 {
					t.Fatalf("hits: room %d, task provider %d — want 0 and 1", roomHits.Load(), utilHits.Load())
				}
				rows := calls.recorded()
				if len(rows) != 1 {
					t.Fatalf("model_calls rows = %d, want 1", len(rows))
				}
				row := rows[0]
				if row.Purpose != task.Purpose() || row.RuntimeID != "gw2" || row.Model != "m2" || row.ConversationID != "c_task" {
					t.Fatalf("row = %+v, want purpose %s on gw2/m2 in c_task", row, task.Purpose())
				}
				if !tc.limit && row.Input+row.Output != 15 {
					t.Fatalf("row usage = %d in + %d out, want the reported 15", row.Input, row.Output)
				}
			})
		}
	}
}

// Only utility-role calls take the utility agent's slot: a busy slot is a
// 409 carrying ErrUtilityBusy for them, and no wait for a task that names
// its own agent.
func TestRunTextSlotIsTheUtilityRolesOnly(t *testing.T) {
	rt := &utilityAgentRuntime{}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })
	utilityAgentSlot.Lock()
	defer utilityAgentSlot.Unlock()

	_, err := app.RunText(t.Context(), textCallFor(enum.TextTaskCommitMessage, TextTarget{}))
	if !errors.Is(err, ErrUtilityBusy) || apperror.As(err).StatusCode() != 409 {
		t.Fatalf("busy utility task = %v, want 409 ErrUtilityBusy", err)
	}
	if _, err := app.RunText(t.Context(), textCallFor(enum.TextTaskHello, TextTarget{Agent: "util-agent"})); err != nil {
		t.Fatalf("hello on its own agent waited on the utility slot: %v", err)
	}
	if rows := calls.recorded(); len(rows) != 1 || rows[0].Purpose != enum.CallPurposeHello {
		t.Fatalf("rows = %+v, want only the hello row", rows)
	}
}

// A task that names its own runtime passes that runtime's error through —
// the owner must read it — while a utility task's broken agent is the
// bounded cannot-serve 409.
func TestRunTextAgentErrorsByServer(t *testing.T) {
	rt := &utilityAgentRuntime{promptErr: errUtilityBoom}
	app, _, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })

	if _, err := app.RunText(t.Context(), textCallFor(enum.TextTaskWebSearch, TextTarget{Agent: "util-agent"})); !errors.Is(err, errUtilityBoom) {
		t.Fatalf("web search err = %v, want the agent's own", err)
	}
	if _, err := app.RunText(t.Context(), textCallFor(enum.TextTaskTitle, TextTarget{})); apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "cannot serve") {
		t.Fatalf("title err = %v, want the cannot-serve 409", err)
	}
}

// The declaration is the contract: a utility task naming a runtime, or a
// named-runtime task without one, is a programming error the runner
// refuses before any call.
func TestRunTextRefusesAMisdeclaredCall(t *testing.T) {
	rt := &utilityAgentRuntime{}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })
	bad := []TextCall{
		{Task: enum.TextTaskTitle, User: "x", Target: &TextTarget{Agent: "util-agent"}},
		{Task: enum.TextTaskHello, User: "x"},
		{Task: enum.TextTaskHello, User: "x", Target: &TextTarget{Agent: "a", Provider: "p"}},
	}
	for _, call := range bad {
		if _, err := app.RunText(t.Context(), call); apperror.As(err).StatusCode() != 500 {
			t.Errorf("%+v: err = %v, want 500", call, err)
		}
	}
	if prompts, _, _, _ := rt.snapshot(); prompts != 0 || len(calls.recorded()) != 0 {
		t.Fatal("a refused call reached the agent or recorded a row")
	}
}

// TestNoOneShotOutsideTheRunner fails when application code reaches a model
// for a one-shot answer any other way than RunText: a direct
// appagent.OneShot or Deps.GenerateText call outside the runner's file.
func TestNoOneShotOutsideTheRunner(t *testing.T) {
	root := filepath.Join("..")
	allowed := map[string]map[string]bool{
		"OneShot":      {filepath.Join("conversation", "texttask.go"): true, filepath.Join("agent", "oneshot.go"): true},
		"GenerateText": {filepath.Join("conversation", "texttask.go"): true, filepath.Join("job", "generate.go"): true},
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if ok := allowed[sel.Sel.Name]; ok != nil && !ok[rel] {
				t.Errorf("%s: calls %s directly — one-shot text goes through ConversationApp.RunText (declare an enum.TextTask)", fset.Position(call.Pos()), sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// An agent's row counts what the agent reported and what was measured
// beside it, by the same rule as a turn's row: reported tokens stay with
// their raw counters, an unreported output is a marked estimate, and a
// failed call keeps the tokens it spent.
func TestRunTextAgentRowCounts(t *testing.T) {
	usage, err := valueobject.NewUsage(120, 30, 0, 40)
	if err != nil {
		t.Fatal(err)
	}
	rawInput := 120
	full := event.NewAgentFinishedEvent(enum.FinishReasonStop, usage, valueobject.AgentTurnTelemetry{
		Model: "served-1", TTFTMS: 7, ModelMS: 90, StreamedTokens: 41, RawUsage: valueobject.RawTokenUsage{Input: &rawInput}}, nil)
	silent := event.NewAgentFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}, valueobject.AgentTurnTelemetry{ModelMS: 90, StreamedTokens: 25}, nil)
	for _, tc := range []struct {
		name      string
		rt        *utilityAgentRuntime
		in, out   int
		estimated bool
		failed    bool
	}{
		{name: "reported", rt: &utilityAgentRuntime{finished: &full}, in: 120, out: 40},
		{name: "not reported", rt: &utilityAgentRuntime{finished: &silent}, out: 25, estimated: true},
		{name: "failed after spending", rt: &utilityAgentRuntime{finished: &full, promptErr: errUtilityBoom}, in: 120, out: 40, failed: true},
		{name: "blank answer", rt: &utilityAgentRuntime{finished: &full, answer: "  "}, in: 120, out: 40, failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, calls, _ := utilityAgentFixture(t, tc.rt)
			_, err := app.RunText(t.Context(), textCallFor(enum.TextTaskWebSearch, TextTarget{Agent: "util-agent"}))
			if (err != nil) != tc.failed {
				t.Fatalf("err = %v, want failed=%v", err, tc.failed)
			}
			rows := calls.recorded()
			if len(rows) != 1 {
				t.Fatalf("rows = %d, want 1", len(rows))
			}
			row := rows[0]
			if row.Input != tc.in || row.Output != tc.out || row.OutputEstimated != tc.estimated || row.Failed != tc.failed || row.ModelMS != 90 {
				t.Fatalf("row = %+v, want in %d out %d estimated %v failed %v modelMS 90", row, tc.in, tc.out, tc.estimated, tc.failed)
			}
			if tc.in > 0 && (row.CacheRead != 30 || row.TTFTMS != 7 || row.Model != "served-1" || row.RawUsage.Input == nil || *row.RawUsage.Input != 120) {
				t.Fatalf("row = %+v, want the cache read, first-token time, served model, and raw input", row)
			}
		})
	}
}
