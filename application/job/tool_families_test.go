package job

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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
)

// familyDriver is a catalog carrying one or two members of every deferred
// family plus core tools — enough to prove membership, order, and the
// resident exemption without the production catalog's full weight.
func familyDriver(t *testing.T) EnvironmentBundle {
	t.Helper()
	tools := map[string]dservice.Tool{}
	for _, name := range []string{
		"read_file", "exec",
		"browser_navigate", "browser_click", "browser_snapshot",
		"generate_image", "generate_video", "speak", "transcribe", "media_models",
		"chat_list", "chat_notify_owner", "chat_search",
		"board_get", "board_list", "board_create", "board_watch", "board_unwatch",
		"board_archive", "board_restore", "board_delete",
		"conversation_list", "conversation_send", "conversation_stop", "conversation_create_project",
		"memory_save", "memory_recall", "memory_mark", "memory_forget",
	} {
		tools[name] = fatTool{schema: allowlistSchema(t, name)}
	}
	return EnvironmentBundle{Tools: tools, DefaultRoot: "/workspace"}
}

func wireNames(tools []valueobject.ToolSchema) []string {
	names := make([]string, 0, len(tools))
	for _, s := range tools {
		names = append(names, s.Name())
	}
	return names
}

func projectConv(t *testing.T, id string) *aggregate.Conversation {
	t.Helper()
	conv := seedConv(t, id)
	if err := conv.SetProject("p_1"); err != nil {
		t.Fatal(err)
	}
	return conv
}

// tools[] is a pure function of (room policy, active set): two turns over
// an unchanged set serialize byte-identical, and the fold — which rebuilds
// the same list through the same roomToolSchemas and never touches the
// set — cannot move it either.
func TestRoomToolSetWireStableAcrossTurnsAndFold(t *testing.T) {
	ctx := context.Background()
	summary := mustSummaryTool(t)
	driver := familyDriver(t)
	conv := projectConv(t, "room")
	conv.ActivateToolFamilies("browser", "memory")

	baseline := wireJSON(roomToolSchemas(ctx, conv, driver, summary).wire)
	if again := wireJSON(roomToolSchemas(ctx, conv, driver, summary).wire); again != baseline {
		t.Fatal("a second turn moved tools[] with an unchanged active set")
	}

	// The fold's aggregate transition: Compact rewrites history only —
	// the active set survives, so the surface the fold sends is the one
	// the turn sent.
	for _, text := range []string{"one", "two", "three"} {
		m, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(m)
	}
	next, err := entity.NewMessage(enum.RoleUser, "[CONTEXT THRESHOLD REACHED] fold")
	if err != nil {
		t.Fatal(err)
	}
	conv.Compact(next, 1, nil)
	if got := conv.ToolFamilies(); !slices.Equal(got, []string{"browser", "memory"}) {
		t.Fatalf("fold changed the active set: %v", got)
	}
	if after := wireJSON(roomToolSchemas(ctx, conv, driver, summary).wire); after != baseline {
		t.Fatal("the fold moved tools[] with an unchanged active set")
	}
}

// Activation changes tools[] exactly once: the deferred members join
// after the harness schemas in table order — never activation order —
// and asking again changes nothing.
func TestToolFamiliesActivationChangesWireExactlyOnce(t *testing.T) {
	ctx := context.Background()
	summary := mustSummaryTool(t)
	driver := familyDriver(t)
	conv := projectConv(t, "room")

	before := wireJSON(roomToolSchemas(ctx, conv, driver, summary).wire)
	names := wireNames(roomToolSchemas(ctx, conv, driver, summary).wire)
	for _, deferred := range []string{"browser_navigate", "memory_recall", "board_create", "chat_list", "conversation_stop", "generate_image"} {
		if slices.Contains(names, deferred) {
			t.Fatalf("inactive family member %q rode tools[]: %v", deferred, names)
		}
	}
	for _, kept := range []string{"board_get", "board_list", "conversation_list", "conversation_send", "memory_save", toolLoadTool} {
		if !slices.Contains(names, kept) {
			t.Fatalf("always-loaded tool %q missing from tools[]: %v", kept, names)
		}
	}

	// Activate memory first, then browser: the wire must still order the
	// families by the table (browser before memory), not by call order.
	if added := conv.ActivateToolFamilies("memory"); !slices.Equal(added, []string{"memory"}) {
		t.Fatalf("ActivateToolFamilies(memory) added %v", added)
	}
	if added := conv.ActivateToolFamilies("browser"); !slices.Equal(added, []string{"browser"}) {
		t.Fatalf("ActivateToolFamilies(browser) added %v", added)
	}
	after := wireJSON(roomToolSchemas(ctx, conv, driver, summary).wire)
	if after == before {
		t.Fatal("activation did not change tools[]")
	}
	names = wireNames(roomToolSchemas(ctx, conv, driver, summary).wire)
	// The whole surface, in order: core tools sorted, the harness
	// schemas, then active families in table order — browser before
	// memory though memory activated first — members in driver order,
	// summary last.
	want := []string{
		"board_get", "board_list", "conversation_list", "conversation_send",
		"exec", "memory_save", "read_file",
		dservice.ToolAskOwner, dservice.ToolMCPSearch, dservice.ToolMCPCall, toolLoadTool,
		"browser_click", "browser_navigate", "browser_snapshot",
		"memory_forget", "memory_mark", "memory_recall",
		summary.Schema().Name(),
	}
	if !slices.Equal(names, want) {
		t.Fatalf("tools[] order = %v, want %v", names, want)
	}

	// Asking again adds nothing and moves nothing.
	if added := conv.ActivateToolFamilies("browser", "memory"); len(added) != 0 {
		t.Fatalf("re-activation added %v", added)
	}
	if again := wireJSON(roomToolSchemas(ctx, conv, driver, summary).wire); again != after {
		t.Fatal("re-activation moved tools[]")
	}
}

