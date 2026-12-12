package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	toolproject "github.com/jahrulnr/nusashell/infrastructure/service/tool/project"
	toolskill "github.com/jahrulnr/nusashell/infrastructure/service/tool/skill"
	toolsummary "github.com/jahrulnr/nusashell/infrastructure/service/tool/summary"
)

// mustSummaryTool builds the injected compaction contract once per Deps.
func mustSummaryTool(t *testing.T) dservice.Tool {
	t.Helper()
	tool, err := toolsummary.NewSummaryTool()
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

// isFoldRequest reports whether conv is the compaction scratch: its
// history carries the handoff instruction, a message no live room ever
// holds. The tool catalog cannot tell the two apart — the summary schema
// rides every room's surface so the turn and the fold send the same
// tools array.
func isFoldRequest(conv *aggregate.Conversation) bool {
	for _, m := range conv.Messages() {
		if strings.Contains(m.Content(), "[CONTEXT THRESHOLD REACHED]") {
			return true
		}
	}
	return false
}

// requireWorkspaceContext asserts msg is the workspace context record the
// turn loop appends after an editable user line: a system-role hydration
// message carrying one completed injection-typed `workspace` call whose
// JSON input names dir and whose stored output is exactly `workspace
// changed to <dir-or-(unset)>` — no measured latency.
func requireWorkspaceContext(t *testing.T, msg entity.Message, dir string) {
	t.Helper()
	if msg.Role() != enum.RoleSystem || msg.Editable() {
		t.Fatalf("workspace context = %v editable=%v, want a synthetic system record", msg.Role(), msg.Editable())
	}
	if msg.Content() != "" {
		t.Fatalf("workspace context content=%q", msg.Content())
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].Name() != "workspace" || calls[0].Type() != enum.TooltypeInjection {
		t.Fatalf("workspace context calls = %+v", calls)
	}
	var input struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(calls[0].Input()), &input); err != nil {
		t.Fatalf("workspace input is not valid JSON: %q", calls[0].Input())
	}
	if input.Path != dir {
		t.Fatalf("workspace input path = %q, want %q", input.Path, dir)
	}
	shown := dir
	if shown == "" {
		shown = "(unset)"
	}
	if want := "workspace changed to " + shown; calls[0].Output() != want {
		t.Fatalf("workspace output = %q, want %q", calls[0].Output(), want)
	}
	if calls[0].OutputLatency() != "" {
		t.Fatalf("injection latency = %q, want empty — a stored record, not an execution", calls[0].OutputLatency())
	}
}

// countWorkspaceContexts tallies the injection records in a history — at
// most one live pin per directory: an unchanged pin is not repeated.
func countWorkspaceContexts(msgs []entity.Message) int {
	n := 0
	for _, m := range msgs {
		for _, call := range m.ToolCalls() {
			if call.Type() == enum.TooltypeInjection && call.Name() == "workspace" {
				n++
			}
		}
	}
	return n
}

// seedRoom builds a saved conversation holding one editable user line —
// the runTurn precondition every turn test starts from.
func seedRoom(t *testing.T, convs drepo.Conversation, convID, text string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(t.Context(), convID, user); err != nil {
		t.Fatal(err)
	}
	return conv
}

// hydrationDeps wires the full job surface — conversation and provider
// repos plus the local environment — so Edit and Send run end to end
// against a scripted service.
func hydrationDeps(t *testing.T, svc dservice.TextModelService) Deps {
	t.Helper()
	prov, err := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	m, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	return Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Providers:   providers,
		Environments: map[enum.Environment]EnvironmentDriver{
			enum.EnvironmentLocal: EnvironmentBundle{
				Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
			},
		},
		Config: config.ConversationConfig{MaxTurnStep: 4},
	}
}

// A completed turn is [user, workspace record, assistant]: the record
// cites the bound workspace as valid JSON even with quoting in the path,
// the system prompt stays verbatim, and the write persists.
func TestRunTurnAppendsWorkspaceContextAfterEditableLine(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	dir := `/tmp/work "quoted"\dir` // exercises JSON escaping end to end
	conv := seedRoom(t, d.Convs, "room", "hi")
	conv.SetWorkspace(dir)
	conv.SetSystemPrompt("EMBEDDED PROMPT — untouched")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	svc := &captureSvc{}
	// The driver's default must lose to the binding.
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{DefaultRoot: "/elsewhere"}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("history = %d msgs, want user+context+answer", len(msgs))
	}
	requireWorkspaceContext(t, msgs[1], dir)
	if msgs[2].Role() != enum.RoleAssistant || msgs[2].Content() != "done" {
		t.Fatalf("reply = %+v", msgs[2])
	}
	if svc.sawPrompt != "EMBEDDED PROMPT — untouched" {
		t.Fatalf("provider saw prompt %q — the embedded prompt must pass through verbatim", svc.sawPrompt)
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != 3 {
		t.Fatalf("persisted history = %d, want 3", len(stored.Messages()))
	}
	requireWorkspaceContext(t, stored.Messages()[1], dir)
}

// With no bound workspace the record cites the driver's fallback root;
// with neither it renders "(unset)" and binds nothing into tool context.
func TestRunTurnWorkspaceContextFallbackAndUnset(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &captureSvc{}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{DefaultRoot: "/srv/root"}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	requireWorkspaceContext(t, conv.Messages()[1], "/srv/root")

	conv2 := seedRoom(t, d.Convs, "empty", "hi")
	if err := d.runTurn(t.Context(), "empty", conv2, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	requireWorkspaceContext(t, conv2.Messages()[1], "")
	if out := conv2.Messages()[1].ToolCalls()[0].Output(); !strings.Contains(out, "(unset)") {
		t.Fatalf("unset workspace output = %q, want the (unset) marker", out)
	}
}

// The record is exact-turn state, not a loop step: a tool round-trip
// ends on an assistant message, so no second record lands.
func TestRunTurnSingleContextThroughToolLoop(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"push": pushTool{schema: schema}}}
	svc := &steerFoldSvc{}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	// user / workspace record / assistant+push call / assistant done
	if len(msgs) != 4 {
		t.Fatalf("history = %d msgs, want 4", len(msgs))
	}
	requireWorkspaceContext(t, msgs[1], "")
	if got := countWorkspaceContexts(msgs); got != 1 {
		t.Fatalf("workspace records = %d, want exactly 1 per editable line", got)
	}
	if msgs[3].Content() != "done" {
		t.Fatalf("final answer = %q", msgs[3].Content())
	}
}

// overflowOnceSvc 413s the first real call with no append — the
// provider's own overflow verdict — then serves the scratch summary and
// the retried send.
type overflowOnceSvc struct{ realCalls atomic.Int32 }

