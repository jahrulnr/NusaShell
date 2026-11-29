// Package profile is the WebUI boundary for the owner's profile: user.md and
// soul.md.
package profile

import (
	"context"

	"github.com/gin-gonic/gin"

	appprofile "github.com/jahrulnr/nusashell/application/profile"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the profile use case. *appprofile.App satisfies it.
type Service interface {
	Get(ctx context.Context) (appprofile.View, error)
	Update(ctx context.Context, e appprofile.Edit) (appprofile.View, error)
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/profile", func(c *gin.Context) {
		v, err := svc.Get(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.PUT("/profile", func(c *gin.Context) {
		var e appprofile.Edit
		if err := c.ShouldBindJSON(&e); err != nil {
			transport.RespondError(c, apperror.New(400, "invalid profile", err))
			return
		}
		v, err := svc.Update(c.Request.Context(), e)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
}
