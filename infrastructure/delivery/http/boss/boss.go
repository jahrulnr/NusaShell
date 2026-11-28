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
		delivery, err := svc.Heartbeat(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, gin.H{"delivery": delivery, "status": svc.Status()})
	})
	// A local producer — the owner's own script, a monitor — reports an
	// event. Its source names it; "heartbeat" is the scheduler's alone.
	api.POST("/boss/events", func(c *gin.Context) {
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
