// Package terminal is the owner-terminal REST boundary: the pane's
// session list and the kill action. The live stream itself is the
// WebSocket in delivery/websocket.
package terminal

import (
	"context"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Service is the registry surface the pane reads and drives.
// *appconversation.ConversationApp satisfies it.
type Service interface {
	TerminalSessions(ctx context.Context, p appconversation.Place) (*appconversation.TerminalRoster, error)
	KillTerminal(ctx context.Context, p appconversation.Place, id string) error
}

// Deps wires the use case; Terminals is optional — nil leaves the
// boundary unregistered.
type Deps struct {
	Terminals Service
}

// Register mounts this boundary's routes under /api.
func Register(api *gin.RouterGroup, d Deps) {
	if d.Terminals == nil {
		return
	}
	s := &server{terminals: d.Terminals}
	api.GET("/terminal/sessions", s.list)
	api.DELETE("/terminal/sessions/:id", s.kill)
}

type server struct {
	terminals Service
}

// list answers the place's sessions — live and exited — for the tab
// strip. The place comes from the query like every draft-aware read.
func (s *server) list(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	roster, err := s.terminals.TerminalSessions(c.Request.Context(), p)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, struct {
		Data      []appconversation.TerminalInfo `json:"data"`
		PlaceUsed int                            `json:"placeUsed"`
		PlaceMax  int                            `json:"placeMax"`
		TotalUsed int                            `json:"totalUsed"`
		TotalMax  int                            `json:"totalMax"`
		Blocked   *dservice.WorkloadBlock        `json:"blocked,omitempty"`
	}{
		Data:      roster.Sessions,
		PlaceUsed: roster.PlaceUsed, PlaceMax: roster.PlaceMax,
		TotalUsed: roster.TotalUsed, TotalMax: roster.TotalMax,
		Blocked: roster.Blocked,
	})
}

// kill ends one session; every attached viewer sees the exit.
func (s *server) kill(c *gin.Context) {
	p, ok := transport.Place(c)
	if !ok {
		return
	}
	if err := s.terminals.KillTerminal(c.Request.Context(), p, c.Param("id")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}
