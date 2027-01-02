package job

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	toolsummary "github.com/jahrulnr/nusashell/infrastructure/service/tool/summary"
)

// fatHistory is an earlier checkpoint followed by n tool steps whose
// outputs are 20 KB each. The head keeps the older "system" userType on
// purpose: a checkpoint written before that provenance existed must still be
// read as one.
func fatHistory(t *testing.T, n int) []entity.Message {
	t.Helper()
	head, _ := entity.NewMessage(enum.RoleUser, "CHECKPOINT: before")
	head.SetUserType(enum.LLMUserTypeSystem)
	out := []entity.Message{head}
	for i := range n {
		m, _ := entity.NewMessage(enum.RoleAssistant, fmt.Sprintf("step %d", i))
		tc, err := entity.NewToolCall(fmt.Sprintf("c%d", i), "exec", `{}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		tc.SetOutput(strings.Repeat("y", 20_000))
		if err := m.AddToolCall(tc); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func sizeOf(h []entity.Message) int {
	n := 0
	for _, m := range h {
		n += len(m.Content())
		for _, tc := range m.ToolCalls() {
			n += len(tc.OutputWithUntrustedTag())
		}
	}
	return n
}

func TestFitCompactionInput(t *testing.T) {
	h := fatHistory(t, 6)
	under := func(limit int) func([]entity.Message) bool {
		return func(m []entity.Message) bool { return sizeOf(m) <= limit }
	}
	if got, _ := fitCompactionInput(h, under(1<<30)); len(got) != 7 || got[1].ToolCalls()[0].OutputBudget() != 32000 {
		t.Fatal("a history that fits goes whole")
	}
	// Clipping each output to 8000 bytes is enough here.
	got, err := fitCompactionInput(h, under(60_000))
	if err != nil || len(got) != 7 || got[1].ToolCalls()[0].OutputBudget() != 8000 {
		t.Fatalf("clipped: %d msgs, budget %d, %v", len(got), got[1].ToolCalls()[0].OutputBudget(), err)
	}
	if h[1].ToolCalls()[0].OutputBudget() != 32000 {
		t.Fatal("fitting changed the history it was handed")
	}
	// Too small even at the tightest clip: the oldest steps go, the
	// earlier checkpoint stays first, and a note says what is missing.
	got, err = fitCompactionInput(h, under(1_500))
	if err != nil || len(got) < 3 || got[0].Content() != "CHECKPOINT: before" ||
		!strings.Contains(got[1].Content(), "earlier messages are left out") || got[len(got)-1].Content() != "step 5" {
		t.Fatalf("dropped: %+v %v", got, err)
	}
	if sizeOf(got) > 1_500 {
		t.Fatalf("still %d bytes", sizeOf(got))
	}
	// The note says what is missing; it is a system payload, not a checkpoint,
	// so the UI draws no fold boundary for it.
	if got[1].UserType() != enum.LLMUserTypeSystem {
		t.Fatalf("the left-out note carries %q, want system", got[1].UserType())
	}
}

// longTurnSvc asks for "push" on its first ten real calls, then answers;
// it serves every handoff and counts them.
type longTurnSvc struct {
	real, handoffs atomic.Int32
	failHandoff    int32 // handoff number to refuse with a 413; 0 = never
}

func (s *longTurnSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if isFoldRequest(conv) {
		if s.handoffs.Add(1) == s.failHandoff {
			return tr, apperror.New(413, "context overflow", nil)
		}
		m, _ := entity.NewMessage(enum.RoleAssistant, "")
		tc, _ := entity.NewToolCall(fmt.Sprintf("sum_%d", s.handoffs.Load()), toolsummary.ToolName, `{"text":"CHECKPOINT"}`, enum.TooltypeOrigin)
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
		tr.Message = &m
		return tr, nil
	}
	n := s.real.Add(1)
	if n > 10 {
		m, _ := entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
		tr.Message = &m
		return tr, nil
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "")
	tc, _ := entity.NewToolCall(fmt.Sprintf("call_%d", n), "push", `{}`, enum.TooltypeOrigin)
	m.AddToolCall(tc)
	m.SetFinishReason(enum.FinishReasonToolCalls)
	tr.Message = &m
	return tr, nil
}

func longTurn(t *testing.T, svc *longTurnSvc) *aggregate.Conversation {
	t.Helper()
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 64, CompactBudgetPct: 100, CompactKeepTail: 2},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	// A 500-token input allowance: every fat tool result fills it.
	model := entity.Model{}
	model.SetContextWindow(entity.DefaultUnknownMaxOutputTokens + 500)
	schema, _ := valueobject.NewToolSchema("push", "test tool", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"push": fatTool{schema: schema}}}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	return conv
}

// A turn that fills the window again after folding folds again — over
// the history it added since — instead of running into the provider's
// limit; the folds a turn pays for stay bounded.
func TestRunTurnFoldsAgainInALongTurn(t *testing.T) {
	svc := &longTurnSvc{}
	conv := longTurn(t, svc)
	if n := svc.handoffs.Load(); n < 2 || n > 8 {
		t.Fatalf("folds = %d, want more than one and at most eight", n)
	}
	if conv.Last().Content() != "done" {
		t.Fatalf("the turn must finish: %+v", conv.Last())
	}
}

// A handoff the provider refuses as too large is sent again, smaller,
// instead of failing the turn.
func TestCompactionRetriesASmallerHandoffOn413(t *testing.T) {
	svc := &longTurnSvc{failHandoff: 1}
	conv := longTurn(t, svc)
	if conv.Last().Content() != "done" || conv.Messages()[0].UserType() != enum.LLMUserTypeCompaction {
		t.Fatalf("the refused handoff must be retried: %+v", conv.Messages())
	}
}

// compactSpySvc records what the handoff request's replay carried, then
// answers with a plain-text checkpoint.
type compactSpySvc struct {
	memoryTool bool
	ordinary   bool
}

func (s *compactSpySvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	for _, m := range conv.ModelReplay() {
		if strings.Contains(m.Content(), "ORDINARY-TEXT-SENTINEL") {
			s.ordinary = true
		}
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "memory_search" || strings.Contains(tc.Output(), "SENTINEL-MEM-OUT") {
				s.memoryTool = true
			}
		}
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "CHECKPOINT")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// The compaction handoff is a second provider request: under a scoped
// contact context its replay view drops owner-memory tool records exactly
// like the turn's own replay, while ordinary text still reaches it — and
// the sealed history keeps the memory result for the owner.
func TestContactCompactionOmitsOwnerMemoryToolOutput(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{CompactKeepTail: 2},
	}
	conv := seedRoom(t, d.Convs, "room", "go")
	appendBoth := func(m entity.Message) {
		t.Helper()
		conv.Append(m)
		if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), m); err != nil {
			t.Fatal(err)
		}
	}
	mem, err := entity.NewMessage(enum.RoleAssistant, "recalled")
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("call_mem", "memory_search", `{"q":"x"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	call.SetStoredOutput("SENTINEL-MEM-OUT", "1ms")
	if err := mem.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	appendBoth(mem)
	plain, err := entity.NewMessage(enum.RoleAssistant, "ORDINARY-TEXT-SENTINEL")
	if err != nil {
		t.Fatal(err)
	}
	plain.SetFinishReason(enum.FinishReasonStop)
	appendBoth(plain)
	for _, txt := range []string{"t1", "t2", "t3"} {
		m, err := entity.NewMessage(enum.RoleUser, txt)
		if err != nil {
			t.Fatal(err)
		}
		appendBoth(m)
	}
	prov, err := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	model, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	svc := &compactSpySvc{}
	ctx := dservice.WithContactAccess(t.Context(), valueobject.AccessRules{})
	if err := d.compact(ctx, conv.ID(), conv, EnvironmentBundle{}, &prov, model, svc, 2, nil); err != nil {
		t.Fatal(err)
	}
	if svc.memoryTool {
		t.Fatal("the handoff replay carried the owner-memory tool record")
	}
	if !svc.ordinary {
		t.Fatal("the handoff replay lost ordinary text")
	}
	// The sealed era still holds the memory result — the filter scopes
	// the view, never the store.
	all, err := d.Convs.LoadAt(t.Context(), conv.ID(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range all {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "memory_search" && strings.Contains(tc.Output(), "SENTINEL-MEM-OUT") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the sealed history lost the memory tool result")
	}
}
