package conversation

import (
	"context"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// ExecSessionSurface is what the room's agent runs on the machine and the
// owner can stop: the exec_session processes, which outlive their turn and are
// listed here, and the one command a live turn is waiting on. Nil leaves its
// routes unregistered.
// *appconversation.ConversationApp satisfies it.
type ExecSessionSurface interface {
	LiveExecSessions(ctx context.Context, convID string) ([]dservice.LiveExecSession, error)
	StopExecSession(ctx context.Context, convID string, id int) error
	StopCommand(ctx context.Context, convID, callID string) error
}

// stopCommand ends the running command a live tool row shows, by its call id.
// The id is a provider's own string, so it travels in the body, never in the
// path. 404 means the command is not running any more.
func (s *server) stopCommand(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var in struct {
		CallID string `json:"callId"`
	}
	if !transport.DecodeJSON(c, &in) {
		return
	}
	if in.CallID == "" {
		transport.WriteProblem(c, 400, "invalid_argument", "callId is required")
		return
	}
	if err := s.execSessions.StopCommand(c.Request.Context(), id, in.CallID); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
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
