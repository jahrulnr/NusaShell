// Package planusage is the WebUI boundary for cached agent and provider
// subscription-usage readings and their on-demand refresh.
package planusage

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	appplanusage "github.com/jahrulnr/nusashell/application/planusage"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dtransport "github.com/jahrulnr/nusashell/infrastructure/delivery/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Service is the plan-usage surface. *appplanusage.App satisfies it.
type Service interface {
	Readings(ctx context.Context) ([]appplanusage.Reading, error)
	Refresh(ctx context.Context, kind appplanusage.Kind, id string) (appplanusage.Reading, error)
	ProviderIcon(ctx context.Context, id string) (valueobject.Icon, error)
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/usage", s.list)
	api.GET("/usage/provider/:id/icon", s.icon)
	api.POST("/usage/:kind/:id/refresh", s.refresh)
}

type server struct{ svc Service }

func (s *server) list(c *gin.Context) {
	readings, err := s.svc.Readings(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out := make([]dtransport.PlanUsagePayload, 0, len(readings))
	for _, reading := range readings {
		out = append(out, dtransport.MarshalPlanUsage(reading))
	}
	c.JSON(http.StatusOK, gin.H{"readings": out})
}

func (s *server) icon(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	icon, err := s.svc.ProviderIcon(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	// A known provider whose site has no icon is an answer, not a failure.
	if len(icon.Bytes) == 0 {
		c.Status(http.StatusNoContent)
		return
	}
	c.Header("Cache-Control", "private, max-age=86400")
	c.Header("X-Content-Type-Options", "nosniff")
	if icon.MIME == "image/svg+xml" {
		c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	c.Data(http.StatusOK, icon.MIME, icon.Bytes)
}

func (s *server) refresh(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	reading, err := s.svc.Refresh(c.Request.Context(), appplanusage.Kind(c.Param("kind")), id)
	// A subject with no usage meter is still a listed subject: its refresh
	// answers the empty reading, never a 404 that would drop the ring.
	if err != nil && !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, dtransport.MarshalPlanUsage(reading))
}
