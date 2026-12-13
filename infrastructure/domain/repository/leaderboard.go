package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Leaderboard persists the benchmark cache: the last good snapshot of the
// leaderboard source plus the fetch bookkeeping around it. Storage shape —
// one JSON document — is the adapter's call; the port sees only the whole
// snapshot.
type Leaderboard interface {
	// Load returns the stored snapshot. A missing cache is an empty
	// snapshot, not an error; a corrupt one is an error — silently
	// reading it as empty would hide a broken store behind "never
	// fetched".
	Load(ctx context.Context) (valueobject.SourceSnapshot, error)

	// Save replaces the whole snapshot — a failed fetch rewrites only
	// the snapshot's error fields, a good one its entries.
	Save(ctx context.Context, snap valueobject.SourceSnapshot) error
}
