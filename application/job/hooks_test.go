package job

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	apphooks "github.com/jahrulnr/nusashell/application/hooks"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repohook "github.com/jahrulnr/nusashell/infrastructure/repository/hook"
)

// fakeHookRunner answers hook runs from a func, so a test decides each
// event's verdict without a shell, and records every request and last run.
type fakeHookRunner struct {
	mu      sync.Mutex
	calls   []dservice.HookRunRequest
	respond func(ctx context.Context, req dservice.HookRunRequest) valueobject.HookVerdict
	last    map[dservice.HookRunKey]dservice.HookRunRecord
}

func (f *fakeHookRunner) Run(ctx context.Context, req dservice.HookRunRequest) dservice.HookRunResult {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	respond := f.respond
	f.mu.Unlock()
	verdict := valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	if respond != nil {
		verdict = respond(ctx, req)
	}
	f.mu.Lock()
	if f.last == nil {
		f.last = map[dservice.HookRunKey]dservice.HookRunRecord{}
	}
	f.last[dservice.HookRunKey{Event: req.Event, Matcher: req.Matcher, Command: req.Command.Command}] = dservice.HookRunRecord{
		At: time.Now(), Outcome: verdict.Outcome, Detail: verdict.Detail,
	}
	f.mu.Unlock()
	return dservice.HookRunResult{Verdict: verdict}
}

func (f *fakeHookRunner) LastRuns() map[dservice.HookRunKey]dservice.HookRunRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[dservice.HookRunKey]dservice.HookRunRecord, len(f.last))
	for k, v := range f.last {
		out[k] = v
	}
	return out
}

func (f *fakeHookRunner) requests(event enum.HookEvent) []dservice.HookRunRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []dservice.HookRunRequest
	for _, r := range f.calls {
		if r.Event == event {
			out = append(out, r)
		}
	}
	return out
}

// hookStore writes one hooks.json for a test and returns the store.
func hookStore(t *testing.T, text string) *repohook.Store {
	t.Helper()
	store := repohook.New(t.TempDir())
	file, err := store.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(t.Context(), text, file.Revision); err != nil {
		t.Fatal(err)
	}
	return store
}

// hookStep is one scripted provider answer: text plus the tool calls it asks
// for (none means a final answer).
type hookStep struct {
	text  string
	calls []hookCall
}

type hookCall struct{ id, name, input string }

// hookScriptSvc answers each provider call with the next scripted step.
type hookScriptSvc struct {
	calls  int
	steps  []hookStep
	onCall func(n int, conv *aggregate.Conversation)
}

func (s *hookScriptSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	if s.onCall != nil {
		s.onCall(s.calls, conv)
	}
	step := s.steps[min(s.calls-1, len(s.steps)-1)]
	m, err := entity.NewMessage(enum.RoleAssistant, step.text)
	if err != nil {
		return tr, err
	}
	if len(step.calls) > 0 {
		for _, c := range step.calls {
			call, err := entity.NewToolCall(c.id, c.name, c.input, enum.TooltypeOrigin)
			if err != nil {
				return tr, err
			}
			if err := m.AddToolCall(call); err != nil {
				return tr, err
			}
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m.SetFinishReason(enum.FinishReasonStop)
	}
	tr.Message = &m
	return tr, nil
}

// hookTool is a registered tool that records its runs and answers one text.
type hookTool struct {
	schema valueobject.ToolSchema
	text   string
	calls  int
}

func (x *hookTool) Schema() valueobject.ToolSchema { return x.schema }
func (x *hookTool) Execute(_ context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	x.calls++
	return dservice.ToolResult{Text: x.text}, nil
}

// hookDeps is the turn harness with one provider (gw1/m1), a hooks store, and
// the fake runner wired in.
func hookDeps(t *testing.T, svc dservice.TextModelService, store *repohook.Store, runner dservice.HookRunner) (Deps, EnvironmentBundle) {
	t.Helper()
	d := hydrationDeps(t, svc)
	d.Convs = repoconversation.NewConversationRepository(t.TempDir())
	d.Hooks = apphooks.New(store, nil, nil)
	d.HookRunner = runner
	d.StorageDir = t.TempDir()
	return d, d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
}

const oneHookEverywhere = `{"hooks":{
 "UserPromptSubmit":[{"hooks":[{"type":"command","command":"prompt.sh"}]}],
 "PreToolUse":[{"matcher":"","hooks":[{"type":"command","command":"pre.sh"}]}],
 "PostToolUse":[{"matcher":"","hooks":[{"type":"command","command":"post.sh"}]}],
 "Stop":[{"hooks":[{"type":"command","command":"stop.sh"}]}]
}}`

func hookReminders(t *testing.T, convs interface {
	Load(context.Context, string) (*aggregate.Conversation, error)
}, convID string) []entity.Message {
	t.Helper()
	loaded, err := convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	var out []entity.Message
	for _, m := range loaded.Messages() {
		if m.Reminder() {
			out = append(out, m)
		}
	}
	return out
}

// TestHookBlocksSendAndLeavesNoRoom pins ADR-0023 §6: a block refuses the
// message before it is stored, ends the turn with 422 hook_blocked carrying
// the reason, and a fresh room that never got its first line is deleted.
func TestHookBlocksSendAndLeavesNoRoom(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "no secrets in a message"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	svc := &hookScriptSvc{steps: []hookStep{{text: "should never run"}}}
	d, _ := hookDeps(t, svc, store, runner)
	receipt := NewPersistenceReceipt()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: receipt, ProviderID: "gw1", ModelID: "m1", Message: "here is my secret"}
	j.Result = make(chan error, 1)
	j.Bind("freshroom", nil)
	err := j.Execute(t.Context())
	if err == nil {
		t.Fatal("a blocked send reported success")
	}
	ae := apperror.As(err)
	if ae.StatusCode() != 422 || ae.Code() != CodeHookBlocked {
		t.Fatalf("error = %d %s: %v", ae.StatusCode(), ae.Code(), err)
	}
	if ae.Error() != "A hook blocked this message: no secrets in a message" {
		t.Fatalf("message = %q", ae.Error())
	}
	if receipt.UserMessagePersisted() {
		t.Fatal("a blocked message reports its line persisted")
	}
	if _, lerr := d.Convs.Load(t.Context(), "freshroom"); lerr == nil {
		t.Fatal("a blocked fresh room was left behind")
	}
	if svc.calls != 0 {
		t.Fatalf("the model was called %d times for a blocked message", svc.calls)
	}
	reqs := runner.requests(enum.HookEventUserPromptSubmit)
	if len(reqs) != 1 {
		t.Fatalf("prompt hook ran %d times, want 1", len(reqs))
	}
	var payload hookPayload
	if err := json.Unmarshal(reqs[0].Payload, &payload); err != nil {
		t.Fatalf("payload: %v (%s)", err, reqs[0].Payload)
	}
	if payload.Prompt != "here is my secret" || payload.HookEventName != "UserPromptSubmit" || payload.Model != "m1" || payload.SessionID != "freshroom" || payload.Cwd == "" {
		t.Fatalf("payload = %+v", payload)
	}
}

