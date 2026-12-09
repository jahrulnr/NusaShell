package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// GuardAuditQuery scopes an audit listing: one contact's decisions, or
// every contact's; one checkpoint and one verdict, or all of each; the
// window [From, To) the telemetry page's range names (zero leaves that end
// open); older than Before (zero is now) for paging; at most Limit rows.
type GuardAuditQuery struct {
	ContactID  string
	Checkpoint enum.GuardCheckpoint // "" = any
	Verdict    enum.GuardVerdict    // "" = any
	From       time.Time            // zero = unbounded
	To         time.Time            // zero = unbounded; exclusive
	Before     time.Time
	Limit      int
}

// GuardAudit stores the guard's decisions (ADR-0015 §4): every check is
// recorded. The verdict is final — a deny is never settled later.
type GuardAudit interface {
	// Record appends one decision's audit row.
	Record(ctx context.Context, r valueobject.GuardRecord) error
	// List answers decisions newest first; a zero Before is now, a zero
	// From/To leaves that end of the window unbounded, and an empty
	// ContactID/Checkpoint/Verdict filters nothing.
	List(ctx context.Context, q GuardAuditQuery) ([]valueobject.GuardRecord, error)
}