func (s *overflowOnceSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	if isFoldRequest(conv) {
		m, _ := entity.NewMessage(enum.RoleAssistant, "")
		tc, err := entity.NewToolCall("sum_1", toolsummary.ToolName, `{"text":"CHECKPOINT"}`, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
		conv.Append(m)
		return nil
	}
	if s.realCalls.Add(1) == 1 {
		return apperror.New(413, "context overflow", errors.New("too long"))
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	conv.Append(m)
	return nil
}

// keepTail=1 is the tightest tail the config admits: after the 413-driven
// fold, exactly one workspace record survives — seated right before the
// retried reply — and the retry does not append a duplicate.
func TestRunTurn413KeepTailOneLeavesSingleContext(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, CompactKeepTail: 1},
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &overflowOnceSvc{}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("history = %d msgs, want checkpoint+context+answer: %+v", len(msgs), msgs)
	}
	if msgs[0].UserType() != enum.LLMUserTypeCompaction || len(msgs[0].ToolCalls()) != 0 {
		t.Fatalf("head = %+v, want the compaction checkpoint", msgs[0])
	}
	requireWorkspaceContext(t, msgs[1], "")
	if msgs[2].Content() != "done" {
		t.Fatalf("retried reply = %q", msgs[2].Content())
	}
	if got := countWorkspaceContexts(msgs); got != 1 {
		t.Fatalf("workspace records = %d, want 1 — the retry must not duplicate it", got)
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != 3 || countWorkspaceContexts(stored.Messages()) != 1 {
		t.Fatalf("persisted tail = %d msgs %d records", len(stored.Messages()), countWorkspaceContexts(stored.Messages()))
	}
}

// Editing a user line rewrites the turn: RewriteFrom drops the old
// workspace record with the rest of the suffix, and the regenerated turn
// writes a fresh one citing the room's current binding.
func TestEditDropsAndRegeneratesWorkspaceContext(t *testing.T) {
	svc := &captureSvc{}
	d := hydrationDeps(t, svc)
	conv := seedRoom(t, d.Convs, "room", "original")
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	conv.SetWorkspace("/ws/one")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	driver := d.Environments[enum.EnvironmentLocal]
	model, ok := mustProviderModel(t, d, "gw1", "m1")
	if !ok {
		t.Fatal("seed provider missing m1")
	}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	before, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Messages()) != 3 {
		t.Fatalf("seeded history = %d, want 3", len(before.Messages()))
	}
	oldContextID := before.Messages()[1].ID()

	j := &Edit{Deps: d, MsgID: before.Messages()[0].ID(), Content: "edited"}
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	after, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := after.Messages()
	if len(msgs) != 3 || msgs[0].Content() != "edited" {
		t.Fatalf("regenerated history = %+v", msgs)
	}
	requireWorkspaceContext(t, msgs[1], "/ws/one")
	if msgs[1].ID() == oldContextID {
		t.Fatal("the rewritten turn must mint a fresh workspace record, not keep the old one")
	}
	if got := countWorkspaceContexts(msgs); got != 1 {
		t.Fatalf("workspace records = %d, want exactly 1", got)
	}
	if msgs[2].Content() != "done" {
		t.Fatalf("regenerated answer = %q", msgs[2].Content())
	}
}

func mustProviderModel(t *testing.T, d Deps, providerID, modelID string) (entity.Model, bool) {
	t.Helper()
	prov, err := d.Providers.Load(t.Context(), providerID)
	if err != nil {
		return entity.Model{}, false
	}
	return prov.Model(modelID)
}

// dirProbe records the workspace dir bound into tool execution context —
// the same value the workspace record cites.
type dirProbe struct {
	schema valueobject.ToolSchema
	saw    string
}

func (t *dirProbe) Schema() valueobject.ToolSchema { return t.schema }
func (t *dirProbe) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.saw = dservice.WorkspaceDir(ctx)
	return dservice.ToolResult{Text: "ok"}, nil
}

// dirProbeSvc asks for the probe tool on call 1 and answers on call 2.
type dirProbeSvc struct{ calls atomic.Int32 }