// TestHookAddsPromptContextAsOneReminder pins ADR-0023 §7: added context is
// one harness reminder appended after the message line, so the sent prefix
// stays as it was.
func TestHookAddsPromptContextAsOneReminder(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK, Contexts: []string{"branch: feature/x"}}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	svc := &hookScriptSvc{steps: []hookStep{{text: "done"}}}
	d, _ := hookDeps(t, svc, store, runner)
	conv := seedRoom(t, d.Convs, "room", "earlier")
	_ = conv
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "m1", Message: "what branch?"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatalf("send: %v", err)
	}
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	// The last user line is the sent message, followed by the reminder, then
	// the model's answer.
	var sentIdx, remIdx = -1, -1
	for i, m := range msgs {
		if m.Role() == enum.RoleUser && m.Content() == "what branch?" {
			sentIdx = i
		}
		if m.Reminder() {
			remIdx = i
		}
	}
	if sentIdx < 0 || remIdx != sentIdx+1 {
		t.Fatalf("reminder at %d, message at %d: %+v", remIdx, sentIdx, msgs)
	}
	want := entity.ReminderText(entity.RecordReminder("hook:UserPromptSubmit", "The owner's hook added this for the message above:\n\nbranch: feature/x"))
	if msgs[remIdx].Content() != want {
		t.Fatalf("reminder = %q, want %q", msgs[remIdx].Content(), want)
	}
	if msgs[remIdx].UserType() != enum.LLMUserTypeHarness || !msgs[remIdx].Reminder() {
		t.Fatalf("reminder provenance: %s", msgs[remIdx].UserType())
	}
}

// TestHookPreToolUseBlocksAndTurnContinues pins ADR-0023 §6: a PreToolUse
// block is the call's own failed result, nothing executes, and the model
// keeps going.
func TestHookPreToolUseBlocksAndTurnContinues(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventPreToolUse && req.Command.Command == "pre.sh" {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "exec is off today"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	svc := &hookScriptSvc{steps: []hookStep{
		{text: "let me run it", calls: []hookCall{{id: "call_1", name: "exec", input: `{"command":"rm -rf /tmp/x"}`}}},
		{text: "understood, skipped"},
	}}
	d, bundle := hookDeps(t, svc, store, runner)
	tool := &hookTool{schema: allowlistSchema(t, "exec"), text: "ran"}
	bundle.Tools = map[string]dservice.Tool{"exec": tool}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "clean up")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if tool.calls != 0 {
		t.Fatalf("a blocked call executed %d times", tool.calls)
	}
	loaded, _ := d.Convs.Load(t.Context(), "room")
	var out string
	failed := false
	for _, m := range loaded.Messages() {
		for _, c := range m.ToolCalls() {
			if c.ID() == "call_1" {
				out, failed = c.Output(), c.Failed()
			}
		}
	}
	if out != "error: a PreToolUse hook blocked this call: exec is off today" || !failed {
		t.Fatalf("blocked result = %q failed=%v", out, failed)
	}
	if last := loaded.Last(); last == nil || last.Content() != "understood, skipped" {
		t.Fatalf("turn did not continue: %+v", loaded.Last())
	}
	pre := runner.requests(enum.HookEventPreToolUse)
	if len(pre) != 1 {
		t.Fatalf("pre hooks ran %d times", len(pre))
	}
	var payload hookPayload
	_ = json.Unmarshal(pre[0].Payload, &payload)
	if payload.ToolName != "exec" || payload.ToolUseID != "call_1" || string(payload.ToolInput) != `{"command":"rm -rf /tmp/x"}` {
		t.Fatalf("pre payload = %+v", payload)
	}
	if post := runner.requests(enum.HookEventPostToolUse); len(post) != 0 {
		t.Fatalf("a blocked call ran PostToolUse: %+v", post)
	}
}

