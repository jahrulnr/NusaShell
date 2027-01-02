package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// PluginFetcher materializes a plugin source in a fresh temporary directory.
type PluginFetcher interface {
	Fetch(ctx context.Context, src valueobject.PluginSource) (dir, revision string, cleanup func(), err error)
	// FetchMarketplace is Fetch for a marketplace source. A catalog kept in
	// another agent's own format comes back as NusaShell's one-file catalog
	// (repository.PluginCatalogFile). previous are the entries of the copy
	// already stored, whose package checks still hold for an unchanged commit.
	FetchMarketplace(ctx context.Context, src valueobject.PluginSource, previous []valueobject.PluginMarketplaceEntry) (dir, revision string, cleanup func(), err error)
}
