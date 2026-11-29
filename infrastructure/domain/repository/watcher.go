package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// WatcherRepository keeps NusaBoss's watchers — their definition and where
// each stood after its last run — as one collection.
type WatcherRepository interface {
	List(ctx context.Context) ([]*aggregate.Watcher, error)
	// Save replaces the whole collection atomically.
	Save(ctx context.Context, all []*aggregate.Watcher) error
}
