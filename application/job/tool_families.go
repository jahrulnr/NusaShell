package job

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// toolLoadTool is the harness-owned loader every room is offered: one call
// activates built-in tool families for the room, sticky for the room's
// life. No executor is registered for it — the turn intercepts the call,
// the same route mcp_search/mcp_call take.
const toolLoadTool = "tool_load"

// toolFamily is one deferrable built-in tool family: the name tool_load
// accepts, the rule that decides which catalog tools belong to it, and
// the resident-room exemption. The slice order is the wire order active
// members append in — never the order a room activated them.
type toolFamily struct {
	name string
	// prefix matches member names by prefix (browser_, chat_); names
	// lists members explicitly where no prefix covers exactly the family.
	prefix string
	names  []string
	// residentExempt keeps the family's tools loaded in the resident
	// room — chat_* is the owner-notification path and never defers.
	residentExempt bool
}

func (f toolFamily) member(tool string) bool {
	if f.prefix != "" {
		return strings.HasPrefix(tool, f.prefix)
	}
	return slices.Contains(f.names, tool)
}

// toolFamilies is the deferred built-in catalog, in wire order: browser,
// media, chat, board, conversation, memory. Every name was checked
// against the driver catalog — the conversation/memory/chat/board MCP
// wrappers and the native media tools — so a listed member that the
// catalog does not carry simply never matches, and a real member missing
// here would stay loaded forever (the failure this table exists to
// prevent).
var toolFamilies = []toolFamily{
	{name: "browser", prefix: "browser_"},
	{name: "media", names: []string{"generate_image", "generate_video", "speak", "transcribe", "media_models"}},
	{name: "chat", prefix: "chat_", residentExempt: true},
	{name: "board", names: []string{"board_create", "board_archive", "board_restore", "board_delete", "board_watch", "board_unwatch"}},
	{name: "conversation", names: []string{"conversation_create_project", "conversation_export", "conversation_personas", "conversation_projects", "conversation_report", "conversation_stop"}},
	{name: "memory", names: []string{"memory_mark", "memory_forget", "memory_recall"}},
}

// familyByName resolves a family name from the table; nil when unknown.
func familyByName(name string) *toolFamily {
	for i := range toolFamilies {
		if toolFamilies[i].name == name {
			return &toolFamilies[i]
		}
	}
	return nil
}

// deferredFamily names the family a catalog tool belongs to, "" for a
// tool no family defers — core tools, the fusion tools, the harness
// schemas, and the resident room's exempt families all answer "". The
// resident decision lives here so RoomTools and tool_load read one rule.
func deferredFamily(tool string, resident bool) string {
	for _, f := range toolFamilies {
		if f.residentExempt && resident {
			continue
		}
		if f.member(tool) {
			return f.name
		}
	}
	return ""
}

// builtinMemberSchema resolves a name to its driver catalog schema — the
// direct-call branch's proof that the called name is a real deferred
// member and not a prefix lookalike the table would never activate for.
func builtinMemberSchema(name string, driver EnvironmentDriver) (valueobject.ToolSchema, bool) {
	for _, s := range driver.CoreToolSchemas() {
		if s.Name() == name {
			return s, true
		}
	}
	return valueobject.ToolSchema{}, false
}

// toolLoadSchema is the harness-owned declaration every provider room is
// offered — built from the table so the enum and the description can
// never drift from the names tool_load accepts.
var toolLoadSchema = mustToolLoadSchema()

func mustToolLoadSchema() valueobject.ToolSchema {
	names := make([]string, 0, len(toolFamilies))
	quoted := make([]string, 0, len(toolFamilies))
	for _, f := range toolFamilies {
		names = append(names, f.name)
		quoted = append(quoted, strconv.Quote(f.name))
	}
	description := "Load built-in tool families for this room — " + strings.Join(names, ", ") +
		". A loaded family's tools become callable natively from the next request and stay loaded for the rest of the room's life; call it when the task needs a capability the loaded tools lack."
	parameters := `{"type":"object","additionalProperties":false,"required":["families"],"properties":{"families":{"type":"array","minItems":1,"uniqueItems":true,"items":{"type":"string","enum":[` +
		strings.Join(quoted, ",") + `]}}}}`
	return mustMCPSchema(toolLoadTool, description, parameters, valueobject.ReadOnly())
}

