package job

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// fakeContactAccess stands in for the contact use case: it hands back a
// fixed admission and counts authorizations and quota claims.
type fakeContactAccess struct {
	adm        aggregate.Admission
	err        error
	claimErr   error
	speakers   map[string]valueobject.SpeakerNote
	authorized int
	claims     int
}

func (f *fakeContactAccess) AuthorizeTurn(context.Context, valueobject.ChatSource) (aggregate.Admission, error) {
	f.authorized++
	return f.adm, f.err
}

func (f *fakeContactAccess) ClaimTurn(context.Context, valueobject.ChatSource, aggregate.Admission) error {
	f.claims++
	return f.claimErr
}

func (f *fakeContactAccess) SpeakerBriefs(context.Context, []valueobject.ContactIdentity) (map[string]valueobject.SpeakerNote, error) {
	if f.speakers == nil {
		return map[string]valueobject.SpeakerNote{}, nil
	}
	return f.speakers, nil
}

// channelSource is the Chat a channel turn carries: display fields plus
// the verified actor the job re-resolves.
func channelSource() *valueobject.ChatSource {
	s := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	s.Actor = &valueobject.ChannelActor{
		ChatID:     "42",
		Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}},
	}
	return &s
}

func channelOpts() SendOptions {
	return SendOptions{
		Chat:   channelSource(),
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"},
	}
}

// contactRules is a restricted grant: read/write inside dir on the
// harness runtime, no exec, no memory, one named MCP server.
func contactRules(dir string) valueobject.AccessRules {
	return valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace,
			valueobject.AccessNetwork, valueobject.AccessBrowser,
		},
		MCPServers: []string{"browser"},
		Folders:    []string{dir},
		Projects:   []string{"*"},
		Runtimes:   []enum.Runtime{enum.RuntimeHarness},
	}
}

func admittedContact(rules valueobject.AccessRules) aggregate.Admission {
	return aggregate.Admission{Admit: true, Reason: aggregate.AdmitContact, Access: rules}
}

