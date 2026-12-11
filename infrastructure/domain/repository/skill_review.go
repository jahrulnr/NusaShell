package repository

import (
	"context"
	"time"
)

// SkillReviewState is one scope's review cadence row: the last pass's
// outcome, the review room it ran in, and the live in-flight claim. Scope is
// a project id, or "conv:<conversation id>" for a room outside every
// project. The per-room iteration counters live in SkillReviewRoom rows —
// this row never carries a count, so no room's finish can overwrite
// another's progress.
type SkillReviewState struct {
	Scope         string
	Label         string // project name or room title, for the Skills page
	LastPassAt    time.Time
	LastResult    string // applied | none | rejected | unavailable
	LastReason    string
	LastChangeID  string
	RoomID        string
	InFlightUntil time.Time
	// LastCalls/LastInput/LastOutput are what the last pass actually spent:
	// model calls and token sums from the telemetry. A pass that never
	// started a turn keeps zeros and says so in LastReason, so the two
	// "unavailable" cases stay distinguishable from the row alone.
	LastCalls  int
	LastInput  int
	LastOutput int
}

// SkillReviewRoom is one source room's cadence counter inside a scope: the
// tool iterations that room logged since its own last reviewed mark.
type SkillReviewRoom struct {
	Scope          string
	RoomID         string
	Iterations     int
	LastReviewedAt time.Time
}

// SkillReviewStates keeps the review cadence rows (migration 0043). The
// in-flight claim is the cross-restart guard: it lives in the database, not
// in process memory, so a restart cannot run two passes of one scope.
type SkillReviewStates interface {
	// Get answers the scope's row; ok=false means no pass ever ran there.
	Get(ctx context.Context, scope string) (st SkillReviewState, ok bool, err error)
	// List answers every scope's row for the Skills page, label order.
	List(ctx context.Context) ([]SkillReviewState, error)
	// Save writes the whole row; the trigger and the finishing pass are the
	// only writers and the pass holds the claim, so a plain upsert is enough.
	Save(ctx context.Context, st SkillReviewState) error
	// ClaimInFlight marks the scope in-flight until `until` and reports
	// whether this caller won. It wins only while the stored claim is absent
	// or not after `now` — an expired claim is taken over, a live one
	// refuses — and it touches no other column, so a racing trigger cannot
	// clobber the row's state.
	ClaimInFlight(ctx context.Context, scope string, now, until time.Time) (bool, error)
	// RoomScope answers which scope's review room convID is, so the finished-
	// turn trigger can skip a review room's own turns. ok=false means convID
	// is not a review room.
	RoomScope(ctx context.Context, convID string) (scope string, ok bool, err error)
	// AddRoomIterations adds n to one source room's counter and answers the
	// new total. One atomic upsert per room: two rooms finishing at once each
	// write their own key, and two finishes of the same room add up instead
	// of the later one overwriting the earlier.
	AddRoomIterations(ctx context.Context, scope, roomID string, n int) (int, error)
	// RoomIterations answers one room's counter; ok=false means that room has
	// never accrued in this scope.
	RoomIterations(ctx context.Context, scope, roomID string) (room SkillReviewRoom, ok bool, err error)
	// RoomProgress answers every room's counter in a scope, room id order,
	// for the Skills page.
	RoomProgress(ctx context.Context, scope string) ([]SkillReviewRoom, error)
	// ReviewedRoom resets one room's counter and stamps its last reviewed
	// mark. It touches no other room and no other column.
	ReviewedRoom(ctx context.Context, scope, roomID string, reviewedAt time.Time) error
}
