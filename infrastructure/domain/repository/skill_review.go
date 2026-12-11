package repository

import (
	"context"
	"time"
)

// SkillReviewState is one scope's review cadence row: the tool iterations the
// source room logged since the last finished pass, the last pass's outcome,
// the review room it ran in, and the live in-flight claim. Scope is a
// project id, or "conv:<conversation id>" for a room outside every project.
type SkillReviewState struct {
	Scope         string
	Label         string // project name or room title, for the Skills page
	Iterations    int
	LastPassAt    time.Time
	LastResult    string // applied | none | rejected | unavailable
	LastReason    string
	LastChangeID  string
	RoomID        string
	InFlightUntil time.Time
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
}