// TestHookPostToolUseAddsOneReminderPerStep pins ADR-0023 §6: PostToolUse
// context and block reasons — and any PreToolUse context — reach the model as
// one reminder after the step's results, in call order.
func TestHookPostToolUseAddsOneReminderPerStep(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		switch req.Event {
		case enum.HookEventPreToolUse:
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK, Contexts: []string{"pre note"}}
		case enum.HookEventPostToolUse:
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "fix the test", Contexts: []string{"post note"}}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	svc := &hookScriptSvc{steps: []hookStep{
		{text: "run two", calls: []hookCall{{id: "call_1", name: "exec", input: `{"command":"false"}`}, {id: "call_2", name: "exec", input: `{"command":"true"}`}}},
		{text: "all done"},
	}}
	d, bundle := hookDeps(t, svc, store, runner)
	tool := &hookTool{schema: allowlistSchema(t, "exec"), text: "exit 1"}
	bundle.Tools = map[string]dservice.Tool{"exec": tool}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "run tests")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if tool.calls != 2 {
		t.Fatalf("tool ran %d times", tool.calls)
	}
	reminders := hookReminders(t, d.Convs, "room")
	if len(reminders) != 1 {
		t.Fatalf("reminders = %d: %+v", len(reminders), reminders)
	}
	want := entity.ReminderText(entity.RecordReminder("hook:PostToolUse",
		"The owner's hook added this about the tool results above:\n\nexec: pre note\n\nexec: post note\n\nexec: fix the test\n\nexec: pre note\n\nexec: post note\n\nexec: fix the test"))
	if reminders[0].Content() != want {
		t.Fatalf("reminder = %q, want %q", reminders[0].Content(), want)
	}
	post := runner.requests(enum.HookEventPostToolUse)
	if len(post) != 2 {
		t.Fatalf("post hooks ran %d times", len(post))
	}
	var payload hookPayload
	_ = json.Unmarshal(post[0].Payload, &payload)
	if payload.ToolName != "exec" || payload.ToolUseID != "call_1" || payload.ToolResponse == nil || payload.ToolResponse.Output != "exit 1" || payload.ToolResponse.Truncated {
		t.Fatalf("post payload = %+v", payload)
	}
	// The reminder lands after both results and before the next provider call:
	// every tool call result precedes it in history.
	loaded, _ := d.Convs.Load(t.Context(), "room")
	msgs := loaded.Messages()
	remAt, lastToolResult := -1, -1
	for i, m := range msgs {
		if m.Reminder() {
			remAt = i
		}
		for _, c := range m.ToolCalls() {
			if c.HasOutput() {
				lastToolResult = i
			}
		}
	}
	if remAt < 0 || lastToolResult > remAt {
		t.Fatalf("reminder at %d, last result at %d", remAt, lastToolResult)
	}
}

