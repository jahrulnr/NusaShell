package job

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// approveStub is an AgentRuntime whose Prompt exposes the whole prompt and
// the turn's approve callback to the test.
type approveStub struct {
	dservice.AgentRuntime
	mu      sync.Mutex
	prompt  *dservice.AgentPrompt
	approve dservice.Approver
}

func (s *approveStub) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *approveStub) Prompt(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, approve dservice.Approver) error {
	s.mu.Lock()
	cp := p
	s.prompt = &cp
	s.approve = approve
	s.mu.Unlock()
	m, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		return err
	}
	m.SetFinishReason(enum.FinishReasonStop)
	p.Conversation.Append(m)
	return nil
}

// A channel-scoped agent turn binds AlwaysAsk regardless of the agent's own
// approval policy, withholds the transcript, and answers every permission
// request from the contact's rules — inside the grant allow-once, outside
// or unclassifiable the request's own rejection — never reaching the owner
// broker (nil here: reaching it would error) and never persisting a rule.
func TestAgentTurnContactApprovalAnswer(t *testing.T) {
	dir := t.TempDir()
	stub := &approveStub{}
	d := honestDeps(t, stub)
	// The agent's own policy would auto-approve everything; the contact
	// rules must still decide.
	agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAutoAll)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Agents.Save(t.Context(), &agent); err != nil {
		t.Fatal(err)
	}
	var released bool
	d.MCPServers = func(context.Context, string, string) ([]dservice.MCPServer, func()) {
		return []dservice.MCPServer{{Name: "browser"}}, func() { released = true }
	}
	conv, input := agentRoom(t, d, "room-contact", "hello")
	conv.SetWorkspace(dir)
	// An owner-memory record already in the room: the contact's replay
	// view must not carry it, and the turn is offered no raw transcript.
	memMsg, err := entity.NewMessage(enum.RoleAssistant, "recalled something")
	if err != nil {
		t.Fatal(err)
	}
	memCall, err := entity.NewToolCall("call_mem", "memory_search", `{"q":"SENTINEL-OWNER-MEMORY"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	if err := memMsg.AddToolCall(memCall); err != nil {
		t.Fatal(err)
	}
	conv.Append(memMsg)
	rules := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessNetwork},
		Folders:    []string{dir},
		Runtimes:   []enum.Runtime{enum.RuntimeAgent},
		Projects:   []string{"*"},
		MCPServers: []string{"browser"},
	}
	ctx := dservice.WithExtraFolders(dservice.WithContactAccess(t.Context(), rules), nil)
	if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
		t.Fatal(err)
	}
	if !stub.prompt.AlwaysAsk {
		t.Fatal("restricted turn did not bind AlwaysAsk")
	}
	if stub.prompt.Transcript != nil {
		t.Fatal("restricted turn was offered a raw history transcript")
	}
	if stub.prompt.Elicit != nil {
		t.Fatal("restricted turn was offered the owner elicitation broker")
	}
	if !released {
		t.Fatal("the MCP scope release never ran")
	}
	for _, m := range conv.ModelReplay() {
		if strings.Contains(m.Content(), "SENTINEL-OWNER-MEMORY") {
			t.Fatal("owner memory reached the contact's replay view")
		}
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "memory_search" {
				t.Fatal("the memory tool call itself reached the contact's replay view")
			}
		}
	}

	opts := []valueobject.ApprovalOption{
		{ID: "allow-once", Name: "Allow once", Choice: enum.ApprovalAllowOnce},
		{ID: "allow-always", Name: "Always", Choice: enum.ApprovalAllowAlways},
		{ID: "reject-once", Name: "Reject", Choice: enum.ApprovalRejectOnce},
	}
	req := func(action enum.ToolAction, paths ...string) valueobject.ApprovalRequest {
		r, err := valueobject.NewApprovalRequest("r", "c", "tool", `{}`, action, opts)
		if err != nil {
			t.Fatal(err)
		}
		return r.WithPaths(paths)
	}
	for name, tc := range map[string]struct {
		req  valueobject.ApprovalRequest
		want string
	}{
		"read inside":     {req(enum.ToolActionRead, dir+"/a.txt"), "allow-once"},
		"read relative":   {req(enum.ToolActionRead, "a.txt"), "allow-once"},
		"read outside":    {req(enum.ToolActionRead, "/etc/passwd"), "reject-once"},
		"read no path":    {req(enum.ToolActionRead), "reject-once"},
		"edit inside":     {req(enum.ToolActionEdit, dir+"/a.txt"), "allow-once"},
		"edit outside":    {req(enum.ToolActionEdit, "/etc/x"), "reject-once"},
		"unknown action":  {req(enum.ToolActionExecute, dir+"/a.txt"), "reject-once"},
		"fetch allowed":   {req(enum.ToolActionFetch), "allow-once"},
		"move needs two":  {req(enum.ToolActionMove, dir+"/a"), "reject-once"},
		"move two inside": {req(enum.ToolActionMove, dir+"/a", dir+"/b"), "allow-once"},
	} {
		got, err := stub.approve(t.Context(), tc.req)
		if err != nil {
			t.Fatalf("%s: approve errored — the owner broker must never see a contact request: %v", name, err)
		}
		if got != tc.want {
			t.Errorf("%s: approve = %q, want %q", name, got, tc.want)
		}
	}
}

// A contact-scoped agent turn attaches only the built-in MCP servers its
// rules delegate. The media catalog is a built-in like the rest: even a
// grant naming it explicitly cannot attach it — AllowsMCPServer's default
// branch refuses every bundled server but memory and browser. The picker
// below applies that same predicate the server wiring does, over the full
// built-in set, so the assertion reads what the room would actually get.
func TestAgentTurnContactCannotAttachMediaServer(t *testing.T) {
	dir := t.TempDir()
	stub := &approveStub{}
	d := honestDeps(t, stub)
	agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Agents.Save(t.Context(), &agent); err != nil {
		t.Fatal(err)
	}
	var pickerScoped bool
	var servers []dservice.MCPServer
	d.MCPServers = func(ctx context.Context, convID, fusionID string) ([]dservice.MCPServer, func()) {
		rules, scoped := dservice.ContactAccessFrom(ctx)
		pickerScoped = scoped
		for _, name := range []string{"conversation", "browser", "memory", "chat", "board", "skill", "media"} {
			if rules.AllowsMCPServer(name, true, "") {
				servers = append(servers, dservice.MCPServer{Name: name})
			}
		}
		return servers, nil
	}
	conv, input := agentRoom(t, d, "room-media-contact", "hello")
	conv.SetWorkspace(dir)
	rules := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessNetwork, valueobject.AccessBrowser},
		Folders:    []string{dir},
		Runtimes:   []enum.Runtime{enum.RuntimeAgent},
		Projects:   []string{"*"},
		MCPServers: []string{"media", "browser"},
	}
	ctx := dservice.WithContactAccess(t.Context(), rules)
	if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
		t.Fatal(err)
	}
	if !pickerScoped {
		t.Fatal("the MCP server picker ran without the contact's rules — the turn was not scoped")
	}
	for _, s := range stub.prompt.MCPServers {
		if s.Name == "media" {
			t.Fatalf("the agent prompt carries the media server for a scoped contact: %+v", stub.prompt.MCPServers)
		}
	}
}

// A retry re-runs the authority of the room's last real user line: one a
// channel contact wrote re-resolves that sender and binds the contact's
// rules again — the resume stays scoped, never the owner's reach.
func TestResumeChannelLineStaysScoped(t *testing.T) {
	stub := &approveStub{}
	d := honestDeps(t, stub)
	conv, _ := agentRoom(t, d, "room-resume", "hello")
	ws := conv.Workspace()
	rules := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace},
		Folders:    []string{ws},
		Runtimes:   []enum.Runtime{enum.RuntimeAgent},
		Projects:   []string{"*"},
		MCPServers: []string{},
	}
	contacts := &fakeContactAccess{adm: admittedContact(rules)}
	d.Contacts = contacts
	last, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact follow-up", Chat: channelSource()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), last); err != nil {
		t.Fatal(err)
	}
	j := &Resume{Deps: d, Ctx: t.Context()}
	j.Bind(conv.ID(), nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if contacts.authorized != 1 {
		t.Fatalf("contact re-resolution ran %d times, want once", contacts.authorized)
	}
	if contacts.claims != 1 {
		t.Fatalf("quota claims = %d, want one", contacts.claims)
	}
	if !stub.prompt.AlwaysAsk {
		t.Fatal("resume of a channel line did not bind AlwaysAsk — it ran unscoped")
	}
}

// A restricted turn hands the agent each MCP server under a name made for
// that turn — <name>_<8 hex> — so a permission request's structured
// mcp__<alias>__<tool> names exactly what this turn attached. One nonce
// serves the whole turn, the next turn's differs, args and env keep the
// real name, and the callback's own slice is never mutated. An owner's
// turn keeps the plain names.
func TestAgentTurnContactMCPServerAlias(t *testing.T) {
	dir := t.TempDir()
	stub := &approveStub{}
	d := honestDeps(t, stub)
	agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Agents.Save(t.Context(), &agent); err != nil {
		t.Fatal(err)
	}
	var served []dservice.MCPServer
	d.MCPServers = func(context.Context, string, string) ([]dservice.MCPServer, func()) {
		served = []dservice.MCPServer{
			{Name: "browser", Args: []string{"mcp", "run", "browser"}, Env: map[string]string{"REAL_NAME": "browser"}},
			{Name: "conversation"},
		}
		return served, nil
	}
	rules := contactRules(dir)
	rules.Runtimes = []enum.Runtime{enum.RuntimeAgent}

	aliasRe := regexp.MustCompile(`^[a-z]+_[0-9a-f]{8}$`)
	names := func() []string {
		var out []string
		for _, s := range stub.prompt.MCPServers {
			out = append(out, s.Name)
		}
		return out
	}

	conv, input := agentRoom(t, d, "room-alias-a", "hello")
	ctx := dservice.WithContactAccess(t.Context(), rules)
	if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
		t.Fatal(err)
	}
	first := names()
	if len(first) != 2 {
		t.Fatalf("prompt servers = %v, want the two attached", first)
	}
	for _, n := range first {
		if !aliasRe.MatchString(n) {
			t.Fatalf("server name %q is not <name>_<8 hex>", n)
		}
	}
	// One nonce within the turn: both aliases share their suffix.
	if first[0][len(first[0])-8:] != first[1][len(first[1])-8:] {
		t.Fatalf("aliases %v do not share one nonce", first)
	}
	// Args and env keep the real server; only the reported name changed.
	for _, s := range stub.prompt.MCPServers {
		if s.Name == first[0] {
			if strings.Join(s.Args, " ") != "mcp run browser" || s.Env["REAL_NAME"] != "browser" {
				t.Fatalf("aliased server lost its launch: %+v", s)
			}
		}
	}
	// The callback's own slice was not mutated.
	if served[0].Name != "browser" || served[1].Name != "conversation" {
		t.Fatalf("the MCPServers callback's slice was mutated: %+v", served)
	}

	conv2, input2 := agentRoom(t, d, "room-alias-b", "hello")
	if err := d.runAgentTurn(ctx, conv2.ID(), conv2, nil, input2, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
		t.Fatal(err)
	}
	second := names()
	if second[0][len(second[0])-8:] == first[0][len(first[0])-8:] {
		t.Fatalf("two turns reused the nonce: %v then %v", first, second)
	}

	// An owner's turn is never aliased.
	conv3, input3 := agentRoom(t, d, "room-alias-owner", "hello")
	if err := d.runAgentTurn(t.Context(), conv3.ID(), conv3, nil, input3, nil, nil, valueobject.TurnOrigin{}, ""); err != nil {
		t.Fatal(err)
	}
	for _, n := range names() {
		if aliasRe.MatchString(n) {
			t.Fatalf("owner turn server name %q was aliased", n)
		}
	}
}

// approveReq builds the permission request a contact's always-ask agent
// sends for one structured MCP tool name.
func approveReq(t *testing.T, tool string) valueobject.ApprovalRequest {
	t.Helper()
	r, err := valueobject.NewApprovalRequest("r", "c", "browser action", `{}`, enum.ToolActionOther, []valueobject.ApprovalOption{
		{ID: "allow-once", Name: "Allow once", Choice: enum.ApprovalAllowOnce},
		{ID: "reject-once", Name: "Reject", Choice: enum.ApprovalRejectOnce},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r.WithTool(tool)
}

// An attached bundled server's permission ask is answered by the policy
// alone — the relay judges the real call — while an attached remote
// server's ask still passes the guard, whose deny selects the request's
// own reject option.
func TestAgentTurnContactAttachedMCPGuard(t *testing.T) {
	dir := t.TempDir()
	run := func(t *testing.T, convID string, servers []dservice.MCPServer, rules valueobject.AccessRules) (*approveStub, *fakeGuard, []string) {
		t.Helper()
		stub := &approveStub{}
		guard := &fakeGuard{}
		d := honestDeps(t, stub)
		d.Guard = guard
		agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAsk)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Agents.Save(t.Context(), &agent); err != nil {
			t.Fatal(err)
		}
		d.MCPServers = func(context.Context, string, string) ([]dservice.MCPServer, func()) {
			return servers, nil
		}
		conv, input := agentRoom(t, d, convID, "hello")
		ctx := withGuardScope(dservice.WithContactAccess(t.Context(), rules),
			newGuardScope(conv.ID(), *channelSource(), admittedContact(rules)))
		if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range stub.prompt.MCPServers {
			names = append(names, s.Name)
		}
		return stub, guard, names
	}

	t.Run("bundled skips the approve guard", func(t *testing.T) {
		rules := guardRules(dir, valueobject.GuardCheckpoints{Tool: true})
		rules.Runtimes = []enum.Runtime{enum.RuntimeAgent}
		stub, guard, names := run(t, "room-att-bundled", []dservice.MCPServer{{Name: "browser"}}, rules)
		if len(names) != 1 {
			t.Fatalf("prompt servers = %v", names)
		}
		got, err := stub.approve(t.Context(), approveReq(t, "mcp__"+names[0]+"__browser_navigate"))
		if err != nil {
			t.Fatal(err)
		}
		if got != "allow-once" {
			t.Fatalf("bundled attached ask = %q, want allow-once", got)
		}
		if qs := guard.called(enum.GuardTool); len(qs) != 0 {
			t.Fatalf("the approve path asked the guard %d times for a bundled call the relay judges", len(qs))
		}
	})

	t.Run("remote passes the guard once", func(t *testing.T) {
		rules := valueobject.AccessRules{
			Tools:      []valueobject.AccessCategory{valueobject.AccessNetwork},
			MCPServers: []string{"docs"},
			Folders:    []string{dir},
			Runtimes:   []enum.Runtime{enum.RuntimeAgent},
			Projects:   []string{"*"},
			Guard:      valueobject.GuardRules{GuardCheckpoints: valueobject.GuardCheckpoints{Tool: true}},
		}
		guardDeny := &fakeGuard{decide: func(valueobject.GuardQuery) enum.GuardVerdict { return enum.GuardDeny }}
		stub := &approveStub{}
		d := honestDeps(t, stub)
		d.Guard = guardDeny
		agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAsk)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Agents.Save(t.Context(), &agent); err != nil {
			t.Fatal(err)
		}
		d.MCPServers = func(context.Context, string, string) ([]dservice.MCPServer, func()) {
			return []dservice.MCPServer{{Name: "docs", Transport: enum.MCPHTTP, URL: "https://docs.example/mcp"}}, nil
		}
		conv, input := agentRoom(t, d, "room-att-remote", "hello")
		ctx := withGuardScope(dservice.WithContactAccess(t.Context(), rules),
			newGuardScope(conv.ID(), *channelSource(), admittedContact(rules)))
		if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
			t.Fatal(err)
		}
		alias := stub.prompt.MCPServers[0].Name
		got, err := stub.approve(t.Context(), approveReq(t, "mcp__"+alias+"__docs_search"))
		if err != nil {
			t.Fatal(err)
		}
		if got != "reject-once" {
			t.Fatalf("guard-denied remote ask = %q, want the request's reject option", got)
		}
		qs := guardDeny.called(enum.GuardTool)
		if len(qs) != 1 {
			t.Fatalf("guard saw %d tool queries, want exactly one", len(qs))
		}
		if !strings.Contains(qs[0].Subject, "mcp__"+alias+"__docs_search") {
			t.Fatalf("guard subject %q does not name the attached tool", qs[0].Subject)
		}
	})
}

// An input-denied turn rejects every permission ask with the request's
// own reject option before the policy or the guard runs — an attached
// MCP name changes nothing.
func TestAgentTurnContactInputDeniedRejectsAttached(t *testing.T) {
	dir := t.TempDir()
	stub := &approveStub{}
	guard := &fakeGuard{}
	d := honestDeps(t, stub)
	d.Guard = guard
	agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Agents.Save(t.Context(), &agent); err != nil {
		t.Fatal(err)
	}
	d.MCPServers = func(context.Context, string, string) ([]dservice.MCPServer, func()) {
		return []dservice.MCPServer{{Name: "browser"}}, nil
	}
	rules := guardRules(dir, valueobject.GuardCheckpoints{Tool: true})
	rules.Runtimes = []enum.Runtime{enum.RuntimeAgent}
	conv, input := agentRoom(t, d, "room-att-denied", "hello")
	scope := newGuardScope(conv.ID(), *channelSource(), admittedContact(rules))
	scope.denyInput(valueobject.GuardFeedback{DecisionID: "guard_1", Checkpoint: enum.GuardInput, Verdict: enum.GuardDeny, Reason: "no"})
	ctx := withGuardScope(dservice.WithContactAccess(t.Context(), rules), scope)
	if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
		t.Fatal(err)
	}
	alias := stub.prompt.MCPServers[0].Name
	got, err := stub.approve(t.Context(), approveReq(t, "mcp__"+alias+"__browser_navigate"))
	if err != nil {
		t.Fatal(err)
	}
	if got != "reject-once" {
		t.Fatalf("input-denied attached ask = %q, want reject-once", got)
	}
	if qs := guard.called(enum.GuardTool); len(qs) != 0 {
		t.Fatalf("the guard ran %d times on an input-denied turn", len(qs))
	}
}

// relayScopeStub is an AgentRuntime whose Prompt runs a hook while the
// prompt is live — the moment a relayed MCP call could arrive.
type relayScopeStub struct {
	dservice.AgentRuntime
	during func()
}

func (s *relayScopeStub) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *relayScopeStub) Prompt(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
	if s.during != nil {
		s.during()
	}
	m, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		return err
	}
	m.SetFinishReason(enum.FinishReasonStop)
	p.Conversation.Append(m)
	return nil
}

// The relay's guard reads the scope off the context the turn hands
// d.MCPServers — the one Grants.ScopedToken keeps as grant.Scope. The
// contact is bound through the real bindContactAccess and the callback
// keeps ScopedToken's WithCancel: a bundled call judged mid-prompt must
// see this turn's guard scope, or the relay would silently skip the guard.
func TestRelayedCallReadsTheTurnsGuardScope(t *testing.T) {
	stub := &relayScopeStub{}
	d := honestDeps(t, stub)
	conv, input := agentRoom(t, d, "room-relay-scope", "hello")
	rules := guardRules(conv.Workspace(), valueobject.GuardCheckpoints{Tool: true})
	rules.Runtimes = []enum.Runtime{enum.RuntimeAgent}
	d.Contacts = &fakeContactAccess{adm: admittedContact(rules)}
	guard := &fakeGuard{decide: denyAt(enum.GuardTool)}
	d.Guard = guard

	var relayed context.Context
	d.MCPServers = func(ctx context.Context, convID, fusionID string) ([]dservice.MCPServer, func()) {
		cctx, cancel := context.WithCancel(ctx)
		relayed = cctx
		return []dservice.MCPServer{{Name: "browser"}}, func() { cancel() }
	}

	var feedback string
	stub.during = func() {
		feedback = d.GuardRelayedCall(t.Context(), relayed, "browser", "browser_navigate",
			json.RawMessage(`{"url":"https://example.com"}`))
	}
	bound, _, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, *channelSource(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.runAgentTurn(bound, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
		t.Fatal(err)
	}
	if feedback == "" {
		t.Fatal("the relayed call was not refused — the turn's guard scope never reached the relay context")
	}
	qs := guard.called(enum.GuardTool)
	if len(qs) != 1 {
		t.Fatalf("guard tool queries = %d, want the one relayed call", len(qs))
	}
	if !strings.Contains(qs[0].Subject, "mcp__browser__browser_navigate") {
		t.Fatalf("guard subject %q does not name the real server and tool", qs[0].Subject)
	}
}
