package job

import (
	"context"
	"os"
	"path/filepath"
	"slices"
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
	"github.com/jahrulnr/nusashell/infrastructure/system/toolchain"
)

// scopeProbe is the fake exec/web tool: it records what the bound
// context carried when the gate let the call through — the sandbox scope
// and the contact rules — which is what a real runner would have confined
// by.
type scopeProbe struct {
	name      string
	sandboxed atomic.Bool
	scope     atomic.Value // dservice.SandboxScope
	rules     atomic.Value // valueobject.AccessRules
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
	if scope, ok := dservice.SandboxFrom(ctx); ok {
		p.sandboxed.Store(true)
		p.scope.Store(scope)
	}
	if rules, ok := dservice.ContactAccessFrom(ctx); ok {
		p.rules.Store(rules)
	}
	return dservice.ToolResult{Text: "probe ok"}, nil
}

// sandboxScriptSvc asks for one scripted tool call per provider call and
// answers plainly once the script runs out.
type sandboxScriptSvc struct {
	calls []struct{ name, input string }
	at    atomic.Int32
}

func (s *sandboxScriptSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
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

// webVisibilityProbe is a stand-in for a sandboxed room's web tool: when
// the gate lets it run, it reads the room's persisted history the way a
// tool that inspects the room would and records whether an earlier step's
// exec call is already there with its output — the same-turn evidence
// question.
type webVisibilityProbe struct {
	convs drepo.Conversation
	found atomic.Bool
	calls atomic.Int32
}

func (p *webVisibilityProbe) Schema() valueobject.ToolSchema {
	s, err := valueobject.NewToolSchema("web_search", "probe web_search", nil, true, enum.ToolPermissionAgent)
	if err != nil {
		panic(err)
	}
	return s
}

func (p *webVisibilityProbe) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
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

// sandboxRoomDeps builds the Deps a sandboxed automation room turns
// under: the room's marks decide its allowlist, and the confinement —
// built from facts for the project whose folder is workspace — resolves
// its scope.
func sandboxRoomDeps(t *testing.T, convs drepo.Conversation, workspace string) Deps {
	return Deps{
		Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       convs,
		Config:      config.ConversationConfig{MaxTurnStep: 10},
		Confinement: testConfinement(t, "p_box", []string{workspace}),
	}
}

// A sandboxed room's web tool in a later step of the same turn sees the
// exec call an earlier step made: each call's result is patched into the
// store before the next step's tools run, so the persisted history the
// tool reads is already complete.
func TestSandboxedRoomToolSeesEarlierStepCalls(t *testing.T) {
	staging := t.TempDir()
	convs := repoconversation.NewConversationRepository(t.TempDir())
	execProbe := &scopeProbe{name: "exec"}
	webProbe := &webVisibilityProbe{convs: convs}
	driver := EnvironmentBundle{
		WorkspaceStore: repoworkspace.NewLocal(),
		DefaultRoot:    staging,
		Tools: map[string]dservice.Tool{
			"exec":       execProbe,
			"web_search": webProbe,
		},
	}
	d := sandboxRoomDeps(t, convs, staging)

	conv := seedRoom(t, convs, "sandboxed", "run the job")
	if err := conv.SetProject("p_box"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(staging)

	svc := &sandboxScriptSvc{calls: []struct{ name, input string }{
		{"exec", `{"command":"printf 'exit 0'"}`},
		{"web_search", `{"query":"probe"}`},
	}}
	if err := d.runTurn(t.Context(), "sandboxed", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if webProbe.calls.Load() == 0 {
		t.Fatal("web_search never ran")
	}
	if !webProbe.found.Load() {
		t.Fatal("web_search's LoadAt did not see the earlier step's exec call with its output")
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

// A sandboxed room's turn binds its scope and allowlist end to end: the
// file tools reach the staging folder only, exec carries the sandbox
// scope, and an allowlisted tool runs with the room's workspace.
func TestSandboxedRoomTurnBindsScopeAndAllowlist(t *testing.T) {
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
	webProbe := &scopeProbe{name: "web_search"}
	driver := EnvironmentBundle{
		WorkspaceStore: store,
		DefaultRoot:    staging,
		Tools: map[string]dservice.Tool{
			"write_file": writeTool,
			"read_file":  readTool,
			"exec":       execProbe,
			"web_search": webProbe,
		},
	}

	confinement := testConfinement(t, "p_box", []string{staging})
	confinement.Runtimes = func() []toolchain.Runtime {
		return []toolchain.Runtime{{
			Name: "python", Command: "python3",
			Exe: refDir + "/python3", Bin: refDir + "/bin", Root: refDir,
		}}
	}
	d := Deps{
		Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 10},
		Confinement: confinement,
	}

	conv := seedRoom(t, d.Convs, "sandboxed", "run the job")
	if err := conv.SetProject("p_box"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(staging)

	svc := &sandboxScriptSvc{calls: []struct{ name, input string }{
		{"write_file", `{"path":"out.txt","content":"hello"}`},
		{"read_file", `{"path":"` + secret + `"}`},
		{"exec", `{"command":"cat ` + secret + `"}`},
		{"web_search", `{"query":"probe"}`},
	}}
	if err := d.runTurn(t.Context(), "sandboxed", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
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
	private := filepath.Join(confinement.StorageDir, "automation-sandbox", conv.ID())
	if !slices.Equal(scope.ReadWrite, []string{private, staging}) {
		t.Fatalf("sandbox ReadWrite = %v, want [private %s]", scope.ReadWrite, staging)
	}
	if want := []string{refDir, refDir + "/python3"}; !slices.Equal(scope.ReadOnly, want) {
		t.Fatalf("sandbox ReadOnly = %v, want %v", scope.ReadOnly, want)
	}
	if execProbe.workspace.Load() != staging {
		t.Fatalf("exec workspace = %v, want %s", execProbe.workspace.Load(), staging)
	}

	// (d) web_search passed the gate inside the room's allowlist.
	if !webProbe.ran.Load() {
		t.Fatal("web_search did not run inside the sandboxed allowlist")
	}
	if webProbe.workspace.Load() != staging {
		t.Fatalf("web_search workspace = %v, want %s", webProbe.workspace.Load(), staging)
	}
}
