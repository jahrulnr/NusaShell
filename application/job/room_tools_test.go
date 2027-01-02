package job

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// countingSummary wraps the injected compaction contract and counts
// Execute calls — a turn's summary call must be refused before the
// executor the fold owns can ever run.
type countingSummary struct {
	dservice.Tool
	calls int
}

func (t *countingSummary) Execute(ctx context.Context, call entity.ToolCall, emit dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.calls++
	return t.Tool.Execute(ctx, call, emit)
}

// summaryCraftedService emits one crafted call to the named tool, then on
// the next Send reads its recorded output and the offered catalog.
type summaryCraftedService struct {
	t       *testing.T
	tool    string
	calls   int
	offered map[string]bool
	out     string
	failed  bool
}

func (s *summaryCraftedService) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	if s.calls == 1 {
		s.offered = map[string]bool{}
		for _, schema := range conv.Tools() {
			s.offered[schema.Name()] = true
		}
		msg, _ := entity.NewMessage(enum.RoleAssistant, "")
		call, err := entity.NewToolCall("call_"+s.tool, s.tool, `{"text":"CHECKPOINT"}`, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		msg.AddToolCall(call)
		msg.SetFinishReason(enum.FinishReasonToolCalls)
		tr.Message = &msg
		return tr, nil
	}
	for _, msg := range conv.Messages() {
		for _, call := range msg.ToolCalls() {
			if call.Name() == s.tool && call.Type() == enum.TooltypeOrigin {
				s.out, s.failed = call.Output(), call.Failed()
			}
		}
	}
	msg, _ := entity.NewMessage(enum.RoleAssistant, "done")
	msg.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &msg
	return tr, nil
}

// The summary schema rides every room's catalog so the turn and the fold
// send a byte-identical tools array — but only the fold may run it. A
// turn whose model calls it anyway gets a clear refusal recorded as a
// failed result, and the fold's executor never runs.
func TestRunTurnRefusesSummaryCallOutsideCompaction(t *testing.T) {
	summary := &countingSummary{Tool: mustSummaryTool(t)}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		SummaryTool: summary,
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	driver, _, _ := allowlistDriver(t)
	svc := &summaryCraftedService{t: t, tool: summary.Schema().Name()}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if !svc.offered[summary.Schema().Name()] {
		t.Fatalf("offered = %v, the summary schema must ride the room's catalog", svc.offered)
	}
	if svc.out != "error: the summary tool is only available during compaction" {
		t.Fatalf("summary output = %q, want the compaction-only refusal", svc.out)
	}
	if !svc.failed {
		t.Fatal("the refused summary call must record failed")
	}
	if summary.calls != 0 {
		t.Fatalf("the fold's executor ran %d times inside a turn", summary.calls)
	}
}

// EstimatedTokens already counts every agent-callable tool's name,
// description, and parameters — the fold scratch's estimate therefore
// grows by exactly the room catalog's content once it carries the whole
// surface instead of the summary schema alone. The delta is chars/4,
// give or take one token of integer-division rounding.
func TestFoldScratchEstimateCountsTheRoomCatalog(t *testing.T) {
	ctx := context.Background()
	convs := repoconversation.NewConversationRepository(t.TempDir())
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       convs,
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, convs, "room", "go")

	tools := map[string]dservice.Tool{}
	for i := range 4 {
		params := fmt.Sprintf(`{"type":"object","properties":{"arg%d":{"type":"string","description":"%s"}},"required":["arg%d"]}`,
			i, strings.Repeat("p", 400), i)
		schema, err := valueobject.NewToolSchema(fmt.Sprintf("tool_%d", i), fmt.Sprintf("estimate tool %d", i), json.RawMessage(params), true, enum.ToolPermissionAgent)
		if err != nil {
			t.Fatal(err)
		}
		tools[schema.Name()] = fatTool{schema: schema}
	}
	driver := EnvironmentBundle{Tools: tools}
	list := roomToolSchemas(ctx, conv, driver, d.SummaryTool, false).wire

	// The fold scratch's shape: the room's system prompt, the handoff
	// instruction, and the call surface under test.
	instruction, err := entity.NewMessage(enum.RoleUser, "[CONTEXT THRESHOLD REACHED] hand off")
	if err != nil {
		t.Fatal(err)
	}
	scratchOf := func(tools []valueobject.ToolSchema) (*aggregate.Conversation, error) {
		s, err := aggregate.NewConversation(conv.ID())
		if err != nil {
			return nil, err
		}
		s.SetSystemPrompt("handoff system prompt")
		s.Append(instruction)
		s.SetTools(tools)
		return s, nil
	}
	withCatalog, err := scratchOf(list)
	if err != nil {
		t.Fatal(err)
	}
	summaryOnly, err := scratchOf([]valueobject.ToolSchema{d.SummaryTool.Schema()})
	if err != nil {
		t.Fatal(err)
	}

	// What the catalog adds over the summary schema alone: every
	// agent-callable schema but the summary's own.
	wantChars := 0
	for _, s := range list {
		if s.Name() == d.SummaryTool.Schema().Name() || !s.CallableByAgent() {
			continue
		}
		wantChars += len(s.Name()) + len(s.Description()) + len(s.Parameters())
	}
	if wantChars == 0 {
		t.Fatal("the room catalog contributed nothing to measure")
	}
	delta := withCatalog.EstimatedTokens() - summaryOnly.EstimatedTokens()
	if delta != wantChars/4 && delta != wantChars/4+1 {
		t.Fatalf("estimate delta = %d tokens, want ~%d (catalog %d chars / 4)", delta, wantChars/4, wantChars)
	}
	t.Logf("fold scratch estimate: catalog %d tokens vs summary-only %d tokens (delta %d, catalog schema %d chars)",
		withCatalog.EstimatedTokens(), summaryOnly.EstimatedTokens(), delta, wantChars)
}

// A contact-scoped turn's grant classifies every unlisted name closed —
// the summary schema is no exception: it is not offered, the allowlist
// gains no member, and a crafted call is refused at admission like any
// other unpermitted tool.
func TestRunTurnContactScopeKeepsSummaryOffTheWire(t *testing.T) {
	dir := t.TempDir()
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")

	readFile, err := valueobject.NewToolSchema("read_file", "read a workspace file", nil, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	exec, err := valueobject.NewToolSchema("exec", "run a command", nil, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{
		DefaultRoot: dir,
		Tools: map[string]dservice.Tool{
			"read_file": fatTool{schema: readFile},
			"exec":      fatTool{schema: exec},
		},
	}
	svc := &summaryCraftedService{t: t, tool: "summary"}
	ctx := dservice.WithContactAccess(t.Context(), contactRules(dir))
	if err := d.runTurn(ctx, conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if !svc.offered["read_file"] {
		t.Fatalf("offered = %v, the scoped grant must still offer read_file", svc.offered)
	}
	if svc.offered["summary"] {
		t.Fatalf("offered = %v, the summary schema must not reach a scoped contact", svc.offered)
	}
	if svc.offered["exec"] || svc.offered["ask_owner"] {
		t.Fatalf("offered = %v, the scoped grant must keep unclassified names closed", svc.offered)
	}
	if svc.out != "error: tool not permitted" {
		t.Fatalf("summary output = %q, want the admission refusal", svc.out)
	}
	if !svc.failed {
		t.Fatal("the refused summary call must record failed")
	}
}
