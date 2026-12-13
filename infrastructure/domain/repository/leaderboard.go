package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// BenchmarkCache is the stored state of every benchmark source, keyed by
// source. A source absent from the map was never fetched.
type BenchmarkCache map[valueobject.BenchmarkSource]valueobject.SourceSnapshot

// Leaderboard persists the benchmark cache: the last good entries of each
// source plus the fetch bookkeeping around them. Storage shape — one JSON
// document or a table — is the adapter's call; the port sees only whole
// snapshots.
type Leaderboard interface {
	// Load returns every stored source snapshot. A missing cache is an
	// empty cache, not an error; a corrupt one is an error — silently
	// reading it as empty would hide a broken store behind "never
	// fetched".
	Load(ctx context.Context) (BenchmarkCache, error)

	// Save replaces one source's snapshot and leaves the others as they
	// are — a failed fetch rewrites only its own source's error fields.
	Save(ctx context.Context, source valueobject.BenchmarkSource, snap valueobject.SourceSnapshot) error
}
