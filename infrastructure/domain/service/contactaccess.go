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

type contactBriefCtxKey struct{}

// WithContactBrief binds the register brief a channel contact's turn
// reads at request time (ADR-0015 §3). Like the access rules it is
// resolved fresh when the turn binds; unlike them it never gates
// anything — it only shapes the prompt the model receives.
func WithContactBrief(ctx context.Context, brief valueobject.ContactBrief) context.Context {
	return context.WithValue(ctx, contactBriefCtxKey{}, brief)
}

// ContactBriefFrom returns the register brief bound to this turn's
// context, if any.
func ContactBriefFrom(ctx context.Context) (valueobject.ContactBrief, bool) {
	brief, ok := ctx.Value(contactBriefCtxKey{}).(valueobject.ContactBrief)
	return brief, ok
}

// ConfinedWorkspace reports whether the turn runs under a contact's access
// rules that restrict it below the owner's full grant. Unscoped contexts —
// owner turns, jobs without contact binding — are never confined.
func ConfinedWorkspace(ctx context.Context) bool {
	rules, ok := ContactAccessFrom(ctx)
	return ok && !rules.Unrestricted()
}

// WithoutContactAccess returns a context that reads as unscoped: the room's
// own view of its standing context. State that belongs to the room rather
// than to one turn's contact grant — the committed system head and the
// section texts it announced — is computed under it, while the turn's own
// context still decides what that turn's prompt may show.
func WithoutContactAccess(ctx context.Context) context.Context {
	return context.WithValue(ctx, contactAccessCtxKey{}, contactAccessCleared{})
}

type contactAccessCleared struct{}
