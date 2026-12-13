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

// contextRecordCalls counts tool calls riding system-role messages —
// the shape context records took before they became harness reminders.
// No turn may write one again.
func contextRecordCalls(msgs []entity.Message) int {
	n := 0
	for _, m := range msgs {
		if m.Role() != enum.RoleSystem {
			continue
		}
		n += len(m.ToolCalls())
	}
	return n
}

// recordReminders lists the reminder bodies carrying a context record of
// the given name, oldest first — the shape every step-level announcement
// takes since the injection records retired. Each body keeps its
// `Context record "name":` header and payload.
func recordReminders(conv *aggregate.Conversation, name string) []string {
	var out []string
	for _, m := range conv.Messages() {
		if !m.Reminder() {
			continue
		}
		body := strings.TrimSuffix(strings.TrimPrefix(m.Content(), entity.ReminderTag+"\n"), "\n</system-reminder>")
		if strings.HasPrefix(body, "Context record \""+name+"\":") {
			out = append(out, body)
		}
	}
	return out
}

// requireAnnouncedWorkspace asserts the committed head carries dir inside
// its workspace section — the text the retired pin record used to cite.
func requireAnnouncedWorkspace(t *testing.T, conv *aggregate.Conversation, dir string) {
	t.Helper()
	shown := dir
	if shown == "" {
		shown = "(unset)"
	}
	requireAnnounced(t, conv, headWorkspace, "workspace changed to "+shown)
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

// seedExchangedRoom saves a conversation holding one earlier
// user/assistant exchange and then the editable user line — the history
// a fold needs now that the workspace pin no longer pads the tail.
func seedExchangedRoom(t *testing.T, convs drepo.Conversation, convID, text string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "earlier")
	if err != nil {
		t.Fatal(err)
	}
	answer, err := entity.NewMessage(enum.RoleAssistant, "earlier answer")
	if err != nil {
		t.Fatal(err)
	}
	answer.SetFinishReason(enum.FinishReasonStop)
	line, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []entity.Message{user, answer, line} {
		conv.Append(m)
	}
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range []entity.Message{user, answer, line} {
		if _, err := convs.AppendMessage(t.Context(), convID, m); err != nil {
			t.Fatal(err)
		}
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

// The workspace binding is a committed-head section now: the first turn
// commits it into the system prompt — the directory verbatim, quoting and
// all — and no injection record lands in the history. A prompt the caller
// already set is kept verbatim: the head never commits under it.
func TestRunTurnCommitsWorkspaceIntoHead(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	dir := `/tmp/work "quoted"\dir` // plain text now — quoting needs no escaping
	conv := seedRoom(t, d.Convs, "room", "hi")
	conv.SetWorkspace(dir)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	svc := &captureSvc{}
	// The driver's default must lose to the binding.
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{DefaultRoot: "/elsewhere"}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 {
		t.Fatalf("history = %d msgs, want user+answer — the workspace rides the prompt, not a record", len(msgs))
	}
	if msgs[1].Role() != enum.RoleAssistant || msgs[1].Content() != "done" {
		t.Fatalf("reply = %+v", msgs[1])
	}
	requireAnnouncedWorkspace(t, conv, dir)
	if !strings.Contains(svc.sawPrompt, "# Workspace") || !strings.Contains(svc.sawPrompt, dir) {
		t.Fatalf("provider prompt lacks the workspace section:\n%s", svc.sawPrompt)
	}
	if got := contextRecordCalls(msgs); got != 0 {
		t.Fatalf("workspace injection records = %d, want 0", got)
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if !stored.HeadCommitted() {
		t.Fatal("the committed head did not persist")
	}
	requireAnnouncedWorkspace(t, stored, dir)

	// A caller-set prompt is kept verbatim and the head stays uncommitted.
	conv2 := seedRoom(t, d.Convs, "embedded", "hi")
	conv2.SetWorkspace(dir)
	conv2.SetSystemPrompt("EMBEDDED PROMPT — untouched")
	if err := d.Convs.Save(t.Context(), conv2); err != nil {
		t.Fatal(err)
	}
	svc2 := &captureSvc{}
	if err := d.runTurn(t.Context(), "embedded", conv2, EnvironmentBundle{DefaultRoot: "/elsewhere"}, nil, entity.Model{}, svc2, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if svc2.sawPrompt != "EMBEDDED PROMPT — untouched" {
		t.Fatalf("provider saw prompt %q — the embedded prompt must pass through verbatim", svc2.sawPrompt)
	}
	if conv2.HeadCommitted() {
		t.Fatal("a caller-set prompt must not commit the head")
	}
}

// With no bound workspace the section cites the driver's fallback root;
// with neither it renders "(unset)".
func TestRunTurnWorkspaceSectionFallbackAndUnset(t *testing.T) {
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
	requireAnnouncedWorkspace(t, conv, "/srv/root")

	conv2 := seedRoom(t, d.Convs, "empty", "hi")
	if err := d.runTurn(t.Context(), "empty", conv2, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	requireAnnouncedWorkspace(t, conv2, "")
	if out := conv2.Announced()[headWorkspace]; !strings.Contains(out, "(unset)") {
		t.Fatalf("unset workspace section = %q, want the (unset) marker", out)
	}
}

// The workspace section is committed once at the turn's start, not per
// loop step: a tool round-trip changes nothing, so no reminder lands and
// no record is written.
func TestRunTurnSingleWorkspaceSectionThroughToolLoop(t *testing.T) {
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
	// user / assistant+push call / assistant done — no workspace record.
	if len(msgs) != 3 {
		t.Fatalf("history = %d msgs, want 3", len(msgs))
	}
	if got := contextRecordCalls(msgs); got != 0 {
		t.Fatalf("workspace records = %d, want 0", got)
	}
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("reminders = %d, want 0 on the commit turn", got)
	}
	requireAnnouncedWorkspace(t, conv, "")
	if msgs[2].Content() != "done" {
		t.Fatalf("final answer = %q", msgs[2].Content())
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
// fold the history is checkpoint + kept tail + retried reply, with no
// workspace record anywhere — the fold also dropped the committed head,
// which the next turn rebuilds silently.
func TestRunTurn413FoldLeavesNoWorkspaceRecord(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, CompactKeepTail: 1},
	}
	conv := seedExchangedRoom(t, d.Convs, "room", "hi")
	svc := &overflowOnceSvc{}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("history = %d msgs, want checkpoint+tail+answer: %+v", len(msgs), msgs)
	}
	if msgs[0].UserType() != enum.LLMUserTypeCompaction || len(msgs[0].ToolCalls()) != 0 {
		t.Fatalf("head = %+v, want the compaction checkpoint", msgs[0])
	}
	if msgs[len(msgs)-1].Content() != "done" {
		t.Fatalf("retried reply = %q", msgs[len(msgs)-1].Content())
	}
	if got := contextRecordCalls(msgs); got != 0 {
		t.Fatalf("workspace records = %d, want 0 — the fold retired the pin", got)
	}
	// The fold cleared the committed head; this turn's prompt still holds
	// the text it started with, and the next turn recommits.
	if conv.HeadCommitted() {
		t.Fatal("the fold kept the committed head")
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != 3 || contextRecordCalls(stored.Messages()) != 0 {
		t.Fatalf("persisted tail = %d msgs %d records", len(stored.Messages()), contextRecordCalls(stored.Messages()))
	}
}

// Editing a user line rewrites the turn: RewriteFrom drops the old
// suffix, and the regenerated turn finds the committed head already
// standing — the workspace section it carries is unchanged, so nothing
// is announced and no record is written.
func TestEditKeepsCommittedWorkspaceHead(t *testing.T) {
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
	if len(before.Messages()) != 2 {
		t.Fatalf("seeded history = %d, want 2", len(before.Messages()))
	}
	headBefore := before.Head()

	j := &Edit{Deps: d, MsgID: before.Messages()[0].ID(), Input: valueobject.UserInput{Text: "edited"}}
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	after, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := after.Messages()
	if len(msgs) != 2 || msgs[0].Content() != "edited" {
		t.Fatalf("regenerated history = %+v", msgs)
	}
	requireAnnouncedWorkspace(t, after, "/ws/one")
	if after.Head() != headBefore {
		t.Fatal("the committed head changed across an edit — it must stay frozen")
	}
	if got := contextRecordCalls(msgs); got != 0 {
		t.Fatalf("workspace records = %d, want 0", got)
	}
	if got := len(headReminders(after)); got != 0 {
		t.Fatalf("reminders = %d, want 0 — the binding never changed", got)
	}
	if msgs[1].Content() != "done" {
		t.Fatalf("regenerated answer = %q", msgs[1].Content())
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

// sysImitator scripts the model imitating the hydration call it observed.
type sysImitator struct{ calls atomic.Int32 }

func (s *sysImitator) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	var m entity.Message
	if s.calls.Add(1) == 1 {
		m, _ = entity.NewMessage(enum.RoleAssistant, "checking the context")
		tc, err := entity.NewToolCall("call_1", "project_context", `{"path":"/somewhere"}`, enum.TooltypeOrigin)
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

// A model that imitates a system hydration call it observed gets the
// permission gate, not the executor: the call name resolves in the
// catalog but ToolPermissionSystem keeps it out of the agent's reach.
func TestSystemContextImitationDeniedByPermissionGate(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	wsSchema, _ := valueobject.NewToolSchema("project_context", "hydration record", nil, true, enum.ToolPermissionSystem)
	driver := EnvironmentBundle{
		DefaultRoot: "/ws",
		Tools:       map[string]dservice.Tool{"project_context": &dirProbe{schema: wsSchema}},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, &sysImitator{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	var denied bool
	for _, m := range msgs {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "project_context" && tc.Type() == enum.TooltypeOrigin {
				denied = true
				if tc.Output() != "error: tool not permitted" {
					t.Fatalf("imitated call output = %q, want the permission denial", tc.Output())
				}
			}
		}
	}
	if !denied {
		t.Fatal("imitated project_context call missing from history")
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
	requireAnnouncedWorkspace(t, conv, "/fallback/dir")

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
	requireAnnouncedWorkspace(t, conv2, "/bound/dir")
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
// records whether the system prompt it was handed still cites the
// workspace, proving the committed head's text survives the fold it
// triggered. failAt numbers a real call to fail with a bare 413 — the
// provider's own overflow verdict — appending nothing.
type foldWatchSvc struct {
	realCalls atomic.Int32
	failAt    int32 // real call number to 413; 0 = never
	promptWS  bool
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
		if strings.Contains(conv.SystemPrompt(), "workspace changed to") {
			s.promptWS = true
		}
		m, _ = entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
	}
	conv.Append(m)
	return nil
}

// The fold fires mid-turn on a tail that ends with the answered
// assistant call — the user line is sealed inside the checkpoint — and
// it drops the committed head. The retried call still carries the head
// text the turn started with, so the workspace citation is never lost;
// the next turn recommits silently. [checkpoint, answered call, reply].
func TestRunTurnCompactDropsHeadPromptSurvives(t *testing.T) {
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
	if len(msgs) != 3 {
		t.Fatalf("history = %d msgs, want checkpoint+call+answer: %+v", len(msgs), msgs)
	}
	if msgs[0].UserType() != enum.LLMUserTypeCompaction || len(msgs[0].ToolCalls()) != 0 {
		t.Fatalf("head = %+v, want the compaction checkpoint", msgs[0])
	}
	if msgs[1].Role() != enum.RoleAssistant || !msgs[1].ToolCalls()[0].HasOutput() {
		t.Fatalf("kept tail = %+v, want the answered assistant call", msgs[1])
	}
	if msgs[2].Content() != "done" {
		t.Fatalf("final answer = %q", msgs[2].Content())
	}
	if !svc.promptWS {
		t.Fatal("the post-fold provider call lost the workspace citation — the prompt must keep the committed head's text")
	}
	if conv.HeadCommitted() {
		t.Fatal("the fold kept the committed head — the next turn must recommit")
	}
	if got := contextRecordCalls(msgs); got != 0 {
		t.Fatalf("workspace records = %d, want 0", got)
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != 3 || contextRecordCalls(stored.Messages()) != 0 {
		t.Fatalf("persisted history = %d msgs %d records", len(stored.Messages()), contextRecordCalls(stored.Messages()))
	}
}

// The provider's own 413 verdict folds mid-turn onto the same kind of
// non-editable tail — the kept assistant call — so the retried call
// finds the same state as after a budget fold: the committed head is
// dropped, its text still rides the prompt, and nothing is re-recorded.
// [checkpoint, answered call, reply].
func TestRunTurn413FoldDropsHeadPromptSurvives(t *testing.T) {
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
	// answered assistant call.
	svc := &foldWatchSvc{failAt: 2}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("history = %d msgs, want checkpoint+call+answer: %+v", len(msgs), msgs)
	}
	if msgs[0].UserType() != enum.LLMUserTypeCompaction || len(msgs[0].ToolCalls()) != 0 {
		t.Fatalf("head = %+v, want the compaction checkpoint", msgs[0])
	}
	if msgs[1].Role() != enum.RoleAssistant || !msgs[1].ToolCalls()[0].HasOutput() {
		t.Fatalf("kept tail = %+v, want the answered assistant call", msgs[1])
	}
	if msgs[2].Content() != "done" {
		t.Fatalf("retried reply = %q", msgs[2].Content())
	}
	if !svc.promptWS {
		t.Fatal("the retried provider call lost the workspace citation")
	}
	if conv.HeadCommitted() {
		t.Fatal("the fold kept the committed head")
	}
	if got := contextRecordCalls(msgs); got != 0 {
		t.Fatalf("workspace records = %d, want 0", got)
	}
	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != 3 || contextRecordCalls(stored.Messages()) != 0 {
		t.Fatalf("persisted history = %d msgs %d records", len(stored.Messages()), contextRecordCalls(stored.Messages()))
	}
}

// A fold whose kept tail retains the editable user line changes nothing
// about delivery: the head drops with the fold, the prompt keeps its
// text, and the kept tail rides forward untouched —
// [checkpoint, user, answered call, reply].
func TestRunTurn413FoldKeepsTailAcrossHeadDrop(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4, CompactKeepTail: 2},
	}
	conv := seedExchangedRoom(t, d.Convs, "room", "go")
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
		t.Fatalf("history = %d msgs, want checkpoint+user+call+answer: %+v", len(msgs), msgs)
	}
	if msgs[1].Role() != enum.RoleUser || msgs[1].Content() != "go" {
		t.Fatalf("kept tail = %+v, want the user line", msgs[1])
	}
	if msgs[2].Role() != enum.RoleAssistant || !msgs[2].ToolCalls()[0].HasOutput() {
		t.Fatalf("kept call = %+v, want the answered assistant call", msgs[2])
	}
	if msgs[3].Content() != "done" {
		t.Fatalf("retried reply = %q", msgs[3].Content())
	}
	if !svc.promptWS {
		t.Fatal("the retried provider call lost the workspace citation")
	}
	if conv.HeadCommitted() {
		t.Fatal("the fold kept the committed head")
	}
	if got := contextRecordCalls(msgs); got != 0 {
		t.Fatalf("workspace records = %d, want 0", got)
	}
}

// The same loop shape without a fold commits the head once at the turn's
// start and never touches it again: the tool round-trip lands no record
// and no reminder — section delivery is not a loop step.
func TestRunTurnNoFoldLeavesHeadQuiet(t *testing.T) {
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
	if len(msgs) != 3 {
		t.Fatalf("history = %d msgs, want user+call+answer", len(msgs))
	}
	if msgs[1].Role() != enum.RoleAssistant || msgs[2].Content() != "done" {
		t.Fatalf("tail = %+v, want the call then the answer", msgs[1:])
	}
	if !conv.HeadCommitted() {
		t.Fatal("the turn never committed the head")
	}
	if got := contextRecordCalls(msgs); got != 0 {
		t.Fatalf("workspace records = %d, want 0", got)
	}
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("reminders = %d, want 0 — nothing changed mid-turn", got)
	}
}

// The workspace section's dedup is the announced baseline, not a record
// scan: an unchanged binding announces nothing, and a rebind announces
// exactly one reminder — the head string itself never moves.
func TestWorkspaceSectionDedupsAcrossTurns(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	driver := EnvironmentBundle{DefaultRoot: "/fallback/dir"}
	turn := func(text string) *aggregate.Conversation {
		t.Helper()
		conv, err := d.Convs.Load(t.Context(), "room")
		if err != nil {
			t.Fatal(err)
		}
		user, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(user)
		if _, err := d.Convs.AppendMessage(t.Context(), "room", user); err != nil {
			t.Fatal(err)
		}
		if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, doneSvc{}, nil, nil, valueobject.TurnOrigin{}); err != nil {
			t.Fatal(err)
		}
		return conv
	}
	seedRoom(t, d.Convs, "room", "seed")

	conv := turn("first")
	requireAnnouncedWorkspace(t, conv, "/fallback/dir")
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("commit reminders = %d, want 0", got)
	}

	// A second turn over the same directory announces nothing.
	conv = turn("second")
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("unchanged turn reminders = %d, want 0", got)
	}
	if got := contextRecordCalls(conv.Messages()); got != 0 {
		t.Fatalf("workspace records = %d, want 0", got)
	}

	// A bound workspace change is a real change: exactly one reminder,
	// and the announced baseline advances to the new directory.
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	loaded.SetWorkspace("/other/dir")
	if err := d.Convs.Save(t.Context(), loaded); err != nil {
		t.Fatal(err)
	}
	conv = turn("third")
	reminders := headReminders(conv)
	if len(reminders) != 1 || !strings.Contains(reminders[0], "/other/dir") {
		t.Fatalf("rebind reminders = %v, want one naming /other/dir", reminders)
	}
	requireAnnouncedWorkspace(t, conv, "/other/dir")
}

// A turn announces its origin as one harness reminder. The same origin
// is not repeated while its announced baseline stands; a different one
// — or a zero/unknown origin that has nothing to say — is handled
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
	got := recordReminders(conv, "origin")
	if len(got) != 1 {
		t.Fatalf("origin reminders = %d, want 1: %v", len(got), got)
	}
	if !strings.Contains(got[0], "turn origin: web") {
		t.Fatalf("web origin reminder = %q", got[0])
	}
	if want := `{"kind":"web"}`; conv.Announced()["origin"] != want {
		t.Fatalf("announced origin = %q, want %q", conv.Announced()["origin"], want)
	}

	// The announced baseline still cites web, so a second web turn adds
	// nothing.
	turn("another web turn", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if got := recordReminders(conv, "origin"); len(got) != 1 {
		t.Fatalf("origin reminders = %d, want 1 — unchanged origin repeated", len(got))
	}

	// A channel turn is a real change and announces its name.
	turn("from chat", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"})
	got = recordReminders(conv, "origin")
	if len(got) != 2 {
		t.Fatalf("origin reminders = %d, want 2", len(got))
	}
	if !strings.Contains(got[1], "turn origin: chat channel telegram") {
		t.Fatalf("channel origin reminder = %q", got[1])
	}

	// An automation names the run, and the zero/unknown values write
	// nothing.
	turn("scheduled", valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "Daily report"})
	turn("no origin", valueobject.TurnOrigin{})
	turn("bad origin", valueobject.TurnOrigin{Kind: "carrier-pigeon"})
	got = recordReminders(conv, "origin")
	if len(got) != 3 {
		t.Fatalf("origin reminders = %d, want 3: %v", len(got), got)
	}
	if !strings.Contains(got[2], `turn origin: automation "Daily report"`) {
		t.Fatalf("automation origin reminder = %q", got[2])
	}

	stored, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if got := recordReminders(stored, "origin"); len(got) != 3 {
		t.Fatal("origin reminders did not persist")
	}
	if want := `{"kind":"automation","name":"Daily report"}`; stored.Announced()["origin"] != want {
		t.Fatalf("persisted announced origin = %q, want %q", stored.Announced()["origin"], want)
	}
}

// A read-envelope worker room announces what it is once: the worker context
// record names its parent and the read boundary, and the fixed baseline
// means later turns add nothing. An ordinary room announces none.
func TestRunTurnAnnouncesWorkerContextOnce(t *testing.T) {
	d := Deps{
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetWorker("c_parent", "audit", enum.WorkerEnvelopeRead, false); err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "first")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", user); err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{DefaultRoot: "/work"}
	turn := func(convID string, conv *aggregate.Conversation, text string) {
		t.Helper()
		u, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(u)
		if _, err := d.Convs.AppendMessage(t.Context(), convID, u); err != nil {
			t.Fatal(err)
		}
		if err := d.runTurn(t.Context(), convID, conv, driver, nil, entity.Model{}, doneSvc{}, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
			t.Fatal(err)
		}
	}

	want := `Context record "worker":` + "\n\n" + "this room is a read-only worker of thread c_parent. Its tools are read operations only: no write, exec, spawn, send, generate, or browser action is offered here, and neither tool_load nor mcp_search can add one. Carry out the task from the parent with these tools; your final reply returns to the parent automatically. When a step needs a tool this room lacks, skip it and say so in that reply instead of searching for it."
	turn("room", conv, "task one")
	got := recordReminders(conv, "worker")
	if len(got) != 1 || got[0] != want {
		t.Fatalf("worker reminders = %v, want exactly the record text", got)
	}
	if baseline := conv.Announced()["worker"]; baseline != `{"workerOf":"c_parent","envelope":"read"}` {
		t.Fatalf("announced worker = %q", baseline)
	}
	turn("room", conv, "task two")
	if got := recordReminders(conv, "worker"); len(got) != 1 {
		t.Fatalf("worker reminders after second turn = %d, want 1", len(got))
	}

	// An ordinary room announces no worker record.
	plain := seedRoom(t, d.Convs, "plain", "hi")
	turn("plain", plain, "again")
	if got := recordReminders(plain, "worker"); len(got) != 0 {
		t.Fatalf("ordinary room worker reminders = %v, want none", got)
	}
}

// contextScript is an EnvironmentDriver whose ToolContexts returns a
// scripted record set — it exercises the job's append contract without a
// real hydrator. Like the real bundle it honors the skip set: a denied or
// head-delivered name never reaches the record pass.
type contextScript struct {
	EnvironmentBundle
	contexts []ToolContext
	err      error
}

func (s *contextScript) ToolContexts(_ context.Context, skip map[string]bool) ([]ToolContext, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := make([]ToolContext, 0, len(s.contexts))
	for _, c := range s.contexts {
		if !skip[c.Name] {
			out = append(out, c)
		}
	}
	return out, nil
}

// Each environment tool context lands as its own harness reminder under
// the real tool name, one per record per pass. The skills catalog is
// skipped: it rides the committed head now, so its scripted context
// never becomes a reminder.
func TestAppendToolContextsRecordsEachCallOnOneMessage(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	driver := &contextScript{contexts: []ToolContext{
		{Name: "runtime_context", Input: `{"path":"/ws"}`, Output: `{"currentDate":"2026-01-01T00:00:00Z"}`},
		{Name: "skills", Input: `{"path":"/ws"}`, Output: "catalog"},
		{Name: "project_context", Input: `{"path":"/ws"}`, Output: "paths"},
	}}
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("history = %d messages, want 3 — one user line plus one reminder per record", len(msgs))
	}
	for _, msg := range msgs[1:] {
		if msg.Role() != enum.RoleUser || msg.UserType() != enum.LLMUserTypeHarness {
			t.Fatalf("reminder role/type = %s/%s, want a harness user line", msg.Role(), msg.UserType())
		}
		if !strings.HasPrefix(msg.Content(), entity.ReminderTag+"\nContext record \"") {
			t.Fatalf("reminder lacks the context-record envelope: %q", msg.Content())
		}
	}
	if got := recordReminders(conv, "runtime_context"); len(got) != 1 || !strings.Contains(got[0], `"currentDate":"2026-01-01T00:00:00Z"`) {
		t.Fatalf("runtime_context reminders = %v", got)
	}
	if got := recordReminders(conv, "project_context"); len(got) != 1 || !strings.Contains(got[0], "paths") {
		t.Fatalf("project_context reminders = %v", got)
	}
	if got := recordReminders(conv, "skills"); len(got) != 0 {
		t.Fatalf("skills reminders = %v, want none — the catalog rides the head", got)
	}
	// The announced baselines key on name+input and hold the full render.
	for _, want := range []struct{ key, output string }{
		{"runtime_context\x00{\"path\":\"/ws\"}", `{"currentDate":"2026-01-01T00:00:00Z"}`},
		{"project_context\x00{\"path\":\"/ws\"}", "paths"},
	} {
		if got := conv.Announced()[want.key]; got != want.output {
			t.Fatalf("announced[%q] = %q, want %q", want.key, got, want.output)
		}
	}
	// The step's own meta save carries the baselines — mirror it here.
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	stored, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := conv.Announced()["project_context\x00{\"path\":\"/ws\"}"]; stored.Announced()["project_context\x00{\"path\":\"/ws\"}"] != got {
		t.Fatal("the announced baselines did not persist")
	}
}

// Volatile-only churn must not re-announce: a tool that renders a fresh
// timestamp every pass supplies a Dedup normalizer and the job compares
// semantic content only. A semantic change still announces — and the
// baseline keeps the full-fidelity output, never the key.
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
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{contexts: contexts("2026-01-01T00:00:00Z", "nusashell")}); err != nil {
		t.Fatal(err)
	}
	if got := len(conv.Messages()); got != 2 {
		t.Fatalf("history = %d messages, want 2", got)
	}

	// Same semantic payload behind a fresh timestamp: still one reminder.
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{contexts: contexts("2026-01-01T00:00:13Z", "nusashell")}); err != nil {
		t.Fatal(err)
	}
	if got := len(conv.Messages()); got != 2 {
		t.Fatalf("volatile-only change re-announced — history = %d, want 2", got)
	}

	// A semantic change announces with the full output, timestamp and all.
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{contexts: contexts("2026-01-01T00:00:26Z", "nusashell 1.2")}); err != nil {
		t.Fatal(err)
	}
	got := recordReminders(conv, "runtime_context")
	if len(got) != 2 {
		t.Fatalf("semantic change skipped — reminders = %d, want 2", len(got))
	}
	if want := `"environment":"nusashell 1.2"`; !strings.Contains(got[1], want) {
		t.Fatalf("reminder = %q, want the full render carrying %s", got[1], want)
	}
	key := "runtime_context\x00{\"path\":\"/ws\"}"
	if want := `{"currentDate":"2026-01-01T00:00:26Z","environment":"nusashell 1.2"}`; conv.Announced()[key] != want {
		t.Fatalf("announced baseline = %q, want %q", conv.Announced()[key], want)
	}
}

