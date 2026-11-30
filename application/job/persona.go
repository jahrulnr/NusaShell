package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// RoomPersona answers the persona a room runs, as the model reads it — ""
// when it adds nothing. A room whose persona was deleted runs the default
// one again, and the room says so from then on: the next save stores it.
// Every runtime reads it here, so a harness turn, an agent turn, and the
// context meter agree on what the room runs.
func (d Deps) RoomPersona(ctx context.Context, conv *aggregate.Conversation) (string, error) {
	if d.Personas == nil {
		return "", nil
	}
	p, err := d.Personas.Get(ctx, conv.PersonaID())
	if apperror.As(err).StatusCode() == apperror.StatusNotFound && conv.PersonaID() != aggregate.DefaultPersonaID {
		if err := conv.SetPersona(aggregate.DefaultPersonaID); err != nil {
			return "", err
		}
		p, err = d.Personas.Get(ctx, aggregate.DefaultPersonaID)
	}
	if err != nil {
		return "", err
	}
	return p.Prompt(), nil
}
