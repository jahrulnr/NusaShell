package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ModelDatabaseFetcher downloads the public model database.
type ModelDatabaseFetcher interface {
	Fetch(ctx context.Context) (valueobject.ModelDatabase, error)
}
