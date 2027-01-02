package job

import (
	"context"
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

// computerDeps is the turn composition the computer-use gate needs: the
// broker and surface facts its access check reads.
func computerDeps(t *testing.T) Deps {
	t.Helper()
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:        repoconversation.NewConversationRepository(t.TempDir()),
		Config:       config.ConversationConfig{MaxTurnStep: 6},
		SummaryTool:  mustSummaryTool(t),
		Approvals:    NewApprovals(),
		Elicitations: NewElicitations(OwnerAnswerTimeout),
	}
}

// computerCatalog is the deferred set an installed computer-use server
// offers: the screen tools on the reserved server plus a look-alike act
// on a different server, which must never raise the computer gate.
func computerCatalog(t *testing.T, transport enum.MCPTransport) (look, act, conseq, other *extTool) {
	t.Helper()
	look = extToolFor(t, dservice.ComputerMCPServer, "computer_look", `{"type":"object"}`, "screen", transport)
	act = extToolFor(t, dservice.ComputerMCPServer, "computer_act", `{"type":"object","properties":{"actions":{"type":"array"}},"required":["actions"]}`, "acted", transport)
	conseq = extToolFor(t, dservice.ComputerMCPServer, "computer_act_consequential", `{"type":"object","properties":{"actions":{"type":"array"}},"required":["actions"]}`, "committed", transport)
	other = extToolFor(t, "other", "other_act", `{"type":"object"}`, "other acted", enum.MCPHTTP)
	return look, act, conseq, other
}

// Installing and switching on computer use is the consent: on an owner
// room with someone present every tool — act and act_consequential
// included — runs immediately and no approval event is ever emitted.
func TestRunTurnComputerToolsRunWithoutApproval(t *testing.T) {
	d := computerDeps(t)
	look, act, conseq, _ := computerCatalog(t, enum.MCPStdio)
	driver := EnvironmentBundle{Extra: stubExtra{tools: []dservice.Tool{look, act, conseq}}}
	conv := seedRoom(t, d.Convs, "room", "click save")
	var seen []valueobject.ApprovalRequest
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() != enum.TurnEventApproval {
			return
		}
		req := ev.Approval()
		seen = append(seen, req)
		_ = d.Approvals.Answer(conv.ID(), req.ID(), "deny")
	}
	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_act","arguments":{"actions":[{"type":"click"}]}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_act_consequential","arguments":{"actions":[{"type":"key","keys":"enter"}]}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_look","arguments":{}}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatal(err)
	}
	if act.calls != 1 || conseq.calls != 1 || look.calls != 1 {
		t.Fatalf("computer tools executed act=%d conseq=%d look=%d, want 1 each", act.calls, conseq.calls, look.calls)
	}
	for i, want := range []string{"acted", "committed", "screen"} {
		if out, failed := svc.result(fmt.Sprintf("call_%d", i)); out != want || failed {
			t.Fatalf("call_%d result = %q failed=%v, want %s", i, out, failed, want)
		}
	}
	if len(seen) != 0 {
		t.Fatalf("computer tools raised %d approvals, want none", len(seen))
	}
}

// D7: a turn that is not an owner room with a person present gets the
// fixed refusal for every computer tool — a contact-scoped turn whose
// grant would otherwise reach the server, an automation turn, and a turn
// with no answer surface.
func TestRunTurnComputerAccessDenied(t *testing.T) {
	const want = "computer use is only available in the owner's own rooms with someone present"
	newCase := func(t *testing.T) (Deps, EnvironmentBundle, *extTool, *aggregate.Conversation) {
		d := computerDeps(t)
		// A remote transport is what lets a scoped grant reach an MCP
		// server at all — the computer gate must still refuse it.
		look, _, _, _ := computerCatalog(t, enum.MCPHTTP)
		driver := EnvironmentBundle{
			DefaultRoot: t.TempDir(),
			Extra:       stubExtra{tools: []dservice.Tool{look}},
		}
		conv := seedRoom(t, d.Convs, "room", "look")
		return d, driver, look, conv
	}
	run := func(t *testing.T, d Deps, driver EnvironmentBundle, conv *aggregate.Conversation, ctx context.Context, onEvent event.TurnEventHandler, origin valueobject.TurnOrigin) *mcpScriptedService {
		svc := &mcpScriptedService{t: t, calls: []scriptedCall{
			{name: dservice.ToolMCPCall, input: `{"ref":"computer_look","arguments":{}}`},
		}}
		if err := d.runTurn(ctx, conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, origin); err != nil {
			t.Fatal(err)
		}
		return svc
	}

	t.Run("contact scoped", func(t *testing.T) {
		d, driver, look, conv := newCase(t)
		rules := valueobject.AccessRules{
			Tools:      []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessNetwork},
			MCPServers: []string{dservice.ComputerMCPServer},
			Folders:    []string{driver.DefaultRoot},
			Projects:   []string{"*"},
			Runtimes:   []enum.Runtime{enum.RuntimeHarness},
		}
		ctx := dservice.WithContactAccess(t.Context(), rules)
		svc := run(t, d, driver, conv, ctx, func(event.TurnEvent) {}, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel})
		if look.calls != 0 {
			t.Fatalf("contact-scoped computer_look executed %d times", look.calls)
		}
		out, failed := svc.result("call_0")
		if out != want {
			t.Fatalf("contact-scoped result = %q, want the D7 refusal", out)
		}
		if !failed {
			t.Fatal("the D7 refusal records as a failed tool result")
		}
	})

	t.Run("automation origin", func(t *testing.T) {
		d, driver, look, conv := newCase(t)
		svc := run(t, d, driver, conv, t.Context(), func(event.TurnEvent) {}, valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation})
		if look.calls != 0 {
			t.Fatalf("automation computer_look executed %d times", look.calls)
		}
		out, failed := svc.result("call_0")
		if out != want {
			t.Fatalf("automation result = %q, want the D7 refusal", out)
		}
		if !failed {
			t.Fatal("the D7 refusal records as a failed tool result")
		}
	})

	t.Run("no answer surface", func(t *testing.T) {
		d, driver, look, conv := newCase(t)
		// No handler and no surface fact: nobody could ever answer, so
		// even look is refused.
		svc := run(t, d, driver, conv, t.Context(), nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
		if look.calls != 0 {
			t.Fatalf("surface-less computer_look executed %d times", look.calls)
		}
		out, failed := svc.result("call_0")
		if out != want {
			t.Fatalf("surface-less result = %q, want the D7 refusal", out)
		}
		if !failed {
			t.Fatal("the D7 refusal records as a failed tool result")
		}
	})
}

