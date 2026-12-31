package job

import "context"

// ownerCarrierKey carries whether a turn was started by the owner's own act —
// the owner's words sent to the room, the owner's edit of their own message,
// or an explicit resume. A machine start (a completion wake, an automatic
// continue, an agent follow) never carries it. The turn reads it to decide
// whether it may spend the completions a failure holds for the owner and
// whether its success releases that hold.
type ownerCarrierKey struct{}

// withOwnerCarrier marks the turn started on ctx as the owner's own act or
// not.
func withOwnerCarrier(ctx context.Context, owner bool) context.Context {
	return context.WithValue(ctx, ownerCarrierKey{}, owner)
}

// ownerCarrierFrom reports whether the turn started on ctx is the owner's own
// act. An unmarked ctx is not.
func ownerCarrierFrom(ctx context.Context) bool {
	owner, _ := ctx.Value(ownerCarrierKey{}).(bool)
	return owner
}
