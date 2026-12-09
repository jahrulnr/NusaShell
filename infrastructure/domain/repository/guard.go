package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// GuardAuditQuery scopes an audit listing: one contact's decisions, or
// every contact's; older than Before (zero is now); at most Limit rows.
type GuardAuditQuery struct {
	ContactID string
	Before    time.Time
	Limit     int
}

// GuardAudit stores the guard's decisions (ADR-0015 §4): every check is
// recorded, and an escalation is settled when the owner answers it.
type GuardAudit interface {
	// Record appends one decision's audit row.
	Record(ctx context.Context, r valueobject.GuardRecord) error
	// Resolve settles an escalation with the owner's answer; a missing
	// decision is a 404.
	Resolve(ctx context.Context, id string, res enum.GuardResolution) error
	// List answers decisions newest first; a zero Before is now and an
	// empty ContactID lists every contact.
	List(ctx context.Context, q GuardAuditQuery) ([]valueobject.GuardRecord, error)
}
