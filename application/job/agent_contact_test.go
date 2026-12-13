package job

import (
	"context"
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