// Only the records whose (name, input, normalized output) changed are
// carried on the next pass's reminders; same-name records dedup per
// input so one untouched record never anchors another same-name rescan.
// The skills entry proves the head-delivered name stays out of the pass.
func TestAppendToolContextsReRecordsOnlyChanged(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	pass := func(skills, pathsA, pathsB string) error {
		return d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{contexts: []ToolContext{
			{Name: "skills", Input: `{"path":"/ws"}`, Output: skills},
			{Name: "project_context", Input: `{"path":"/ws/a"}`, Output: pathsA},
			{Name: "project_context", Input: `{"path":"/ws/b"}`, Output: pathsB},
		}})
	}
	if err := pass("catalog", "bin-a", "bin-b"); err != nil {
		t.Fatal(err)
	}
	if err := pass("catalog", "bin-a", "bin-b v2"); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 4 {
		t.Fatalf("history = %d messages, want 4 — user line plus three reminders", len(msgs))
	}
	got := recordReminders(conv, "project_context")
	if len(got) != 3 {
		t.Fatalf("project_context reminders = %d, want 3", len(got))
	}
	if !strings.Contains(got[2], "bin-b v2") {
		t.Fatalf("re-announced reminder = %q, want the /ws/b render", got[2])
	}
	// The two bindings announce independently: /ws/a still cites bin-a.
	if baseline := conv.Announced()["project_context\x00{\"path\":\"/ws/a\"}"]; baseline != "bin-a" {
		t.Fatalf("announced /ws/a baseline = %q, want bin-a", baseline)
	}

	// Nothing changed at all → no new reminder.
	if err := pass("catalog", "bin-a", "bin-b v2"); err != nil {
		t.Fatal(err)
	}
	if got := len(conv.Messages()); got != 4 {
		t.Fatalf("unchanged pass re-announced — history = %d, want 4", got)
	}
}