// TestHookPostToolUseOutputCapped pins the 256 KiB cap with truncated=true.
func TestHookPostToolUseOutputCapped(t *testing.T) {
	huge := strings.Repeat("z", hookToolOutputCap+10)
	ht := &hookTurn{set: valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{
		enum.HookEventPostToolUse: {{Commands: []valueobject.HookCommand{{Command: "post.sh"}}}},
	}}}
	runner := &fakeHookRunner{}
	ht.runner = runner
	ht.toolPost(t.Context(), "exec", `{}`, "call_1", huge, nil)
	reqs := runner.requests(enum.HookEventPostToolUse)
	if len(reqs) != 1 {
		t.Fatalf("post ran %d times", len(reqs))
	}
	var payload hookPayload
	if err := json.Unmarshal(reqs[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ToolResponse == nil || !payload.ToolResponse.Truncated || len(payload.ToolResponse.Output) != hookToolOutputCap {
		t.Fatalf("response cap: truncated=%v len=%d", payload.ToolResponse != nil && payload.ToolResponse.Truncated, len(payload.ToolResponse.Output))
	}
}

// TestHookInvalidFileRunsNothing pins ADR-0023 §2: a file that does not parse
// runs no hook at all.
func TestHookInvalidFileRunsNothing(t *testing.T) {
	store := repohook.New(t.TempDir())
	if err := os.WriteFile(store.Path(), []byte(`{"hooks":{"PreToolUse":[{"matcher":"(","hooks":[{"type":"command","command":"x"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &fakeHookRunner{respond: func(context.Context, dservice.HookRunRequest) valueobject.HookVerdict {
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "should never fire"}
	}}
	svc := &hookScriptSvc{steps: []hookStep{
		{text: "run", calls: []hookCall{{id: "call_1", name: "exec", input: `{"command":"true"}`}}},
		{text: "done"},
	}}
	d, bundle := hookDeps(t, svc, store, runner)
	tool := &hookTool{schema: allowlistSchema(t, "exec"), text: "ok"}
	bundle.Tools = map[string]dservice.Tool{"exec": tool}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "go")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if tool.calls != 1 {
		t.Fatalf("tool ran %d times, want 1", tool.calls)
	}
	runner.mu.Lock()
	calls := len(runner.calls)
	runner.mu.Unlock()
	if calls != 0 {
		t.Fatalf("a broken hook file ran %d hooks", calls)
	}
}

// TestHookSnapshotUnaffectedByEditMidTurn pins ADR-0023 §2: the file is read
// when the turn starts, so an edit applies from the next turn.
func TestHookSnapshotUnaffectedByEditMidTurn(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{}
	svc := &hookScriptSvc{steps: []hookStep{
		{text: "run", calls: []hookCall{{id: "call_1", name: "exec", input: `{"command":"true"}`}}},
		{text: "done"},
	}}
	d, bundle := hookDeps(t, svc, store, runner)
	tool := &hookTool{schema: allowlistSchema(t, "exec"), text: "ok"}
	bundle.Tools = map[string]dservice.Tool{"exec": tool}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "go")
	// The edit lands after the turn read its snapshot and before the tool
	// hook would run.
	svc.onCall = func(n int, _ *aggregate.Conversation) {
		if n != 1 {
			return
		}
		file, err := store.Load(t.Context())
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := store.Save(t.Context(), `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"new.sh"}]}]}}`, file.Revision); err != nil {
			t.Error(err)
		}
	}
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	pre := runner.requests(enum.HookEventPreToolUse)
	if len(pre) != 1 || pre[0].Command.Command != "pre.sh" {
		t.Fatalf("PreToolUse hooks = %+v, want the snapshot's pre.sh", pre)
	}
	// The first turn ended on the snapshot's own Stop hook: pre.sh was the
	// only tool hook, and stop.sh ran once.
	if stops := runner.requests(enum.HookEventStop); len(stops) != 1 || stops[0].Command.Command != "stop.sh" {
		t.Fatalf("first turn's Stop hooks = %+v, want the snapshot's stop.sh", stops)
	}
	preCount, stopCount := len(runner.requests(enum.HookEventPreToolUse)), len(runner.requests(enum.HookEventStop))
	// The next turn reads the new file.
	svc2 := &hookScriptSvc{steps: []hookStep{
		{text: "run", calls: []hookCall{{id: "call_2", name: "exec", input: `{"command":"true"}`}}},
		{text: "ok"},
	}}
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc2, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("second runTurn: %v", err)
	}
	pre = runner.requests(enum.HookEventPreToolUse)
	if len(pre) != preCount+1 || pre[len(pre)-1].Command.Command != "new.sh" {
		t.Fatalf("the second turn's PreToolUse hooks = %+v, want new.sh", pre)
	}
	if stops := runner.requests(enum.HookEventStop); len(stops) != stopCount {
		t.Fatalf("second turn ran a Stop hook the new file does not have: %+v", stops)
	}
}

// TestHookStopBlocksUpToThreeTimes pins ADR-0023 §6: a Stop block sends the
// reason back and the turn continues, at most three times per turn; the
// fourth block is not applied and the turn completes.
func TestHookStopBlocksUpToThreeTimes(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventStop {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "tests still fail"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	svc := &hookScriptSvc{steps: []hookStep{{text: "I am done"}}}
	d, bundle := hookDeps(t, svc, store, runner)
	d.Config.MaxTurnStep = 8
	conv := seedRoom(t, d.Convs, "room", "fix the tests")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if svc.calls != 4 {
		t.Fatalf("provider calls = %d, want 4 (three Stop continuations)", svc.calls)
	}
	stops := runner.requests(enum.HookEventStop)
	if len(stops) != 4 {
		t.Fatalf("Stop hook ran %d times, want 4", len(stops))
	}
	var firstActive, laterActive *bool
	for i, req := range stops {
		var payload hookPayload
		if err := json.Unmarshal(req.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.StopHookActive == nil || payload.LastAssistantMessage != "I am done" {
			t.Fatalf("stop payload %d = %+v", i, payload)
		}
		if i == 0 {
			firstActive = payload.StopHookActive
		} else {
			laterActive = payload.StopHookActive
		}
	}
	if *firstActive || !*laterActive {
		t.Fatalf("stop_hook_active: first=%v later=%v", *firstActive, *laterActive)
	}
	reminders := hookReminders(t, d.Convs, "room")
	if len(reminders) != 3 {
		t.Fatalf("stop reminders = %d, want 3", len(reminders))
	}
	want := entity.ReminderText(entity.RecordReminder("hook:Stop", "The owner's Stop hook asks you to keep going before you finish:\n\ntests still fail"))
	if reminders[0].Content() != want {
		t.Fatalf("stop reminder = %q, want %q", reminders[0].Content(), want)
	}
	// Only the last reply is the turn's answer: it alone carries the stats.
	loaded, _ := d.Convs.Load(t.Context(), "room")
	answers := 0
	stamped := 0
	for _, m := range loaded.Messages() {
		if m.Role() == enum.RoleAssistant && m.Content() == "I am done" {
			answers++
			if !m.TurnStats().IsZero() {
				stamped++
			}
		}
	}
	if answers != 4 || stamped != 1 {
		t.Fatalf("answers = %d, stamped = %d", answers, stamped)
	}
	if loaded.Terminal() != "completed" {
		t.Fatalf("terminal = %q", loaded.Terminal())
	}
}

// TestHookStopNotAppliedOnTheLastStep pins that a block on the turn's last
// step is not applied: there is no step left to continue into.
func TestHookStopNotAppliedOnTheLastStep(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "keep going"}
	}}
	svc := &hookScriptSvc{steps: []hookStep{{text: "final"}}}
	d, bundle := hookDeps(t, svc, store, runner)
	d.Config.MaxTurnStep = 2
	conv := seedRoom(t, d.Convs, "room", "go")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if svc.calls != 2 {
		t.Fatalf("provider calls = %d, want 2 (one continuation, then the last step completes)", svc.calls)
	}
	if stops := runner.requests(enum.HookEventStop); len(stops) != 2 {
		t.Fatalf("Stop hook ran %d times, want 2", len(stops))
	}
	if reminders := hookReminders(t, d.Convs, "room"); len(reminders) != 1 {
		t.Fatalf("stop reminders = %d, want 1", len(reminders))
	}
	loaded, _ := d.Convs.Load(t.Context(), "room")
	if loaded.Terminal() != "completed" {
		t.Fatalf("terminal = %q", loaded.Terminal())
	}
	// The last run record of the Stop hook says it blocked.
	rec := runner.LastRuns()[dservice.HookRunKey{Event: enum.HookEventStop, Command: "stop.sh"}]
	if rec.Outcome != valueobject.HookOutcomeBlocked {
		t.Fatalf("last run = %+v, want blocked", rec)
	}
}

// TestHookStopContinueFalseEndsTurn pins that continue:false ends the turn on
// Stop whatever another hook says.
func TestHookStopContinueFalseEndsTurn(t *testing.T) {
	store := hookStore(t, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.sh"},{"type":"command","command":"b.sh"}]}]}}`)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Command.Command == "a.sh" {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "a says keep going"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK, End: true}
	}}
	svc := &hookScriptSvc{steps: []hookStep{{text: "done"}}}
	d, bundle := hookDeps(t, svc, store, runner)
	conv := seedRoom(t, d.Convs, "room", "go")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	// Both hooks of the event run at once — the decision is merged after.
	if svc.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", svc.calls)
	}
	if reminders := hookReminders(t, d.Convs, "room"); len(reminders) != 0 {
		t.Fatalf("continue:false still appended a reminder: %+v", reminders)
	}
}

