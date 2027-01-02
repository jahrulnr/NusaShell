package job

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// hangingTool blocks until its ctx dies and answers the ctx error with no
// output — the shape a stuck process takes once the seam deadline fires.
type hangingTool struct{ schema valueobject.ToolSchema }

func newHangingTool(t *testing.T, name string, perm enum.ToolPermission) *hangingTool {
	t.Helper()
	schema, err := valueobject.NewToolSchema(name, "blocks forever",
		json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`),
		true, perm)
	if err != nil {
		t.Fatal(err)
	}
	return &hangingTool{schema: schema}
}

func (h *hangingTool) Schema() valueobject.ToolSchema { return h.schema }

func (h *hangingTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	<-ctx.Done()
	return dservice.ToolResult{}, ctx.Err()
}

// hangThenAnswerSvc asks for one exec call, then answers final text once
// the call's result comes back — the second answer existing at all is the
// proof the turn continued past the timed-out tool.
type hangThenAnswerSvc struct{ calls int }

func (s *hangThenAnswerSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	m, err := entity.NewMessage(enum.RoleAssistant, "done after the timeout")
	if err != nil {
		return tr, err
	}
	if s.calls == 1 {
		call, err := entity.NewToolCall("call_1", "exec", `{"command":"sleep 999"}`, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		if err := m.AddToolCall(call); err != nil {
			return tr, err
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m.SetFinishReason(enum.FinishReasonStop)
	}
	tr.Message = &m
	return tr, nil
}

func shrinkDeadline(t *testing.T, d time.Duration) {
	t.Helper()
	old := toolCallDeadline
	toolCallDeadline = d
	t.Cleanup(func() { toolCallDeadline = old })
}

// The turn seam: a tool that outlives the ceiling is recorded as a
// timed-out result — the shared wording, marked failed — and the turn
// continues to its next provider step. Mutation target: dropping the
// WithTimeout at this seam leaves the parent ctx (2s below) as the only
// stopper, so the turn dies canceled instead of completing — red.
func TestToolDeadlineIsATimedOutResultNotACancel(t *testing.T) {
	shrinkDeadline(t, 150*time.Millisecond)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	tool := newHangingTool(t, "exec", enum.ToolPermissionAgent)
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "hi")

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	svc := &hangThenAnswerSvc{}
	err := d.runTurn(ctx, "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
	if err != nil {
		t.Fatalf("a timed-out tool must not end the turn: %v", err)
	}
	if svc.calls < 2 {
		t.Fatalf("provider calls = %d — the turn never continued past the tool", svc.calls)
	}

	loaded, lerr := d.Convs.Load(t.Context(), "room")
	if lerr != nil {
		t.Fatal(lerr)
	}
	var found *entity.ToolCall
	for _, m := range loaded.Messages() {
		for i := range m.ToolCalls() {
			c := m.ToolCalls()[i]
			if c.ID() == "call_1" {
				found = &c
			}
		}
	}
	if found == nil {
		t.Fatal("the exec call is not in the persisted history")
	}
	if found.Output() != dservice.ToolCallTimeoutText {
		t.Fatalf("tool output = %q, want the shared %q", found.Output(), dservice.ToolCallTimeoutText)
	}
	if !found.Failed() {
		t.Fatal("a timed-out call is a failed call — the record must say so")
	}
	if last := loaded.Last(); last == nil || last.Content() != "done after the timeout" {
		t.Fatalf("last = %+v, want the answer after the timeout", last)
	}
}

// internalTimeoutTool fails inside the turn's ceiling with its own typed
// timeout — the browser's shape on a busy host, not a four-minute hang.
type internalTimeoutTool struct{ schema valueobject.ToolSchema }

func newInternalTimeoutTool(t *testing.T) *internalTimeoutTool {
	t.Helper()
	schema, err := valueobject.NewToolSchema("exec", "times out internally",
		json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return &internalTimeoutTool{schema: schema}
}

func (x *internalTimeoutTool) Schema() valueobject.ToolSchema { return x.schema }

func (x *internalTimeoutTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{}, &dservice.ToolTimeout{What: "the browser", Wait: 15 * time.Second, Err: context.DeadlineExceeded}
}

// A tool's own typed timeout is the readable outcome even though the turn's
// four-minute ceiling never fired; failed stays true either way.
func TestToolInternalTimeoutUsesReadableFailureText(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	tool := newInternalTimeoutTool(t)
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &hangThenAnswerSvc{}
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	var found *entity.ToolCall
	for _, m := range conv.Messages() {
		for i := range m.ToolCalls() {
			c := m.ToolCalls()[i]
			if c.ID() == "call_1" {
				found = &c
			}
		}
	}
	if found == nil {
		t.Fatal("the exec call is not in history")
	}
	want := "timed out: waited 15s for the browser to answer. The target or this host may be busy; try again, or give it more time first."
	if found.Output() != want {
		t.Fatalf("tool output = %q, want %q", found.Output(), want)
	}
	if !found.Failed() {
		t.Fatal("an internal timeout is a failed call")
	}
}

// quickSystemTool answers immediately — the control proving the build
// reaches the tools after the stuck one.
func quickSystemTool(t *testing.T) dservice.Tool {
	t.Helper()
	schema, err := valueobject.NewToolSchema("quick", "answers at once",
		json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionSystem)
	if err != nil {
		t.Fatal(err)
	}
	return quickTool{schema}
}

type quickTool struct{ schema valueobject.ToolSchema }

func (q quickTool) Schema() valueobject.ToolSchema { return q.schema }

func (q quickTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{Text: "quick answer"}, nil
}

// The hydration seam: a system tool that outlives the ceiling is recorded
// as timed out — the shared wording — and the context build continues to
// the remaining tools. Mutation target: dropping the WithTimeout at this
// seam leaves the parent ctx as the only stopper, so the build aborts
// with the ctx error instead of returning records — red.
func TestHydrationDeadlineIsATimedOutRecord(t *testing.T) {
	shrinkDeadline(t, 150*time.Millisecond)
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"stuck": newHangingTool(t, "stuck", enum.ToolPermissionSystem),
		"quick": quickSystemTool(t),
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	contexts, err := bundle.ToolContexts(ctx, nil)
	if err != nil {
		t.Fatalf("a timed-out hydration tool must not abort the build: %v", err)
	}
	if len(contexts) != 2 {
		t.Fatalf("contexts = %+v, want both records — the build must continue past the timeout", contexts)
	}
	byName := map[string]ToolContext{}
	for _, c := range contexts {
		byName[c.Name] = c
	}
	if byName["stuck"].Output != dservice.ToolCallTimeoutText {
		t.Fatalf("hydration output = %q, want the shared %q", byName["stuck"].Output, dservice.ToolCallTimeoutText)
	}
	if byName["quick"].Output != "quick answer" {
		t.Fatalf("the tool after the timeout = %q, want its own answer", byName["quick"].Output)
	}
}

// slowSummary delegates to the real summary tool after a delay — the fold
// work the ceiling must never cut.
type slowSummary struct {
	inner dservice.Tool
	delay time.Duration
}

func (s slowSummary) Schema() valueobject.ToolSchema { return s.inner.Schema() }

func (s slowSummary) Execute(ctx context.Context, call entity.ToolCall, emit dservice.ToolEmitter) (dservice.ToolResult, error) {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return dservice.ToolResult{}, ctx.Err()
	}
	return s.inner.Execute(ctx, call, emit)
}

// The written exception: compaction is NOT capped. With the seam deadline
// shrunk to 50ms and a fold whose summary needs ~200ms, the fold still
// completes and the turn finishes — if anyone wraps compact.go's
// summary.Execute in the deadline, this test turns red.
func TestCompactionIsNotCapped(t *testing.T) {
	shrinkDeadline(t, 50*time.Millisecond)
	slow := slowSummary{inner: mustSummaryTool(t), delay: 200 * time.Millisecond}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: slow,
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 64, CompactBudgetPct: 100, CompactKeepTail: 2},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	model := entity.Model{}
	model.SetContextWindow(entity.DefaultUnknownMaxOutputTokens + 500)
	schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"push": fatTool{schema: schema}}}
	svc := &longTurnSvc{}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("a fold longer than the seam deadline must still complete: %v", err)
	}
	if svc.handoffs.Load() == 0 {
		t.Fatal("no fold happened — the test proves nothing")
	}
	if conv.Last().Content() != "done" {
		t.Fatalf("the turn must finish past the slow fold: %+v", conv.Last())
	}
}

// slowTool answers after a pause longer than the shrunken ceiling.
type slowTool struct{ schema valueobject.ToolSchema }

func (s slowTool) Schema() valueobject.ToolSchema { return s.schema }

func (s slowTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	select {
	case <-time.After(400 * time.Millisecond):
		return dservice.ToolResult{Text: "the sidekick's report"}, nil
	case <-ctx.Done():
		return dservice.ToolResult{}, ctx.Err()
	}
}

// callThenAnswerSvc asks for one call of name, then answers final text.
type callThenAnswerSvc struct {
	name  string
	calls int
}

func (s *callThenAnswerSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	m, err := entity.NewMessage(enum.RoleAssistant, "reviewed")
	if err != nil {
		return tr, err
	}
	if s.calls == 1 {
		call, err := entity.NewToolCall("call_1", s.name, `{"message":"build it"}`, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		if err := m.AddToolCall(call); err != nil {
			return tr, err
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m.SetFinishReason(enum.FinishReasonStop)
	}
	tr.Message = &m
	return tr, nil
}

// A fusion lead's wait is the one call the turn seam does not bound: it runs
// past the ceiling and its report is the call's output. Mutation target:
// dropping the dservice.Unbounded check records the timed-out text instead.
func TestSidekickWaitOutlivesTheTurnSeam(t *testing.T) {
	shrinkDeadline(t, 100*time.Millisecond)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	schema, err := valueobject.NewToolSchema(dservice.ToolSidekick, "hands off and waits",
		json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}}}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{dservice.ToolSidekick: slowTool{schema}}}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "lead", "build the endpoint")
	if err := conv.SetFusion("fusion_pair"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	svc := &callThenAnswerSvc{name: dservice.ToolSidekick}
	if err := d.runTurn(ctx, "lead", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	loaded, err := d.Convs.Load(t.Context(), "lead")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages() {
		for _, c := range m.ToolCalls() {
			if c.ID() == "call_1" {
				if c.Output() != "the sidekick's report" || c.Failed() {
					t.Fatalf("the wait recorded %q failed=%v, want the report", c.Output(), c.Failed())
				}
				return
			}
		}
	}
	t.Fatal("the sidekick call is not in the persisted history")
}