func testSchema(t *testing.T, name string) valueobject.ToolSchema {
	t.Helper()
	s, err := valueobject.NewToolSchema(name, "", json.RawMessage(`{}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The gate is the whole call surface's one classifier: unscoped and
// unrestricted contexts allow everything; a scoped grant allows exactly
// the categories it names inside the folders it names, and every
// unclassified name — plan, unknown — fails closed.
func TestRestrictedToolAllowedGateTable(t *testing.T) {
	dir := t.TempDir()
	ctx := dservice.WithWorkspaceDir(context.Background(), dir)

	if !restrictedToolAllowed(ctx, testSchema(t, "exec")) {
		t.Fatal("unscoped context must allow every tool")
	}
	unrestricted := valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace, valueobject.AccessExec,
			valueobject.AccessNetwork, valueobject.AccessSendFiles, valueobject.AccessBrowser, valueobject.AccessMemory,
		},
		MCPServers: []string{"*"}, Folders: []string{"*"}, Projects: []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: valueobject.MemoryScopeOwner,
	}
	scoped := dservice.WithContactAccess(ctx, unrestricted)
	if !restrictedToolAllowed(scoped, testSchema(t, "exec")) {
		t.Fatal("an unrestricted grant must allow every tool")
	}

	rules := contactRules(dir)
	limited := dservice.WithContactAccess(ctx, rules)
	for name, want := range map[string]bool{
		"read_file":           true, // read_workspace + allowed dir
		"write_file":          true, // write_workspace + allowed dir
		"apply_patch":         true,
		"search":              true,
		"web_search":          true, // network_egress
		"web_fetch":           true,
		"web_answer":          true,
		"web_search_media":    true,
		"web_search_products": true,
		"web_search_places":   true,
		"memory":              false, // no owner memory scope
		"owner":               false,
		"update_plan":         false,
		"exec":                false, // unsandboxed local exec never delegates
		"exec_session":        false,
		"skills":              false,
		"transcribe":          false, // media generation accepts host paths
		"media_models":        false,
		"project_denied":      false,
	} {
		if got := restrictedToolAllowed(limited, testSchema(t, name)); got != want {
			t.Errorf("restrictedToolAllowed(%q) = %v, want %v", name, got, want)
		}
	}

	// MCP tools classify by declared server origin first. The browser
	// grant opens the chat's own browser below the owner's reach: the
	// ordinary tools pass on browser+network alone, while the four that
	// act on the owner's own browser stay refused until the grant covers
	// the whole host.
	browser := testSchema(t, "browser_navigate").WithMCPServer("browser")
	if !restrictedToolAllowed(limited, browser) {
		t.Fatal("browser+network must allow the chat browser's tools")
	}
	for _, own := range []string{"browser_profile", "browser_vault_fill", "browser_get_annotation", "browser_lock"} {
		if restrictedToolAllowed(limited, testSchema(t, own).WithMCPServer("browser")) {
			t.Errorf("%s must stay refused on a confined turn", own)
		}
	}
	hostQuota := unrestricted
	hostQuota.TurnsPerDay = 5
	hostCtx := dservice.WithContactAccess(ctx, hostQuota)
	if !restrictedToolAllowed(hostCtx, browser) {
		t.Fatal("full-host grant with only quota narrowing must allow browser")
	}
	for _, own := range []string{"browser_profile", "browser_vault_fill", "browser_get_annotation", "browser_lock"} {
		if !restrictedToolAllowed(hostCtx, testSchema(t, own).WithMCPServer("browser")) {
			t.Errorf("%s must pass under a whole-host grant", own)
		}
	}
	memory := testSchema(t, "memory_search").WithMCPServer("memory")
	if restrictedToolAllowed(limited, memory) {
		t.Fatal("memory MCP server without owner memory must fail")
	}
	conv := testSchema(t, "conv_search").WithMCPServer("conversation")
	if restrictedToolAllowed(limited, conv) {
		t.Fatal("ambient-privilege MCP servers must fail closed")
	}
	skill := testSchema(t, "skill_read").WithMCPServer("skill")
	if restrictedToolAllowed(limited, skill) {
		t.Fatal("the skill catalog crosses workspace and owner skill roots; it must fail closed for contacts")
	}
	other := testSchema(t, "other_tool").WithMCPServer("other")
	if restrictedToolAllowed(limited, other) {
		t.Fatal("an MCP server the grant does not name must fail")
	}

	// A workspace outside the grant denies every folder-bound tool even
	// when its category is allowed.
	foreign := dservice.WithContactAccess(
		dservice.WithWorkspaceDir(context.Background(), t.TempDir()),
		contactRules("/nonexistent-grant"))
	if restrictedToolAllowed(foreign, testSchema(t, "read_file")) {
		t.Fatal("read_file outside the granted folders must fail")
	}
}

// The built-in grants drive the same gate once "@room" resolves to the
// room's dir: guest reaches the folder tools inside it — never exec,
// owner memory, the network, or the browser; trusted adds the network
// tools and still closes exec. The same rules bound to a turn working in
// another folder reach nothing folder-bound.
func TestRestrictedToolAllowedBuiltinGrants(t *testing.T) {
	room := t.TempDir()
	guest := builtinRules(t, valueobject.ContactPolicyGuest).ForRoom(room)
	guestCtx := dservice.WithContactAccess(dservice.WithWorkspaceDir(context.Background(), room), guest)
	for name, want := range map[string]bool{
		"read_file":           true, // read_workspace inside @room
		"search":              true,
		"read_media":          true,
		"project_context":     true,
		"write_file":          true, // write_workspace inside @room
		"apply_patch":         true,
		"web_search":          false, // no network_egress
		"web_fetch":           false,
		"web_answer":          false,
		"web_search_media":    false,
		"web_search_products": false,
		"web_search_places":   false,
		"exec":                false, // no exec grant
		"exec_session":        false,
		"memory":              false, // no owner memory scope
		"update_plan":         false,
	} {
		if got := restrictedToolAllowed(guestCtx, testSchema(t, name)); got != want {
			t.Errorf("guest restrictedToolAllowed(%q) = %v, want %v", name, got, want)
		}
	}
	if restrictedToolAllowed(guestCtx, testSchema(t, "browser_navigate").WithMCPServer("browser")) {
		t.Error("guest reached the browser server")
	}

	trusted := builtinRules(t, valueobject.ContactPolicyTrusted).ForRoom(room)
	trustedCtx := dservice.WithContactAccess(dservice.WithWorkspaceDir(context.Background(), room), trusted)
	for name, want := range map[string]bool{
		"read_file":           true,
		"write_file":          true,
		"web_search":          true, // network_egress
		"web_fetch":           true,
		"web_answer":          true,
		"web_search_media":    true,
		"web_search_products": true,
		"web_search_places":   true,
		"exec":                false, // no exec grant
		"exec_session":        false,
		"memory":              false,
		"update_plan":         false,
	} {
		if got := restrictedToolAllowed(trustedCtx, testSchema(t, name)); got != want {
			t.Errorf("trusted restrictedToolAllowed(%q) = %v, want %v", name, got, want)
		}
	}
	if restrictedToolAllowed(trustedCtx, testSchema(t, "browser_navigate").WithMCPServer("browser")) {
		t.Error("trusted reached the browser server")
	}

	// The same guest rules bound to a turn working in a different folder
	// reach nothing folder-bound.
	foreign := dservice.WithContactAccess(
		dservice.WithWorkspaceDir(context.Background(), t.TempDir()),
		guest)
	for _, name := range []string{"read_file", "write_file", "apply_patch", "search"} {
		if restrictedToolAllowed(foreign, testSchema(t, name)) {
			t.Errorf("guest %s allowed outside its room folder", name)
		}
	}
}

// An explicit exec grant runs the local terminal whatever the guard
// checkpoints say: trusted plus exec admits exec, exec_session, and
// write_stdin with every checkpoint off, with only the tool checkpoint
// off, and with all on — the guard judges the commands but never gates
// the grant. Trusted itself holds no exec — the tables above keep it
// closed.
func TestRestrictedToolAllowedExecGrant(t *testing.T) {
	room := t.TempDir()
	execRules := builtinRules(t, valueobject.ContactPolicyTrusted)
	execRules.Tools = append(slices.Clone(execRules.Tools), valueobject.AccessExec)

	for name, cp := range map[string]valueobject.GuardCheckpoints{
		"guard off":       valueobject.NoGuardCheckpoints,
		"tool off":        {Input: true, Reply: true},
		"all checkpoints": valueobject.AllGuardCheckpoints,
	} {
		rules := execRules
		rules.Guard.GuardCheckpoints = cp
		ctx := dservice.WithContactAccess(
			dservice.WithWorkspaceDir(context.Background(), room),
			rules.ForRoom(room))
		for _, tool := range []string{"exec", "exec_session", "write_stdin"} {
			if !restrictedToolAllowed(ctx, testSchema(t, tool)) {
				t.Errorf("exec grant with %s refused %s", name, tool)
			}
		}
	}

	// Trusted without exec refuses all three even with every checkpoint on.
	plain := builtinRules(t, valueobject.ContactPolicyTrusted)
	plain.Guard.GuardCheckpoints = valueobject.AllGuardCheckpoints
	ctx := dservice.WithContactAccess(
		dservice.WithWorkspaceDir(context.Background(), room),
		plain.ForRoom(room))
	for _, tool := range []string{"exec", "exec_session", "write_stdin"} {
		if restrictedToolAllowed(ctx, testSchema(t, tool)) {
			t.Errorf("trusted without exec allowed %s", tool)
		}
	}
}

// A bound sandbox scope is the confined grant's way to exec: the scope
// confines the local runner, so exec passes the gate while exec_session
// and write_stdin — never sandboxed — stay refused. An explicit exec
// grant allows all three without a scope.
func TestRestrictedToolAllowedSandboxScope(t *testing.T) {
	dir := t.TempDir()
	ctx := dservice.WithContactAccess(
		dservice.WithWorkspaceDir(context.Background(), dir),
		contactRules(dir))
	sandboxed := dservice.WithSandbox(ctx, dservice.SandboxScope{ReadWrite: []string{dir}})

	if restrictedToolAllowed(ctx, testSchema(t, "exec")) {
		t.Fatal("exec without a sandbox scope must stay refused")
	}
	if !restrictedToolAllowed(sandboxed, testSchema(t, "exec")) {
		t.Fatal("exec under a bound sandbox scope must pass the gate")
	}
	for _, name := range []string{"exec_session", "write_stdin"} {
		if restrictedToolAllowed(sandboxed, testSchema(t, name)) {
			t.Errorf("%s must stay refused under a sandbox scope", name)
		}
	}

	// An explicit exec grant allows all three without any scope.
	execRules := builtinRules(t, valueobject.ContactPolicyTrusted)
	execRules.Tools = append(slices.Clone(execRules.Tools), valueobject.AccessExec)
	owner := dservice.WithContactAccess(
		dservice.WithWorkspaceDir(context.Background(), dir),
		execRules.ForRoom(dir))
	for _, name := range []string{"exec", "exec_session", "write_stdin"} {
		if !restrictedToolAllowed(owner, testSchema(t, name)) {
			t.Errorf("exec grant refused %s", name)
		}
	}
}

// A confined builder turn opens the skill tools for the builder marker
// alone; every other confined turn keeps them refused, and exec still
// needs its sandbox scope.
func TestRestrictedToolAllowedSkillBuilder(t *testing.T) {
	dir := t.TempDir()
	ctx := dservice.WithContactAccess(
		dservice.WithWorkspaceDir(context.Background(), dir),
		contactRules(dir))
	ctx = dservice.WithToolAllowlist(ctx, dservice.BuilderRoomTools)
	builder := dservice.WithSkillBuilder(ctx)
	sandboxed := dservice.WithSandbox(builder, dservice.SandboxScope{ReadWrite: []string{dir}})

	for _, name := range []string{"skills", "read_skill", "skill_validate", "skill_manage"} {
		if restrictedToolAllowed(ctx, testSchema(t, name)) {
			t.Errorf("%s must stay refused without the builder marker", name)
		}
		if !restrictedToolAllowed(builder, testSchema(t, name)) {
			t.Errorf("%s must pass under the builder marker", name)
		}
	}
	if restrictedToolAllowed(builder, testSchema(t, "exec")) {
		t.Error("exec must stay refused without a sandbox scope")
	}
	if !restrictedToolAllowed(sandboxed, testSchema(t, "exec")) {
		t.Error("exec must pass under the bound sandbox scope")
	}
}

// skill_nominate is allowlist-only: a turn with no bound allowlist —
// every ordinary room — refuses it, a review room's list admits it, and
// the builder's list does not.
func TestRestrictedToolAllowedSkillNominate(t *testing.T) {
	schema := testSchema(t, "skill_nominate")
	if restrictedToolAllowed(context.Background(), schema) {
		t.Fatal("skill_nominate must stay refused with no bound allowlist")
	}
	review := dservice.WithToolAllowlist(context.Background(), dservice.ReviewRoomTools)
	if !restrictedToolAllowed(review, schema) {
		t.Fatal("skill_nominate must pass inside the review allowlist")
	}
	builder := dservice.WithToolAllowlist(context.Background(), dservice.BuilderRoomTools)
	if restrictedToolAllowed(builder, schema) {
		t.Fatal("skill_nominate must stay refused inside the builder allowlist")
	}
}

// scriptedTurn asks for one named tool call on its first provider call
// and answers plainly on the second.
type scriptedTurn struct {
	calls int
	tool  string
}

func (s *scriptedTurn) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	if s.calls == 1 && s.tool != "" {
		m, err := entity.NewMessage(enum.RoleAssistant, "calling "+s.tool)
		if err != nil {
			return tr, err
		}
		call, err := entity.NewToolCall("call_1", s.tool, `{}`, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		if err := m.AddToolCall(call); err != nil {
			return tr, err
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
		tr.Message = &m
		return tr, nil
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// spyTool records whether the executor ran and answers with fixed text.
type spyTool struct {
	name string
	ran  *bool
}

func (t spyTool) Schema() valueobject.ToolSchema {
	s, err := valueobject.NewToolSchema(t.name, "", json.RawMessage(`{}`), true, enum.ToolPermissionAgent)
	if err != nil {
		panic(err)
	}
	return s
}

func (t spyTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	*t.ran = true
	return dservice.ToolResult{Text: "spy-ok"}, nil
}

// contactJobDeps wires a Send-runnable Deps plus a fake contact access and
// a room bound to dir, so a channel-carried send exercises the real
// authorize → quota → dispatch path.
func contactJobDeps(t *testing.T, svc dservice.TextModelService, contacts *fakeContactAccess, dir string) Deps {
	t.Helper()
	d := hydrationDeps(t, svc)
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.Tools = map[string]dservice.Tool{}
	bundle.DefaultRoot = dir
	d.Environments[enum.EnvironmentLocal] = bundle
	if contacts != nil {
		d.Contacts = contacts
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	conv.SetWorkspace(dir)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	return d
}

// A channel turn whose grant does not cover the room's runtime or
// project is refused before the durable input commits and before any
// provider call — and spends no quota.
func TestSendContactAccessDeniesBeforeDispatch(t *testing.T) {
	dir := t.TempDir()
	for name, rules := range map[string]valueobject.AccessRules{
		"runtime": contactRules(dir), // harness allowed; swap runtimes below
		"folder":  contactRules(t.TempDir()),
	} {
		svc := &scriptedTurn{}
		contacts := &fakeContactAccess{adm: admittedContact(rules)}
		if name == "runtime" {
			r := rules
			r.Runtimes = []enum.Runtime{enum.RuntimeAgent}
			contacts.adm = admittedContact(r)
		}
		d := contactJobDeps(t, svc, contacts, dir)
		err := send(t, d, nil, channelOpts())
		if err == nil || apperror.As(err).StatusCode() != 403 {
			t.Fatalf("%s: send = %v, want a 403 refusal", name, err)
		}
		if svc.calls != 0 {
			t.Fatalf("%s: provider called %d times on a refused turn", name, svc.calls)
		}
		if contacts.claims != 0 {
			t.Fatalf("%s: quota claimed %d times on a refused turn", name, contacts.claims)
		}
	}
}

// The admitted path authorizes once, claims quota once, and dispatches;
// a tool the grant allows reaches its executor while a denied name
// records the standard refusal — the filtered catalog never offers it.
func TestSendContactAccessDispatchAndToolGate(t *testing.T) {
	dir := t.TempDir()

	// Allowed: the turn runs, the spy executor fires, quota spent once.
	ran := false
	svc := &scriptedTurn{tool: "read_file"}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.Tools["read_file"] = spyTool{name: "read_file", ran: &ran}
	bundle.Tools["exec"] = spyTool{name: "exec", ran: &ran}
	d.Environments[enum.EnvironmentLocal] = bundle
	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if contacts.authorized != 1 || contacts.claims != 1 {
		t.Fatalf("authorized=%d claims=%d, want 1 each", contacts.authorized, contacts.claims)
	}
	if !ran {
		t.Fatal("the granted read_file never reached its executor")
	}

	// Denied: the model asks for exec — filtered out of the catalog —
	// and the recorded result is the standard not-permitted error.
	ran = false
	svc = &scriptedTurn{tool: "exec"}
	contacts = &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d = contactJobDeps(t, svc, contacts, dir)
	bundle = d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.Tools["exec"] = spyTool{name: "exec", ran: &ran}
	d.Environments[enum.EnvironmentLocal] = bundle
	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if ran {
		t.Fatal("a denied tool reached its executor")
	}
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "exec" && strings.Contains(tc.Output(), "tool not permitted") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("denied exec did not record 'error: tool not permitted'")
	}
}

// A quota refusal and an authorization failure both stop the turn before
// the provider runs; an unavailable contact service refuses the channel
// turn outright.
func TestSendContactAccessFailures(t *testing.T) {
	dir := t.TempDir()

	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{
		adm:      admittedContact(contactRules(dir)),
		claimErr: apperror.NewCoded(429, "contact_turn_quota", "daily limit", nil),
	}
	d := contactJobDeps(t, svc, contacts, dir)
	if err := send(t, d, nil, channelOpts()); err == nil {
		t.Fatal("quota refusal must fail the send")
	}
	if svc.calls != 0 {
		t.Fatalf("provider called %d times after quota refusal", svc.calls)
	}

	svc = &scriptedTurn{}
	contacts = &fakeContactAccess{err: apperror.NewCoded(403, "channel_access", "no longer admitted", nil)}
	d = contactJobDeps(t, svc, contacts, dir)
	if err := send(t, d, nil, channelOpts()); err == nil {
		t.Fatal("authorization failure must fail the send")
	}
	if contacts.claims != 0 {
		t.Fatal("quota claimed without an admission")
	}

	svc = &scriptedTurn{}
	d = contactJobDeps(t, svc, nil, dir)
	d.Contacts = nil
	if err := send(t, d, nil, channelOpts()); err == nil || !strings.Contains(err.Error(), "contact access is unavailable") {
		t.Fatalf("missing Contacts = %v, want unavailable refusal", err)
	}
}

// A confined contact turn renders exactly the sections its grant allows:
// the allowed record executes for the fresh prompt — the chapter-3 fix —
// while a tool the grant denies never runs and never reaches the prompt.
// The turn still commits, announces, and writes nothing.
func TestContactAccessDeniesHydration(t *testing.T) {
	dir := t.TempDir()
	deniedRan, allowedRan := false, false

	mkTool := func(name string, ran *bool) dservice.Tool {
		s, err := valueobject.NewToolSchema(name, "", json.RawMessage(`{}`), true, enum.ToolPermissionSystem)
		if err != nil {
			t.Fatal(err)
		}
		return &hydrationSpy{schema: s, ran: ran, text: name + " context"}
	}
	svc := &headRecordingSvc{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	// "project_context" is a classified read tool — allowed by
	// read_workspace. "mystery_probe" is unclassified — fails closed.
	bundle.Tools["project_context"] = mkTool("project_context", &allowedRan)
	bundle.Tools["mystery_probe"] = mkTool("mystery_probe", &deniedRan)
	d.Environments[enum.EnvironmentLocal] = bundle

	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if deniedRan {
		t.Fatal("a denied tool ran during hydration")
	}
	if !allowedRan {
		t.Fatal("the confined render skipped a record its grant allows")
	}
	if len(svc.calls) == 0 {
		t.Fatal("the confined turn never reached the provider")
	}
	prompt := svc.calls[len(svc.calls)-1].prompt
	if !strings.Contains(prompt, "# Context: project_context") || !strings.Contains(prompt, "project_context context") {
		t.Fatalf("confined prompt lacks the allowed section:\n%s", prompt)
	}
	if strings.Contains(prompt, "mystery_probe") {
		t.Fatalf("confined prompt leaked a denied record:\n%s", prompt)
	}
	if !strings.Contains(prompt, "# Context: origin") || !strings.Contains(prompt, "turn origin: chat channel telegram") {
		t.Fatalf("confined prompt lacks the origin section:\n%s", prompt)
	}
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if got := headReminders(conv); len(got) != 0 {
		t.Fatalf("confined turn wrote %d reminders: %v", len(got), got)
	}
}

// The other half of the gate: reminders unconfined turns already wrote —
// origin, both deferred inventories, a tool snapshot, completions, and
// head sections — are canonical room context a confined turn's replay
// must not read. The message filter drops every harness reminder line;
// the contact's own input still arrives.
func TestContactAccessHidesReminderReplay(t *testing.T) {
	dir := t.TempDir()
	svc := &headRecordingSvc{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)

	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	for _, inner := range []string{
		"Context record \"origin\":\n\nturn origin: the project board",
		"Context record \"mcp_inventory\":\n\n- browser_search",
		"Context record \"builtin_inventory\":\n\n- workspace",
		"Context record \"memory\":\n\nowner facts the grant hides",
		"Context record \"completions\":\n\nBackground completions the room has not read yet.",
		"Head section \"project\" changed:\n\nowner-only project text",
	} {
		reminder, err := entity.NewUserMessage(valueobject.UserInput{
			Text: entity.ReminderText(inner),
		})
		if err != nil {
			t.Fatal(err)
		}
		reminder.SetUserType(enum.LLMUserTypeHarness)
		conv.Append(reminder)
		if _, err := d.Convs.AppendMessage(t.Context(), "room", reminder); err != nil {
			t.Fatal(err)
		}
	}

	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if len(svc.calls) == 0 {
		t.Fatal("the confined turn never reached the provider")
	}
	for _, call := range svc.calls {
		for _, line := range call.msgs {
			if strings.Contains(line, "<system-reminder>") {
				t.Fatalf("confined replay carried a reminder: %s", line)
			}
		}
		joined := strings.Join(call.msgs, "\n")
		for _, marker := range []string{
			"the project board", "browser_search", "owner facts",
			"Background completions", "owner-only project text",
		} {
			if strings.Contains(joined, marker) {
				t.Fatalf("confined replay leaked %q: %s", marker, joined)
			}
		}
	}
	// Sanity: the filter hides reminders, not the conversation — the
	// room's user lines still replay.
	if !strings.Contains(strings.Join(svc.calls[0].msgs, "\n"), "user||hi") {
		t.Fatal("confined replay lost the room's user lines")
	}
}

// A retry re-runs the authority of the input that started the turn, not
// whatever user line is newest: a later owner steer must not launder a
// contact turn back into owner reach — even after compaction sealed the
// contact's line — and a workspace override is checked against the grant
// before quota is spent. A genuinely newer owner input still resumes
// unscoped.
func TestResumeUsesOriginalContactAuthority(t *testing.T) {
	dir := t.TempDir()

	setup := func(t *testing.T, contact, steer, owner, sealed, workspace bool) (Deps, *fakeContactAccess, *scriptedTurn) {
		t.Helper()
		svc := &scriptedTurn{}
		contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
		d := contactJobDeps(t, svc, contacts, dir)
		if workspace {
			bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
			bundle.WorkspaceStore = repoworkspace.NewLocal()
			d.Environments[enum.EnvironmentLocal] = bundle
		}
		appendLine := func(m entity.Message) entity.Message {
			t.Helper()
			if _, err := d.Convs.AppendMessage(t.Context(), "room", m); err != nil {
				t.Fatal(err)
			}
			return m
		}
		var steerMsg entity.Message
		if contact {
			c, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact asks", Chat: channelSource()})
			if err != nil {
				t.Fatal(err)
			}
			appendLine(c)
		}
		if steer {
			s, err := entity.NewMessage(enum.RoleUser, "owner steer")
			if err != nil {
				t.Fatal(err)
			}
			s.SetSteer(true)
			steerMsg = appendLine(s)
		}
		if owner {
			o, err := entity.NewUserMessage(valueobject.UserInput{Text: "owner follow-up"})
			if err != nil {
				t.Fatal(err)
			}
			appendLine(o)
		}
		if sealed {
			// room holds [seed owner, contact, steer]; sealing the first
			// two leaves only the checkpoint and the steer live.
			checkpoint, err := entity.NewMessage(enum.RoleUser, "sealed summary")
			if err != nil {
				t.Fatal(err)
			}
			checkpoint.SetUserType(enum.LLMUserTypeCompaction)
			if err := d.Convs.Compact(t.Context(), "room", checkpoint, 2, []entity.Message{steerMsg}); err != nil {
				t.Fatal(err)
			}
		}
		return d, contacts, svc
	}

	run := func(t *testing.T, d Deps, workspace string) error {
		t.Helper()
		j := &Resume{Deps: d, Ctx: t.Context(), ProviderID: "gw1", ModelID: "m1", Opts: SendOptions{Workspace: workspace}}
		j.Bind("room", nil)
		return j.Execute(t.Context())
	}

	t.Run("steer does not replace the contact", func(t *testing.T) {
		d, contacts, svc := setup(t, true, true, false, false, false)
		if err := run(t, d, ""); err != nil {
			t.Fatal(err)
		}
		if contacts.authorized != 1 || contacts.claims != 1 || svc.calls != 1 {
			t.Fatalf("authorized=%d claims=%d calls=%d, want 1 each", contacts.authorized, contacts.claims, svc.calls)
		}
	})

	t.Run("sealed contact still re-authorizes", func(t *testing.T) {
		d, contacts, svc := setup(t, true, true, false, true, false)
		live, err := d.Convs.Load(t.Context(), "room")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range live.Messages() {
			if m.Content() == "contact asks" {
				t.Fatal("sealed contact line still in the live tail")
			}
		}
		history, err := d.Convs.LoadAt(t.Context(), "room", 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		sealed := false
		for _, m := range history {
			if m.Content() == "contact asks" {
				sealed = true
			}
		}
		if !sealed {
			t.Fatal("LoadAt lost the sealed contact line")
		}
		if err := run(t, d, ""); err != nil {
			t.Fatal(err)
		}
		if contacts.authorized != 1 || contacts.claims != 1 || svc.calls != 1 {
			t.Fatalf("authorized=%d claims=%d calls=%d, want 1 each", contacts.authorized, contacts.claims, svc.calls)
		}
	})

	t.Run("newer owner input resumes unscoped", func(t *testing.T) {
		d, contacts, svc := setup(t, true, false, true, false, false)
		if err := run(t, d, ""); err != nil {
			t.Fatal(err)
		}
		if contacts.authorized != 0 || contacts.claims != 0 || svc.calls != 1 {
			t.Fatalf("authorized=%d claims=%d calls=%d, want 0,0,1", contacts.authorized, contacts.claims, svc.calls)
		}
	})

	t.Run("workspace override is checked before quota", func(t *testing.T) {
		d, contacts, svc := setup(t, true, false, false, false, true)
		err := run(t, d, t.TempDir())
		if err == nil || apperror.As(err).Code() != "channel_access" || apperror.As(err).StatusCode() != 403 {
			t.Fatalf("resume = %v, want a 403 channel_access refusal", err)
		}
		if contacts.authorized != 1 || contacts.claims != 0 || svc.calls != 0 {
			t.Fatalf("authorized=%d claims=%d calls=%d, want 1,0,0", contacts.authorized, contacts.claims, svc.calls)
		}
	})
}

// A channel turn whose source carries a verified chat binds that chat's
// browser profile to the turn; a source without one binds nothing, so a
// browser grant can never fall back to the owner's browser.
func TestBindContactAccessBindsChatBrowserProfile(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}

	source := channelSource()
	bound, _, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, *source, nil)
	if err != nil {
		t.Fatal(err)
	}
	profile, ok := dservice.BrowserChatFrom(bound)
	if want := source.BrowserProfile(); !ok || profile != want || want == "" {
		t.Fatalf("bound chat browser = %q, %v — want %q", profile, ok, want)
	}

	plain := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	bound, _, err = d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	if profile, ok := dservice.BrowserChatFrom(bound); ok {
		t.Fatalf("a source with no verified chat bound browser profile %q", profile)
	}
}

// hydrationSpy is a system tool whose Execute only records that it ran.
type hydrationSpy struct {
	schema valueobject.ToolSchema
	ran    *bool
	text   string
}

func (h *hydrationSpy) Schema() valueobject.ToolSchema { return h.schema }

func (h *hydrationSpy) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	*h.ran = true
	return dservice.ToolResult{Text: h.text}, nil
}