// TestHookStopCanceledCommitsFinishedReply pins ADR-0023 §6: the owner
// pressing stop while Stop hooks run kills them and commits the finished
// reply as the completed turn's answer.
func TestHookStopCanceledCommitsFinishedReply(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	var once sync.Once
	runner := &fakeHookRunner{}
	runner.respond = func(ctx context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventStop {
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeFailed, Detail: "canceled"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}
	svc := &hookScriptSvc{steps: []hookStep{{text: "finished work"}}}
	d, bundle := hookDeps(t, svc, store, runner)
	conv := seedRoom(t, d.Convs, "room", "go")
	go func() {
		<-entered
		cancel()
	}()
	if err := d.runTurn(ctx, "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	loaded, _ := d.Convs.Load(t.Context(), "room")
	if loaded.Terminal() != "completed" {
		t.Fatalf("terminal = %q", loaded.Terminal())
	}
	last := loaded.Last()
	if last == nil || last.Content() != "finished work" || !!last.TurnStats().IsZero() {
		t.Fatalf("reply after the stop: %+v", last)
	}
	if reminders := hookReminders(t, d.Convs, "room"); len(reminders) != 0 {
		t.Fatalf("reminders = %d, want none", len(reminders))
	}
}

// TestHookCancelDuringToolHookCancelsTheTurn pins that a cancel landing while
// a tool hook runs takes the turn's normal cancel path, not a hook failure.
func TestHookCancelDuringToolHookCancelsTheTurn(t *testing.T) {
	for _, cancelEvent := range []enum.HookEvent{enum.HookEventPreToolUse, enum.HookEventPostToolUse} {
		t.Run(string(cancelEvent), func(t *testing.T) {
			store := hookStore(t, oneHookEverywhere)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			entered := make(chan struct{})
			var once sync.Once
			runner := &fakeHookRunner{}
			runner.respond = func(ctx context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
				if req.Event == cancelEvent {
					once.Do(func() { close(entered) })
					<-ctx.Done()
					return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeFailed, Detail: "canceled"}
				}
				return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
			}
			svc := &hookScriptSvc{steps: []hookStep{
				{text: "run", calls: []hookCall{{id: "call_1", name: "exec", input: `{"command":"true"}`}}},
				{text: "done"},
			}}
			d, bundle := hookDeps(t, svc, store, runner)
			tool := &hookTool{schema: allowlistSchema(t, "exec"), text: "ok"}
			bundle.Tools = map[string]dservice.Tool{"exec": tool}
			d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
			conv := seedRoom(t, d.Convs, "room", "go")
			go func() {
				<-entered
				cancel()
			}()
			err := d.runTurn(ctx, "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
			ae := apperror.As(err)
			if err == nil || ae.StatusCode() != 408 {
				t.Fatalf("err = %v, want 408 turn canceled", err)
			}
			// A stop during PreToolUse leaves the call without an answer from
			// the hook, so the tool must not run on it.
			want := 1
			if cancelEvent == enum.HookEventPreToolUse {
				want = 0
			}
			if tool.calls != want {
				t.Fatalf("tool ran %d times, want %d", tool.calls, want)
			}
		})
	}
}

// TestHookPostToolUseSkipsHarnessCalls pins ADR-0023 §3: PostToolUse follows a
// tool an executor ran; a call the harness answers itself runs none.
func TestHookPostToolUseSkipsHarnessCalls(t *testing.T) {
	runner := &fakeHookRunner{}
	target := &hookTool{schema: extSchema(t, "srv", "mcp__srv__ping", `{"type":"object"}`, enum.MCPHTTP), text: "pong"}
	svc := &hookScriptSvc{steps: []hookStep{
		{text: "look", calls: []hookCall{{id: "call_1", name: dservice.ToolMCPSearch, input: `{"query":"ping"}`}}},
		{text: "ping", calls: []hookCall{{id: "call_2", name: dservice.ToolMCPCall, input: `{"ref":"mcp__srv__ping","arguments":{}}`}}},
		{text: "done"},
	}}
	d, bundle := hookDeps(t, svc, hookStore(t, oneHookEverywhere), runner)
	bundle.Extra = hookExtra{tools: []dservice.Tool{target}}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "ping the server")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if target.calls != 1 {
		t.Fatalf("the MCP target ran %d times", target.calls)
	}
	post := runner.requests(enum.HookEventPostToolUse)
	if len(post) != 1 {
		t.Fatalf("PostToolUse ran %d times, want 1", len(post))
	}
	var payload hookPayload
	_ = json.Unmarshal(post[0].Payload, &payload)
	if payload.ToolName != "mcp__srv__ping" || payload.ToolUseID != "call_2" {
		t.Fatalf("post payload = %+v", payload)
	}
}

// TestHookBlockedSteerIsRecalledAndTurnContinues pins ADR-0023 §6: a steered
// message is judged when the turn takes it; a block withdraws the steer, the
// turn goes on, and the owner is told why and gets the words back.
func TestHookBlockedSteerIsRecalledAndTurnContinues(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			var payload hookPayload
			_ = json.Unmarshal(req.Payload, &payload)
			if strings.Contains(payload.Prompt, "forbidden") {
				return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "steer refused"}
			}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	svc := &hookScriptSvc{steps: []hookStep{{text: "first answer"}}}
	svc.onCall = func(n int, conv *aggregate.Conversation) {}
	d, bundle := hookDeps(t, svc, store, runner)
	conv := seedRoom(t, d.Convs, "room", "go")
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	receipt, err := box.SubmitBefore(valueobject.UserInput{Text: "forbidden words", InputID: "steer-1", Origin: enum.TurnOriginChannel, Chat: &valueobject.ChatSource{Channel: "telegram"}}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	var refused []string
	d.ChannelRefused = func(source valueobject.ChatSource) { refused = append(refused, source.Channel) }
	var events []event.TurnEvent
	var mu sync.Mutex
	onEvent := func(ev event.TurnEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, onEvent, box, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if receipt.State() != SteeringRecalled {
		t.Fatalf("receipt = %s, want %s", receipt.State(), SteeringRecalled)
	}
	loaded, _ := d.Convs.Load(t.Context(), "room")
	for _, m := range loaded.Messages() {
		if strings.Contains(m.Content(), "forbidden words") {
			t.Fatalf("a blocked steer reached history: %q", m.Content())
		}
	}
	if last := loaded.Last(); last == nil || last.Content() != "first answer" {
		t.Fatalf("the turn did not go on: %+v", loaded.Last())
	}
	var recalled, notice bool
	for _, ev := range events {
		if ev.Kind() == enum.TurnEventSteerRecalled && ev.SteerInputID() == "steer-1" {
			recalled = true
		}
		if ev.Kind() == enum.TurnEventNotice && ev.NoticeSeverity() == enum.NoticeWarning && strings.Contains(ev.Delta(), "steer refused") {
			notice = true
		}
	}
	if !recalled || !notice {
		t.Fatalf("events: recalled=%v notice=%v (%d events)", recalled, notice, len(events))
	}
	if len(refused) != 1 || refused[0] != "telegram" {
		t.Fatalf("the chat was told %v", refused)
	}
	// The model was never handed the blocked steer's words: the prompt hook
	// saw it once and the provider request carries only the seeded line.
	if calls := svc.calls; calls != 1 {
		t.Fatalf("provider calls = %d", calls)
	}
}

// TestHookConfinedTurnBlocksButAddsNoReminder pins ADR-0023 §7: a confined
// turn's hooks can block, but no harness reminder reaches its model, and its
// Stop hooks do not run.
func TestHookConfinedTurnBlocksButAddsNoReminder(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		switch req.Event {
		case enum.HookEventPreToolUse:
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "blocked in a confined turn", Contexts: []string{"should not appear"}}
		case enum.HookEventStop:
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "stop should not run"}
		case enum.HookEventUserPromptSubmit:
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK, Contexts: []string{"prompt context dropped"}}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	svc := &hookScriptSvc{steps: []hookStep{
		{text: "run", calls: []hookCall{{id: "call_1", name: "exec", input: `{"command":"true"}`}}},
		{text: "done"},
	}}
	d, bundle := hookDeps(t, svc, store, runner)
	tool := &hookTool{schema: allowlistSchema(t, "exec"), text: "ok"}
	bundle.Tools = map[string]dservice.Tool{"exec": tool}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "go")
	// A scoped contact's rules confined this turn; exec is the one grant.
	ctx := dservice.WithContactAccess(t.Context(), valueobject.AccessRules{Tools: []valueobject.AccessCategory{valueobject.AccessExec}})
	if err := d.runTurn(ctx, "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if tool.calls != 0 {
		t.Fatalf("the confined turn executed a blocked call %d times", tool.calls)
	}
	if reminders := hookReminders(t, d.Convs, "room"); len(reminders) != 0 {
		t.Fatalf("a confined turn stored %d reminders: %+v", len(reminders), reminders)
	}
	if stops := runner.requests(enum.HookEventStop); len(stops) != 0 {
		t.Fatalf("a confined turn ran Stop hooks: %+v", stops)
	}
	if pre := runner.requests(enum.HookEventPreToolUse); len(pre) != 1 {
		t.Fatalf("PreToolUse ran %d times", len(pre))
	}
}

