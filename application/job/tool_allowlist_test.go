package job

import (
	"context"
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

// allowlistTool counts its executions — a refused call must leave the
// count at zero.
type allowlistTool struct {
	schema valueobject.ToolSchema
	calls  int
	text   string
}

func (t *allowlistTool) Schema() valueobject.ToolSchema { return t.schema }

func (t *allowlistTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.calls++
	// The turn's bindings ride the executor's ctx: the scratch pad and
	// the room's allowlist are both readable from inside a tool.
	if dservice.TurnStateFrom(ctx) == nil {
		return dservice.ToolResult{}, errNoTurnState
	}
	if _, ok := dservice.ToolAllowlistFrom(ctx); !ok {
		return dservice.ToolResult{}, errNoAllowlist
	}
	return dservice.ToolResult{Text: t.text}, nil
}

var (
	errNoTurnState = errString("the turn scratch pad is not bound")
	errNoAllowlist = errString("the room allowlist is not bound")
)

type errString string

func (e errString) Error() string { return string(e) }

func allowlistSchema(t *testing.T, name string) valueobject.ToolSchema {
	t.Helper()
	schema, err := valueobject.NewToolSchema(name, "test tool "+name, nil, true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

// allowlistDriver wires the review room's shape: the read tools the
// allowlist names, plus exec and skill_manage as the interesting cases.
func allowlistDriver(t *testing.T) (EnvironmentBundle, *allowlistTool, *allowlistTool, *allowlistTool) {
	t.Helper()
	skills := &allowlistTool{schema: allowlistSchema(t, "skills"), text: `{"skills":[]}`}
	exec := &allowlistTool{schema: allowlistSchema(t, "exec"), text: "ran"}
	manage := &allowlistTool{schema: allowlistSchema(t, "skill_manage"), text: "managed"}
	return EnvironmentBundle{
		DefaultRoot: "/workspace",
		Tools:       map[string]dservice.Tool{"skills": skills, "exec": exec, "skill_manage": manage},
	}, skills, exec, manage
}

var reviewAllowlist = []string{"skills", "read_skill", "read_file", "search", "skill_manage"}

// allowlistService scripts the turn: first Send checks the offered list
// and emits a crafted exec call beside an allowed skills call; second
// Send reads both recorded results and finishes.
type allowlistService struct {
	t       *testing.T
	calls   int
	offered map[string]bool
}

func (s *allowlistService) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	if s.calls == 1 {
		s.offered = map[string]bool{}
		for _, schema := range conv.Tools() {
			s.offered[schema.Name()] = true
		}
		msg, _ := entity.NewMessage(enum.RoleAssistant, "")
		for _, name := range []string{"exec", "skills"} {
			call, err := entity.NewToolCall("call_"+name, name, `{}`, enum.TooltypeOrigin)
			if err != nil {
				return tr, err
			}
			msg.AddToolCall(call)
		}
		msg.SetFinishReason(enum.FinishReasonToolCalls)
		tr.Message = &msg
		return tr, nil
	}
	for _, msg := range conv.Messages() {
		for _, call := range msg.ToolCalls() {
			if call.Type() != enum.TooltypeOrigin {
				continue
			}
			switch call.Name() {
			case "exec":
				if !call.HasOutput() || call.Output() != "error: tool not permitted" {
					s.t.Fatalf("exec output = %q, want the recorded refusal", call.Output())
				}
			case "skills":
				if !call.HasOutput() || call.Output() != `{"skills":[]}` {
					s.t.Fatalf("skills output = %q, want the tool result", call.Output())
				}
			}
		}
	}
	msg, _ := entity.NewMessage(enum.RoleAssistant, "done")
	msg.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &msg
	return tr, nil
}

// A room whose allowlist names the review surface offers exactly those
// tools: a crafted exec call — never offered, possibly stale or hostile —
// comes back as a recorded refusal and its executor never runs, while an
// allowlisted call executes normally.
func TestRunTurnAllowlistRefusesCraftedCall(t *testing.T) {
	d := Deps{Credentials: testCredentials{},
		Convs:         repoconversation.NewConversationRepository(t.TempDir()),
		Config:        config.ConversationConfig{MaxTurnStep: 4},
		ToolAllowlist: func(*aggregate.Conversation) ([]string, bool) { return reviewAllowlist, true },
	}
	conv := seedRoom(t, d.Convs, "review-room", "review the skills")
	driver, skills, exec, manage := allowlistDriver(t)
	svc := &allowlistService{t: t}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if !svc.offered["skills"] || !svc.offered["skill_manage"] {
		t.Fatalf("offered = %v, want the allowlisted tools present", svc.offered)
	}
	if svc.offered["exec"] {
		t.Fatalf("offered = %v, exec must not be offered", svc.offered)
	}
	if exec.calls != 0 {
		t.Fatalf("exec ran %d times despite the allowlist", exec.calls)
	}
	if skills.calls != 1 {
		t.Fatalf("skills ran %d times, want 1", skills.calls)
	}
	if manage.calls != 0 {
		t.Fatalf("skill_manage ran %d times, want 0 — nothing called it", manage.calls)
	}
}

// An unlisted room never sees skill_manage: it is filtered from the
// offered list, and a crafted call to it is refused at admission before
// the executor can run — the allowlist-only gate needs no room config.
func TestRunTurnSkillManageUnreachableWithoutAllowlist(t *testing.T) {
	d := Deps{Credentials: testCredentials{},
		Convs:  repoconversation.NewConversationRepository(t.TempDir()),
		Config: config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := seedRoom(t, d.Convs, "plain-room", "hi")
	driver, _, _, manage := allowlistDriver(t)
	// The scripted service emits one crafted skill_manage call, then
	// reads its recorded refusal.
	svc := &manageCraftedService{t: t}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if svc.offered["skill_manage"] {
		t.Fatalf("offered = %v, skill_manage leaked to an unlisted room", svc.offered)
	}
	if manage.calls != 0 {
		t.Fatalf("skill_manage ran %d times on an unlisted room", manage.calls)
	}
}

// loopService never finishes: every Send asks for one more tool call, so
// the turn ends only at the step cap.
type loopService struct{ calls int }

func (s *loopService) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	msg, _ := entity.NewMessage(enum.RoleAssistant, "")
	call, err := entity.NewToolCall("call_"+string(rune('a'+s.calls)), "skills", `{}`, enum.TooltypeOrigin)
	if err != nil {
		return tr, err
	}
	msg.AddToolCall(call)
	msg.SetFinishReason(enum.FinishReasonToolCalls)
	tr.Message = &msg
	return tr, nil
}

// A room the TurnLimits resolver binds runs under its budgets: a bound
// MaxSteps caps the loop where the shared config would allow more steps,
// and an unbound room keeps the configured cap.
func TestRunTurnTurnLimitsCapsTheLoop(t *testing.T) {
	newDeps := func(limits func(*aggregate.Conversation) (dservice.TurnLimits, bool)) Deps {
		return Deps{Credentials: testCredentials{},
			Convs:      repoconversation.NewConversationRepository(t.TempDir()),
			Config:     config.ConversationConfig{MaxTurnStep: 8},
			TurnLimits: limits,
		}
	}
	t.Run("bound room stops at its cap", func(t *testing.T) {
		d := newDeps(func(*aggregate.Conversation) (dservice.TurnLimits, bool) {
			return dservice.TurnLimits{MaxSteps: 2, CompactBudgetPct: 60}, true
		})
		conv := seedRoom(t, d.Convs, "review-room", "review")
		driver, _, _, _ := allowlistDriver(t)
		svc := &loopService{}
		err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
		if err == nil || !strings.Contains(err.Error(), "tool loop limit") {
			t.Fatalf("err = %v, want the step cap to stop the loop", err)
		}
		if svc.calls != 2 {
			t.Fatalf("service ran %d sends, want exactly the resolved cap of 2", svc.calls)
		}
	})
	t.Run("unbound room keeps the configured cap", func(t *testing.T) {
		d := newDeps(func(*aggregate.Conversation) (dservice.TurnLimits, bool) {
			return dservice.TurnLimits{}, false
		})
		conv := seedRoom(t, d.Convs, "plain-room", "hi")
		driver, _, _, _ := allowlistDriver(t)
		svc := &loopService{}
		err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
		if err == nil || !strings.Contains(err.Error(), "tool loop limit") {
			t.Fatalf("err = %v, want the configured cap to stop the loop", err)
		}
		if svc.calls != 8 {
			t.Fatalf("service ran %d sends, want the configured cap of 8", svc.calls)
		}
	})
}

// manageCraftedService emits one crafted skill_manage call, then reads
// its recorded refusal.
type manageCraftedService struct {
	t       *testing.T
	calls   int
	offered map[string]bool
}

func (s *manageCraftedService) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	if s.calls == 1 {
		s.offered = map[string]bool{}
		for _, schema := range conv.Tools() {
			s.offered[schema.Name()] = true
		}
		msg, _ := entity.NewMessage(enum.RoleAssistant, "")
		call, err := entity.NewToolCall("call_manage", "skill_manage", `{"action":"create","name":"x","evidence":{"kind":"quote","quote":"a b c"}}`, enum.TooltypeOrigin)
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
			if call.Name() == "skill_manage" && call.Type() == enum.TooltypeOrigin {
				if !call.HasOutput() || call.Output() != "error: tool not permitted" {
					s.t.Fatalf("skill_manage output = %q, want the recorded refusal", call.Output())
				}
			}
		}
	}
	msg, _ := entity.NewMessage(enum.RoleAssistant, "done")
	msg.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &msg
	return tr, nil
}
