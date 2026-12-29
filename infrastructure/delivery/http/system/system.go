// Package system is the server lifecycle boundary — the liveness endpoint
// and the owner-initiated shutdown.
package system

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// Deps wires the lifecycle surface; Shutdown is optional — nil leaves the
// stop route unregistered.
type Deps struct {
	// Shutdown begins the process's one shutdown sequence and returns:
	// the drain reaches the listener only after the earlier phases, so
	// the answer lands before the socket closes.
	Shutdown func()
}

// Register mounts this boundary's routes under /api.
func Register(api *gin.RouterGroup, d Deps) {
	api.GET("/health", health)
	if d.Shutdown != nil {
		s := &server{shutdown: d.Shutdown}
		api.POST("/system/stop", s.stop)
	}
}

type server struct {
	shutdown func()
}

func health(c *gin.Context) {
	c.JSON(200, struct {
		Status string `json:"status"`
	}{Status: "ok"})
}

// stop answers POST /api/system/stop: the shutdown is already running by
// the time the 202 leaves, so a caller that retries meets a closing
// listener, not a second sequence.
func (s *server) stop(c *gin.Context) {
	s.shutdown()
	c.JSON(http.StatusAccepted, struct {
		Stopping bool `json:"stopping"`
	}{Stopping: true})
}