// TestHookBlockedInputLeavesQueueRecalled pins ADR-0023 §6: a blocked message's
// durable input leaves the queue as recalled — never held — so it does not
// hold up the next one.
func TestHookBlockedInputLeavesQueueRecalled(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "not now"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	svc := &hookScriptSvc{steps: []hookStep{{text: "never"}}}
	d, _ := hookDeps(t, svc, store, runner)
	queue := &hookQueue{state: map[string]string{}}
	d.Inputs = queue
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "m1", Message: "blocked words", InputID: "cl_abc"}
	j.Result = make(chan error, 1)
	j.Bind("room2", nil)
	err := j.Execute(t.Context())
	if apperror.As(err).Code() != CodeHookBlocked {
		t.Fatalf("err = %v, want hook_blocked", err)
	}
	queue.mu.Lock()
	state := queue.state["cl_abc"]
	queue.mu.Unlock()
	if state != "recalled" {
		t.Fatalf("durable input state = %q, want recalled", state)
	}
}

// hookQueue is a durable input queue fake that remembers only each record's
// state, so a block's recall is visible.
type hookQueue struct {
	drepo.InputQueue
	mu    sync.Mutex
	state map[string]string
}

func (q *hookQueue) Claim(_ context.Context, inputID, _ string, _ time.Time) (entity.AcceptedInput, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.state[inputID] = "claimed"
	return entity.AcceptedInput{}, nil
}