// The resident room never defers chat_*: its owner-notification path
// keeps the family loaded with no activation, while every other room
// waits for tool_load.
func TestRoomToolsResidentKeepsChatFamily(t *testing.T) {
	driver := familyDriver(t)
	names := func(conv *aggregate.Conversation) []string { return wireNames(RoomTools(conv, driver)) }

	resident := seedConv(t, "resident")
	resident.SetResident(true)
	got := names(resident)
	for _, want := range []string{"chat_list", "chat_notify_owner", "chat_search"} {
		if !slices.Contains(got, want) {
			t.Fatalf("resident room lost %s with no activation: %v", want, got)
		}
	}
	if slices.Contains(got, "browser_navigate") {
		t.Fatalf("resident room kept a deferred browser member: %v", got)
	}

	plain := seedConv(t, "plain")
	got = names(plain)
	for _, deferred := range []string{"chat_list", "chat_notify_owner", "chat_search"} {
		if slices.Contains(got, deferred) {
			t.Fatalf("non-resident room offered %s before activation: %v", deferred, got)
		}
	}
	plain.ActivateToolFamilies("chat")
	got = names(plain)
	for _, want := range []string{"chat_list", "chat_notify_owner", "chat_search"} {
		if !slices.Contains(got, want) {
			t.Fatalf("activated room lost %s: %v", want, got)
		}
	}
}

// The active set is room state: a fork inherits it, /clear drops it, and
// a fold keeps it — the three transitions the ticket pins down.
func TestToolFamiliesTransitions(t *testing.T) {
	conv := projectConv(t, "room")
	conv.ActivateToolFamilies("browser", "memory")

	fork, err := conv.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if got := fork.ToolFamilies(); !slices.Equal(got, []string{"browser", "memory"}) {
		t.Fatalf("fork families = %v, want [browser memory]", got)
	}

	// A fold keeps the set.
	m, err := entity.NewMessage(enum.RoleUser, "x")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(m)
	next, err := entity.NewMessage(enum.RoleUser, "fold")
	if err != nil {
		t.Fatal(err)
	}
	conv.Compact(next, 0, nil)
	if got := conv.ToolFamilies(); !slices.Equal(got, []string{"browser", "memory"}) {
		t.Fatalf("fold dropped families: %v", got)
	}

	// /clear resets it — on the aggregate the repository's Clear persists.
	conv.ClearHistory()
	if got := conv.ToolFamilies(); len(got) != 0 {
		t.Fatalf("clear kept families: %v", got)
	}
}

// toolLoadOutput is the call's JSON result shape.
type toolLoadOutput struct {
	Activated []string `json:"activated"`
	Tools     []string `json:"tools"`
}

func decodeToolLoad(t *testing.T, out string) toolLoadOutput {
	t.Helper()
	var got toolLoadOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("tool_load output is not JSON: %q", out)
	}
	return got
}

func toolLoadCall(t *testing.T, input string) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall("call_load", toolLoadTool, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return call
}

