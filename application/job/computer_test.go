package job

import (
	"context"
	"fmt"
	"slices"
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
)

// computerDeps is the turn composition the computer-use gate needs: the
// approval broker a provider room's acting calls wait on.
func computerDeps(t *testing.T) Deps {
	t.Helper()
	return Deps{Credentials: testCredentials{},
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

// answerApprovals is the turn's event handler standing in for the owner:
// every approval request is answered with optionID and recorded for the
// test's assertions.
func answerApprovals(a *Approvals, convID, optionID string, seen *[]valueobject.ApprovalRequest) event.TurnEventHandler {
	return func(ev event.TurnEvent) {
		if ev.Kind() != enum.TurnEventApproval {
			return
		}
		req := ev.Approval()
		*seen = append(*seen, req)
		_ = a.Answer(convID, req.ID(), optionID)
	}
}

// approvalOptions is the exact offer a computer act makes: allow once or
// deny once — never a blanket grant.
func approvalOptions() []valueobject.ApprovalOption {
	return []valueobject.ApprovalOption{
		{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
		{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
	}
}

// An owner's allow runs each acting call once, and the request the owner
// saw carries the exact title, the arguments as sent, the call id, and
// the two-option offer — for act and act_consequential alike.
func TestRunTurnComputerActWaitsForOwnerAllow(t *testing.T) {
	d := computerDeps(t)
	look, act, conseq, _ := computerCatalog(t, enum.MCPStdio)
	driver := EnvironmentBundle{Extra: stubExtra{tools: []dservice.Tool{look, act, conseq}}}
	conv := seedRoom(t, d.Convs, "room", "click save")
	var seen []valueobject.ApprovalRequest
	onEvent := answerApprovals(d.Approvals, conv.ID(), "allow", &seen)
	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_act","arguments":{"actions":[{"type":"click"}]}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_act_consequential","arguments":{"actions":[{"type":"key","keys":"enter"}]}}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatal(err)
	}
	if act.calls != 1 || conseq.calls != 1 {
		t.Fatalf("computer tools executed act=%d conseq=%d, want 1 each", act.calls, conseq.calls)
	}
	if out, failed := svc.result("call_0"); out != "acted" || failed {
		t.Fatalf("act result = %q failed=%v, want acted", out, failed)
	}
	if out, failed := svc.result("call_1"); out != "committed" || failed {
		t.Fatalf("consequential result = %q failed=%v, want committed", out, failed)
	}
	if len(seen) != 2 {
		t.Fatalf("approvals raised = %d, want 2", len(seen))
	}
	for i, want := range []struct {
		title string
		input string
	}{
		{"Use the mouse and keyboard on this computer", `{"actions":[{"type":"click"}]}`},
		{"Commit something on this computer (send, buy, delete, submit, install, or change a setting)", `{"actions":[{"type":"key","keys":"enter"}]}`},
	} {
		req := seen[i]
		if req.CallID() != fmt.Sprintf("call_%d", i) {
			t.Fatalf("approval %d call id = %q, want the tool call id", i, req.CallID())
		}
		if req.Title() != want.title {
			t.Fatalf("approval %d title = %q, want %q", i, req.Title(), want.title)
		}
		if req.Input() != want.input {
			t.Fatalf("approval %d input = %q, want the arguments as sent %q", i, req.Input(), want.input)
		}
		if req.Action() != enum.ToolActionOther {
			t.Fatalf("approval %d action = %q, want other", i, req.Action())
		}
		if !slices.Equal(req.Options(), approvalOptions()) {
			t.Fatalf("approval %d options = %+v, want allow/deny once", i, req.Options())
		}
	}
}

// A deny — like any answer but allow, an empty one, or a cancelled wait —
// records the fixed denial text as an ordinary result and never runs the
// tool.
func TestRunTurnComputerActOwnerDeny(t *testing.T) {
	d := computerDeps(t)
	look, act, _, _ := computerCatalog(t, enum.MCPStdio)
	driver := EnvironmentBundle{Extra: stubExtra{tools: []dservice.Tool{look, act}}}
	conv := seedRoom(t, d.Convs, "room", "click save")
	var seen []valueobject.ApprovalRequest
	onEvent := answerApprovals(d.Approvals, conv.ID(), "deny", &seen)
	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_act","arguments":{"actions":[{"type":"click"}]}}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatal(err)
	}
	if act.calls != 0 {
		t.Fatalf("denied computer_act executed %d times", act.calls)
	}
	out, failed := svc.result("call_0")
	if out != "The owner denied this action, so nothing was done on the screen. Do not retry it unless the owner asks." {
		t.Fatalf("denial result = %q, want the fixed denial text", out)
	}
	if failed {
		t.Fatal("a denied approval must record a normal, non-error result")
	}
	if len(seen) != 1 {
		t.Fatalf("approvals raised = %d, want 1", len(seen))
	}
}

// A turn cancelled while the approval waits never runs the tool: the
// wait answers the denial text and the turn's own cancel check ends it.
func TestRunTurnComputerActApprovalCancel(t *testing.T) {
	d := computerDeps(t)
	look, act, _, _ := computerCatalog(t, enum.MCPStdio)
	driver := EnvironmentBundle{Extra: stubExtra{tools: []dservice.Tool{look, act}}}
	conv := seedRoom(t, d.Convs, "room", "click save")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventApproval {
			cancel()
		}
	}
	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_act","arguments":{"actions":[{"type":"click"}]}}`},
	}}
	err := d.runTurn(ctx, conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if apperror.As(err).StatusCode() != 408 {
		t.Fatalf("runTurn = %v, want the canceled turn's 408", err)
	}
	if act.calls != 0 {
		t.Fatalf("cancelled computer_act executed %d times", act.calls)
	}
}

