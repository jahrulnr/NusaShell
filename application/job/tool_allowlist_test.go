package job

import (
	"context"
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
	// The turn's bindings ride the executor's ctx: the room's
	// allowlist is readable from inside a tool.
	if _, ok := dservice.ToolAllowlistFrom(ctx); !ok {
		return dservice.ToolResult{}, errNoAllowlist
	}
	return dservice.ToolResult{Text: t.text}, nil
}

var errNoAllowlist = errString("the room allowlist is not bound")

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

// allowlistDriver wires a confined room's shape: one tool the
// sandboxed surface names and one it does not.
func allowlistDriver(t *testing.T) (EnvironmentBundle, *allowlistTool, *allowlistTool) {
	t.Helper()
	read := &allowlistTool{schema: allowlistSchema(t, "read_file"), text: `{"file":"ok"}`}
	memory := &allowlistTool{schema: allowlistSchema(t, "memory"), text: "ran"}
	return EnvironmentBundle{
		DefaultRoot: t.TempDir(),
		Tools:       map[string]dservice.Tool{"read_file": read, "memory": memory},
	}, read, memory
}

// allowlistService scripts the turn: first Send checks the offered list
// and emits a crafted memory call beside an allowed read_file call;
// second Send reads both recorded results and finishes.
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
		for _, name := range []string{"memory", "read_file"} {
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
			case "memory":
				if !call.HasOutput() || call.Output() != "error: tool not permitted" {
					s.t.Fatalf("memory output = %q, want the recorded refusal", call.Output())
				}
			case "read_file":
				if !call.HasOutput() || call.Output() != `{"file":"ok"}` {
					s.t.Fatalf("read_file output = %q, want the tool result", call.Output())
				}
			}
		}
	}
	msg, _ := entity.NewMessage(enum.RoleAssistant, "done")
	msg.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &msg
	return tr, nil
}

// A confined room's allowlist offers exactly the sandboxed surface: a
// crafted memory call — never offered, possibly stale or hostile —
// comes back as a recorded refusal and its executor never runs, while
// an allowlisted call executes normally.
func TestRunTurnAllowlistRefusesCraftedCall(t *testing.T) {
	workspace := t.TempDir()
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Confinement: testConfinement(t, "p_box", []string{workspace}),
	}
	conv := seedRoom(t, d.Convs, "confined-room", "do the job")
	if err := conv.SetProject("p_box"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(workspace)
	driver, read, memory := allowlistDriver(t)
	driver.DefaultRoot = workspace
	svc := &allowlistService{t: t}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if !svc.offered["read_file"] {
		t.Fatalf("offered = %v, want the allowlisted tools present", svc.offered)
	}
	if svc.offered["memory"] {
		t.Fatalf("offered = %v, memory must not be offered", svc.offered)
	}
	if memory.calls != 0 {
		t.Fatalf("memory ran %d times despite the allowlist", memory.calls)
	}
	if read.calls != 1 {
		t.Fatalf("read_file ran %d times, want 1", read.calls)
	}
}
