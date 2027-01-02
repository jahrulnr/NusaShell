// Package combo is the WebUI boundary for model combos.
package combo

import (
	"context"

	"github.com/gin-gonic/gin"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// Service is the combo use case. *appcombo.App satisfies it.
type Service interface {
	List(ctx context.Context) ([]appcombo.View, error)
	Create(ctx context.Context, in appcombo.Input) (appcombo.View, error)
	Update(ctx context.Context, id string, in appcombo.Input) (appcombo.View, error)
	Delete(ctx context.Context, id string) error
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/combos", func(c *gin.Context) {
		v, err := svc.List(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": v})
	})
	api.POST("/combos", func(c *gin.Context) {
		var in appcombo.Input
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
	api.PUT("/combos/:id", func(c *gin.Context) {
		var in appcombo.Input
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
	api.DELETE("/combos/:id", func(c *gin.Context) {
		if err := svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
}
