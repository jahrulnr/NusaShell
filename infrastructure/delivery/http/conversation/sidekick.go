package conversation

import (
	"context"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// SidekickStopper cancels a lead room's attached sidekick turn for the
// room's owner — the control use case's owner-facing stop, which answers
// the contract's 404 for a stale link and 409 for a sidekick that is no
// longer working. Nil leaves the route unregistered.
// *appcontrol.App satisfies it.
type SidekickStopper interface {
	StopSidekick(ctx context.Context, leadID, sidekickID string) error
}

// stopSidekick answers the owner's stop of one sidekick room: the lead is
// the path's room, the sidekick the exact id the caller's row named, so a
// stale row can never stop a replacement. 204 once the cancel is accepted.
func (s *server) stopSidekick(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	if err := s.sidekickStops.StopSidekick(c.Request.Context(), id, c.Param("sidekickId")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}
