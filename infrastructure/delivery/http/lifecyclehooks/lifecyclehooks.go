// Package lifecyclehooks is the WebUI boundary of Settings → Hooks
// (ADR-0023): the owner reads the hook file with each hook's last run, and
// saves the whole text back. /api/hooks belongs to the automations' webhook;
// this boundary lives at /api/lifecycle-hooks.
package lifecyclehooks

import (
	"context"

	"github.com/gin-gonic/gin"

	apphooks "github.com/jahrulnr/nusashell/application/hooks"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// Service is the lifecycle-hooks settings use case. *apphooks.App satisfies
// it.
type Service interface {
	Status(ctx context.Context) (apphooks.Status, error)
	Save(ctx context.Context, text, revision string) (apphooks.Status, error)
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/lifecycle-hooks", s.status)
	api.PUT("/lifecycle-hooks", s.save)
}

type server struct{ svc Service }

func (s *server) status(c *gin.Context) {
	st, err := s.svc.Status(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, st)
}

// save takes {"text": "...", "revision": "..."}: the owner's whole file
// exactly as sent, and the revision they read. Invalid text answers 400
// hooks_invalid with the problem beside detail and nothing written; a stale
// revision answers 409 hooks_changed.
func (s *server) save(c *gin.Context) {
	var body struct {
		Text     string `json:"text"`
		Revision string `json:"revision"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	st, err := s.svc.Save(c.Request.Context(), body.Text, body.Revision)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, st)
}
