package job

import (
	"context"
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
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
)

// scopeProbe is the fake exec/skills tool: it records what the bound
// context carried when the gate let the call through — the sandbox scope,
// the contact rules, and the builder marker — which is what a real runner
// would have confined by.
type scopeProbe struct {
	name      string
	sandboxed atomic.Bool
	scope     atomic.Value // dservice.SandboxScope
	rules     atomic.Value // valueobject.AccessRules
	builder   atomic.Bool
	workspace atomic.Value // string
	ran       atomic.Bool
}

func (p *scopeProbe) Schema() valueobject.ToolSchema {
	s, err := valueobject.NewToolSchema(p.name, "probe "+p.name, nil, true, enum.ToolPermissionAgent)
	if err != nil {
		panic(err)
	}
	return s
}

func (p *scopeProbe) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	p.ran.Store(true)
	p.workspace.Store(dservice.WorkspaceDir(ctx))
	p.builder.Store(dservice.SkillBuilderFrom(ctx))
	if scope, ok := dservice.SandboxFrom(ctx); ok {
		p.sandboxed.Store(true)
		p.scope.Store(scope)
	}
	if rules, ok := dservice.ContactAccessFrom(ctx); ok {
		p.rules.Store(rules)
	}
	return dservice.ToolResult{Text: "probe ok"}, nil
}

// buildScriptSvc asks for one scripted tool call per provider call and
// answers plainly once the script runs out.
type buildScriptSvc struct {
	calls []struct{ name, input string }
	at    atomic.Int32
}

func (s *buildScriptSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	i := int(s.at.Add(1)) - 1
	if i >= len(s.calls) {
		m, _ := entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
		tr.Message = &m
		return tr, nil
	}
	m, err := entity.NewMessage(enum.RoleAssistant, "calling "+s.calls[i].name)
	if err != nil {
		return tr, err
	}
	tc, err := entity.NewToolCall("call_"+string(rune('a'+i)), s.calls[i].name, s.calls[i].input, enum.TooltypeOrigin)
	if err != nil {
		return tr, err
	}
	if err := m.AddToolCall(tc); err != nil {
		return tr, err
	}
	m.SetFinishReason(enum.FinishReasonToolCalls)
	tr.Message = &m
	return tr, nil
}

// manageVisibilityProbe is a stand-in for skill_manage: when the gate lets
// it run, it reads the room's persisted history the way Manage does and
// records whether an earlier step's exec call is already there with its
// output — the same-turn evidence question.
type manageVisibilityProbe struct {
	convs drepo.Conversation
	found atomic.Bool
	calls atomic.Int32
}

func (p *manageVisibilityProbe) Schema() valueobject.ToolSchema {
	s, err := valueobject.NewToolSchema("skill_manage", "probe skill_manage", nil, true, enum.ToolPermissionAgent)
	if err != nil {
		panic(err)
	}
	return s
}

func (p *manageVisibilityProbe) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	p.calls.Add(1)
	msgs, err := p.convs.LoadAt(ctx, dservice.ConversationID(ctx), 0, 0)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	for _, m := range msgs {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "exec" && tc.HasOutput() {
				p.found.Store(true)
			}
		}
	}
	return dservice.ToolResult{Text: "probe ok"}, nil
}

// A builder's skill_manage in a later step of the same turn sees the exec
// call an earlier step made: each call's result is patched into the store
// before the next step's tools run, so the persisted history the manage
// use case reads is already complete.
func TestBuilderManageSeesEarlierStepCalls(t *testing.T) {
	staging := t.TempDir()
	convs := repoconversation.NewConversationRepository(t.TempDir())
	execProbe := &scopeProbe{name: "exec"}
	manageProbe := &manageVisibilityProbe{convs: convs}
	driver := EnvironmentBundle{
		WorkspaceStore: repoworkspace.NewLocal(),
		DefaultRoot:    staging,
		Tools: map[string]dservice.Tool{
			"exec":         execProbe,
			"skill_manage": manageProbe,
		},
	}
	d := Deps{
		Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       convs,
		Config:      config.ConversationConfig{MaxTurnStep: 10},
		ToolAllowlist: func(conv *aggregate.Conversation) ([]string, bool) {
			if conv == nil || conv.Build().IsZero() {
				return nil, false
			}
			return dservice.BuilderRoomTools, true
		},
		RoomScope: func(conv *aggregate.Conversation) (RoomScope, bool, error) {
			if conv == nil || conv.Build().IsZero() {
				return RoomScope{}, false, nil
			}
			return RoomScope{
				Rules: valueobject.AccessRules{
					Tools: []valueobject.AccessCategory{
						valueobject.AccessReadWorkspace,
						valueobject.AccessWriteWorkspace,
						valueobject.AccessNetwork,
					},
					Folders:     []string{conv.Workspace()},
					Runtimes:    []enum.Runtime{enum.RuntimeHarness},
					MemoryScope: valueobject.MemoryScopeNone,
					Guard:       valueobject.GuardRules{GuardCheckpoints: valueobject.NoGuardCheckpoints},
				},
				Sandbox: &dservice.SandboxScope{ReadWrite: []string{conv.Workspace()}},
			}, true, nil
		},
	}

	conv := seedRoom(t, convs, "builder", "build a skill")
	build, err := valueobject.NewSkillBuild(valueobject.SkillBuildOwner, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetBuild(build); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(staging)

	svc := &buildScriptSvc{calls: []struct{ name, input string }{
		{"exec", `{"command":"printf 'exit 0'"}`},
		{"skill_manage", `{"action":"create"}`},
	}}
	if err := d.runTurn(t.Context(), "builder", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if manageProbe.calls.Load() == 0 {
		t.Fatal("skill_manage never ran")
	}
	if !manageProbe.found.Load() {
		t.Fatal("skill_manage's LoadAt did not see the earlier step's exec call with its output")
	}
}

// toolOutputs lists every tool call's recorded output in the room.
func toolOutputs(conv *aggregate.Conversation) map[string]string {
	out := map[string]string{}
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			out[tc.Name()] = tc.Output()
		}
	}
	return out
}