// The loader validates against the table before touching state: an
// unknown family — alone or mixed with valid ones — is refused through
// the invalid-input path and activates nothing.
func TestToolLoadRefusesUnknownAndEmpty(t *testing.T) {
	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	driver := familyDriver(t)
	ctx := t.Context()

	for _, input := range []string{
		`{"families":["bogus"]}`,
		`{"families":["browser","bogus"]}`,
		`{"families":[]}`,
		`{"families":["browser"],"extra":1}`,
		`not json`,
	} {
		out, failed, err := d.toolLoad(ctx, conv.ID(), conv, driver, toolLoadCall(t, input))
		if err != nil {
			t.Fatalf("%s: err = %v", input, err)
		}
		if !failed || !strings.HasPrefix(out, "error: invalid tool_load input") {
			t.Fatalf("%s: out=%q failed=%v, want an invalid-input refusal", input, out, failed)
		}
		if got := conv.ToolFamilies(); len(got) != 0 {
			t.Fatalf("%s: refused call changed the active set: %v", input, got)
		}
	}
}

// A valid call activates the family, persists it, and reports the members
// now riding tools[]; a repeat reports activated=[] with tools filled.
func TestToolLoadActivatesAndPersists(t *testing.T) {
	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	// board_* rides only a project room — the loader's tools[] answer
	// must reflect the same gate the wire does.
	if err := conv.SetProject("p_1"); err != nil {
		t.Fatal(err)
	}
	driver := familyDriver(t)
	ctx := t.Context()

	out, failed, err := d.toolLoad(ctx, conv.ID(), conv, driver, toolLoadCall(t, `{"families":["browser"]}`))
	if err != nil || failed {
		t.Fatalf("tool_load failed: out=%q err=%v", out, err)
	}
	got := decodeToolLoad(t, out)
	if !slices.Equal(got.Activated, []string{"browser"}) {
		t.Fatalf("activated = %v, want [browser]", got.Activated)
	}
	wantTools := []string{"browser_click", "browser_navigate", "browser_snapshot"}
	if !slices.Equal(got.Tools, wantTools) {
		t.Fatalf("tools = %v, want %v", got.Tools, wantTools)
	}
	if fams := conv.ToolFamilies(); !slices.Equal(fams, []string{"browser"}) {
		t.Fatalf("aggregate families = %v", fams)
	}

	// Persisted through the conversation save path: a fresh Load sees it.
	loaded, err := d.Convs.Load(ctx, conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if fams := loaded.ToolFamilies(); !slices.Equal(fams, []string{"browser"}) {
		t.Fatalf("loaded families = %v, want [browser]", fams)
	}

	// A second call for the same family: nothing new, tools still listed.
	out, failed, err = d.toolLoad(ctx, conv.ID(), conv, driver, toolLoadCall(t, `{"families":["browser"]}`))
	if err != nil || failed {
		t.Fatalf("second tool_load failed: %q %v", out, err)
	}
	got = decodeToolLoad(t, out)
	if len(got.Activated) != 0 {
		t.Fatalf("second call activated = %v, want []", got.Activated)
	}
	if !slices.Equal(got.Tools, wantTools) {
		t.Fatalf("second call tools = %v, want %v", got.Tools, wantTools)
	}

	// A partial family reports only its deferred members.
	out, _, err = d.toolLoad(ctx, conv.ID(), conv, driver, toolLoadCall(t, `{"families":["memory","board"]}`))
	if err != nil {
		t.Fatal(err)
	}
	got = decodeToolLoad(t, out)
	if !slices.Equal(got.Activated, []string{"board", "memory"}) {
		t.Fatalf("activated = %v, want [board memory] sorted", got.Activated)
	}
	want := []string{"board_archive", "board_create", "board_delete", "board_restore", "board_unwatch", "board_watch",
		"memory_forget", "memory_mark", "memory_recall"}
	if !slices.Equal(got.Tools, want) {
		t.Fatalf("tools = %v, want %v", got.Tools, want)
	}
}

// The resident room's chat family is never deferred: asking for it
// activates nothing and reports no members — chat_* was always loaded.
func TestToolLoadResidentChatIsAlreadyLoaded(t *testing.T) {
	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "resident", "hi")
	conv.SetResident(true)
	out, failed, err := d.toolLoad(t.Context(), conv.ID(), conv, familyDriver(t), toolLoadCall(t, `{"families":["chat"]}`))
	if err != nil || failed {
		t.Fatalf("tool_load failed: %q %v", out, err)
	}
	got := decodeToolLoad(t, out)
	if len(got.Activated) != 0 || len(got.Tools) != 0 {
		t.Fatalf("resident chat load = %+v, want empty activated and tools", got)
	}
	if fams := conv.ToolFamilies(); len(fams) != 0 {
		t.Fatalf("resident chat recorded families: %v", fams)
	}
}

// turnWireProbe records the offered tools[] names on every Send and
// plays its scripted calls on the first — the request-level evidence a
// same-turn activation test needs: which declarations each provider
// request of the turn actually carried.
type turnWireProbe struct {
	t     *testing.T
	calls []scriptedCall
	seq   int
	wires [][]string
}

