package conversation

import (
	"context"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// SideStopper cancels a lead room's attached side turn for the room's
// owner — the control use case's owner-facing stop, which answers the
// contract's 404 for a stale link and 409 for a side that is no longer
// working. Nil leaves the route unregistered.
// *appcontrol.App satisfies it.
type SideStopper interface {
	StopSide(ctx context.Context, leadID, sideID string) error
}

// stopSide answers the owner's stop of one side room: the lead is the
// path's room, the side the exact id the caller's row named, so a stale
// row can never stop a replacement. 204 once the cancel is accepted.
func (s *server) stopSide(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	if err := s.sideStops.StopSide(c.Request.Context(), id, c.Param("sideId")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}
