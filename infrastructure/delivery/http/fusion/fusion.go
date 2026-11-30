// Package fusion is the WebUI boundary for fusions.
package fusion

import (
	"context"

	"github.com/gin-gonic/gin"

	appfusion "github.com/jahrulnr/nusashell/application/fusion"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// Service is the fusion use case. *appfusion.App satisfies it.
type Service interface {
	List(ctx context.Context) ([]appfusion.View, error)
	Create(ctx context.Context, in appfusion.Input) (appfusion.View, error)
	Update(ctx context.Context, id string, in appfusion.Input) (appfusion.View, error)
	Delete(ctx context.Context, id string) error
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/fusions", func(c *gin.Context) {
		v, err := svc.List(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": v})
	})
	api.POST("/fusions", func(c *gin.Context) {
		var in appfusion.Input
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
	api.PUT("/fusions/:id", func(c *gin.Context) {
		var in appfusion.Input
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
	api.DELETE("/fusions/:id", func(c *gin.Context) {
		if err := svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
}