func (p *turnWireProbe) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	p.seq++
	p.wires = append(p.wires, wireNames(conv.Tools()))
	if p.seq > 1 {
		msg, _ := entity.NewMessage(enum.RoleAssistant, "done")
		msg.SetFinishReason(enum.FinishReasonStop)
		conv.Append(msg)
		return nil
	}
	msg, _ := entity.NewMessage(enum.RoleAssistant, "")
	for i, sc := range p.calls {
		call, err := entity.NewToolCall(fmt.Sprintf("call_%d", i), sc.name, sc.input, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		msg.AddToolCall(call)
	}
	msg.SetFinishReason(enum.FinishReasonToolCalls)
	conv.Append(msg)
	return nil
}

// End to end through dispatch in ONE turn: the model calls tool_load for
// browser and a native browser call in the same batch; the loader's
// rebuild lands before the next provider request, so that request's
// tools[] carries the browser members and the browser call — dispatched
// after the loader in the same pending batch — is permitted and runs.
// This is requirement 2's "next request", not the next turn's.
func TestRunTurnToolLoadDispatch(t *testing.T) {
	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 6},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	driver := familyDriver(t)

	probe := &turnWireProbe{t: t, calls: []scriptedCall{
		{name: toolLoadTool, input: `{"families":["browser"]}`},
		{name: "browser_navigate", input: `{"url":"https://example.com"}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, probe, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	// Two provider requests: the first offered no browser member, the
	// second — built after tool_load refreshed the room's tool set —
	// carries the whole family natively.
	if len(probe.wires) != 2 {
		t.Fatalf("turn made %d provider requests, want 2", len(probe.wires))
	}
	for _, n := range []string{"browser_navigate", "browser_click", "browser_snapshot"} {
		if slices.Contains(probe.wires[0], n) {
			t.Fatalf("first request offered %s before activation", n)
		}
		if !slices.Contains(probe.wires[1], n) {
			t.Fatalf("request after tool_load missing %s: %v", n, probe.wires[1])
		}
	}
	if !slices.Contains(probe.wires[1], toolLoadTool) {
		t.Fatalf("request after tool_load lost the loader itself: %v", probe.wires[1])
	}

	// The loader reported the activation, and the same-turn browser call
	// was admitted against the rebuilt set: its recorded result is the
	// executor's, never the "tool not permitted" refusal.
	var loadOut, navOut string
	var navFailed bool
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			switch tc.Name() {
			case toolLoadTool:
				loadOut = tc.Output()
			case "browser_navigate":
				navOut, navFailed = tc.Output(), tc.Failed()
			}
		}
	}
	got := decodeToolLoad(t, loadOut)
	if !slices.Equal(got.Activated, []string{"browser"}) {
		t.Fatalf("tool_load output = %s, want activated [browser]", loadOut)
	}
	if navFailed || navOut == "" || navOut == "error: tool not permitted" {
		t.Fatalf("same-turn browser_navigate = %q failed=%v, want the executor's result", navOut, navFailed)
	}
	if fams := conv.ToolFamilies(); !slices.Equal(fams, []string{"browser"}) {
		t.Fatalf("turn left families = %v", fams)
	}
}

// inventoryBaseline is the announced snapshot the builtin_inventory
// reminders carry — the inactive-family set as JSON.
func inventoryBaseline(conv *aggregate.Conversation) (string, bool) {
	baseline, seen := conv.Announced()[builtinInventoryTool]
	return baseline, seen
}

type inventoryInput struct {
	Families []struct {
		Name  string   `json:"name"`
		Tools []string `json:"tools"`
	} `json:"families"`
}

func decodeInventory(t *testing.T, raw string) inventoryInput {
	t.Helper()
	var in inventoryInput
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatalf("inventory baseline is not JSON: %q", raw)
	}
	return in
}

func inventoryNames(in inventoryInput) []string {
	names := make([]string, 0, len(in.Families))
	for _, f := range in.Families {
		names = append(names, f.Name)
	}
	return names
}

// The inventory announcement lists every not-yet-active family in table
// order with its policy-admitted member names, lands once per
// activation change, and closes with the empty snapshot when the last
// family activates — the same write rules mcp_inventory follows.
func TestBuiltinInventoryRecordLifecycle(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetProject("p_1"); err != nil {
		t.Fatal(err)
	}
	driver := familyDriver(t)
	ctx := t.Context()

	if err := d.appendBuiltinInventoryContext(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	baseline, seen := inventoryBaseline(conv)
	if !seen {
		t.Fatal("no builtin_inventory baseline announced")
	}
	in := decodeInventory(t, baseline)
	wantFamilies := []string{"browser", "media", "chat", "board", "conversation", "memory"}
	if got := inventoryNames(in); !slices.Equal(got, wantFamilies) {
		t.Fatalf("inactive families = %v, want %v", got, wantFamilies)
	}
	browser := in.Families[0]
	if !slices.Equal(browser.Tools, []string{"browser_click", "browser_navigate", "browser_snapshot"}) {
		t.Fatalf("browser members = %v", browser.Tools)
	}
	reminders := recordReminders(conv, builtinInventoryTool)
	if len(reminders) != 1 || !strings.Contains(reminders[0], "browser_navigate") || !strings.Contains(reminders[0], "tool_load") {
		t.Fatalf("inventory reminders = %v, want member names and the loader hint", reminders)
	}

	// Same state again — the announced baseline already cites it.
	if err := d.appendBuiltinInventoryContext(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	if got := recordReminders(conv, builtinInventoryTool); len(got) != 1 {
		t.Fatalf("unchanged set wrote %d reminders, want 1", len(got))
	}

	// Activation rewrites once: browser leaves the inactive list.
	conv.ActivateToolFamilies("browser")
	if err := d.appendBuiltinInventoryContext(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	baseline, _ = inventoryBaseline(conv)
	in = decodeInventory(t, baseline)
	if got := inventoryNames(in); slices.Contains(got, "browser") || len(got) != 5 {
		t.Fatalf("post-activation families = %v, want the five others", got)
	}
	if got := recordReminders(conv, builtinInventoryTool); len(got) != 2 {
		t.Fatalf("activation wrote %d reminders total, want 2", len(got))
	}

	// The last activation closes the set with the empty snapshot.
	conv.ActivateToolFamilies("media", "chat", "board", "conversation", "memory")
	if err := d.appendBuiltinInventoryContext(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	baseline, _ = inventoryBaseline(conv)
	in = decodeInventory(t, baseline)
	if len(in.Families) != 0 {
		t.Fatalf("closing snapshot families = %v, want empty", inventoryNames(in))
	}
	reminders = recordReminders(conv, builtinInventoryTool)
	if len(reminders) != 3 || !strings.Contains(reminders[2], "no deferred built-in tool families remain") {
		t.Fatalf("closing reminder = %v", reminders)
	}
}

// A scoped contact's inventory lists only the families whose members its
// grant admits — here owner memory alone, so memory is the only family
// and only its deferred members appear.
func TestBuiltinInventoryPolicyFilter(t *testing.T) {
	tools := map[string]dservice.Tool{}
	for _, name := range []string{
		"browser_navigate", "generate_image", "speak",
		"chat_list", "board_create", "conversation_stop",
		"memory_save", "memory_recall", "memory_mark", "memory_forget",
	} {
		schema := allowlistSchema(t, name)
		if strings.HasPrefix(name, "memory_") {
			schema = schema.WithMCPServer("memory")
		}
		tools[name] = fatTool{schema: schema}
	}
	driver := EnvironmentBundle{Tools: tools, DefaultRoot: "/workspace"}
	rules := valueobject.AccessRules{
		Tools:       []valueobject.AccessCategory{valueobject.AccessMemory},
		MCPServers:  []string{"memory"},
		MemoryScope: valueobject.MemoryScopeOwner,
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
	}
	ctx := dservice.WithContactAccess(t.Context(), rules)
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "room", "hi")

	if err := d.appendBuiltinInventoryContext(ctx, conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	baseline, seen := inventoryBaseline(conv)
	if !seen {
		t.Fatal("no builtin_inventory baseline announced")
	}
	in := decodeInventory(t, baseline)
	if got := inventoryNames(in); !slices.Equal(got, []string{"memory"}) {
		t.Fatalf("scoped families = %v, want [memory] only", got)
	}
	want := []string{"memory_forget", "memory_mark", "memory_recall"}
	if !slices.Equal(in.Families[0].Tools, want) {
		t.Fatalf("memory members = %v, want %v", in.Families[0].Tools, want)
	}
}

// The resident room's exempt chat family is never deferred, so the
// inventory never lists it.
func TestBuiltinInventoryResidentHasNoChat(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	conv := seedRoom(t, d.Convs, "resident", "hi")
	conv.SetResident(true)
	driver := familyDriver(t)

	if err := d.appendBuiltinInventoryContext(t.Context(), conv.ID(), conv, driver); err != nil {
		t.Fatal(err)
	}
	baseline, seen := inventoryBaseline(conv)
	if !seen {
		t.Fatal("no builtin_inventory baseline announced")
	}
	in := decodeInventory(t, baseline)
	if slices.Contains(inventoryNames(in), "chat") {
		t.Fatalf("resident inventory listed the exempt chat family: %v", inventoryNames(in))
	}
}

// countingTool counts its executions — the evidence a refused call never ran.
type countingTool struct {
	schema valueobject.ToolSchema
	calls  *int
	text   string
}

func (t countingTool) Schema() valueobject.ToolSchema { return t.schema }
func (t countingTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	*t.calls++
	return dservice.ToolResult{Text: t.text}, nil
}

// countingConvs wraps the conversation port to count Save calls — the
// activation write is the only Save the direct-call branch adds.
type countingConvs struct {
	drepo.Conversation
	saves *int
}

func (c countingConvs) Save(ctx context.Context, conv *aggregate.Conversation) error {
	*c.saves++
	return c.Conversation.Save(ctx, conv)
}

// A direct call to an inactive deferred member IS the activation: the
// family joins the room's set, persists, the arguments validate, the
// tool set rebuilds, and the executor runs — all inside one turn, so
// the next provider request already carries the family's declarations.
func TestDirectCallActivatesInactiveFamily(t *testing.T) {
	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 6},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	driver := familyDriver(t)

	probe := &turnWireProbe{t: t, calls: []scriptedCall{
		{name: "browser_navigate", input: `{"url":"https://example.com"}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, probe, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	if len(probe.wires) != 2 {
		t.Fatalf("turn made %d provider requests, want 2", len(probe.wires))
	}
	for _, n := range []string{"browser_navigate", "browser_click", "browser_snapshot"} {
		if slices.Contains(probe.wires[0], n) {
			t.Fatalf("first request offered %s before activation", n)
		}
		if !slices.Contains(probe.wires[1], n) {
			t.Fatalf("request after the direct call missing %s: %v", n, probe.wires[1])
		}
	}
	if fams := conv.ToolFamilies(); !slices.Equal(fams, []string{"browser"}) {
		t.Fatalf("families = %v, want [browser]", fams)
	}

	// The executor ran and its result is the call's output — and the
	// activation persisted through the conversation save path.
	var navOut string
	var navFailed bool
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "browser_navigate" {
				navOut, navFailed = tc.Output(), tc.Failed()
			}
		}
	}
	if navFailed || navOut == "" || strings.HasPrefix(navOut, "error:") {
		t.Fatalf("direct browser_navigate = %q failed=%v, want the executor's result", navOut, navFailed)
	}
	loaded, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if fams := loaded.ToolFamilies(); !slices.Equal(fams, []string{"browser"}) {
		t.Fatalf("loaded families = %v, want [browser]", fams)
	}
}

