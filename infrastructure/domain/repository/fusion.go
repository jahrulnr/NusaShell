package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// Fusion stores the owner's lead–sidekick pairs. A missing id is not found,
// with a stable identity.
type Fusion interface {
	// List returns every fusion by creation.
	List(ctx context.Context) ([]*aggregate.Fusion, error)
	// Get loads one fusion.
	Get(ctx context.Context, id string) (*aggregate.Fusion, error)
	// Save writes a fusion. readAt is the updatedAt the caller's edit was
	// based on (zero for a new one); when the stored one differs the write is
	// refused with aggregate.ErrFusionChanged.
	Save(ctx context.Context, f *aggregate.Fusion, readAt time.Time) error
	// Delete removes a fusion. Not found when nothing is stored.
	Delete(ctx context.Context, id string) error
}