// An empty context set writes nothing, and a production error aborts the
// pass before any partial record is persisted.
func TestAppendToolContextsEmptyAndError(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{}); err != nil {
		t.Fatal(err)
	}
	if got := len(conv.Messages()); got != 1 {
		t.Fatalf("empty contexts wrote a message — history = %d, want 1", got)
	}
	want := errors.New("production failed")
	if err := d.appendToolContexts(t.Context(), conv.ID(), conv, &contextScript{err: want}); !errors.Is(err, want) {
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

	// Two passes differing only in the ticking field announce once each.
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 || len(recordReminders(conv, "alpha_ctx")) != 1 || len(recordReminders(conv, "zeta_ctx")) != 1 {
		t.Fatalf("volatile churn re-announced — history = %d messages", len(msgs))
	}
	if zeta.tick < 2 {
		t.Fatalf("dedup skipped execution — tick = %d, want a render per pass", zeta.tick)
	}
}

// With a project carrying extra folders, a hydration record's context
// input still names path+folders, and the committed head's workspace
// section cites them in the same sentence.
func TestBundleToolContextsExtraFoldersReachTheHead(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "go")
	schema, err := valueobject.NewToolSchema("project_context", "stub", nil, true, enum.ToolPermissionSystem)
	if err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"project_context": &skillDiscovery{schema: schema, text: "pinned"},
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
	// The section the head commits names the same reach in prose.
	if got := workspaceSectionText("/ws", []string{"/ws/other"}); got != "workspace changed to /ws; also reachable by absolute path: /ws/other" {
		t.Fatalf("workspace section = %q", got)
	}
	dead, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.appendToolContexts(dead, conv.ID(), conv, driver); err != context.Canceled {
		t.Fatalf("cancel = %v", err)
	}
	if got := len(conv.Messages()); got != 1 {
		t.Fatalf("canceled pass wrote a message — history = %d, want 1", got)
	}
}

