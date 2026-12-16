package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// LearnedLines keeps what the nightly memory pass learned about the
// owner: at most aggregate.LearnedProfileMaxPerKind lines of each kind.
type LearnedLines interface {
	// List answers every stored line. An empty table is an empty set,
	// not an error.
	List(ctx context.Context) ([]valueobject.LearnedLine, error)
	// Save replaces the whole set in one transaction: rows not in the
	// profile are deleted, the rest are upserted.
	Save(ctx context.Context, p *aggregate.LearnedProfile) error
	// Get answers one stored line; found is false when the id is gone.
	Get(ctx context.Context, id string) (line valueobject.LearnedLine, found bool, err error)
	// Delete removes one line; it answers false when the line is gone.
	Delete(ctx context.Context, id string) (bool, error)
}
