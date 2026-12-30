package service

import (
	"context"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// toolAllowlistCtxKey carries the exact tool names one room's turns may
// use. It is bound per turn by the application from the room's recorded
// allowlist; a context without one is unrestricted.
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

// SandboxedRoomTools is the exact surface a sandboxed automation room's
// turns may use (#395, ADR-0019 §8): the workspace file tools, web
// research, and sandboxed exec — nothing else. Terminal sessions, the
// computer, the browser, MCP servers and plugins, memory, the board,
// other conversations, media, and skills are neither offered nor
// executed: the allowlist refuses them at every choke point, and the
// room's scope keeps even the offered ones inside the project's folders.
var SandboxedRoomTools = []string{"read_file", "search", "write_file", "apply_patch", "web_search", "web_fetch", "exec"}

// RoomToolAllowlist answers the exact tool names a room's marks confine
// its turns to: a confined room gets SandboxedRoomTools and every other
// room stays unbound. It is the marks-to-tools decision; the scope that
// confines what those tools may touch is the application's.
func RoomToolAllowlist(marks valueobject.RoomMarks) (names []string, bound bool) {
	if marks.Confined() {
		return SandboxedRoomTools, true
	}
	return nil, false
}
