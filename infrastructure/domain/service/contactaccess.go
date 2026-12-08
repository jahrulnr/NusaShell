package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type contactAccessCtxKey struct{}

// WithContactAccess binds the access rules a channel contact's turn runs
// under. The rules are a clone: the caller's snapshot never aliases the
// context's, and readers get the stored copy by value.
func WithContactAccess(ctx context.Context, rules valueobject.AccessRules) context.Context {
	return context.WithValue(ctx, contactAccessCtxKey{}, rules.Clone())
}

// ContactAccessFrom returns the access rules bound to this turn's context.
// The rules are read-only: callers check Allows* predicates and never
// mutate the returned set — Clone first when a narrower copy is needed.
func ContactAccessFrom(ctx context.Context) (valueobject.AccessRules, bool) {
	rules, ok := ctx.Value(contactAccessCtxKey{}).(valueobject.AccessRules)
	return rules, ok
}

// ConfinedWorkspace reports whether the turn runs under a contact's access
// rules that restrict it below the owner's full grant. Unscoped contexts —
// owner turns, jobs without contact binding — are never confined.
func ConfinedWorkspace(ctx context.Context) bool {
	rules, ok := ContactAccessFrom(ctx)
	return ok && !rules.Unrestricted()
}