// A builder room's turn runs confined end to end: the file tools reach the
// staging folder only, exec carries the sandbox scope, and the skill tools
// pass the gate for the builder marker alone.
func TestBuilderRoomTurnIsConfined(t *testing.T) {
	staging := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	refDir := t.TempDir()

	store := repoworkspace.NewLocal()
	writeTool, err := toolfile.NewFileWriteTool(store, staging)
	if err != nil {
		t.Fatal(err)
	}
	readTool, err := toolfile.NewFileReadTool(store, staging, toolfile.MediaDeps{})
	if err != nil {
		t.Fatal(err)
	}
	execProbe := &scopeProbe{name: "exec"}
	skillsProbe := &scopeProbe{name: "skills"}
	driver := EnvironmentBundle{
		WorkspaceStore: store,
		DefaultRoot:    staging,
		Tools: map[string]dservice.Tool{
			"write_file": writeTool,
			"read_file":  readTool,
			"exec":       execProbe,
			"skills":     skillsProbe,
		},
	}

	d := Deps{
		Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 10},
		ToolAllowlist: func(conv *aggregate.Conversation) ([]string, bool) {
			if conv == nil || conv.Build().IsZero() {
				return nil, false
			}
			return dservice.BuilderRoomTools, true
		},
		RoomScope: func(conv *aggregate.Conversation) (RoomScope, bool, error) {
			if conv == nil || conv.Build().IsZero() {
				return RoomScope{}, false, nil
			}
			return RoomScope{
				Rules: valueobject.AccessRules{
					Tools: []valueobject.AccessCategory{
						valueobject.AccessReadWorkspace,
						valueobject.AccessWriteWorkspace,
						valueobject.AccessNetwork,
					},
					Folders:     []string{conv.Workspace()},
					Runtimes:    []enum.Runtime{enum.RuntimeHarness},
					MemoryScope: valueobject.MemoryScopeNone,
					Guard:       valueobject.GuardRules{GuardCheckpoints: valueobject.NoGuardCheckpoints},
				},
				Sandbox: &dservice.SandboxScope{
					ReadOnly:  []string{refDir},
					ReadWrite: []string{conv.Workspace()},
				},
			}, true, nil
		},
	}

	conv := seedRoom(t, d.Convs, "builder", "build a skill")
	build, err := valueobject.NewSkillBuild(valueobject.SkillBuildOwner, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetBuild(build); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(staging)

	svc := &buildScriptSvc{calls: []struct{ name, input string }{
		{"write_file", `{"path":"out.txt","content":"hello"}`},
		{"read_file", `{"path":"` + secret + `"}`},
		{"exec", `{"command":"cat ` + secret + `"}`},
		{"skills", `{}`},
	}}
	if err := d.runTurn(t.Context(), "builder", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	// (a) write_file landed inside the staging folder.
	got, err := os.ReadFile(filepath.Join(staging, "out.txt"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("staging/out.txt = %q, %v", got, err)
	}

	// (b) read_file on an absolute path outside staging was refused.
	outputs := toolOutputs(conv)
	if !strings.Contains(outputs["read_file"], "outside this room's workspace") {
		t.Fatalf("read_file output = %q, want the confinement refusal", outputs["read_file"])
	}

	// (c) exec ran under the bound sandbox scope — the fake runner's
	// equivalent of Landlock denying the read.
	if !execProbe.ran.Load() {
		t.Fatal("exec was never admitted")
	}
	if !execProbe.sandboxed.Load() {
		t.Fatal("exec ran without a bound SandboxScope")
	}
	scope, _ := execProbe.scope.Load().(dservice.SandboxScope)
	if len(scope.ReadWrite) != 1 || scope.ReadWrite[0] != staging {
		t.Fatalf("sandbox ReadWrite = %v, want [%s]", scope.ReadWrite, staging)
	}
	if len(scope.ReadOnly) != 1 || scope.ReadOnly[0] != refDir {
		t.Fatalf("sandbox ReadOnly = %v, want [%s]", scope.ReadOnly, refDir)
	}
	if execProbe.workspace.Load() != staging {
		t.Fatalf("exec workspace = %v, want %s", execProbe.workspace.Load(), staging)
	}

	// (d) skills passed the gate under the builder marker.
	if !skillsProbe.ran.Load() || !skillsProbe.builder.Load() {
		t.Fatal("skills did not run under the builder marker")
	}
	if skillsProbe.workspace.Load() != staging {
		t.Fatalf("skills workspace = %v, want %s", skillsProbe.workspace.Load(), staging)
	}
}
