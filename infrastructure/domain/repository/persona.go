package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// Persona stores personas. The built-in ones always exist: until the owner
// rewrites one it reads as it ships, and deleting the owner's rewrite
// returns it to that. A missing id is not found, with a stable identity.
type Persona interface {
	// List returns every persona: the built-in ones in shipped order, then
	// the owner's by creation.
	List(ctx context.Context) ([]*aggregate.Persona, error)
	// Get loads one persona.
	Get(ctx context.Context, id string) (*aggregate.Persona, error)
	// Save writes a persona. readAt is the updatedAt the caller's edit was
	// based on (zero for a new one); when the stored one differs the write is
	// refused with aggregate.ErrPersonaChanged.
	Save(ctx context.Context, p *aggregate.Persona, readAt time.Time) error
	// Delete removes the stored record: an owner-made persona is gone, a
	// built-in one reads as shipped again. Not found when nothing is stored.
	Delete(ctx context.Context, id string) error
}
