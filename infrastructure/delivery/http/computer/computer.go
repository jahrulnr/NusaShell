// Package computer serves the computer-use surface: install status, the
// install/remove verbs, and the permissions request. Progress rides the
// WebSocket as computer.install frames.
package computer

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	appcomputer "github.com/jahrulnr/nusashell/application/computer"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the computer-use surface. *appcomputer.App satisfies it.
type Service interface {
	Status(ctx context.Context) (appcomputer.Status, error)
	Install(ctx context.Context) error
	Remove(ctx context.Context) error
	RequestPermissions(ctx context.Context) (appcomputer.Readiness, error)
}

// Register mounts the computer-use routes under /api. A nil service
// registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/computer", s.status)
	api.POST("/computer/install", s.install)
	api.DELETE("/computer", s.remove)
	api.POST("/computer/permissions", s.permissions)
}

type server struct{ svc Service }

// status answers GET /api/computer — the whole surface in one document.
func (s *server) status(c *gin.Context) {
	out, err := s.svc.Status(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// install starts the Optimus download in the background and answers
// 202 — progress rides the WebSocket as computer.install frames. A host
// missing a prerequisite is refused with 412 and the requirement the
// owner must complete; nothing was scheduled or downloaded.
func (s *server) install(c *gin.Context) {
	if err := s.svc.Install(c.Request.Context()); err != nil {
		if req, ok := errors.AsType[*dservice.ComputerInstallRequirement](err); ok {
			transport.RespondError(c, apperror.NewCodedExtra(http.StatusPreconditionFailed,
				"computer_install_requirements",
				"Complete this requirement on the machine running NusaShell, then check again.",
				map[string]any{"requirement": req}, err))
			return
		}
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{})
}

// remove deletes the install and turns computer.enabled off; 409 while
// an install runs.
func (s *server) remove(c *gin.Context) {
	if err := s.svc.Remove(c.Request.Context()); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// permissions asks Optimus to request the OS permissions the desktop
// needs and answers the readiness object; 409 while the server is not
// connected.
func (s *server) permissions(c *gin.Context) {
	out, err := s.svc.RequestPermissions(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