// Schema-invalid arguments refuse the call after the family already
// activated — activation precedes validation by design — and nothing
// executes. The tool set is not rebuilt this turn, so the member joins
// the wire on the next activation-aware build.
func TestDirectCallInvalidArgs(t *testing.T) {
	navCalls := 0
	navSchema, err := valueobject.NewToolSchema("browser_navigate", "nav",
		json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"]}`),
		true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	driver := familyDriver(t)
	driver.Tools["browser_navigate"] = countingTool{schema: navSchema, calls: &navCalls, text: "ran"}

	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 6},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	probe := &turnWireProbe{t: t, calls: []scriptedCall{
		{name: "browser_navigate", input: `{"url":123}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, probe, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	if navCalls != 0 {
		t.Fatalf("invalid call executed %d times, want 0", navCalls)
	}
	if fams := conv.ToolFamilies(); !slices.Equal(fams, []string{"browser"}) {
		t.Fatalf("families = %v, want [browser] — activation precedes validation", fams)
	}
	var navOut string
	var navFailed bool
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "browser_navigate" {
				navOut, navFailed = tc.Output(), tc.Failed()
			}
		}
	}
	if !navFailed || !strings.HasPrefix(navOut, "error: invalid browser_navigate input:") {
		t.Fatalf("invalid call = %q failed=%v, want the schema refusal", navOut, navFailed)
	}
	// No rebuild on a refused validation: the next request still lacks
	// the member — it rides from the next turn's build.
	if slices.Contains(probe.wires[1], "browser_navigate") {
		t.Fatalf("refused call still refreshed tools[]: %v", probe.wires[1])
	}
}

// A name that only looks like a family member — the prefix matches but
// the catalog does not declare it — takes the ordinary refusal path and
// activates nothing.
func TestDirectCallUndeclaredName(t *testing.T) {
	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 6},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	driver := familyDriver(t)
	probe := &turnWireProbe{t: t, calls: []scriptedCall{
		{name: "browser_nonexistent", input: `{"url":"https://example.com"}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, probe, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if fams := conv.ToolFamilies(); len(fams) != 0 {
		t.Fatalf("undeclared name activated families: %v", fams)
	}
	var out string
	var failed bool
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "browser_nonexistent" {
				out, failed = tc.Output(), tc.Failed()
			}
		}
	}
	if !failed || !strings.HasPrefix(out, "error:") {
		t.Fatalf("undeclared call = %q failed=%v, want a refusal", out, failed)
	}
}

// The resident room never defers chat: a direct chat_list call rides the
// always-loaded wire with no activation and no family recorded.
func TestDirectCallResidentChatNeedsNoActivation(t *testing.T) {
	navCalls := 0
	driver := familyDriver(t)
	driver.Tools["chat_list"] = countingTool{schema: allowlistSchema(t, "chat_list"), calls: &navCalls, text: "chats"}

	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 6},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "resident", "hi")
	conv.SetResident(true)
	probe := &turnWireProbe{t: t, calls: []scriptedCall{
		{name: "chat_list", input: `{"limit":5}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, probe, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if navCalls != 1 {
		t.Fatalf("resident chat_list executed %d times, want 1", navCalls)
	}
	if fams := conv.ToolFamilies(); len(fams) != 0 {
		t.Fatalf("resident chat call recorded families: %v", fams)
	}
	if !slices.Contains(probe.wires[0], "chat_list") {
		t.Fatalf("resident first request lacked chat_list: %v", probe.wires[0])
	}
}

// An active family's member called directly takes the ordinary path —
// no branch, no second activation write. The inactive twin pays exactly
// one extra Save for the activation.
func TestDirectCallActiveFamilySkipsActivationWrite(t *testing.T) {
	run := func(t *testing.T, conv *aggregate.Conversation, saves *int) {
		driver := familyDriver(t)
		probe := &turnWireProbe{t: t, calls: []scriptedCall{
			{name: "browser_navigate", input: `{"url":"https://example.com"}`},
		}}
		d := Deps{
			Convs:       countingConvs{Conversation: repoconversation.NewConversationRepository(t.TempDir()), saves: saves},
			Config:      config.ConversationConfig{MaxTurnStep: 6},
			SummaryTool: mustSummaryTool(t),
		}
		// The conv must live in THIS repo — persist it the way seedRoom does.
		user, err := entity.NewMessage(enum.RoleUser, "hi")
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(user)
		if err := d.Convs.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), user); err != nil {
			t.Fatal(err)
		}
		if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, probe, nil, nil, valueobject.TurnOrigin{}); err != nil {
			t.Fatal(err)
		}
	}

	inactive := seedConv(t, "room-a")
	savesA := new(int)
	run(t, inactive, savesA)

	active := seedConv(t, "room-b")
	active.ActivateToolFamilies("browser")
	savesB := new(int)
	run(t, active, savesB)

	if *savesA != *savesB+1 {
		t.Fatalf("saves inactive=%d active=%d, want exactly one extra for the activation", *savesA, *savesB)
	}
	if got := active.ToolFamilies(); !slices.Equal(got, []string{"browser"}) {
		t.Fatalf("active room families drifted: %v", got)
	}
}

// A project-less room may not call any board_* tool — RoomTools removes
// the whole prefix there — so a direct board_create takes the ordinary
// refusal path: the family stays inactive and the executor never runs.
func TestDirectCallBoardOutsideProjectRefused(t *testing.T) {
	boardCalls := 0
	driver := familyDriver(t)
	driver.Tools["board_create"] = countingTool{schema: allowlistSchema(t, "board_create"), calls: &boardCalls, text: "created"}

	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 6},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi") // no project
	probe := &turnWireProbe{t: t, calls: []scriptedCall{
		{name: "board_create", input: `{"title":"ticket"}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, probe, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if boardCalls != 0 {
		t.Fatalf("project-less board_create executed %d times, want 0", boardCalls)
	}
	if fams := conv.ToolFamilies(); len(fams) != 0 {
		t.Fatalf("refused board call activated families: %v", fams)
	}
	var out string
	var failed bool
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "board_create" {
				out, failed = tc.Output(), tc.Failed()
			}
		}
	}
	if !failed || !strings.HasPrefix(out, "error:") {
		t.Fatalf("project-less board_create = %q failed=%v, want a refusal", out, failed)
	}
}

