package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// PluginFetcher materializes a plugin source in a fresh temporary directory.
type PluginFetcher interface {
	Fetch(ctx context.Context, src valueobject.PluginSource) (dir, revision string, cleanup func(), err error)
}
