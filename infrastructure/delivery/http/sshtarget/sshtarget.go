// Package sshtarget is the WebUI boundary for the machines threads run on
// over SSH.
package sshtarget

import (
	"context"

	"github.com/gin-gonic/gin"

	appsshtarget "github.com/jahrulnr/nusashell/application/sshtarget"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// Service is the SSH target use case. *appsshtarget.App satisfies it.
type Service interface {
	List(ctx context.Context) ([]appsshtarget.View, error)
	Create(ctx context.Context, in appsshtarget.Input) (appsshtarget.View, error)
	Update(ctx context.Context, id string, in appsshtarget.Input) (appsshtarget.View, error)
	Delete(ctx context.Context, id string) error
	Check(ctx context.Context, id string) (appsshtarget.Check, error)
	Trust(ctx context.Context, id, fingerprint string) (appsshtarget.Check, error)
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/ssh-targets", func(c *gin.Context) {
		v, err := svc.List(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": v})
	})
	api.POST("/ssh-targets", func(c *gin.Context) {
		var in appsshtarget.Input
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
	api.PUT("/ssh-targets/:id", func(c *gin.Context) {
		var in appsshtarget.Input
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
	api.DELETE("/ssh-targets/:id", func(c *gin.Context) {
		if err := svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
	api.POST("/ssh-targets/:id/check", func(c *gin.Context) {
		v, err := svc.Check(c.Request.Context(), c.Param("id"))
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.POST("/ssh-targets/:id/trust", func(c *gin.Context) {
		var in struct {
			Fingerprint string `json:"fingerprint"`
		}
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.Trust(c.Request.Context(), c.Param("id"), in.Fingerprint)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
}