// toolLoad runs one tool_load call: validate the requested families
// against the table, activate the deferrable ones on the room, persist
// the set through the conversation save path, and report what changed
// plus the member names now riding tools[]. Unknown families, an empty
// list, and malformed input are invalid-input results — never a panic
// and never a failed turn.
func (d Deps) toolLoad(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, call entity.ToolCall) (string, bool, error) {
	invalid := func(format string, args ...any) (string, bool, error) {
		return fmt.Sprintf("error: invalid tool_load input: "+format, args...), true, nil
	}
	var in struct {
		Families []string `json:"families"`
	}
	dec := json.NewDecoder(strings.NewReader(call.Input()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return invalid("%v", err)
	}
	if len(in.Families) == 0 {
		return invalid("families must name at least one tool family")
	}
	known := make([]string, 0, len(toolFamilies))
	for _, f := range toolFamilies {
		known = append(known, f.name)
	}
	requested := map[string]bool{}
	for _, name := range in.Families {
		if familyByName(name) == nil {
			return invalid("unknown tool family %q — known families: %s", name, strings.Join(known, ", "))
		}
		requested[name] = true
	}
	// A family the room never defers — chat in the resident room — is
	// already loaded: it neither activates nor reports members.
	resident := conv.Resident()
	activate := []string{}
	for name := range requested {
		if f := familyByName(name); !(f.residentExempt && resident) {
			activate = append(activate, name)
		}
	}
	added := conv.ActivateToolFamilies(activate...)
	if added == nil {
		added = []string{}
	}
	if len(added) > 0 {
		// The activation is room state: it must land even when the turn
		// ctx dies right after the call — the same detached-write rule
		// the outcome saves follow.
		if err := d.Convs.Save(context.WithoutCancel(ctx), conv); err != nil {
			return "", false, err
		}
	}
	// The members now riding tools[]: the next request's wire list —
	// room policy included — intersected with the requested families.
	// A member a gate still holds back (a board tool outside a project,
	// say) is honestly absent.
	tools := []string{}
	for _, s := range roomToolSchemas(ctx, conv, driver, d.SummaryTool).wire {
		if fam := deferredFamily(s.Name(), resident); fam != "" && requested[fam] {
			tools = append(tools, s.Name())
		}
	}
	slices.Sort(tools)
	out, err := json.Marshal(struct {
		Activated []string `json:"activated"`
		Tools     []string `json:"tools"`
	}{Activated: added, Tools: tools})
	if err != nil {
		return "", false, err
	}
	return string(out), false, nil
}

// builtinInventoryTool is the context record that carries the room's
// not-yet-active deferred built-in families — the message-level stand-in
// for the member declarations an inactive family keeps off the wire.
const builtinInventoryTool = "builtin_inventory"

// appendBuiltinInventoryContext announces which deferred built-in families
// the room has not activated — each with the member names the turn's
// policy still admits — as one harness reminder beside the MCP
// inventory. Families list in table order; a family whose members are
// all filtered out is dropped, and the resident room's exempt chat
// family is never listed. The announced baseline is the snapshot
// itself: it rewrites only when the inactive set changes — activation
// moves history once — and the empty snapshot lands when the last family
// activates, so the model never trusts a stale list.
func (d Deps) appendBuiltinInventoryContext(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver) error {
	resident := conv.Resident()
	active := make(map[string]bool, len(conv.ToolFamilies()))
	for _, name := range conv.ToolFamilies() {
		active[name] = true
	}
	type familyTools struct {
		Name  string   `json:"name"`
		Tools []string `json:"tools"`
	}
	families := []familyTools{}
	for _, f := range toolFamilies {
		if active[f.name] || (f.residentExempt && resident) {
			continue
		}
		members := []string{}
		for _, s := range driver.CoreToolSchemas() {
			if f.member(s.Name()) && s.CallableByAgent() && roomAdmitsTool(conv, s) && restrictedToolAllowed(ctx, s) {
				members = append(members, s.Name())
			}
		}
		if len(members) == 0 {
			continue
		}
		families = append(families, familyTools{Name: f.name, Tools: members})
	}
	input, err := json.Marshal(struct {
		Families []familyTools `json:"families"`
	}{Families: families})
	if err != nil {
		return apperror.New(500, "builtin inventory marshal failed", err)
	}
	baseline := string(input)
	if _, seen := conv.Announced()[builtinInventoryTool]; !seen && len(families) == 0 {
		return nil // never any deferred members — no record to keep honest
	}
	output := "no deferred built-in tool families remain unloaded for this room"
	if len(families) > 0 {
		var b strings.Builder
		b.WriteString("deferred built-in tool families this room has not loaded — activate with tool_load:\n")
		for _, f := range families {
			fmt.Fprintf(&b, "%s: %s\n", f.Name, strings.Join(f.Tools, ", "))
		}
		output = strings.TrimSuffix(b.String(), "\n")
	}
	return d.announceContext(ctx, convID, conv, builtinInventoryTool, baseline, entity.RecordReminder(builtinInventoryTool, output))
}