func (q *hookQueue) RecallClaimed(_ context.Context, inputID string, _ time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.state[inputID] = "recalled"
	return nil
}

func (q *hookQueue) HoldInput(_ context.Context, inputID, _ string, _ time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.state[inputID] = "held"
	return nil
}

func (q *hookQueue) MarkPersisted(_ context.Context, inputID string, _ time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.state[inputID] = "persisted"
	return nil
}

// hookExtra is the reloadable tool source a deferred MCP tool rides in.
type hookExtra struct{ tools []dservice.Tool }

func (e hookExtra) Tool(name string) (dservice.Tool, bool) {
	for _, t := range e.tools {
		if t.Schema().Name() == name {
			return t, true
		}
	}
	return nil, false
}
func (e hookExtra) Tools() []dservice.Tool { return e.tools }

// TestHookMCPCallFiresForTheTargetName pins ADR-0023 §3: an MCP tool reached
// through mcp_call is judged under its own wire name, never the wrapper's,
// and its PostToolUse runs under that name too.
func TestHookMCPCallFiresForTheTargetName(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventPreToolUse {
			var payload hookPayload
			_ = json.Unmarshal(req.Payload, &payload)
			if payload.ToolName == "mcp__srv__ping" {
				return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "mcp is off"}
			}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	target := &hookTool{schema: extSchema(t, "srv", "mcp__srv__ping", `{"type":"object","properties":{"host":{"type":"string"}}}`, enum.MCPHTTP), text: "pong"}
	svc := &hookScriptSvc{steps: []hookStep{
		{text: "ping it", calls: []hookCall{{id: "call_1", name: dservice.ToolMCPCall, input: `{"ref":"mcp__srv__ping","arguments":{"host":"web-1"}}`}}},
		{text: "ok, no ping"},
	}}
	d, bundle := hookDeps(t, svc, store, runner)
	bundle.Extra = hookExtra{tools: []dservice.Tool{target}}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "ping the server")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if target.calls != 0 {
		t.Fatalf("a blocked MCP target ran %d times", target.calls)
	}
	loaded, _ := d.Convs.Load(t.Context(), "room")
	var out string
	failed := false
	for _, m := range loaded.Messages() {
		for _, c := range m.ToolCalls() {
			if c.ID() == "call_1" {
				out, failed = c.Output(), c.Failed()
			}
		}
	}
	if out != "error: a PreToolUse hook blocked this call: mcp is off" || !failed {
		t.Fatalf("result = %q failed=%v", out, failed)
	}
	pre := runner.requests(enum.HookEventPreToolUse)
	if len(pre) != 1 {
		t.Fatalf("PreToolUse ran %d times, want 1 (the target, not the wrapper)", len(pre))
	}
	var payload hookPayload
	_ = json.Unmarshal(pre[0].Payload, &payload)
	if payload.ToolName != "mcp__srv__ping" || string(payload.ToolInput) != `{"host":"web-1"}` || payload.ToolUseID != "call_1" {
		t.Fatalf("pre payload = %+v", payload)
	}
	if post := runner.requests(enum.HookEventPostToolUse); len(post) != 0 {
		t.Fatalf("a blocked target ran PostToolUse: %+v", post)
	}
}