func (s *dirProbeSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	var m entity.Message
	if s.calls.Add(1) == 1 {
		m, _ = entity.NewMessage(enum.RoleAssistant, "need a tool")
		tc, err := entity.NewToolCall("call_1", "probe", `{}`, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m, _ = entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
	}
	conv.Append(m)
	return nil
}

// wsImitator scripts the model imitating the hydration call it observed.
type wsImitator struct{ calls atomic.Int32 }

func (s *wsImitator) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	var m entity.Message
	if s.calls.Add(1) == 1 {
		m, _ = entity.NewMessage(enum.RoleAssistant, "checking the workspace")
		tc, err := entity.NewToolCall("call_1", "workspace", `{"path":"/somewhere"}`, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m, _ = entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
	}
	conv.Append(m)
	return nil
}

// A model that imitates the workspace pin it observed gets the permission
// gate, not the executor: the call name resolves in the catalog but
// ToolPermissionSystem keeps it out of the agent's reach.
func TestWorkspaceImitationDeniedByPermissionGate(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	wsSchema, _ := valueobject.NewToolSchema("workspace", "hydration record", nil, true, enum.ToolPermissionSystem)
	driver := EnvironmentBundle{
		DefaultRoot: "/ws",
		Tools:       map[string]dservice.Tool{"workspace": &dirProbe{schema: wsSchema}},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, &wsImitator{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	var denied bool
	for _, m := range msgs {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "workspace" && tc.Type() == enum.TooltypeOrigin {
				denied = true
				if tc.Output() != "error: tool not permitted" {
					t.Fatalf("imitated call output = %q, want the permission denial", tc.Output())
				}
			}
		}
	}
	if !denied {
		t.Fatal("imitated workspace call missing from history")
	}
}

// TurnWorkspace resolves one value per turn — the binding first, then the
// driver's default — and runTurn binds that single value into tool
// execution context (exec cwd included) and into the record's text.
func TestTurnWorkspaceBindingFallbackAndExecution(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	probeSchema, _ := valueobject.NewToolSchema("probe", "captures dir", nil, true, enum.ToolPermissionAgent)

	// No binding → the driver's default reaches the tool and the record.
	probe := &dirProbe{schema: probeSchema}
	driver := EnvironmentBundle{
		DefaultRoot: "/fallback/dir",
		Tools:       map[string]dservice.Tool{"probe": probe},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	if got := TurnWorkspace(conv, driver); got != "/fallback/dir" {
		t.Fatalf("unbound TurnWorkspace = %q, want the fallback", got)
	}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, &dirProbeSvc{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if probe.saw != "/fallback/dir" {
		t.Fatalf("tool ctx workspace = %q, want the fallback", probe.saw)
	}
	requireWorkspaceContext(t, conv.Messages()[1], "/fallback/dir")

	// A binding wins over the default for both consumers.
	probe2 := &dirProbe{schema: probeSchema}
	driver2 := EnvironmentBundle{
		DefaultRoot: "/fallback/dir",
		Tools:       map[string]dservice.Tool{"probe": probe2},
	}
	conv2 := seedRoom(t, d.Convs, "bound", "go")
	conv2.SetWorkspace("/bound/dir")
	if got := TurnWorkspace(conv2, driver2); got != "/bound/dir" {
		t.Fatalf("bound TurnWorkspace = %q, want the binding", got)
	}
	if err := d.runTurn(t.Context(), "bound", conv2, driver2, nil, entity.Model{}, &dirProbeSvc{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if probe2.saw != "/bound/dir" {
		t.Fatalf("tool ctx workspace = %q, want the binding", probe2.saw)
	}
	requireWorkspaceContext(t, conv2.Messages()[1], "/bound/dir")
}

// fatTool answers with an oversized result — enough context weight to
// trip the next step's budget check inside a tiny model window.
type fatTool struct{ schema valueobject.ToolSchema }

func (t fatTool) Schema() valueobject.ToolSchema { return t.schema }
func (t fatTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{Text: strings.Repeat("x", 4000)}, nil
}

// foldWatchSvc serves the compaction scratch call (the summary tool is
// offered only there), asks for "push" on the first real call — whose
// fat result is what trips the budget — and on the second real call
// records whether a workspace record sat at the tail it was handed,
// proving the pin lands ahead of the provider call it feeds. failAt
// numbers a real call to fail with a bare 413 — the provider's own
// overflow verdict — appending nothing.
type foldWatchSvc struct {
	realCalls atomic.Int32
	failAt    int32 // real call number to 413; 0 = never
	tailWS    bool
}

func (s *foldWatchSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	if isFoldRequest(conv) {
		m, _ := entity.NewMessage(enum.RoleAssistant, "")
		tc, err := entity.NewToolCall("sum_1", toolsummary.ToolName, `{"text":"CHECKPOINT"}`, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
		conv.Append(m)
		return nil
	}
	n := s.realCalls.Add(1)
	if n == s.failAt {
		return apperror.New(413, "context overflow", errors.New("too long"))
	}
	var m entity.Message
	if n == 1 {
		m, _ = entity.NewMessage(enum.RoleAssistant, "need a tool")
		tc, err := entity.NewToolCall("call_1", "push", `{}`, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		if last := conv.Last(); last != nil {
			for _, tc := range last.ToolCalls() {
				if tc.Type() == enum.TooltypeInjection && tc.Name() == "workspace" {
					s.tailWS = true
				}
			}
		}
		m, _ = entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
	}
	conv.Append(m)
	return nil
}

// The fold fires mid-turn on a tail that ends with the answered
// assistant call — the user line's record is sealed inside the
// checkpoint — so the turn re-pins the workspace for the provider call
// that follows: [checkpoint, answered call, fresh record, reply].
func TestRunTurnCompactRepinsWorkspaceContext(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, CompactBudgetPct: 100, CompactKeepTail: 1},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	conv.SetWorkspace("/ws/repin")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	// A window barely over the output reserve leaves a 500-token input
	// allowance: the seed turn fits, the fat tool result overflows it.
	model := entity.Model{}
	model.SetContextWindow(entity.DefaultUnknownMaxOutputTokens + 500)
	schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"push": fatTool{schema: schema}}}
	svc := &foldWatchSvc{}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 4 {
		t.Fatalf("history = %d msgs, want checkpoint+call+record+answer: %+v", len(msgs), msgs)
	}
	if msgs[0].UserType() != enum.LLMUserTypeCompaction || len(msgs[0].ToolCalls()) != 0 {
		t.Fatalf("head = %+v, want the compaction checkpoint", msgs[0])
	}
	if msgs[1].Role() != enum.RoleAssistant || !msgs[1].ToolCalls()[0].HasOutput() {
		t.Fatalf("kept tail = %+v, want the answered assistant call", msgs[1])
	}
	requireWorkspaceContext(t, msgs[2], "/ws/repin")
	if msgs[3].Content() != "done" {
		t.Fatalf("final answer = %q", msgs[3].Content())
	}
	if !svc.tailWS {
		t.Fatal("the post-fold provider call saw no workspace record at the tail — the model ran blind")
	}
	if got := countWorkspaceContexts(msgs); got != 1 {
		t.Fatalf("workspace records = %d, want 1 — the sealed one stays inside the checkpoint", got)
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != 4 || countWorkspaceContexts(stored.Messages()) != 1 {
		t.Fatalf("persisted history = %d msgs %d records", len(stored.Messages()), countWorkspaceContexts(stored.Messages()))
	}
	requireWorkspaceContext(t, stored.Messages()[2], "/ws/repin")
}

// The provider's own 413 verdict folds mid-turn onto the same kind of
// non-editable tail — the kept assistant call — so the retried call
// must find the workspace re-pinned exactly as after a budget fold:
// [checkpoint, answered call, fresh record, reply].
func TestRunTurn413FoldRepinsWorkspaceContext(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, CompactKeepTail: 1},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	conv.SetWorkspace("/ws/repin")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"push": pushTool{schema: schema}}}
	// The second real call 413s into a fold whose kept tail is the
	// answered assistant call — the seed line's record is sealed.
	svc := &foldWatchSvc{failAt: 2}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 4 {
		t.Fatalf("history = %d msgs, want checkpoint+call+record+answer: %+v", len(msgs), msgs)
	}
	if msgs[0].UserType() != enum.LLMUserTypeCompaction || len(msgs[0].ToolCalls()) != 0 {
		t.Fatalf("head = %+v, want the compaction checkpoint", msgs[0])
	}
	if msgs[1].Role() != enum.RoleAssistant || !msgs[1].ToolCalls()[0].HasOutput() {
		t.Fatalf("kept tail = %+v, want the answered assistant call", msgs[1])
	}
	requireWorkspaceContext(t, msgs[2], "/ws/repin")
	if msgs[3].Content() != "done" {
		t.Fatalf("retried reply = %q", msgs[3].Content())
	}
	if !svc.tailWS {
		t.Fatal("the retried provider call saw no workspace record at the tail — the model ran blind")
	}
	if got := countWorkspaceContexts(msgs); got != 1 {
		t.Fatalf("workspace records = %d, want 1 — the sealed one stays inside the checkpoint", got)
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != 4 || countWorkspaceContexts(stored.Messages()) != 1 {
		t.Fatalf("persisted history = %d msgs %d records", len(stored.Messages()), countWorkspaceContexts(stored.Messages()))
	}
	requireWorkspaceContext(t, stored.Messages()[2], "/ws/repin")
}

// A fold whose kept tail retains the live pin must NOT re-pin: the dedup
// scan sees the surviving same-directory record and suppresses the
// append — [checkpoint, kept pin, kept call, reply], one pin total.
func TestRunTurn413FoldKeepsPinSuppressesRepin(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, CompactKeepTail: 2},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	conv.SetWorkspace("/ws/kept")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"push": pushTool{schema: schema}}}
	svc := &foldWatchSvc{failAt: 2}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 4 {
		t.Fatalf("history = %d msgs, want checkpoint+pin+call+answer: %+v", len(msgs), msgs)
	}
	requireWorkspaceContext(t, msgs[1], "/ws/kept")
	if msgs[2].Role() != enum.RoleAssistant || !msgs[2].ToolCalls()[0].HasOutput() {
		t.Fatalf("kept tail = %+v, want the answered assistant call", msgs[2])
	}
	if msgs[3].Content() != "done" {
		t.Fatalf("retried reply = %q", msgs[3].Content())
	}
	if got := countWorkspaceContexts(msgs); got != 1 {
		t.Fatalf("workspace records = %d, want 1 — the kept pin suppresses a second", got)
	}
}

// The same loop shape without a fold keeps the old contract: a bare
// assistant tail is not pinned — the record stays behind the editable
// line that earned it.
func TestRunTurnNoFoldLeavesNonEditableTailUnpinned(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, CompactBudgetPct: 100, CompactKeepTail: 1},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"push": fatTool{schema: schema}}}
	svc := &foldWatchSvc{}
	// The default window is wide enough that the fat result never
	// reaches the budget — the fold branch never fires.
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 4 {
		t.Fatalf("history = %d msgs, want user+record+call+answer", len(msgs))
	}
	requireWorkspaceContext(t, msgs[1], "")
	if msgs[2].Role() != enum.RoleAssistant || msgs[3].Content() != "done" {
		t.Fatalf("tail = %+v, want the call then the answer with no record between", msgs[2:])
	}
	if svc.tailWS {
		t.Fatal("a non-editable tail was pinned without a fold — the re-pin belongs to the fold only")
	}
	if got := countWorkspaceContexts(msgs); got != 1 {
		t.Fatalf("workspace records = %d, want the 1 behind the user line", got)
	}
}

