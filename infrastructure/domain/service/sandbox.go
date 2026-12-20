package service

import "context"

// SandboxScope is the confinement a turn's exec runs under (ADR-0019): the
// paths the command may read and the directories it may write. A turn with
// a scope bound runs every exec confined, and there is no unconfined
// fallback: a runner that cannot confine refuses the call.
type SandboxScope struct {
	ReadOnly  []string
	ReadWrite []string // the first entry holds the command's HOME and TMPDIR
	Path      []string // directories put ahead of the command's PATH
}

type sandboxCtxKey struct{}

// WithSandbox binds the scope every exec of this turn runs under.
func WithSandbox(ctx context.Context, scope SandboxScope) context.Context {
	return context.WithValue(ctx, sandboxCtxKey{}, SandboxScope{
		ReadOnly:  append([]string(nil), scope.ReadOnly...),
		ReadWrite: append([]string(nil), scope.ReadWrite...),
		Path:      append([]string(nil), scope.Path...),
	})
}

// SandboxFrom returns the scope bound to this turn, if any.
func SandboxFrom(ctx context.Context) (SandboxScope, bool) {
	scope, ok := ctx.Value(sandboxCtxKey{}).(SandboxScope)
	return scope, ok
}