// projectReminders are the live project_context announcements — the
// layout orientation the harness writes, never an agent call.
func projectReminders(conv *aggregate.Conversation) []string {
	return recordReminders(conv, toolproject.ToolName)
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

	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	records := projectReminders(conv)
	if len(records) != 1 {
		t.Fatalf("first pass reminders = %d, want 1", len(records))
	}
	if out := records[0]; !strings.Contains(out, "cmd/ — 2 files") || !strings.Contains(out, "app/ — 2 files") {
		t.Fatalf("fixture did not render the counts:\n%s", out)
	}

	// A file below the displayed depth moves both counts and no name.
	write("cmd/app/deep/more.go", "package deep")
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	if got := len(projectReminders(conv)); got != 1 {
		t.Fatalf("a count-only change re-announced the layout — reminders = %d, want 1", got)
	}

	// A real change still refreshes the announcement.
	write("AGENTS.md", "rules v2")
	if err := d.appendToolContexts(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	if got := len(projectReminders(conv)); got != 2 {
		t.Fatalf("an edited AGENTS.md did not re-announce — reminders = %d, want 2", got)
	}
}

// scriptedSkillsStore is a drepo.Skills whose catalog a test mutates
// between head passes — the committed head reads it on every turn.
// byDir answers a per-workspace catalog; err fails every List.
type scriptedSkillsStore struct {
	catalog drepo.SkillCatalog
	byDir   map[string]drepo.SkillCatalog
	err     error
}

func (s *scriptedSkillsStore) List(_ context.Context, dir string) (drepo.SkillCatalog, error) {
	if s.err != nil {
		return drepo.SkillCatalog{}, s.err
	}
	if s.byDir != nil {
		if catalog, ok := s.byDir[dir]; ok {
			return catalog, nil
		}
	}
	return s.catalog, nil
}
func (s *scriptedSkillsStore) ListAcross(context.Context, string, []string) (drepo.SkillCatalog, map[string]string, error) {
	return s.catalog, nil, nil
}
func (s *scriptedSkillsStore) Read(context.Context, string, string) (drepo.Skill, string, error) {
	return drepo.Skill{}, "", errors.New("read not scripted")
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

// headPass runs one head-maintenance pass on a freshly loaded room — the
// same syncSystemHead call a turn makes — and answers the loaded
// conversation.
func headPass(t *testing.T, d Deps, convID string, driver EnvironmentDriver) *aggregate.Conversation {
	t.Helper()
	conv, err := d.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.syncSystemHead(t.Context(), convID, conv, driver); err != nil {
		t.Fatal(err)
	}
	return conv
}

// skillsHeadDriver offers a system-callable skills tool — the slot the
// committed head's catalog section requires, mirroring the gate the
// retired per-step record applied.
func skillsHeadDriver(t *testing.T) EnvironmentBundle {
	t.Helper()
	schema, err := valueobject.NewToolSchema("skills", "catalog", nil, true, enum.ToolPermissionGeneral)
	if err != nil {
		t.Fatal(err)
	}
	return EnvironmentBundle{
		DefaultRoot: "/ws",
		Tools:       map[string]dservice.Tool{"skills": &skillDiscovery{schema: schema, text: `{}`}},
	}
}

// skillsNotice extracts the delta groups from the newest harness
// reminder — the line notice a changed skills section carries. It
// answers the names each group lists: full lines for Added/Changed
// ("- name [source]: …"), bare names for Removed.
func skillsNotice(t *testing.T, conv *aggregate.Conversation) (added, changed, removed []string) {
	t.Helper()
	reminders := headReminders(conv)
	if len(reminders) == 0 {
		t.Fatal("no head reminders to decode")
	}
	body := reminders[len(reminders)-1]
	if !strings.Contains(body, "The skills list changed.") {
		t.Fatalf("reminder carries no skills delta notice: %q", body)
	}
	section := ""
	for _, line := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(line, "Added:"):
			section = "added"
		case strings.HasPrefix(line, "Changed:"):
			section = "changed"
		case strings.HasPrefix(line, "Removed:"):
			section = "removed"
		case strings.HasPrefix(line, "- ") && section != "":
			entry := strings.TrimPrefix(line, "- ")
			if i := strings.IndexByte(entry, ' '); i >= 0 {
				entry = entry[:i]
			}
			switch section {
			case "added":
				added = append(added, entry)
			case "changed":
				changed = append(changed, entry)
			case "removed":
				removed = append(removed, entry)
			}
		}
	}
	return added, changed, removed
}