// A pin already live in the tail for the same directory is not repeated —
// an identical record per editable line spends tokens without telling the
// model anything new. A directory change, or a tail that lost the pin to
// compaction, still records.
func TestWorkspacePinSkipsWhenUnchanged(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	driver := EnvironmentBundle{DefaultRoot: "/fallback/dir"}
	conv := seedRoom(t, d.Convs, "room", "first")
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, doneSvc{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	requireWorkspaceContext(t, conv.Messages()[1], "/fallback/dir")

	// A second turn over the same directory adds no second pin.
	user2, _ := entity.NewMessage(enum.RoleUser, "second")
	conv.Append(user2)
	if _, err := d.Convs.AppendMessage(t.Context(), "room", user2); err != nil {
		t.Fatal(err)
	}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, doneSvc{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if got := countWorkspaceContexts(conv.Messages()); got != 1 {
		t.Fatalf("pins = %d, want 1 — the live pin already cites this dir", got)
	}

	// A bound workspace change is a real change: the new dir pins again
	// and the newest record is what the wire cites.
	conv.SetWorkspace("/other/dir")
	user3, _ := entity.NewMessage(enum.RoleUser, "third")
	conv.Append(user3)
	if _, err := d.Convs.AppendMessage(t.Context(), "room", user3); err != nil {
		t.Fatal(err)
	}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, doneSvc{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if got := countWorkspaceContexts(conv.Messages()); got != 2 {
		t.Fatalf("pins = %d, want 2 — a dir change must re-record", got)
	}
	requireWorkspaceContext(t, conv.Messages()[len(conv.Messages())-2], "/other/dir")
}

// originContexts lists the injection records that name where a turn came
// from, oldest first.
func originContexts(msgs []entity.Message) []entity.ToolCall {
	var out []entity.ToolCall
	for _, m := range msgs {
		for _, call := range m.ToolCalls() {
			if call.Type() == enum.TooltypeInjection && call.Name() == "origin" {
				out = append(out, call)
			}
		}
	}
	return out
}

// A turn records its origin next to the workspace pin. The same origin is
// not repeated while its record is still in the live tail; a different
// one — or a zero/unknown origin that has nothing to say — is handled
// without churning history.
func TestRunTurnRecordsOriginAndDedups(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "room", "first")
	driver := EnvironmentBundle{DefaultRoot: "/work"}
	turn := func(text string, origin valueobject.TurnOrigin) {
		t.Helper()
		user, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(user)
		if _, err := d.Convs.AppendMessage(t.Context(), "room", user); err != nil {
			t.Fatal(err)
		}
		if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, doneSvc{}, nil, nil, origin); err != nil {
			t.Fatal(err)
		}
	}

	turn("web turn", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if got := originContexts(conv.Messages()); len(got) != 1 {
		t.Fatalf("origin records = %d, want 1: %+v", len(got), got)
	} else {
		call := got[0]
		if call.Input() != `{"kind":"web"}` || call.Output() != "turn origin: web" {
			t.Fatalf("web origin = %q %q", call.Input(), call.Output())
		}
		if call.OutputLatency() != "" {
			t.Fatalf("origin latency = %q, want empty — a stored record, not an execution", call.OutputLatency())
		}
	}

	// The live tail still carries the web record, so a second web turn
	// adds nothing.
	turn("another web turn", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if got := originContexts(conv.Messages()); len(got) != 1 {
		t.Fatalf("origin records = %d, want 1 — unchanged origin repeated", len(got))
	}

	// A channel turn is a real change and records its name.
	turn("from chat", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"})
	got := originContexts(conv.Messages())
	if len(got) != 2 {
		t.Fatalf("origin records = %d, want 2", len(got))
	}
	if got[1].Input() != `{"kind":"channel","name":"telegram"}` || got[1].Output() != "turn origin: chat channel telegram" {
		t.Fatalf("channel origin = %q %q", got[1].Input(), got[1].Output())
	}

	// An automation names the run, and the zero/unknown values write
	// nothing.
	turn("scheduled", valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "Daily report"})
	turn("no origin", valueobject.TurnOrigin{})
	turn("bad origin", valueobject.TurnOrigin{Kind: "carrier-pigeon"})
	got = originContexts(conv.Messages())
	if len(got) != 3 {
		t.Fatalf("origin records = %d, want 3: %+v", len(got), got)
	}
	if got[2].Output() != `turn origin: automation "Daily report"` {
		t.Fatalf("automation origin = %q", got[2].Output())
	}

	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(originContexts(stored.Messages())) != 3 {
		t.Fatal("origin records did not persist")
	}
}

// contextScript is an EnvironmentDriver whose ToolContexts returns a
// scripted record set — it exercises the job's append contract without a
// real hydrator.
type contextScript struct {
	EnvironmentBundle
	contexts []ToolContext
	err      error
}

func (s *contextScript) ToolContexts(_ context.Context, _ map[string]bool) ([]ToolContext, error) {
	return s.contexts, s.err
}

// Each environment tool context lands as its own injection call under the
// real tool name, gathered on a single hidden system message per pass.
func TestAppendToolContextsRecordsEachCallOnOneMessage(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	driver := &contextScript{contexts: []ToolContext{
		{Name: "runtime_context", Input: `{"path":"/ws"}`, Output: `{"currentDate":"2026-01-01T00:00:00Z"}`},
		{Name: "skills", Input: `{"path":"/ws"}`, Output: "catalog"},
		{Name: "workspace", Input: `{"path":"/ws"}`, Output: "paths"},
	}}
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, driver, ""); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 {
		t.Fatalf("history = %d messages, want 2", len(msgs))
	}
	record := msgs[1]
	if record.Role() != enum.RoleSystem {
		t.Fatalf("role = %s, want %s", record.Role(), enum.RoleSystem)
	}
	calls := record.ToolCalls()
	if len(calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(calls))
	}
	for i, want := range []struct{ name, input, output string }{
		{"runtime_context", `{"path":"/ws"}`, `{"currentDate":"2026-01-01T00:00:00Z"}`},
		{"skills", `{"path":"/ws"}`, "catalog"},
		{"workspace", `{"path":"/ws"}`, "paths"},
	} {
		call := calls[i]
		if call.Name() != want.name {
			t.Fatalf("call[%d].Name = %q, want %q", i, call.Name(), want.name)
		}
		if call.Input() != want.input {
			t.Fatalf("call[%d].Input = %q, want %q", i, call.Input(), want.input)
		}
		if call.Type() != enum.TooltypeInjection {
			t.Fatalf("call[%d].Type = %s, want %s", i, call.Type(), enum.TooltypeInjection)
		}
		if !strings.HasPrefix(call.ID(), "call_") {
			t.Fatalf("call[%d].ID = %q, want the minted call_ shape", i, call.ID())
		}
		if !call.HasOutput() || call.Output() != want.output {
			t.Fatalf("call[%d].Output = %q, want %q", i, call.Output(), want.output)
		}
		if call.OutputLatency() != "" {
			t.Fatalf("call[%d].Latency = %q, want empty — a stored record, not an execution", i, call.OutputLatency())
		}
	}
	stored, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != 2 || len(stored.Messages()[1].ToolCalls()) != 3 {
		t.Fatal("the gathered record did not persist")
	}
}

// Volatile-only churn must not re-record: a tool that renders a fresh
// timestamp every pass supplies a Dedup normalizer and the job compares
// semantic content only. A semantic change still re-records — and
// persists the full-fidelity output, never the key.
func TestAppendToolContextsDedupsOnNormalizedOutput(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")

	dedup := func(out string) string {
		var snapshot map[string]any
		if err := json.Unmarshal([]byte(out), &snapshot); err != nil {
			return out
		}
		delete(snapshot, "currentDate")
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return out
		}
		return string(raw)
	}
	contexts := func(date, env string) []ToolContext {
		return []ToolContext{{
			Name:   "runtime_context",
			Input:  `{"path":"/ws"}`,
			Output: fmt.Sprintf(`{"currentDate":%q,"environment":%q}`, date, env),
			Dedup:  dedup,
		}}
	}
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{contexts: contexts("2026-01-01T00:00:00Z", "nusashell")}, ""); err != nil {
		t.Fatal(err)
	}
	if got := len(conv.Messages()); got != 2 {
		t.Fatalf("history = %d messages, want 2", got)
	}

	// Same semantic payload behind a fresh timestamp: still one record.
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{contexts: contexts("2026-01-01T00:00:13Z", "nusashell")}, ""); err != nil {
		t.Fatal(err)
	}
	if got := len(conv.Messages()); got != 2 {
		t.Fatalf("volatile-only change re-recorded — history = %d, want 2", got)
	}

	// A semantic change re-records with the full output, timestamp and all.
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{contexts: contexts("2026-01-01T00:00:26Z", "nusashell 1.2")}, ""); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("semantic change skipped — history = %d, want 3", len(msgs))
	}
	call := msgs[2].ToolCalls()[0]
	if want := `{"currentDate":"2026-01-01T00:00:26Z","environment":"nusashell 1.2"}`; call.Output() != want {
		t.Fatalf("output = %q, want %q", call.Output(), want)
	}
}

