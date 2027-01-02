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

// PluginRegistry asks a marketplace that is a service. market is the
// registry's own source, with no package.
type PluginRegistry interface {
	// Browse answers one page, each entry at its newest release.
	Browse(ctx context.Context, market valueobject.PluginSource, q valueobject.RegistryQuery) (valueobject.RegistryPage, error)
	// Release answers the package ref names at version, "" for the newest, with
	// its scan read now and its source pinned. A release the registry no longer
	// hands out comes back not installable with the reason; a package it does
	// not know is an apperror 404.
	Release(ctx context.Context, market valueobject.PluginSource, ref, version string) (valueobject.PluginMarketplaceEntry, error)
}
