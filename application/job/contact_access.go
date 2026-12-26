package job

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// bindContactAccess re-resolves a channel-carried turn's asserted sender
// and binds the resulting rules to the turn's context. The room's runtime,
// project, and reachable folders must all sit inside the grant; a refusal
// is a 403 before any dispatch. extra is the project's folder set already
// resolved for this turn.
func (d Deps) bindContactAccess(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver, source valueobject.ChatSource, extra []string) (context.Context, aggregate.Admission, error) {
	if d.Contacts == nil {
		return ctx, aggregate.Admission{}, apperror.NewCoded(403, "channel_access", "contact access is unavailable", nil)
	}
	adm, err := d.Contacts.AuthorizeTurn(ctx, source)
	if err != nil {
		return ctx, aggregate.Admission{}, err
	}
	// A room that works in its chat's own folder resolves the policy's
	// @room grant first: the grant is written once for every chat and means
	// this room's folder, so the tool gates below see a real path.
	roomDir := d.chatRoomDir(conv)
	rules := adm.Access.ForRoom(roomDir)
	// The resolved rules are this turn's rules everywhere downstream — the
	// turn fact's access a channel reply is delivered under, the fold gate,
	// and the quota claim all read this admission.
	adm.Access = rules
	// Folder grants name folders on this machine; the same path on another
	// one is not what the owner granted.
	if conv.Environment() != enum.EnvironmentLocal && !rules.Unrestricted() {
		return ctx, adm, apperror.NewCoded(403, "channel_access", "this contact cannot use a thread that runs on another machine", nil)
	}
	if !rules.AllowsRuntime(conv.Runtime()) || !rules.AllowsProject(conv.ProjectID()) {
		return ctx, adm, apperror.NewCoded(403, "channel_access", "this contact cannot use the room's runtime or project", nil)
	}
	for _, root := range append([]string{conv.Workspace()}, extra...) {
		// The room's own chat workspace hosts the turn without a folder
		// grant; what the contact may do inside it is the tool gates'
		// decision.
		if root != "" && !rules.AllowsRoomRoot(root, roomDir) {
			return ctx, adm, apperror.NewCoded(403, "channel_access", "this contact cannot use the room's workspace", nil)
		}
	}
	if conv.Runtime() == enum.RuntimeAgent && !rules.AllowsFolder(TurnWorkspace(conv, driver)) {
		return ctx, adm, apperror.NewCoded(403, "channel_access", "this contact cannot use the agent's workspace", nil)
	}
	// A studio room's whole output is files under its workspace: a grant
	// that cannot write there cannot run it at all.
	if conv.Runtime() == enum.RuntimeStudio && !rules.AllowsTool(valueobject.AccessWriteWorkspace) {
		return ctx, adm, apperror.NewCoded(403, "channel_access", "this contact cannot write studio output", nil)
	}
	// The turn's guard scope rides the same bound context: every channel
	// turn this admits carries its prefilled guard query. A verified chat
	// also names its own browser profile, so a browser grant below the
	// owner's reach drives that chat's browser, never the owner's.
	bound := withGuardScope(ctx, newGuardScope(conv.ID(), source, adm))
	if profile := source.BrowserProfile(); profile != "" {
		bound = dservice.WithBrowserChat(bound, profile)
	}
	return dservice.WithContactBrief(dservice.WithContactAccess(bound, rules), adm.Brief()), adm, nil
}

// bindRoomScope confines a scoped room's turn — a skill builder room
// (#318) or a room a sandboxed automation marked (#395): the resolved
// rules become the turn's contact access — which is what makes the file
// tools, the network tools, and the sandboxed exec gate behave — the
// builder marker opens the skill tools to a builder turn alone, and the
// sandbox scope confines every exec. Every context-building site that
// cuts a room's tool surface binds it the same way, so the offered list,
// pending-call admission, hydration, and the executor recheck can never
// disagree. A marked room that cannot be confined is refused outright:
// there is no unconfined fallback (ADR-0019 §8).
func (d Deps) bindRoomScope(ctx context.Context, conv *aggregate.Conversation) (context.Context, error) {
	if d.RoomScope == nil {
		return ctx, nil
	}
	scope, ok, err := d.RoomScope(conv)
	if err != nil {
		return ctx, err
	}
	if !ok {
		return ctx, nil
	}
	ctx = dservice.WithContactAccess(ctx, scope.Rules)
	if !conv.Build().IsZero() {
		ctx = dservice.WithSkillBuilder(ctx)
	}
	if scope.Sandbox != nil {
		ctx = dservice.WithSandbox(ctx, *scope.Sandbox)
	}
	return ctx, nil
}

// chatRoomDir answers the folder a room works in when it is that chat's own
// workspace (chats.workspace/<channel>/<id>), "" for any other room. It is
// what makes a room's own folder host its turn and what @room resolves to;
// an unwired root or an unreadable one answers nothing.
func (d Deps) chatRoomDir(conv *aggregate.Conversation) string {
	if d.ChatWorkspaceRoot == nil {
		return ""
	}
	root, err := d.ChatWorkspaceRoot()
	if err != nil || !valueobject.IsChatWorkspace(root, conv.Workspace()) {
		return ""
	}
	return conv.Workspace()
}

