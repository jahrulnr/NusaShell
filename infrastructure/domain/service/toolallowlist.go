package service

import (
	"context"
	"slices"
)

// toolAllowlistCtxKey carries the exact tool names one room's turns may
// use. It is bound per turn by the application from the room's recorded
// allowlist; a context without one is unrestricted — except the tools
// that exist only inside an allowlist, which no unlisted room may call.
type toolAllowlistCtxKey struct{}

// WithToolAllowlist binds the tool names this turn may use. An empty or
// nil list is a real allowlist — the room may call nothing — so callers
// bind it only when the room actually carries one.
func WithToolAllowlist(ctx context.Context, names []string) context.Context {
	return context.WithValue(ctx, toolAllowlistCtxKey{}, slices.Clone(names))
}

// ToolAllowlistFrom returns the bound allowlist. ok is false when the turn
// runs unrestricted; a bound empty list still answers ok with no names.
func ToolAllowlistFrom(ctx context.Context) (names []string, ok bool) {
	names, ok = ctx.Value(toolAllowlistCtxKey{}).([]string)
	return names, ok
}

// allowlistOnlyTools exist only inside a bound allowlist: a turn that
// carries none — every ordinary room — may neither offer nor run them, so
// registering one in the shared catalog never leaks it to a room that was
// never granted it.
var allowlistOnlyTools = map[string]bool{
	"skill_manage":   true,
	"skill_nominate": true,
}

// AllowlistOnlyTool reports whether name is a tool no unlisted turn may
// call. The application reads it at every tool choke point.
func AllowlistOnlyTool(name string) bool { return allowlistOnlyTools[name] }

// ReviewRoomTools is the exact surface a skill-review room's turns may
// use: the catalog and file reads it inspects with, skill_manage its only
// write, and skill_nominate to hand a class to the builder. Every other
// tool — exec, the generic file writers, browser, conversation, board,
// memory — is refused at every choke point.
var ReviewRoomTools = []string{"skills", "read_skill", "read_file", "search", "skill_manage", "skill_nominate"}

// BuilderRoomTools is the exact surface a skill builder room's turns may
// use (#318): the skill catalog, file tools confined to its staging
// folder, web research, sandboxed exec, and the validate and submit tools.
// Exec is dropped from the list on a host where it cannot be sandboxed.
var BuilderRoomTools = []string{"skills", "read_skill", "read_file", "search", "write_file", "apply_patch", "web_search", "web_fetch", "exec", "skill_validate", "skill_manage"}

// SandboxedRoomTools is the exact surface a sandboxed automation room's
// turns may use (#395, ADR-0019 §8): the workspace file tools, web
// research, and sandboxed exec — nothing else. Terminal sessions, the
// computer, the browser, MCP servers and plugins, memory, the board,
// other conversations, media, and skills are neither offered nor
// executed: the allowlist refuses them at every choke point, and the
// room's scope keeps even the offered ones inside the project's folders.
var SandboxedRoomTools = []string{"read_file", "search", "write_file", "apply_patch", "web_search", "web_fetch", "exec"}

type skillBuilderCtxKey struct{}

// WithSkillBuilder marks the turn as a skill builder room's turn: the
// confined tool gate lets the skill tools through for it alone.
func WithSkillBuilder(ctx context.Context) context.Context {
	return context.WithValue(ctx, skillBuilderCtxKey{}, true)
}

// SkillBuilderFrom reports whether the turn is a skill builder room's.
func SkillBuilderFrom(ctx context.Context) bool {
	v, _ := ctx.Value(skillBuilderCtxKey{}).(bool)
	return v
}

// readEnvelopeCtxKey carries the worker room's read boundary: a turn
// bound under it may offer and run only tools whose schema declares
// ReadOnly. It is bound per turn from the room's worker envelope; a
// context without one is unrestricted.
type readEnvelopeCtxKey struct{}

// WithReadEnvelope binds the turn to the read envelope — every schema
// that does not declare ReadOnly is refused at the tool choke points.
func WithReadEnvelope(ctx context.Context) context.Context {
	return context.WithValue(ctx, readEnvelopeCtxKey{}, true)
}

// ReadEnvelopeFrom reports whether the turn runs under the read envelope.
func ReadEnvelopeFrom(ctx context.Context) bool {
	v, _ := ctx.Value(readEnvelopeCtxKey{}).(bool)
	return v
}