// Only the records whose (name, input, normalized output) changed are
// carried on the next pass's message; same-name records dedup per input
// so one untouched record never anchors another same-name rescan.
func TestAppendToolContextsReRecordsOnlyChanged(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	pass := func(skills, pathsA, pathsB string) error {
		return d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{contexts: []ToolContext{
			{Name: "skills", Input: `{"path":"/ws"}`, Output: skills},
			{Name: "workspace", Input: `{"path":"/ws/a"}`, Output: pathsA},
			{Name: "workspace", Input: `{"path":"/ws/b"}`, Output: pathsB},
		}}, "")
	}
	if err := pass("catalog", "bin-a", "bin-b"); err != nil {
		t.Fatal(err)
	}
	if err := pass("catalog", "bin-a", "bin-b v2"); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("history = %d messages, want 3", len(msgs))
	}
	calls := msgs[2].ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("re-recorded calls = %d, want 1", len(calls))
	}
	if calls[0].Name() != "workspace" || calls[0].Input() != `{"path":"/ws/b"}` {
		t.Fatalf("re-recorded %s %s, want workspace /ws/b", calls[0].Name(), calls[0].Input())
	}

	// Nothing changed at all → no new message.
	if err := pass("catalog", "bin-a", "bin-b v2"); err != nil {
		t.Fatal(err)
	}
	if got := len(conv.Messages()); got != 3 {
		t.Fatalf("unchanged pass re-recorded — history = %d, want 3", got)
	}
}

// An empty context set writes nothing, and a production error aborts the
// pass before any partial record is persisted.
func TestAppendToolContextsEmptyAndError(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{}, ""); err != nil {
		t.Fatal(err)
	}
	if got := len(conv.Messages()); got != 1 {
		t.Fatalf("empty contexts wrote a message — history = %d, want 1", got)
	}
	want := errors.New("production failed")
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{err: want}, ""); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if got := len(conv.Messages()); got != 1 {
		t.Fatalf("failed pass wrote a message — history = %d, want 1", got)
	}
}

// tickingTool renders a fresh timestamp every pass — the volatile-output
// shape that defeated verbatim dedup — but its DedupKey strips it so the
// record dedups on semantic content.
type tickingTool struct {
	schema valueobject.ToolSchema
	tick   int
}

func (t *tickingTool) Schema() valueobject.ToolSchema { return t.schema }
func (t *tickingTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.tick++
	return dservice.ToolResult{Text: fmt.Sprintf(`{"tick":%d,"payload":%q}`, t.tick, t.schema.Name())}, nil
}
func (t *tickingTool) DedupKey(output string) string {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(output), &parsed); err != nil {
		return output
	}
	delete(parsed, "tick")
	raw, err := json.Marshal(parsed)
	if err != nil {
		return output
	}
	return string(raw)
}

