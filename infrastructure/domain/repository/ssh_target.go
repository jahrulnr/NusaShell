package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// SSHTargets stores the saved SSH execution targets conversation
// environment bindings point at. A missing id is not found, reported
// with a stable error identity. Update writes the configurable fields
// only — the endpoint columns are never rewritten, so a stored target's
// host, port, and username cannot drift under rooms that reference it.
type SSHTargets interface {
	// Create inserts a new target; a conflict when the id exists.
	Create(ctx context.Context, t aggregate.SSHTarget) error
	// Get loads one target.
	Get(ctx context.Context, id string) (aggregate.SSHTarget, error)
	// List returns every target ordered by name, then id.
	List(ctx context.Context) ([]aggregate.SSHTarget, error)
	// Update replaces a target's configurable fields; not found when the
	// id is absent or its stored endpoint no longer matches the target's.
	Update(ctx context.Context, t aggregate.SSHTarget) error
	// Delete removes a target; not found when absent.
	Delete(ctx context.Context, id string) error
}
