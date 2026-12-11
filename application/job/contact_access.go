package job

import (
	"context"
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
	// turn this admits carries its prefilled guard query.
	bound := withGuardScope(ctx, newGuardScope(conv.ID(), source, adm))
	return dservice.WithContactBrief(dservice.WithContactAccess(bound, rules), adm.Brief()), adm, nil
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
		return rules.AllowsMCPServer(server, schema.MCPTransport() == "", schema.MCPTransport())
	}
	switch schema.Name() {
	case "read_file", "read_media", "search", "workspace", "project_context", "symbol_map":
		return workspace && has(valueobject.AccessReadWorkspace)
	case "write_file", "apply_patch":
		return workspace && has(valueobject.AccessWriteWorkspace)
	case "web_search", "web_fetch", "web_answer":
		return has(valueobject.AccessNetwork)
	case "memory", "owner":
		return rules.AllowsOwnerMemory()
	case "exec", "exec_session", "write_stdin":
		// The local terminal has no confinement: only a grant covering
		// the whole host delegates it — an exec-only grant does not.
		return rules.AllowsHostExec()
	case "update_plan":
		return false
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
	case "web_search", "web_fetch", "web_answer":
		return "network_egress", true
	case "memory", "owner":
		return "memory", true
	}
	if server := schema.MCPServer(); server != "" {
		switch {
		case server == "memory":
			return "memory", true
		case server == "browser":
			return "browser", true
		case schema.MCPTransport() != "":
			return "network_egress", true
		case guard.MarksSensitive(server):
			return "mcp:" + server, true
		}
	}
	return "", false
}

// contactReplayFilter hides records a scoped turn must not replay when
// the grant denies what produced them: owner-memory tools and their
// hydration records without owner memory, and the workspace-reading tools
// without a read grant. Live history is untouched — only the replay view
// is scoped.
func contactReplayFilter(ctx context.Context) func(entity.ToolCall) bool {
	rules, scoped := dservice.ContactAccessFrom(ctx)
	if !scoped || rules.Unrestricted() {
		return nil
	}
	hideMemory := !rules.AllowsOwnerMemory()
	hideWorkspace := !rules.AllowsTool(valueobject.AccessReadWorkspace)
	if !hideMemory && !hideWorkspace {
		return nil
	}
	return func(tc entity.ToolCall) bool {
		if hideMemory && (tc.Name() == "memory" || tc.Name() == "owner" || strings.HasPrefix(tc.Name(), "memory_")) {
			return false
		}
		if hideWorkspace && (tc.Name() == "workspace" || tc.Name() == "project_context" || tc.Name() == "symbol_map") {
			return false
		}
		return true
	}
}