// The declared path gates identically: a computer tool dispatched under
// its own wire name — a legacy declaration the room still carries —
// runs through the same computerGate the mcp_call proxy calls, so act
// executes with no approval just like look.
func TestRunTurnComputerDeclaredPathRuns(t *testing.T) {
	d := computerDeps(t)
	look := extToolFor(t, dservice.ComputerMCPServer, "computer_look", `{"type":"object"}`, "screen", enum.MCPStdio)
	act := extToolFor(t, dservice.ComputerMCPServer, "computer_act", `{"type":"object","properties":{"actions":{"type":"array"}},"required":["actions"]}`, "acted", enum.MCPStdio)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"computer_look": look,
		"computer_act":  act,
	}}
	conv := seedRoom(t, d.Convs, "room", "click then look")
	var seen []valueobject.ApprovalRequest
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() != enum.TurnEventApproval {
			return
		}
		req := ev.Approval()
		seen = append(seen, req)
		_ = d.Approvals.Answer(conv.ID(), req.ID(), "deny")
	}
	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: "computer_act", input: `{"actions":[{"type":"click"}]}`},
		{name: "computer_look", input: `{}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatal(err)
	}
	if act.calls != 1 || look.calls != 1 {
		t.Fatalf("declared computer tools executed act=%d look=%d, want 1 each", act.calls, look.calls)
	}
	if out, failed := svc.result("call_0"); out != "acted" || failed {
		t.Fatalf("declared act result = %q failed=%v, want acted", out, failed)
	}
	if out, failed := svc.result("call_1"); out != "screen" || failed {
		t.Fatalf("declared look result = %q failed=%v, want screen", out, failed)
	}
	if len(seen) != 0 {
		t.Fatalf("declared path raised %d approvals, want none", len(seen))
	}
}

// B3: an ACP session for a contact-scoped or automation turn never
// receives the computer server; the owner's own session keeps it.
func TestAgentTurnComputerServerOwnerOnly(t *testing.T) {
	stub := &approveStub{}
	d := honestDeps(t, stub)
	d.MCPServers = func(context.Context, string, string) ([]dservice.MCPServer, func()) {
		return []dservice.MCPServer{{Name: dservice.ComputerMCPServer}, {Name: "browser"}}, nil
	}
	conv, input := agentRoom(t, d, "room-computer", "hello")
	hasComputer := func() bool {
		for _, s := range stub.prompt.MCPServers {
			if s.Name == dservice.ComputerMCPServer {
				return true
			}
		}
		return false
	}

	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}, ""); err != nil {
		t.Fatal(err)
	}
	if hasComputer() {
		t.Fatal("an automation turn's ACP session received the computer server")
	}

	dir := conv.Workspace()
	rules := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace},
		Folders:    []string{dir},
		Runtimes:   []enum.Runtime{enum.RuntimeAgent},
		Projects:   []string{"*"},
		MCPServers: []string{dservice.ComputerMCPServer, "browser"},
	}
	ctx := dservice.WithContactAccess(t.Context(), rules)
	if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
		t.Fatal(err)
	}
	if hasComputer() {
		t.Fatal("a contact-scoped turn's ACP session received the computer server")
	}
	found := false
	for _, s := range stub.prompt.MCPServers {
		// A scoped turn's servers reach the agent under per-turn aliases
		// (<name>_<8 hex>); the grant's browser is still there.
		if strings.HasPrefix(s.Name, "browser_") && len(s.Name) == len("browser_")+8 {
			found = true
		}
	}
	if !found {
		t.Fatal("the scoped turn lost the servers its grant allows")
	}

	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if !hasComputer() {
		t.Fatal("the owner's ACP session did not receive the computer server")
	}
}