// The skills delta cadence on the committed head: the first pass commits
// the catalog silently, an unchanged or digest-only render announces
// nothing, each real change lands exactly one reminder whose notice
// diffs against the last announced text, and reverting reports the
// removals before the section goes quiet again.
func TestSkillsHeadDeltaLifecycle(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha", "beta")}
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir()), Skills: store}
	seedRoom(t, d.Convs, "skills-head", "go")
	driver := skillsHeadDriver(t)

	// Commit: the catalog joins the head, announced = its text, silent.
	conv := headPass(t, d, "skills-head", driver)
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("commit reminders = %d, want 0", got)
	}

	// Unchanged next pass: nothing.
	conv = headPass(t, d, "skills-head", driver)
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("unchanged pass reminders = %d, want 0", got)
	}

	// A digest-only change is invisible to the model — the render does
	// not carry it, so the text is identical, nothing lands, and the
	// announced baseline keeps the text the model was actually told.
	baseline := conv.Announced()[headSkills]
	store.catalog.Skills[0].Digest = "d-alpha-v2"
	conv = headPass(t, d, "skills-head", driver)
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("digest-only pass reminders = %d, want 0", got)
	}
	if conv.Announced()[headSkills] != baseline {
		t.Fatal("digest-only churn moved the announced baseline")
	}

	// An added skill lands one notice naming it.
	store.catalog.Skills = append(store.catalog.Skills, deltaSkill("gamma"))
	conv = headPass(t, d, "skills-head", driver)
	if got := len(headReminders(conv)); got != 1 {
		t.Fatalf("add pass reminders = %d, want 1", got)
	}
	added, changed, removed := skillsNotice(t, conv)
	if len(added) != 1 || added[0] != "gamma" || len(changed) != 0 || len(removed) != 0 {
		t.Fatalf("add notice = +%v ~%v -%v, want +[gamma]", added, changed, removed)
	}
	requireAnnounced(t, conv, headSkills, "- gamma [builtin]")

	// The baseline advanced: a second change reports only what this pass
	// added — the announced text is the diff's baseline, not the commit's.
	store.catalog.Skills = append(store.catalog.Skills, deltaSkill("delta"))
	conv = headPass(t, d, "skills-head", driver)
	if got := len(headReminders(conv)); got != 2 {
		t.Fatalf("second change reminders = %d, want 2", got)
	}
	added, _, _ = skillsNotice(t, conv)
	if len(added) != 1 || added[0] != "delta" {
		t.Fatalf("second notice added = %v, want [delta] — the baseline must have advanced", added)
	}

	// Reverting to the first catalog reports the removals — the model is
	// told the skills it learned are gone — then the section goes quiet.
	store.catalog = deltaCatalog("alpha", "beta")
	conv = headPass(t, d, "skills-head", driver)
	if got := len(headReminders(conv)); got != 3 {
		t.Fatalf("revert pass reminders = %d, want 3", got)
	}
	_, _, removed = skillsNotice(t, conv)
	if len(removed) != 2 || removed[0] != "delta" || removed[1] != "gamma" {
		t.Fatalf("revert notice removed = %v, want [delta gamma]", removed)
	}
	conv = headPass(t, d, "skills-head", driver)
	if got := len(headReminders(conv)); got != 3 {
		t.Fatalf("post-revert pass reminders = %d, want still 3", got)
	}
}