// TestHookPromptCancelCancelsTheSend pins that a cancel landing while the
// UserPromptSubmit hook runs ends the send canceled and stores nothing.
func TestHookPromptCancelCancelsTheSend(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	var once sync.Once
	runner := &fakeHookRunner{}
	runner.respond = func(ctx context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeFailed, Detail: "canceled"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}
	svc := &hookScriptSvc{steps: []hookStep{{text: "never"}}}
	d, _ := hookDeps(t, svc, store, runner)
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "m1", Message: "hello"}
	j.Result = make(chan error, 1)
	j.Bind("cancelroom", nil)
	go func() {
		<-entered
		cancel()
	}()
	err := j.Execute(ctx)
	if ae := apperror.As(err); err == nil || ae.StatusCode() != 408 {
		t.Fatalf("err = %v, want 408 turn canceled", err)
	}
	if _, lerr := d.Convs.Load(t.Context(), "cancelroom"); lerr == nil {
		t.Fatal("a canceled send left its fresh room behind")
	}
	if svc.calls != 0 {
		t.Fatalf("provider called %d times for a canceled send", svc.calls)
	}
}

// TestHookCriticToolCalls pins ADR-0023 §6 for a fusion critic: its read calls
// run the tool hooks, a block is the call's own result, and a stop that lands
// during the hook leaves the tool unrun.
func TestHookCriticToolCalls(t *testing.T) {
	legs := []criticLeg{
		{calls: []criticCallSpec{{id: "call_1", name: "read_file", input: `{"path":"/work/note.txt"}`}}},
		{text: "Reviewed."},
	}
	t.Run("block", func(t *testing.T) {
		svc := &criticScript{legs: legs}
		driver, read, _, _ := criticToolBundle(t, "the file body")
		d, _, _, _ := criticFixture(t, svc, driver)
		d.Hooks = apphooks.New(hookStore(t, oneHookEverywhere), nil, nil)
		d.HookRunner = &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
			if req.Event == enum.HookEventPreToolUse {
				return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "private file"}
			}
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
		}}
		res, err := d.Critique(t.Context(), criticInput(t, "plan", "check"))
		if err != nil || res != "Reviewed." {
			t.Fatalf("review = %q, %v", res, err)
		}
		if len(read.runs()) != 0 {
			t.Fatalf("a blocked read ran: %v", read.runs())
		}
		if got := svc.seen[1].outputs["call_1"]; got != "error: a PreToolUse hook blocked this call: private file" {
			t.Fatalf("result = %q", got)
		}
	})
	t.Run("stop", func(t *testing.T) {
		driver, read, _, _ := criticToolBundle(t, "the file body")
		d, _, _, _ := criticFixture(t, &criticScript{legs: legs}, driver)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		d.Hooks = apphooks.New(hookStore(t, oneHookEverywhere), nil, nil)
		d.HookRunner = &fakeHookRunner{respond: func(context.Context, dservice.HookRunRequest) valueobject.HookVerdict {
			cancel()
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeFailed, Detail: "canceled"}
		}}
		_, _ = d.Critique(ctx, criticInput(t, "plan", "check"))
		if len(read.runs()) != 0 {
			t.Fatalf("a stopped review still read: %v", read.runs())
		}
	})
}
