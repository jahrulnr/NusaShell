// Package boss is the WebUI boundary for NusaBoss, the resident assistant:
// its state, a heartbeat on demand, and events a local producer submits.
package boss

import (
	"context"

	"github.com/gin-gonic/gin"

	appboss "github.com/jahrulnr/nusashell/application/boss"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the NusaBoss use case. *appboss.App satisfies it.
type Service interface {
	Status() appboss.Status
	Heartbeat(ctx context.Context) (string, error)
	Emit(ctx context.Context, ev valueobject.SystemEvent, body string) (string, error)
	Resolve(key string)
	WatcherCatalog() []appboss.WatcherCheck
	Watchers() []appboss.WatcherView
	Watcher(ref string) (appboss.WatcherView, error)
	AddWatcher(ctx context.Context, in appboss.WatcherInput) (appboss.WatcherView, error)
	UpdateWatcher(ctx context.Context, ref string, in appboss.WatcherInput) (appboss.WatcherView, error)
	DeleteWatcher(ctx context.Context, ref string) error
	RunWatcher(ctx context.Context, ref string) (appboss.WatcherView, error)
	Enabled() bool
	DismissDelivery(ctx context.Context, id string) error
}

type eventBody struct {
	Key      string `json:"key"`
	Source   string `json:"source"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	// Resolved closes the incident named by key instead of reporting one.
	Resolved bool `json:"resolved"`
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/boss", func(c *gin.Context) { c.JSON(200, svc.Status()) })
	api.POST("/boss/heartbeat", func(c *gin.Context) {
		if !svc.Enabled() {
			transport.RespondError(c, apperror.New(409, "NusaBoss is off", nil))
			return
		}
		delivery, err := svc.Heartbeat(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"delivery": delivery, "status": svc.Status()})
	})
	// Watchers: the code-declared catalog must precede the :ref route.
	api.GET("/boss/watchers/catalog", func(c *gin.Context) { c.JSON(200, gin.H{"data": svc.WatcherCatalog()}) })
	api.GET("/boss/watchers", func(c *gin.Context) { c.JSON(200, gin.H{"data": svc.Watchers()}) })
	api.GET("/boss/watchers/:ref", func(c *gin.Context) {
		v, err := svc.Watcher(c.Param("ref"))
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.POST("/boss/watchers", func(c *gin.Context) {
		var in appboss.WatcherInput
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.AddWatcher(c.Request.Context(), in)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(201, v)
	})
	api.PATCH("/boss/watchers/:ref", func(c *gin.Context) {
		var in appboss.WatcherInput
		if !transport.DecodeJSON(c, &in) {
			return
		}
		v, err := svc.UpdateWatcher(c.Request.Context(), c.Param("ref"), in)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.DELETE("/boss/watchers/:ref", func(c *gin.Context) {
		if err := svc.DeleteWatcher(c.Request.Context(), c.Param("ref")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
	api.POST("/boss/watchers/:ref/run", func(c *gin.Context) {
		v, err := svc.RunWatcher(c.Request.Context(), c.Param("ref"))
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, v)
	})
	api.POST("/boss/deliveries/:id/dismiss", func(c *gin.Context) {
		if err := svc.DismissDelivery(c.Request.Context(), c.Param("id")); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	})
	// A local producer — the owner's own script, a monitor — reports an
	// event. Its source names it; "heartbeat" is the scheduler's alone.
	api.POST("/boss/events", func(c *gin.Context) {
		if !svc.Enabled() {
			transport.RespondError(c, apperror.New(409, "NusaBoss is off", nil))
			return
		}
		var in eventBody
		if err := c.ShouldBindJSON(&in); err != nil {
			transport.RespondError(c, apperror.New(400, "invalid event", err))
			return
		}
		if in.Resolved {
			if in.Key == "" {
				transport.RespondError(c, apperror.New(400, "resolving needs the incident key", nil))
				return
			}
			svc.Resolve(in.Key)
			c.JSON(200, gin.H{"delivery": "resolved"})
			return
		}
		ev := valueobject.NewSystemEvent(in.Key, in.Source, enum.ParseEventSeverity(in.Severity), in.Title)
		if !ev.Set() || ev.Source == valueobject.EventSourceHeartbeat {
			transport.RespondError(c, apperror.New(400, "an event needs a source other than heartbeat", nil))
			return
		}
		if ev.Title == "" {
			transport.RespondError(c, apperror.New(400, "an event needs a title", nil))
			return
		}
		if ev.Key == "" {
			ev.Key = ev.Source
		}
		delivery, err := svc.Emit(c.Request.Context(), ev, in.Body)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(202, gin.H{"delivery": delivery})
	})
}