// An announced baseline the delta cannot parse — an error render, an
// unknown shape — is incomparable: the reminder carries the full catalog
// render, which becomes the announced baseline the next pass diffs
// against.
func TestSkillsHeadIncomparableBaselineAnnouncesFullCatalog(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir()), Skills: store}
	seedRoom(t, d.Convs, "skills-incomparable", "go")
	driver := skillsHeadDriver(t)

	conv := headPass(t, d, "skills-incomparable", driver)
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")

	// Corrupt the baseline the way a foreign write or an old shape would.
	conv.Announce(headSkills, "error: discovery failed")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	conv = headPass(t, d, "skills-incomparable", driver)
	if got := len(headReminders(conv)); got != 1 {
		t.Fatalf("incomparable pass reminders = %d, want 1", got)
	}
	reminder := headReminders(conv)[0]
	if !strings.Contains(reminder, "Skills you can use.") || strings.Contains(reminder, "The skills list changed.") {
		t.Fatalf("incomparable reminder is not the full catalog render: %q", reminder)
	}
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")

	// The fresh baseline holds: an unchanged pass announces nothing.
	conv = headPass(t, d, "skills-incomparable", driver)
	if got := len(headReminders(conv)); got != 1 {
		t.Fatalf("post-recovery pass reminders = %d, want still 1", got)
	}
}

