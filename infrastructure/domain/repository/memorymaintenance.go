package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// MemoryMaintenances keeps the nightly pass's single state row.
type MemoryMaintenances interface {
	Load(ctx context.Context) (*aggregate.MemoryMaintenance, error)
	Save(ctx context.Context, m *aggregate.MemoryMaintenance) error
}
