package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// Combo stores the owner's model combos. A missing id is not found, with a
// stable identity.
type Combo interface {
	// List returns every combo by creation.
	List(ctx context.Context) ([]*aggregate.Combo, error)
	// Get loads one combo.
	Get(ctx context.Context, id string) (*aggregate.Combo, error)
	// Save writes a combo. readAt is the updatedAt the caller's edit was
	// based on (zero for a new one); when the stored one differs the write
	// is refused with aggregate.ErrComboChanged.
	Save(ctx context.Context, c *aggregate.Combo, readAt time.Time) error
	// Delete removes a combo. Not found when nothing is stored.
	Delete(ctx context.Context, id string) error
}