// A catalog that cannot be listed is a failed section, not a removed one:
// no reminder lands — neither a change nor a removal — and the announced
// baseline survives the transient error so the next good pass still diffs
// against what the model was told.
func TestSkillsHeadCatalogFailureKeepsBaseline(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir()), Skills: store}
	seedRoom(t, d.Convs, "skills-failure", "go")
	driver := skillsHeadDriver(t)

	conv := headPass(t, d, "skills-failure", driver)
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")
	baseline := conv.Announced()[headSkills]

	store.err = errors.New("discovery failed")
	conv = headPass(t, d, "skills-failure", driver)
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("failed pass reminders = %d, want 0 — a transient error is not a removal", got)
	}
	if got := conv.Announced()[headSkills]; got != baseline {
		t.Fatal("the failed pass moved the announced baseline")
	}

	store.err = nil
	conv = headPass(t, d, "skills-failure", driver)
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("recovered pass reminders = %d, want 0 — the catalog never changed", got)
	}
}

// The catalog's audience gate is the tool's permission verdict: a driver
// whose skills tool the agent may call but the system may not produces no
// skills section at all — the head never carries what hydration would
// have refused.
func TestSkillsHeadRespectsTheCatalogAudience(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	schema, err := valueobject.NewToolSchema("skills", "catalog", nil, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{
		DefaultRoot: "/ws",
		Tools:       map[string]dservice.Tool{"skills": &skillDiscovery{schema: schema, text: `{"skills":[]}`}},
	}
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir()), Skills: store}
	seedRoom(t, d.Convs, "skills-audience", "go")

	conv := headPass(t, d, "skills-audience", driver)
	if conv.HeadCommitted() {
		if strings.Contains(conv.Head(), "# Skills") {
			t.Fatal("agent-only skills tool still produced a head section")
		}
	}
	if _, ok := conv.Announced()[headSkills]; ok {
		t.Fatal("announced carries a skills baseline the audience cannot see")
	}
}

