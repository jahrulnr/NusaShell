// Package persona is the WebUI boundary for personas.
package persona

import (
	"context"

	"github.com/gin-gonic/gin"

	apppersona "github.com/jahrulnr/nusashell/application/persona"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// Service is the persona use case. *apppersona.App satisfies it.
type Service interface {
	List(ctx context.Context) ([]apppersona.View, error)
	Create(ctx context.Context, in apppersona.Input) (apppersona.View, error)
	Update(ctx context.Context, id string, in apppersona.Input) (apppersona.View, error)
	Delete(ctx context.Context, id string) error
	Reset(ctx context.Context, id string) (apppersona.View, error)
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/personas", func(c *gin.Context) {
		v, err := svc.List(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": v})
	})
	api.POST("/personas", func(c *gin.Context) {
		var in apppersona.Input
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.Create(c.Request.Context(), in)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(201, v)
	})
	api.PUT("/personas/:id", func(c *gin.Context) {
		var in apppersona.Input
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.Update(c.Request.Context(), c.Param("id"), in)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.DELETE("/personas/:id", func(c *gin.Context) {
		if err := svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
	api.POST("/personas/:id/reset", func(c *gin.Context) {
		v, err := svc.Reset(c.Request.Context(), c.Param("id"))
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
}
