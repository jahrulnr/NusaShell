package job

import (
	"context"
	"encoding/json"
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

// stubExtra is a ToolSource test double: a fixed set of deferred tools,
// like the owner's MCP registry snapshot.
type stubExtra struct {
	tools []dservice.Tool
}

func (e stubExtra) Tool(name string) (dservice.Tool, bool) {
	for _, t := range e.tools {
		if t.Schema().Name() == name {
			return t, true
		}
	}
	return nil, false
}

func (e stubExtra) Tools() []dservice.Tool { return e.tools }

// extTool is a deferred external-MCP tool double: it records the input
// the mcp_call proxy forwarded and answers with canned text.
type extTool struct {
	schema    valueobject.ToolSchema
	calls     int
	lastInput string
	text      string
}

func (t *extTool) Schema() valueobject.ToolSchema { return t.schema }

func (t *extTool) Execute(_ context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.calls++
	t.lastInput = call.Input()
	return dservice.ToolResult{Text: t.text}, nil
}

func extSchema(t *testing.T, server, name, params string, transport enum.MCPTransport) valueobject.ToolSchema {
	t.Helper()
	s, err := valueobject.NewToolSchema(name, "external "+name+" on "+server, json.RawMessage(params), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return s.WithExternalMCPServer(server, transport)
}

func extToolFor(t *testing.T, server, name, params, text string, transport enum.MCPTransport) *extTool {
	t.Helper()
	return &extTool{schema: extSchema(t, server, name, params, transport), text: text}
}

// wireJSON serializes a call surface the way the stability tests compare
// it: name, description, and parameters per declaration, in order.
func wireJSON(tools []valueobject.ToolSchema) string {
	parts := make([]string, 0, len(tools))
	for _, s := range tools {
		parts = append(parts, fmt.Sprintf("%s\x00%s\x00%s", s.Name(), s.Description(), s.Parameters()))
	}
	return strings.Join(parts, "\x01")
}

func deferredNames(schemas []valueobject.ToolSchema) []string {
	names := make([]string, 0, len(schemas))
	for _, s := range schemas {
		names = append(names, s.Name())
	}
	return names
}

// A provider room with no external MCP server still declares the native
// and built-in capability tools on the wire — the deferred pair joins
// them unconditionally, and nothing from Extra leaks into tools[].
func TestRoomToolSetKeepsCoreToolsWithoutExternalMCP(t *testing.T) {
	ctx := context.Background()
	conv := seedConv(t, "room")
	// board_list rides only a project room's wire; this room joins one so
	// the built-in sample stays on the surface under test. memory_recall
	// and browser_open are deferred-family members — the room activates
	// their families so they ride tools[] like any loaded tool.
	if err := conv.SetProject("p_1"); err != nil {
		t.Fatal(err)
	}
	conv.ActivateToolFamilies("browser", "memory")
	tool := func(name string) dservice.Tool {
		return fatTool{schema: allowlistSchema(t, name)}
	}
	driver := EnvironmentBundle{
		Tools: map[string]dservice.Tool{
			"conversation_list": tool("conversation_list"),
			"memory_recall":     tool("memory_recall"),
			"board_list":        tool("board_list"),
			"browser_open":      tool("browser_open"),
		},
	}
	set := roomToolSchemas(ctx, conv, driver, mustSummaryTool(t), false)
	names := map[string]bool{}
	for _, s := range set.wire {
		names[s.Name()] = true
	}
	for _, want := range []string{"conversation_list", "memory_recall", "board_list", "browser_open", dservice.ToolAskOwner, dservice.ToolMCPSearch, dservice.ToolMCPCall} {
		if !names[want] {
			t.Fatalf("wire missing %q: %v", want, deferredNames(set.wire))
		}
	}
	if len(set.deferred) != 0 {
		t.Fatalf("deferred = %v, want empty without Extra", deferredNames(set.deferred))
	}
	// The summary schema stays last, as the fold contract requires.
	if last := set.wire[len(set.wire)-1].Name(); last != mustSummaryTool(t).Schema().Name() {
		t.Fatalf("last wire tool = %q, want the summary schema", last)
	}
}

// tools[] must not move when the external MCP set changes: add, remove,
// disable (a reload with fewer tools), and a description-only refresh all
// serialize byte-identical. Only the deferred catalog and the inventory
// record may differ.
func TestRoomToolSetWireIsStableAcrossExtraChanges(t *testing.T) {
	ctx := context.Background()
	conv := seedConv(t, "room")
	base := EnvironmentBundle{Tools: map[string]dservice.Tool{"read_file": fatTool{schema: allowlistSchema(t, "read_file")}}}
	summary := mustSummaryTool(t)

	baseline := wireJSON(roomToolSchemas(ctx, conv, base, summary, false).wire)

	ping := extToolFor(t, "srv", "srv_ping", `{"type":"object","properties":{"host":{"type":"string"}},"required":["host"]}`, "pong", enum.MCPHTTP)
	withExtra := base
	withExtra.Extra = stubExtra{tools: []dservice.Tool{ping}}
	added := roomToolSchemas(ctx, conv, withExtra, summary, false)
	if got := wireJSON(added.wire); got != baseline {
		t.Fatal("tools[] changed after adding an external MCP server")
	}
	if names := deferredNames(added.deferred); len(names) != 1 || names[0] != "srv_ping" {
		t.Fatalf("deferred = %v, want [srv_ping]", names)
	}

	// Disable/remove: the registry reloads with the server gone.
	removed := base
	if got := wireJSON(roomToolSchemas(ctx, conv, removed, summary, false).wire); got != baseline {
		t.Fatal("tools[] changed after removing the external MCP server")
	}

	// Description-only change: same names, new text — wire still stable,
	// deferred still lists the ref.
	s2, err := valueobject.NewToolSchema("srv_ping", "external srv_ping on srv — reworded", json.RawMessage(`{"type":"object","properties":{"host":{"type":"string"}},"required":["host"]}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	ping2 := &extTool{schema: s2.WithExternalMCPServer("srv", enum.MCPHTTP), text: "pong2"}
	changed := base
	changed.Extra = stubExtra{tools: []dservice.Tool{ping2}}
	set := roomToolSchemas(ctx, conv, changed, summary, false)
	if got := wireJSON(set.wire); got != baseline {
		t.Fatal("tools[] changed after a description-only refresh")
	}
	if names := deferredNames(set.deferred); len(names) != 1 {
		t.Fatalf("deferred = %v, want the ref to survive a description change", names)
	}
}

// seedConv builds a bare room aggregate for catalog-level tests.
func seedConv(t *testing.T, id string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	return conv
}

// mcpSearch round trip: select: returns the full schemas of exactly the
// named refs; a keyword query returns the matching subset; max_results
// caps it. All against the turn's deferred catalog only.
func TestMCPDiscoverySearchAndSelect(t *testing.T) {
	ping := extToolFor(t, "srv", "srv_ping", `{"type":"object","properties":{"host":{"type":"string"}},"required":["host"]}`, "pong", enum.MCPHTTP)
	write := extToolFor(t, "srv", "srv_write", `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`, "ok", enum.MCPHTTP)
	other := extToolFor(t, "other", "other_fetch", `{"type":"object"}`, "ok", enum.MCPHTTP)
	ctx := withDeferredTools(context.Background(), deferredToolSchemas(context.Background(), EnvironmentBundle{
		Extra: stubExtra{tools: []dservice.Tool{ping, write, other}},
	}, nil))

	d := Deps{Credentials: testCredentials{}}
	call := func(input string) entity.ToolCall {
		tc, err := entity.NewToolCall("c1", dservice.ToolMCPSearch, input, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		return tc
	}

	// select: two refs → two full schemas, parameters included.
	out, failed, err := d.mcpSearch(ctx, call(`{"query":"select:srv_ping,srv_write"}`))
	if err != nil || failed {
		t.Fatalf("select failed: out=%q err=%v", out, err)
	}
	var selected []struct {
		Ref        string          `json:"ref"`
		Parameters json.RawMessage `json:"parameters"`
	}
	if err := json.Unmarshal([]byte(out), &selected); err != nil {
		t.Fatalf("select output not JSON: %q", out)
	}
	if len(selected) != 2 {
		t.Fatalf("select returned %d schemas, want 2: %s", len(selected), out)
	}
	if !strings.Contains(string(selected[0].Parameters), `"host"`) {
		t.Fatalf("select schema lost its parameters: %s", selected[0].Parameters)
	}

	// Keyword "ping" matches only srv_ping.
	out, failed, err = d.mcpSearch(ctx, call(`{"query":"ping"}`))
	if err != nil || failed {
		t.Fatalf("keyword failed: %v", err)
	}
	var hits []struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal([]byte(out), &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Ref != "srv_ping" {
		t.Fatalf("keyword hits = %v, want [srv_ping]", hits)
	}

	// max_results caps the keyword result.
	out, _, err = d.mcpSearch(ctx, call(`{"query":"srv","max_results":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out), &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("max_results=1 returned %d hits, want 1", len(hits))
	}

	// An unknown select ref is a clear error, not a silent skip.
	out, failed, err = d.mcpSearch(ctx, call(`{"query":"select:ghost_tool"}`))
	if err != nil || !failed || !strings.Contains(out, "ghost_tool") {
		t.Fatalf("unknown select ref: out=%q failed=%v err=%v", out, failed, err)
	}
}

// mcp_call is the only route to a deferred tool: it forwards the arguments
// object verbatim to the live executor, validates against the target
// schema, and refuses stale refs and malformed input with clear errors.
func TestRunTurnMCPCallRoutesThroughProxy(t *testing.T) {
	ping := extToolFor(t, "srv", "srv_ping", `{"type":"object","properties":{"host":{"type":"string"},"opts":{"type":"object","properties":{"timeout":{"type":"integer"}},"required":["timeout"]}},"required":["host","opts"]}`, "pong", enum.MCPHTTP)
	driver := EnvironmentBundle{
		Tools: map[string]dservice.Tool{"read_file": fatTool{schema: allowlistSchema(t, "read_file")}},
		Extra: stubExtra{tools: []dservice.Tool{ping}},
	}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "ping the host")

	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPCall, input: `{"ref":"srv_ping","arguments":{"host":"example.com","opts":{"timeout":30}}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"srv_ping","arguments":{"host":"example.com"}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"ghost_tool","arguments":{}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"srv_ping"}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"srv_ping","arguments":{"host":"h","opts":{"timeout":"NaN-ish"}}}`},
		{name: "srv_ping", input: `{"host":"direct"}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	if ping.calls != 1 {
		t.Fatalf("external tool executed %d times, want 1 — invalid/stale/direct calls must not reach it", ping.calls)
	}
	if ping.lastInput != `{"host":"example.com","opts":{"timeout":30}}` {
		t.Fatalf("forwarded arguments = %s, want the bare arguments object", ping.lastInput)
	}
	want := map[string]string{
		"call_0": "pong",
		"call_1": "error: invalid arguments for srv_ping",
		"call_2": `error: unknown MCP tool ref "ghost_tool"`,
		"call_3": "error: invalid mcp_call input",
		"call_4": "error: invalid arguments for srv_ping",
		"call_5": "error: tool not permitted",
	}
	for id, prefix := range want {
		out, failed := svc.result(id)
		if !strings.HasPrefix(out, prefix) {
			t.Fatalf("%s output = %q, want prefix %q", id, out, prefix)
		}
		if prefix == "pong" && failed {
			t.Fatalf("%s: successful call recorded failed", id)
		}
		if prefix != "pong" && !failed {
			t.Fatalf("%s: refused call must record failed", id)
		}
	}
}

// scriptedCall is one tool call a scripted service asks the model to make.
type scriptedCall struct {
	name  string
	input string
}

// mcpScriptedService emits every scripted call on the first Send, then on
// the second records each call's output and finishes.
type mcpScriptedService struct {
	t     *testing.T
	calls []scriptedCall
	seq   int
	outs  map[string]struct {
		text   string
		failed bool
	}
}

func (s *mcpScriptedService) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.seq++
	if s.seq == 1 {
		s.outs = map[string]struct {
			text   string
			failed bool
		}{}
		msg, _ := entity.NewMessage(enum.RoleAssistant, "")
		for i, sc := range s.calls {
			call, err := entity.NewToolCall(fmt.Sprintf("call_%d", i), sc.name, sc.input, enum.TooltypeOrigin)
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
			if call.Type() == enum.TooltypeOrigin {
				s.outs[call.ID()] = struct {
					text   string
					failed bool
				}{call.Output(), call.Failed()}
			}
		}
	}
	msg, _ := entity.NewMessage(enum.RoleAssistant, "done")
	msg.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &msg
	return tr, nil
}

func (s *mcpScriptedService) result(id string) (string, bool) {
	r, ok := s.outs[id]
	if !ok {
		s.t.Fatalf("no recorded result for %s", id)
	}
	return r.text, r.failed
}

// A contact-scoped room sees only the deferred refs its grant allows:
// discovery, the inventory record, and dispatch all agree, and replay
// hides the denied traces.
func TestRunTurnContactScopeFiltersDeferredMCP(t *testing.T) {
	dir := t.TempDir()
	allowed := extToolFor(t, "ext-http", "ext_http_ping", `{"type":"object"}`, "pong", enum.MCPHTTP)
	denied := extToolFor(t, "ext-stdio", "ext_stdio_run", `{"type":"object"}`, "ran", enum.MCPStdio)
	driver := EnvironmentBundle{
		DefaultRoot: dir,
		Tools:       map[string]dservice.Tool{"read_file": fatTool{schema: allowlistSchema(t, "read_file")}},
		Extra:       stubExtra{tools: []dservice.Tool{allowed, denied}},
	}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")

	rules := valueobject.AccessRules{
		Tools:      []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessNetwork},
		MCPServers: []string{"ext-http"},
		Folders:    []string{dir},
		Projects:   []string{"*"},
		Runtimes:   []enum.Runtime{enum.RuntimeHarness},
	}
	ctx := dservice.WithContactAccess(t.Context(), rules)

	// The deferred catalog itself is cut by the grant before the turn runs.
	set := roomToolSchemas(ctx, conv, driver, d.SummaryTool, false)
	if names := deferredNames(set.deferred); len(names) != 1 || names[0] != "ext_http_ping" {
		t.Fatalf("deferred under contact scope = %v, want only [ext_http_ping]", names)
	}

	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPSearch, input: `{"query":"ext"}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"ext_stdio_run","arguments":{}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"ext_http_ping","arguments":{}}`},
	}}
	if err := d.runTurn(ctx, conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	searchOut, _ := svc.result("call_0")
	if strings.Contains(searchOut, "ext_stdio_run") {
		t.Fatalf("mcp_search leaked a denied ref: %s", searchOut)
	}
	if !strings.Contains(searchOut, "ext_http_ping") {
		t.Fatalf("mcp_search missed the allowed ref: %s", searchOut)
	}
	deniedOut, _ := svc.result("call_1")
	if !strings.Contains(deniedOut, "unknown MCP tool ref") {
		t.Fatalf("denied ref call = %q, want the unknown-ref refusal", deniedOut)
	}
	if allowed.calls != 1 {
		t.Fatalf("allowed external tool executed %d times, want 1", allowed.calls)
	}
	if denied.calls != 0 {
		t.Fatalf("denied external tool executed %d times", denied.calls)
	}

	// A confined turn announces no inventory: reminders are canonical
	// room state its replay hides, so the snapshot never lands for it.
	if got := recordReminders(conv, mcpInventoryTool); len(got) != 0 {
		t.Fatalf("confined turn wrote inventory reminders: %v", got)
	}

	// Replay: a scoped turn's model view hides every trace of the denied
	// server — its own filtered records aside, nothing denied may show.
	// The filter reads the same deferred binding the turn carried.
	filter := contactReplayFilter(withDeferredTools(ctx, set.deferred), driver)
	if filter == nil {
		t.Fatal("scoped contact must get a replay filter")
	}
	mkCall := func(name, input, output string) entity.ToolCall {
		tc, err := entity.NewToolCall("x", name, input, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		if output != "" {
			tc.SetStoredOutput(output, "")
		}
		return tc
	}
	cases := []struct {
		tc   entity.ToolCall
		keep bool
	}{
		{mkCall(dservice.ToolMCPCall, `{"ref":"ext_http_ping","arguments":{}}`, "pong"), true},
		{mkCall(dservice.ToolMCPCall, `{"ref":"ext_stdio_run","arguments":{}}`, "ran"), false},
		{mkCall(dservice.ToolMCPSearch, `{"query":"ext"}`, `[{"ref":"ext_http_ping"}]`), true},
		{mkCall(dservice.ToolMCPSearch, `{"query":"ext"}`, `[{"ref":"ext_stdio_run"}]`), false},
		{mkCall(dservice.ToolMCPSearch, `{"query":"ext"}`, `not-json`), false},
		{mkCall("ext_stdio_run", `{"x":1}`, "ran"), false},   // legacy wire name, denied
		{mkCall("ext_http_ping", `{"x":1}`, "pong"), true},   // legacy wire name, allowed
		{mkCall("read_file", `{"path":"/x"}`, "data"), true}, // native tool, untouched
	}
	for i, c := range cases {
		if got := filter(c.tc); got != c.keep {
			t.Fatalf("replay case %d (%s): keep=%v, want %v", i, c.tc.Name(), got, c.keep)
		}
	}
}

// The inventory section lists the room's accessible refs once per
// name-set change: committed silently, a step-boundary block on
// add/remove, the empty-state line when the last ref disappears, and
// nothing for a room that never had external tools.
func TestMCPInventorySnapshots(t *testing.T) {
	convs := repoconversation.NewConversationRepository(t.TempDir())
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Convs: convs}
	conv := seedRoom(t, convs, "room", "hi")

	ping := extToolFor(t, "srv", "srv_ping", `{"type":"object"}`, "pong", enum.MCPHTTP)
	driver := EnvironmentBundle{Extra: stubExtra{tools: []dservice.Tool{ping}}}

	// No external tools: the section never renders, nothing announces.
	set := roomToolSchemas(t.Context(), conv, EnvironmentBundle{}, mustSummaryTool(t), false)
	ctx := withDeferredTools(t.Context(), set.deferred)
	if got := mcpInventoryText(ctx, conv); got != "" {
		t.Fatalf("empty room rendered inventory text %q", got)
	}
	if err := d.syncSystemHead(ctx, conv, driver, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if _, seen := conv.Announced()[mcpInventoryTool]; seen {
		t.Fatal("empty room announced an inventory baseline")
	}

	// First ref appears → one section-change block naming it.
	set = roomToolSchemas(t.Context(), conv, driver, mustSummaryTool(t), false)
	ctx = withDeferredTools(t.Context(), set.deferred)
	if err := d.syncContext(ctx, conv.ID(), conv, driver, valueobject.TurnOrigin{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.syncContext(ctx, conv.ID(), conv, driver, valueobject.TurnOrigin{}, nil); err != nil {
		t.Fatal(err)
	}
	got := sectionReminders(conv, mcpInventoryTool)
	if len(got) != 1 || !strings.Contains(got[0], "srv_ping") {
		t.Fatalf("inventory sections = %v, want one naming srv_ping", got)
	}
	if baseline := conv.Announced()[mcpInventoryTool]; !strings.Contains(baseline, "srv_ping") {
		t.Fatalf("announced baseline = %q, want the refs line", baseline)
	}

	// Same set again → deduped, still one.
	if err := d.syncContext(ctx, conv.ID(), conv, driver, valueobject.TurnOrigin{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := sectionReminders(conv, mcpInventoryTool); len(got) != 1 {
		t.Fatalf("inventory = %v, want dedup to one", got)
	}

	// Last ref removed → the empty-state line records the change.
	set = roomToolSchemas(t.Context(), conv, EnvironmentBundle{}, mustSummaryTool(t), false)
	ctx = withDeferredTools(t.Context(), set.deferred)
	if err := d.syncContext(ctx, conv.ID(), conv, driver, valueobject.TurnOrigin{}, nil); err != nil {
		t.Fatal(err)
	}
	got = sectionReminders(conv, mcpInventoryTool)
	if len(got) != 2 || !strings.Contains(got[1], "no external MCP tools") {
		t.Fatalf("inventory sections = %v, want a closing empty state", got)
	}
	if baseline := conv.Announced()[mcpInventoryTool]; baseline != "no external MCP tools are available to this room" {
		t.Fatalf("closing baseline = %q, want the empty-state line", baseline)
	}
}

// The fold builds its scratch request from the same roomToolSchemas
// output the turn sends, so the provider sees a byte-identical tools[]
// on both paths — the deferred pair included, summary last.
func TestRoomToolSetTurnFoldParity(t *testing.T) {
	ctx := context.Background()
	conv := seedConv(t, "room")
	driver := EnvironmentBundle{
		Tools: map[string]dservice.Tool{"read_file": fatTool{schema: allowlistSchema(t, "read_file")}},
		Extra: stubExtra{tools: []dservice.Tool{extToolFor(t, "srv", "srv_ping", `{"type":"object"}`, "pong", enum.MCPHTTP)}},
	}
	summary := mustSummaryTool(t)
	set := roomToolSchemas(ctx, conv, driver, summary, false)

	var names []string
	for _, s := range set.wire {
		names = append(names, s.Name())
	}
	wantTail := []string{dservice.ToolAskOwner, dservice.ToolMCPSearch, dservice.ToolMCPCall, toolLoadTool, summary.Schema().Name()}
	if len(names) < len(wantTail) {
		t.Fatalf("wire = %v", names)
	}
	for i, want := range wantTail {
		if names[len(names)-len(wantTail)+i] != want {
			t.Fatalf("wire tail = %v, want ...%v", names, wantTail)
		}
	}
	// Deferred tools never appear on the wire — not even their names.
	for _, s := range set.wire {
		if s.Name() == "srv_ping" {
			t.Fatal("deferred tool leaked into tools[]")
		}
	}
	if names := deferredNames(set.deferred); len(names) != 1 || names[0] != "srv_ping" {
		t.Fatalf("deferred = %v, want [srv_ping]", names)
	}
	// A second call — the fold's — is byte-identical.
	again := roomToolSchemas(ctx, conv, driver, summary, false)
	if wireJSON(again.wire) != wireJSON(set.wire) {
		t.Fatal("turn and fold tool surfaces diverged")
	}
}