// A workspace rebind re-renders the catalog under the new binding: when
// the catalog differs per workspace the skills section diffs against the
// announced baseline and lands its own reminder beside the workspace
// one.
func TestSkillsHeadRebindDiffsTheCatalog(t *testing.T) {
	store := &scriptedSkillsStore{
		byDir: map[string]drepo.SkillCatalog{
			"/ws/a": deltaCatalog("alpha"),
			"/ws/b": deltaCatalog("alpha", "beta"),
		},
	}
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir()), Skills: store}
	conv := seedRoom(t, d.Convs, "skills-rebind", "go")
	conv.SetWorkspace("/ws/a")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	driver := skillsHeadDriver(t)

	conv = headPass(t, d, "skills-rebind", driver)
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")
	requireAnnounced(t, conv, headWorkspace, "workspace changed to /ws/a")

	loaded, err := d.Convs.Load(t.Context(), "skills-rebind")
	if err != nil {
		t.Fatal(err)
	}
	loaded.SetWorkspace("/ws/b")
	if err := d.Convs.Save(t.Context(), loaded); err != nil {
		t.Fatal(err)
	}
	conv = headPass(t, d, "skills-rebind", driver)

	reminders := headReminders(conv)
	if len(reminders) != 2 {
		t.Fatalf("rebind reminders = %d, want the skills and workspace changes:\n%v", len(reminders), reminders)
	}
	if !strings.Contains(reminders[0], `Head section "skills"`) {
		t.Fatalf("first reminder = %q, want the skills section", reminders[0])
	}
	if !strings.Contains(reminders[1], `Head section "workspace"`) || !strings.Contains(reminders[1], "/ws/b") {
		t.Fatalf("second reminder = %q, want the workspace rebind", reminders[1])
	}
	// The skills notice is the first reminder: it names the added line.
	if !strings.Contains(reminders[0], "\nAdded:\n- beta [builtin]: does beta") {
		t.Fatalf("rebind skills notice lacks the beta line:\n%s", reminders[0])
	}
	requireAnnounced(t, conv, headSkills, "- beta [builtin]")
	requireAnnounced(t, conv, headWorkspace, "workspace changed to /ws/b")
}
