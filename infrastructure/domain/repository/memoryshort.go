package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// ShortMemories keeps the owner's short memory: at most
// aggregate.ShortMemoryMaxTopics rows.
type ShortMemories interface {
	// Load answers the whole set. An empty table is an empty set, not an error.
	Load(ctx context.Context) (*aggregate.ShortMemory, error)
	// Save replaces the whole set in one transaction: rows not in the
	// aggregate are deleted, the rest are upserted.
	Save(ctx context.Context, s *aggregate.ShortMemory) error
	// Forget deletes one topic; it answers false when the topic is gone.
	Forget(ctx context.Context, id string) (bool, error)
}