// The inventory obeys the same structural gate: a project-less room sees
// no board members, while a project room lists all six deferred ones.
func TestBuiltinInventoryBoardFollowsProject(t *testing.T) {
	d := Deps{Convs: repoconversation.NewConversationRepository(t.TempDir())}
	driver := familyDriver(t)

	boardMembers := func(t *testing.T, conv *aggregate.Conversation) []string {
		t.Helper()
		if err := d.appendBuiltinInventoryContext(t.Context(), conv.ID(), conv, driver); err != nil {
			t.Fatal(err)
		}
		baseline, seen := inventoryBaseline(conv)
		if !seen {
			t.Fatal("no inventory baseline announced")
		}
		in := decodeInventory(t, baseline)
		for _, f := range in.Families {
			if f.Name == "board" {
				return f.Tools
			}
		}
		return nil
	}

	plain := seedRoom(t, d.Convs, "plain", "hi")
	if got := boardMembers(t, plain); len(got) != 0 {
		t.Fatalf("project-less inventory listed board members %v", got)
	}
	// And no other family's member list carries a board_* name either.
	baseline, _ := inventoryBaseline(plain)
	in := decodeInventory(t, baseline)
	for _, f := range in.Families {
		for _, name := range f.Tools {
			if strings.HasPrefix(name, "board_") {
				t.Fatalf("project-less inventory leaked %s under family %s", name, f.Name)
			}
		}
	}

	project := seedRoom(t, d.Convs, "proj", "hi")
	if err := project.SetProject("p_1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"board_archive", "board_create", "board_delete", "board_restore", "board_unwatch", "board_watch"}
	if got := boardMembers(t, project); !slices.Equal(got, want) {
		t.Fatalf("project inventory board members = %v, want %v", got, want)
	}
}

// Inside a project the same direct call activates and runs — the gate
// is the room's shape, not the family.
func TestDirectCallBoardInsideProject(t *testing.T) {
	boardCalls := 0
	driver := familyDriver(t)
	driver.Tools["board_create"] = countingTool{schema: allowlistSchema(t, "board_create"), calls: &boardCalls, text: "created"}

	d := Deps{
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 6},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetProject("p_1"); err != nil {
		t.Fatal(err)
	}
	probe := &turnWireProbe{t: t, calls: []scriptedCall{
		{name: "board_create", input: `{"title":"ticket"}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, probe, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if boardCalls != 1 {
		t.Fatalf("project board_create executed %d times, want 1", boardCalls)
	}
	if fams := conv.ToolFamilies(); !slices.Equal(fams, []string{"board"}) {
		t.Fatalf("families = %v, want [board]", fams)
	}
	for _, n := range []string{"board_create", "board_watch", "board_unwatch", "board_archive", "board_restore", "board_delete"} {
		if !slices.Contains(probe.wires[1], n) {
			t.Fatalf("request after activation missing %s: %v", n, probe.wires[1])
		}
	}
}

// The replay filter judges a builtin_inventory record by the members it
// cites: a scoped contact that may call memory sees a memory-only
// snapshot replay, while one citing browser members it cannot call is
// hidden — the same fail-closed rule mcp_inventory's refs follow.
func TestBuiltinInventoryReplayFilter(t *testing.T) {
	tools := map[string]dservice.Tool{}
	for _, name := range []string{"browser_navigate", "memory_recall", "memory_mark", "memory_forget"} {
		schema := allowlistSchema(t, name)
		if strings.HasPrefix(name, "memory_") {
			schema = schema.WithMCPServer("memory")
		}
		tools[name] = fatTool{schema: schema}
	}
	driver := EnvironmentBundle{Tools: tools, DefaultRoot: "/workspace"}
	rules := valueobject.AccessRules{
		Tools:       []valueobject.AccessCategory{valueobject.AccessMemory},
		MCPServers:  []string{"memory"},
		MemoryScope: valueobject.MemoryScopeOwner,
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
	}
	ctx := dservice.WithContactAccess(t.Context(), rules)
	filter := contactReplayFilter(ctx, driver)
	if filter == nil {
		t.Fatal("scoped contact produced no replay filter")
	}

	record := func(input string) entity.ToolCall {
		tc, err := entity.NewToolCall("inv_1", builtinInventoryTool, input, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		return tc
	}
	allowed := `{"families":[{"name":"memory","tools":["memory_forget","memory_mark","memory_recall"]}]}`
	denied := `{"families":[{"name":"browser","tools":["browser_navigate"]}]}`
	if !filter(record(allowed)) {
		t.Fatal("memory-only inventory hidden from a memory-granted contact")
	}
	if filter(record(denied)) {
		t.Fatal("browser-citing inventory replayed to a contact that cannot call it")
	}
	if filter(record(`{not json`)) {
		t.Fatal("unreadable inventory payload replayed — must fail closed")
	}
}