// The bundle executes every enabled system-callable tool sorted by name
// against the workspace pin input: an agent-only tool produces no
// context, a failing tool still returns a record carrying the error
// text, and a ToolDeduper tool attaches its normalizer. Two passes
// differing only in the volatile field dedup to one record.
func TestBundleToolContextsRunsSystemToolsSorted(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	sysSchema := func(name string) valueobject.ToolSchema {
		s, err := valueobject.NewToolSchema(name, "stub "+name, nil, true, enum.ToolPermissionSystem)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	agentSchema, err := valueobject.NewToolSchema("agent_only", "stub", nil, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	zeta := &tickingTool{schema: sysSchema("zeta_ctx")}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"zeta_ctx":   zeta,
		"alpha_ctx":  &tickingTool{schema: sysSchema("alpha_ctx")},
		"agent_only": &skillDiscovery{schema: agentSchema},
	}}
	ctx := dservice.WithWorkspaceDir(t.Context(), "/ws")
	contexts, err := driver.ToolContexts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(contexts) != 2 {
		t.Fatalf("contexts = %d, want 2 — the agent-only tool produces none", len(contexts))
	}
	if contexts[0].Name != "alpha_ctx" || contexts[1].Name != "zeta_ctx" {
		t.Fatalf("context order = %s, %s — want sorted by name", contexts[0].Name, contexts[1].Name)
	}
	if contexts[0].Input != `{"path":"/ws"}` {
		t.Fatalf("input = %q, want the workspace pin shape", contexts[0].Input)
	}
	for i, c := range contexts {
		if c.Dedup == nil {
			t.Fatalf("contexts[%d] lost its normalizer — a volatile-output tool must carry DedupKey", i)
		}
	}

	// Two passes differing only in the ticking field record once.
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, "/ws"); err != nil {
		t.Fatal(err)
	}
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, "/ws"); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 || len(msgs[1].ToolCalls()) != 2 {
		t.Fatalf("volatile churn re-recorded — history = %d messages", len(msgs))
	}
	if zeta.tick < 2 {
		t.Fatalf("dedup skipped execution — tick = %d, want a render per pass", zeta.tick)
	}
}

// With a project carrying extra folders, the generic context pass used to
// write a `workspace` record naming only the path while the pin wrote
// path+folders — two pins a turn, and "newest pin wins" dedup split. The
// context input must now carry the same folders so one record serves both
// producers.
func TestBundleToolContextsPinCarriesExtraFolders(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	schema, err := valueobject.NewToolSchema("workspace", "stub", nil, true, enum.ToolPermissionSystem)
	if err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"workspace": &skillDiscovery{schema: schema, text: "pinned"},
	}}
	ctx := dservice.WithWorkspaceDir(t.Context(), "/ws")
	ctx = dservice.WithExtraFolders(ctx, []string{"/ws/other"})
	contexts, err := driver.ToolContexts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(contexts) != 1 || contexts[0].Input != `{"path":"/ws","folders":["/ws/other"]}` {
		t.Fatalf("context input = %+v, want the full pin shape", contexts)
	}
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, "/ws"); err != nil {
		t.Fatal(err)
	}
	if err := d.appendWorkspaceContext(ctx, conv.ID(), conv, "/ws"); err != nil {
		t.Fatal(err)
	}
	if got := countWorkspaceContexts(conv.Messages()); got != 1 {
		t.Fatalf("workspace records = %d, want 1 — the pin must dedup against the context record", got)
	}
	dead, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.appendToolContexts(dead, conv.ID(), conv, driver, "/ws"); err != context.Canceled {
		t.Fatalf("cancel = %v", err)
	}
	if got := len(conv.Messages()); got != 2 {
		t.Fatalf("canceled pass wrote a message — history = %d, want 2", got)
	}
}

// projectRecords are the live project_context injection records — the
// layout orientation the harness writes, never an agent call.
func projectRecords(conv *aggregate.Conversation) []entity.ToolCall {
	var calls []entity.ToolCall
	for _, msg := range conv.Messages() {
		for _, call := range msg.ToolCalls() {
			if call.Type() == enum.TooltypeInjection && call.Name() == toolproject.ToolName {
				calls = append(calls, call)
			}
		}
	}
	return calls
}

// A record whose only difference is a directory's file count must dedup
// against the live one: the layout is orientation, and files come and go
// under it on every unrelated edit. A changed layout or AGENTS.md still
// re-records — this is value dedup, not a "same name, skip" shortcut.
func TestProjectContextNotReinjectedWhenOnlyCountsChange(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "project-counts", "go")
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("cmd/app/main.go", "package main")
	write("cmd/app/util.go", "package util")
	tool, err := toolproject.NewProjectContextTool(repoworkspace.NewLocal(), root)
	if err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{toolproject.ToolName: tool}}
	ctx := dservice.WithWorkspaceDir(t.Context(), root)

	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, root); err != nil {
		t.Fatal(err)
	}
	records := projectRecords(conv)
	if len(records) != 1 {
		t.Fatalf("first pass records = %d, want 1", len(records))
	}
	if out := records[0].Output(); !strings.Contains(out, "cmd/ — 2 files") || !strings.Contains(out, "app/ — 2 files") {
		t.Fatalf("fixture did not render the counts:\n%s", out)
	}

	// A file below the displayed depth moves both counts and no name.
	write("cmd/app/deep/more.go", "package deep")
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, root); err != nil {
		t.Fatal(err)
	}
	if got := len(projectRecords(conv)); got != 1 {
		t.Fatalf("a count-only change re-recorded the layout — records = %d, want 1", got)
	}

	// A real change still refreshes the record.
	write("AGENTS.md", "rules v2")
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, root); err != nil {
		t.Fatal(err)
	}
	if got := len(projectRecords(conv)); got != 2 {
		t.Fatalf("an edited AGENTS.md did not re-record — records = %d, want 2", got)
	}
}

// scriptedSkillsStore is a drepo.Skills whose catalog a test mutates
// between hydration passes — the real SkillsTool reads it on every pass.
type scriptedSkillsStore struct{ catalog drepo.SkillCatalog }

func (s *scriptedSkillsStore) List(context.Context, string) (drepo.SkillCatalog, error) {
	return s.catalog, nil
}
func (s *scriptedSkillsStore) ListAcross(context.Context, string, []string) (drepo.SkillCatalog, map[string]string, error) {
	return s.catalog, nil, nil
}
func (s *scriptedSkillsStore) Read(context.Context, string, string) (drepo.Skill, string, error) {
	return drepo.Skill{}, "", errors.New("read not scripted")
}

// skillsDeltaDriver wires the real skills tool — DeltaHydration included —
// as the driver's only tool.
func skillsDeltaDriver(t *testing.T, store *scriptedSkillsStore) EnvironmentBundle {
	t.Helper()
	tool, err := toolskill.NewSkillsTool(store)
	if err != nil {
		t.Fatal(err)
	}
	return EnvironmentBundle{Tools: map[string]dservice.Tool{"skills": tool}}
}

