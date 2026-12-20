package repository

import (
	"context"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrPluginMarketplaceNotFound reports a package root that holds no
// marketplace manifest — distinct from a manifest that fails to parse.
var ErrPluginMarketplaceNotFound = errors.New("plugin marketplace manifest not found")

// Plugin stores installed plugin identity, origin, and state.
type Plugin interface {
	List(ctx context.Context) ([]*aggregate.Plugin, error)
	Get(ctx context.Context, id valueobject.PluginID) (*aggregate.Plugin, error)
	Save(ctx context.Context, p *aggregate.Plugin) error
	Delete(ctx context.Context, id valueobject.PluginID) error
}

// PluginFiles is the installed packages on disk.
type PluginMarketplace interface {
	List(ctx context.Context) ([]*aggregate.PluginMarketplace, error)
	Get(ctx context.Context, name string) (*aggregate.PluginMarketplace, error)
	Save(ctx context.Context, marketplace *aggregate.PluginMarketplace) error
	Delete(ctx context.Context, name string) error
}

type PluginFiles interface {
	// Read normalizes the package at dir; fallbackName names a manifest-less one.
	Read(ctx context.Context, dir, fallbackName string) (valueobject.PluginManifest, error)
	// Store copies the package at src into the cache for id at version and answers its directory. Atomic: a failed copy leaves nothing.
	Store(ctx context.Context, src string, id valueobject.PluginID, version string) (string, error)
	// Remove deletes id's cached versions, and its data directory unless keepData.
	Remove(ctx context.Context, id valueobject.PluginID, keepData bool) error
	// DataDir is id's persistent data directory, created on demand.
	DataDir(id valueobject.PluginID) (string, error)
	ReadMarketplace(ctx context.Context, dir string, source valueobject.PluginSource) (name string, entries []valueobject.PluginMarketplaceEntry, diags []string, err error)
	StoreMarketplace(ctx context.Context, src, name string) (dir string, err error)
	RemoveMarketplace(ctx context.Context, name string) error
}
