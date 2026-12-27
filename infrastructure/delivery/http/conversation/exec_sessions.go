package conversation

import (
	"context"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// ExecSessionSurface is the room's live agent background work — the
// exec_session processes still running after their turn ended, which the
// owner lists and stops. Nil leaves its routes unregistered.
// *appconversation.ConversationApp satisfies it.
type ExecSessionSurface interface {
	LiveExecSessions(ctx context.Context, convID string) ([]dservice.LiveExecSession, error)
	StopExecSession(ctx context.Context, convID string, id int) error
}

// listExecSessions answers the room's live sessions — the rows a surface
// shows and the ids its stop addresses. The list is in-memory only: a
// server restart empties it.
func (s *server) listExecSessions(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	items, err := s.execSessions.LiveExecSessions(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if items == nil {
		items = []dservice.LiveExecSession{}
	}
	c.JSON(200, struct {
		Items []dservice.LiveExecSession `json:"items"`
	}{Items: items})
}

// stopExecSession ends one live session's process tree for the room's
// owner. The use case's errors carry the contract: 404 when nothing live
// answers the id, 500 when the kill failed and the session stays live.
func (s *server) stopExecSession(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	sid, err := strconv.Atoi(c.Param("sessionId"))
	if err != nil || sid < 1 {
		transport.WriteProblem(c, 400, "invalid_argument", "invalid session id")
		return
	}
	if err := s.execSessions.StopExecSession(c.Request.Context(), id, sid); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}