// look runs without asking: no approval is raised on an owner turn with
// an answer surface.
func TestRunTurnComputerLookSkipsApproval(t *testing.T) {
	d := computerDeps(t)
	look, _, _, _ := computerCatalog(t, enum.MCPStdio)
	driver := EnvironmentBundle{Extra: stubExtra{tools: []dservice.Tool{look}}}
	conv := seedRoom(t, d.Convs, "room", "what is on screen")
	var seen []valueobject.ApprovalRequest
	onEvent := answerApprovals(d.Approvals, conv.ID(), "allow", &seen)
	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_look","arguments":{}}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatal(err)
	}
	if look.calls != 1 {
		t.Fatalf("computer_look executed %d times, want 1", look.calls)
	}
	if out, failed := svc.result("call_0"); out != "screen" || failed {
		t.Fatalf("look result = %q failed=%v, want screen", out, failed)
	}
	if len(seen) != 0 {
		t.Fatalf("look raised %d approvals, want none", len(seen))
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
// waits on the owner for act and runs look free, through the same
// computerGate the mcp_call proxy calls.
func TestRunTurnComputerDeclaredPathGate(t *testing.T) {
	d := computerDeps(t)
	look := extToolFor(t, dservice.ComputerMCPServer, "computer_look", `{"type":"object"}`, "screen", enum.MCPStdio)
	act := extToolFor(t, dservice.ComputerMCPServer, "computer_act", `{"type":"object","properties":{"actions":{"type":"array"}},"required":["actions"]}`, "acted", enum.MCPStdio)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"computer_look": look,
		"computer_act":  act,
	}}
	conv := seedRoom(t, d.Convs, "room", "click then look")
	var seen []valueobject.ApprovalRequest
	onEvent := answerApprovals(d.Approvals, conv.ID(), "allow", &seen)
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
	if len(seen) != 1 || seen[0].Title() != "Use the mouse and keyboard on this computer" {
		t.Fatalf("declared path approvals = %+v, want exactly the act ask", seen)
	}
}

// The gate keys on the server, not the tool name: an act on any other
// MCP server runs without an approval.
func TestRunTurnNonComputerActSkipsApproval(t *testing.T) {
	d := computerDeps(t)
	_, _, _, other := computerCatalog(t, enum.MCPStdio)
	driver := EnvironmentBundle{Extra: stubExtra{tools: []dservice.Tool{other}}}
	conv := seedRoom(t, d.Convs, "room", "act")
	var seen []valueobject.ApprovalRequest
	onEvent := answerApprovals(d.Approvals, conv.ID(), "allow", &seen)
	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPCall, input: `{"ref":"other_act","arguments":{}}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatal(err)
	}
	if other.calls != 1 {
		t.Fatalf("other_act executed %d times, want 1", other.calls)
	}
	if len(seen) != 0 {
		t.Fatalf("a non-computer act raised %d approvals, want none", len(seen))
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
		if s.Name == "browser" {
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

// The approval wait uses the arguments JSON verbatim — a crafted mcp_call
// whose arguments carry unusual but valid JSON still shows the owner
// exactly what was sent.
func TestRunTurnComputerActApprovalInputVerbatim(t *testing.T) {
	d := computerDeps(t)
	look, act, _, _ := computerCatalog(t, enum.MCPStdio)
	driver := EnvironmentBundle{Extra: stubExtra{tools: []dservice.Tool{look, act}}}
	conv := seedRoom(t, d.Convs, "room", "type")
	var seen []valueobject.ApprovalRequest
	onEvent := answerApprovals(d.Approvals, conv.ID(), "allow", &seen)
	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPCall, input: `{"ref":"computer_act","arguments":{"actions":[{"type":"type","text":"hello world"}],"extra":[1,2]}}`},
	}}
	// The schema admits additional properties, so the call validates.
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatalf("approvals raised = %d, want 1", len(seen))
	}
	want := `{"actions":[{"type":"type","text":"hello world"}],"extra":[1,2]}`
	if seen[0].Input() != want {
		t.Fatalf("approval input = %q, want the arguments verbatim %q", seen[0].Input(), want)
	}
}
