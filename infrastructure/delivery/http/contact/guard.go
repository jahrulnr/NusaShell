package contact

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	apptelemetry "github.com/jahrulnr/nusashell/application/telemetry"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// GuardService is the guard audit read the owner checks decisions
// through (ADR-0015 §4). *appguard.App satisfies it.
type GuardService interface {
	Decisions(ctx context.Context, q drepo.GuardAuditQuery) ([]valueobject.GuardRecord, error)
}

// RegisterGuard mounts the guard audit route under /api. A nil service
// registers nothing.
func RegisterGuard(api *gin.RouterGroup, svc GuardService) {
	if svc == nil {
		return
	}
	api.GET("/guard-decisions", func(c *gin.Context) {
		q := drepo.GuardAuditQuery{ContactID: c.Query("contact")}
		// The page's shared range: the same `range` name every telemetry
		// tab sends, resolved by the same function, so a guard listing
		// never invents a second range format.
		span, _, rerr := apptelemetry.RangeWindow(c.Query("range"))
		if rerr != nil {
			transport.RespondError(c, rerr)
			return
		}
		// To is exclusive; the current millisecond counts as inside the
		// window so a decision written just now is not filtered out.
		now := time.Now()
		q.From, q.To = now.Add(-span), now.Add(time.Millisecond)
		if raw := c.Query("checkpoint"); raw != "" {
			checkpoint, ok := enum.ParseGuardCheckpoint(raw)
			if !ok {
				transport.RespondError(c, apperror.New(400, "checkpoint must be input, tool or reply", nil))
				return
			}
			q.Checkpoint = checkpoint
		}
		if raw := c.Query("verdict"); raw != "" {
			verdict, ok := enum.ParseGuardVerdict(raw)
			if !ok {
				transport.RespondError(c, apperror.New(400, "verdict must be allow or deny", nil))
				return
			}
			q.Verdict = verdict
		}
		if raw := c.Query("before"); raw != "" {
			before, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				transport.RespondError(c, apperror.New(400, "before must be an RFC3339 timestamp", err))
				return
			}
			q.Before = before
		}
		if raw := c.Query("limit"); raw != "" {
			limit, err := strconv.Atoi(raw)
			if err != nil || limit < 1 {
				transport.RespondError(c, apperror.New(400, "limit must be a positive integer", nil))
				return
			}
			q.Limit = limit
		}
		decisions, err := svc.Decisions(c.Request.Context(), q)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		if decisions == nil {
			decisions = []valueobject.GuardRecord{}
		}
		c.JSON(http.StatusOK, gin.H{"decisions": decisions})
	})
}
