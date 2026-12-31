package http

import (
	"cmp"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
)

// slowRequestAfter is how long a request may take before the server logs it.
// A handler waiting on a blocked resource — a lock, the database, a stalled
// disk — is then named in the server log with its route and elapsed time:
// the record a stall leaves behind. A var so a test can shorten it.
var slowRequestAfter = 3 * time.Second

// slowRequests logs one WARN for a request the server answered late. It
// wraps the whole chain, so a request delayed by any middleware is timed
// too.
func slowRequests() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		elapsed := time.Since(start)
		if elapsed < slowRequestAfter {
			return
		}
		slog.Warn("slow request",
			"method", c.Request.Method,
			"path", cmp.Or(c.FullPath(), c.Request.URL.Path),
			"status", c.Writer.Status(),
			"elapsed", elapsed.Round(time.Millisecond))
	}
}