// restrictedToolAllowed is the per-schema gate a scoped contact's turn
// applies to its whole call surface — the offered list, pending-call
// execution, hydration, and the executor recheck all read it, so they can
// never disagree. An unscoped context or an unrestricted grant allows
// everything; a scoped one classifies by declared MCP origin first, then
// by registered tool name. Anything unclassified fails closed: local exec
// is unsandboxed, media generation accepts host paths, and the remaining
// names can act with ambient owner privileges.
func restrictedToolAllowed(ctx context.Context, schema valueobject.ToolSchema) bool {
	// The room's tool allowlist is the outer gate and applies to every
	// turn, scoped or not: a bound list admits only its names, and a tool
	// that exists only inside an allowlist refuses every unlisted turn.
	// The contact rules below still apply on top of it.
	names, listed := dservice.ToolAllowlistFrom(ctx)
	if listed {
		if !slices.Contains(names, schema.Name()) {
			return false
		}
	} else if dservice.AllowlistOnlyTool(schema.Name()) {
		return false
	}
	// A worker room's read envelope sits above every other rule: only a
	// schema that declares itself incapable of mutation survives, so no
	// contact grant, allowlist, or MCP origin can widen it back.
	if dservice.ReadEnvelopeFrom(ctx) && !schema.ReadOnly() {
		return false
	}
	rules, scoped := dservice.ContactAccessFrom(ctx)
	if !scoped || rules.Unrestricted() {
		return true
	}
	has := rules.AllowsTool
	workspace := dservice.WorkspaceDir(ctx) != "" && rules.AllowsFolder(dservice.WorkspaceDir(ctx))
	if server := schema.MCPServer(); server != "" {
		// The four own-browser tools act on the owner's browser alone;
		// a turn that may only drive its chat's browser never reaches
		// them, whatever the grant says.
		if server == "browser" && schema.MCPTransport() == "" && !dservice.OwnBrowser(ctx) && dservice.OwnBrowserTool(schema.Name()) {
			return false
		}
		return rules.AllowsMCPServer(server, schema.MCPTransport() == "", schema.MCPTransport())
	}
	switch schema.Name() {
	case "read_file", "read_media", "search", "project_context":
		return workspace && has(valueobject.AccessReadWorkspace)
	case "write_file", "apply_patch":
		return workspace && has(valueobject.AccessWriteWorkspace)
	case "web_search", "web_fetch", "web_answer", "web_search_media",
		"web_search_products", "web_search_places":
		return has(valueobject.AccessNetwork)
	case "memory", "owner":
		return rules.AllowsOwnerMemory()
	case "exec":
		// The local terminal has no confinement except a bound sandbox
		// scope, which only exec honors — a pty session is never
		// sandboxed. An explicit exec grant runs unconfined; the guard
		// judges its commands when it is on but never gates the grant.
		_, sandboxed := dservice.SandboxFrom(ctx)
		return has(valueobject.AccessExec) || sandboxed
	case "exec_session", "write_stdin":
		return has(valueobject.AccessExec)
	case "skills", "read_skill", "skill_validate", "skill_manage":
		// The skill tools exist for the rooms that carry them: a review
		// room is unscoped and never reaches this case, so only a builder
		// room's bound marker opens them under a confined grant.
		return dservice.SkillBuilderFrom(ctx)
	case "update_plan":
		return false
	case dservice.ToolMCPSearch, dservice.ToolMCPCall:
		// The deferred-catalog router is harness-owned: discovery and
		// dispatch both re-check every target ref against this same
		// gate, so the router itself carries no grant of its own.
		return true
	default:
		return false
	}
}

// guardSensitive answers the sensitive category a scoped turn's call
// falls in (ADR-0015 §4), or ok=false. Only scoped (contact) turns
// classify: an unscoped context is never sensitive here. Harness
// writes are confined to the workspace, so write_file/apply_patch are
// not sensitive; exec, network egress, owner memory, and a sensitive
// MCP server are.
func guardSensitive(ctx context.Context, schema valueobject.ToolSchema, guard valueobject.GuardRules) (string, bool) {
	if _, scoped := dservice.ContactAccessFrom(ctx); !scoped {
		return "", false
	}
	switch schema.Name() {
	case "exec", "exec_session", "write_stdin":
		return "exec", true
	case "web_search", "web_fetch", "web_answer", "web_search_media",
		"web_search_products", "web_search_places":
		return "network_egress", true
	case "memory", "owner":
		return "memory", true
	}
	if server := schema.MCPServer(); server != "" {
		return guardSensitiveServer(server, schema.MCPTransport(), guard)
	}
	return "", false
}

// guardSensitiveServer answers the sensitive category an MCP server's
// calls fall in (ADR-0015 §4), or ok=false: the owner's memory and the
// chat browser by name, a remote transport as network egress, and any
// server the owner's guard rules mark sensitive.
func guardSensitiveServer(server string, transport enum.MCPTransport, guard valueobject.GuardRules) (string, bool) {
	switch {
	case server == "memory":
		return "memory", true
	case server == "browser":
		return "browser", true
	case transport != "":
		return "network_egress", true
	case guard.MarksSensitive(server):
		return "mcp:" + server, true
	}
	return "", false
}