func deltaSkill(name string) drepo.Skill {
	return drepo.Skill{
		Name:        name,
		Description: "does " + name,
		Path:        "/skills/" + name + "/SKILL.md",
		Source:      "builtin",
		Digest:      "d-" + name,
	}
}

func deltaCatalog(names ...string) drepo.SkillCatalog {
	skills := make([]drepo.Skill, 0, len(names))
	for _, name := range names {
		skills = append(skills, deltaSkill(name))
	}
	return drepo.SkillCatalog{Skills: skills}
}

// skillsChangedRecords lists the skills_changed delta notices in the live
// tail — the records a DeltaHydration producer persists instead of the
// full catalog while a baseline stands.
func skillsChangedRecords(conv *aggregate.Conversation) []entity.ToolCall {
	var calls []entity.ToolCall
	for _, msg := range conv.Messages() {
		for _, call := range msg.ToolCalls() {
			if call.Type() == enum.TooltypeInjection && call.Name() == "skills_changed" {
				calls = append(calls, call)
			}
		}
	}
	return calls
}

// seedSkillsRecord writes a skills injection record by hand — the shape an
// older build or a failed render left in the tail — so a test can prove it
// still anchors the delta baseline.
func seedSkillsRecord(t *testing.T, conv *aggregate.Conversation, convs drepo.Conversation, input, output string) {
	t.Helper()
	msg, err := entity.NewMessage(enum.RoleSystem, "")
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.NewID("call", "")
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall(id.String(), "skills", input, enum.TooltypeInjection)
	if err != nil {
		t.Fatal(err)
	}
	call.SetStoredOutput(output, "")
	if err := msg.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	conv.Append(msg)
	if _, err := convs.AppendMessage(t.Context(), conv.ID(), msg); err != nil {
		t.Fatal(err)
	}
}

// The delta cadence end to end: the first pass writes the full catalog,
// an unchanged or digest-only render writes nothing, a real change lands
// one cumulative skills_changed notice, a second change replaces it, and
// reverting to the baseline writes one empty-lists notice before the slot
// goes quiet again.
func TestSkillsDeltaHydrationLifecycle(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "delta-room", "go")
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha", "beta")}
	driver := skillsDeltaDriver(t, store)
	pass := func() {
		t.Helper()
		if err := d.appendToolContexts(t.Context(), conv.ID(), conv, driver, ""); err != nil {
			t.Fatal(err)
		}
	}
	counts := func() (full, notices int) {
		return len(skillRecords(conv)), len(skillsChangedRecords(conv))
	}

	// First step: no baseline in the live tail — the full record lands.
	pass()
	if full, notices := counts(); full != 1 || notices != 0 {
		t.Fatalf("first pass = %d full %d notices, want 1/0", full, notices)
	}

	// Unchanged next step writes nothing.
	pass()
	if full, notices := counts(); full != 1 || notices != 0 {
		t.Fatalf("unchanged pass = %d full %d notices, want 1/0", full, notices)
	}

	// A digest-only change is invisible to the model — nothing at all.
	store.catalog.Skills[0].Digest = "d-alpha-v2"
	pass()
	if full, notices := counts(); full != 1 || notices != 0 {
		t.Fatalf("digest-only pass = %d full %d notices, want 1/0", full, notices)
	}

	// An added skill lands one notice and no second full record.
	store.catalog.Skills = append(store.catalog.Skills, deltaSkill("gamma"))
	pass()
	if full, notices := counts(); full != 1 || notices != 1 {
		t.Fatalf("add pass = %d full %d notices, want 1/1", full, notices)
	}

	// The same state next step writes nothing — the notice dedups.
	pass()
	if full, notices := counts(); full != 1 || notices != 1 {
		t.Fatalf("repeat pass = %d full %d notices, want 1/1", full, notices)
	}

	// A second change writes a cumulative notice against the baseline:
	// both added skills are named, not just the newest.
	store.catalog.Skills = append(store.catalog.Skills, deltaSkill("delta"))
	pass()
	if full, notices := counts(); full != 1 || notices != 2 {
		t.Fatalf("second change = %d full %d notices, want 1/2", full, notices)
	}
	var notice struct {
		Added []struct {
			Name string `json:"name"`
		} `json:"added"`
	}
	if err := json.Unmarshal([]byte(skillsChangedRecords(conv)[1].Output()), &notice); err != nil {
		t.Fatal(err)
	}
	if len(notice.Added) != 2 || notice.Added[0].Name != "delta" || notice.Added[1].Name != "gamma" {
		t.Fatalf("cumulative notice added = %+v, want delta+gamma sorted", notice.Added)
	}

	// Reverting to the baseline writes one empty-lists notice — the model
	// is told the earlier change is gone — then the slot goes quiet.
	store.catalog = deltaCatalog("alpha", "beta")
	pass()
	if full, notices := counts(); full != 1 || notices != 3 {
		t.Fatalf("revert pass = %d full %d notices, want 1/3", full, notices)
	}
	var reverted struct {
		Added   []any `json:"added"`
		Changed []any `json:"changed"`
		Removed []any `json:"removed"`
	}
	if err := json.Unmarshal([]byte(skillsChangedRecords(conv)[2].Output()), &reverted); err != nil {
		t.Fatal(err)
	}
	if len(reverted.Added) != 0 || len(reverted.Changed) != 0 || len(reverted.Removed) != 0 {
		t.Fatalf("revert notice = %+v, want empty lists", reverted)
	}
	pass()
	if full, notices := counts(); full != 1 || notices != 3 {
		t.Fatalf("post-revert pass = %d full %d notices, want 1/3", full, notices)
	}
}

// A baseline sealed by compaction is gone from the live tail, so the next
// pass has nothing to diff against and writes the full catalog again —
// the new record becomes the baseline.
func TestSkillsDeltaHydrationSealedBaselineRerecords(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "delta-fold", "go")
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	driver := skillsDeltaDriver(t, store)
	pass := func() {
		t.Helper()
		if err := d.appendToolContexts(t.Context(), conv.ID(), conv, driver, ""); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	if got := len(skillRecords(conv)); got != 1 {
		t.Fatalf("first pass records = %d, want 1", got)
	}

	// Fold the whole live tail into a checkpoint: the baseline is sealed.
	summary, err := entity.NewMessage(enum.RoleUser, "checkpoint")
	if err != nil {
		t.Fatal(err)
	}
	conv.Compact(summary, len(conv.Messages()), nil)
	if got := len(skillRecords(conv)); got != 0 {
		t.Fatalf("sealed tail still carries %d skills records", got)
	}

	pass()
	records := skillRecords(conv)
	if len(records) != 1 {
		t.Fatalf("post-fold records = %d, want the fresh full catalog", len(records))
	}
	var catalog drepo.SkillCatalog
	if err := json.Unmarshal([]byte(records[0].Output()), &catalog); err != nil || len(catalog.Skills) != 1 {
		t.Fatalf("post-fold record is not a full catalog: %v", err)
	}
	if got := len(skillsChangedRecords(conv)); got != 0 {
		t.Fatalf("post-fold notices = %d, want 0", got)
	}
}

