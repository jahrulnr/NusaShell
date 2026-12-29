package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ModelDatabase keeps the last fetched copy of the public model database.
type ModelDatabase interface {
	// Load returns the stored snapshot, the zero value when none.
	Load(ctx context.Context) (valueobject.ModelDatabase, error)
	// Save replaces it atomically.
	Save(ctx context.Context, db valueobject.ModelDatabase) error
}