// contactReplayFilter hides records a scoped turn must not replay when
// the grant denies what produced them: owner-memory tools and their
// hydration records without owner memory, the workspace-reading tools
// without a read grant, and every external-MCP trace the room's deferred
// catalog does not currently allow — mcp_call/mcp_search/mcp_inventory
// records carry their refs in the payload, and a legacy wire-named call
// resolves through the driver's Extra set. Live history is untouched —
// only the replay view is scoped.
func contactReplayFilter(ctx context.Context, driver EnvironmentDriver) func(entity.ToolCall) bool {
	rules, scoped := dservice.ContactAccessFrom(ctx)
	if !scoped || rules.Unrestricted() {
		return nil
	}
	hideMemory := !rules.AllowsOwnerMemory()
	hideWorkspace := !rules.AllowsTool(valueobject.AccessReadWorkspace)
	// The turn's accessible deferred set is the allow verdict for every
	// MCP ref; the driver's full Extra catalog names the externals a
	// denied grant must keep out of replay even under their old wire
	// names.
	allowed := deferredNameSet(deferredToolsFrom(ctx))
	external := map[string]bool{}
	if driver != nil {
		for _, tool := range driver.DeferredTools() {
			external[tool.Schema().Name()] = true
		}
	}
	if !hideMemory && !hideWorkspace && len(allowed) == 0 && len(external) == 0 {
		return nil
	}
	return func(tc entity.ToolCall) bool {
		if hideMemory && (tc.Name() == "memory" || tc.Name() == "owner" || strings.HasPrefix(tc.Name(), "memory_")) {
			return false
		}
		if hideWorkspace && tc.Name() == "project_context" {
			return false
		}
		if tc.Name() == builtinInventoryTool {
			return builtinInventoryRecordAllowed(ctx, driver, tc)
		}
		return mcpRecordAllowed(tc, allowed, external)
	}
}

// contactMessageFilter drops whole messages a scoped turn must not
// replay: the committed head's section-change reminders carry canonical
// room context — project text, the workspace binding, catalog deltas —
// that the turn's fresh-rendered prompt already covers within its grant.
// Live history keeps them; only this turn's view hides them.
func contactMessageFilter(ctx context.Context) func(entity.Message) bool {
	rules, scoped := dservice.ContactAccessFrom(ctx)
	if !scoped || rules.Unrestricted() {
		return nil
	}
	return func(m entity.Message) bool {
		return !m.Reminder()
	}
}

// mcpRecordAllowed decides whether one replayed tool call may show a
// scoped contact. Harness MCP records are judged by the refs they carry:
// every ref must sit in the turn's allowed deferred set, and a payload
// that cannot be read fails closed. A call under a legacy external wire
// name is external iff the driver's Extra catalog knows it.
func mcpRecordAllowed(tc entity.ToolCall, allowed map[string]valueobject.ToolSchema, external map[string]bool) bool {
	switch tc.Name() {
	case dservice.ToolMCPCall:
		var in struct {
			Ref string `json:"ref"`
		}
		if err := json.Unmarshal([]byte(tc.Input()), &in); err != nil || in.Ref == "" {
			return false
		}
		_, ok := allowed[in.Ref]
		return ok
	case dservice.ToolMCPSearch:
		var items []struct {
			Ref string `json:"ref"`
		}
		if err := json.Unmarshal([]byte(tc.Output()), &items); err != nil {
			return false
		}
		for _, item := range items {
			if _, ok := allowed[item.Ref]; !ok {
				return false
			}
		}
		return true
	case mcpInventoryTool:
		var in struct {
			Refs []string `json:"refs"`
		}
		if err := json.Unmarshal([]byte(tc.Input()), &in); err != nil {
			return false
		}
		for _, ref := range in.Refs {
			if _, ok := allowed[ref]; !ok {
				return false
			}
		}
		return true
	default:
		if external[tc.Name()] {
			_, ok := allowed[tc.Name()]
			return ok
		}
		return true
	}
}

// builtinInventoryRecordAllowed is the builtin_inventory counterpart of
// the mcp_inventory ref check: every member name the snapshot cites must
// still resolve in the driver catalog and pass this turn's policy — a
// payload that cannot be read, or names a member the room may not call,
// fails closed like an unreadable MCP ref.
func builtinInventoryRecordAllowed(ctx context.Context, driver EnvironmentDriver, tc entity.ToolCall) bool {
	if driver == nil {
		return false
	}
	var in struct {
		Families []struct {
			Tools []string `json:"tools"`
		} `json:"families"`
	}
	if err := json.Unmarshal([]byte(tc.Input()), &in); err != nil {
		return false
	}
	for _, f := range in.Families {
		for _, name := range f.Tools {
			s, ok := builtinMemberSchema(name, driver)
			if !ok || !restrictedToolAllowed(ctx, s) {
				return false
			}
		}
	}
	return true
}