// The baseline is scoped to the binding by the record's input: a rebind
// renders under a new input with no baseline, so the full catalog lands
// for the new workspace even while the old binding's notice stands.
func TestSkillsDeltaHydrationRebindRerecords(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "delta-rebind", "go")
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	driver := skillsDeltaDriver(t, store)
	pass := func(dir string) {
		t.Helper()
		ctx := dservice.WithWorkspaceDir(t.Context(), dir)
		if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, dir); err != nil {
			t.Fatal(err)
		}
	}

	pass("/ws/a")
	store.catalog.Skills = append(store.catalog.Skills, deltaSkill("beta"))
	pass("/ws/a")
	if got := len(skillRecords(conv)); got != 1 || len(skillsChangedRecords(conv)) != 1 {
		t.Fatalf("binding A = %d full %d notices, want 1/1", len(skillRecords(conv)), len(skillsChangedRecords(conv)))
	}

	// The rebind has no baseline for its input: full record, and the old
	// binding's notice neither suppresses nor diffs into it.
	pass("/ws/b")
	records := skillRecords(conv)
	if len(records) != 2 {
		t.Fatalf("post-rebind records = %d, want 2", len(records))
	}
	var input struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(records[1].Input()), &input); err != nil || input.Path != "/ws/b" {
		t.Fatalf("rebind record input = %q", records[1].Input())
	}
	var catalog drepo.SkillCatalog
	if err := json.Unmarshal([]byte(records[1].Output()), &catalog); err != nil || len(catalog.Skills) != 2 {
		t.Fatalf("rebind record is not the full catalog: %v", err)
	}
	if got := len(skillsChangedRecords(conv)); got != 1 {
		t.Fatalf("notices = %d, want still 1 — the rebind wrote no delta", got)
	}
}

// A baseline the tool cannot parse — an error render, an unknown shape —
// is incomparable: the pass falls back to the full record, which becomes
// the new baseline the next pass diffs against.
func TestSkillsDeltaHydrationIncomparableBaselineRerecords(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "delta-error", "go")
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	driver := skillsDeltaDriver(t, store)
	ctx := dservice.WithWorkspaceDir(t.Context(), "/ws")
	seedSkillsRecord(t, conv, d.Convs, `{"path":"/ws"}`, "error: discovery failed")

	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, "/ws"); err != nil {
		t.Fatal(err)
	}
	records := skillRecords(conv)
	if len(records) != 2 {
		t.Fatalf("records = %d, want the error baseline plus the fresh full catalog", len(records))
	}
	var catalog drepo.SkillCatalog
	if err := json.Unmarshal([]byte(records[1].Output()), &catalog); err != nil || len(catalog.Skills) != 1 {
		t.Fatalf("recovery record is not a full catalog: %v", err)
	}
	if got := len(skillsChangedRecords(conv)); got != 0 {
		t.Fatalf("notices = %d, want 0", got)
	}

	// The fresh record is the baseline now: an unchanged pass writes nothing.
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, "/ws"); err != nil {
		t.Fatal(err)
	}
	if got := len(skillRecords(conv)); got != 2 {
		t.Fatalf("post-recovery records = %d, want 2 — the new baseline must hold", got)
	}
}

// A skills record already in the live tail — however it got there — is the
// baseline: an unchanged catalog writes no duplicate full record, and a
// change lands a notice, never a second catalog.
func TestSkillsDeltaHydrationExistingRecordIsBaseline(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "delta-existing", "go")
	catalog := deltaCatalog("alpha", "beta")
	store := &scriptedSkillsStore{catalog: catalog}
	driver := skillsDeltaDriver(t, store)
	ctx := dservice.WithWorkspaceDir(t.Context(), "/ws")

	raw, err := json.MarshalIndent(catalog, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	seedSkillsRecord(t, conv, d.Convs, `{"path":"/ws"}`, string(raw))

	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, "/ws"); err != nil {
		t.Fatal(err)
	}
	if got := len(skillRecords(conv)); got != 1 {
		t.Fatalf("unchanged pass records = %d, want the seeded baseline only", got)
	}

	store.catalog.Skills = append(store.catalog.Skills, deltaSkill("gamma"))
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver, "/ws"); err != nil {
		t.Fatal(err)
	}
	if got := len(skillRecords(conv)); got != 1 || len(skillsChangedRecords(conv)) != 1 {
		t.Fatalf("changed pass = %d full %d notices, want 1/1", len(skillRecords(conv)), len(skillsChangedRecords(conv)))
	}
}

// The @loon sequence replayed on one live tail: 46 skills, then the exact
// mix of digest-only edits and additions that used to re-send the whole
// catalog. The counts are the contract — one full record for the whole
// tail, and one notice per pass that added skills.
func TestSkillsDeltaHydrationLoonReplay(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "delta-replay", "go")
	store := &scriptedSkillsStore{}
	driver := skillsDeltaDriver(t, store)

	next := 0
	add := func(n int) {
		for ; n > 0; n-- {
			store.catalog.Skills = append(store.catalog.Skills, deltaSkill(fmt.Sprintf("skill-%02d", next)))
			next++
		}
	}
	redigest := func(n int) {
		for i := 0; i < n && i < len(store.catalog.Skills); i++ {
			store.catalog.Skills[i].Digest += "+"
		}
	}
	pass := func() {
		t.Helper()
		if err := d.appendToolContexts(t.Context(), conv.ID(), conv, driver, ""); err != nil {
			t.Fatal(err)
		}
	}

	for i := 0; i < 46; i++ {
		add(1)
	}
	pass() // 1. initial catalog — the one full record

	redigest(2)
	pass() // 2. digest change on 2 — nothing

	add(7)
	redigest(3)
	pass() // 3. add 7 + digest — notice 1

	redigest(2)
	pass() // 4. digest — nothing

	add(1)
	pass() // 5. add 1 — notice 2
	add(1)
	pass() // 6. add 1 — notice 3

	redigest(4)
	pass() // 7. digest — nothing
	redigest(4)
	pass() // 8. digest — nothing
	redigest(4)
	pass() // 9. digest — nothing

	add(1)
	redigest(1)
	pass() // 10. add 1 + digest — notice 4

	redigest(1)
	pass() // 11. digest — nothing

	if got := len(skillRecords(conv)); got != 1 {
		t.Fatalf("full skills records = %d, want exactly 1", got)
	}
	if got := len(skillsChangedRecords(conv)); got != 4 {
		t.Fatalf("skills_changed notices = %d, want 4 — one per pass that added skills", got)
	}
}
