// Package feedback is the WebUI boundary for rating an assistant reply:
// like or dislike, with an optional reason the nightly memory pass reads.
// It parses and renders only — the rateable rule and the stored shape
// live in the domain and the use case.
// *appconversation.ConversationApp satisfies Service.
package feedback

import (
	"context"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the feedback use case.
type Service interface {
	RateMessage(ctx context.Context, convID, msgID, verdict, reason string) (valueobject.MessageFeedback, error)
	ClearMessageFeedback(ctx context.Context, convID, msgID string) error
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.PUT("/conversations/:id/messages/:messageId/feedback", put(svc))
	api.DELETE("/conversations/:id/messages/:messageId/feedback", del(svc))
}

// ratingDTO is the stored rating as the wire carries it.
type ratingDTO struct {
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
	UpdatedAt int64  `json:"updatedAt"`
}

func put(svc Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		convID, ok := transport.PathID(c)
		if !ok {
			return
		}
		msgID, ok := messageIDParam(c)
		if !ok {
			return
		}
		var body struct {
			Verdict string `json:"verdict"`
			Reason  string `json:"reason"`
		}
		if !transport.DecodeJSON(c, &body) {
			return
		}
		fb, err := svc.RateMessage(c.Request.Context(), convID, msgID, body.Verdict, body.Reason)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(200, ratingDTO{
			Verdict:   fb.Verdict().String(),
			Reason:    fb.Reason(),
			UpdatedAt: fb.UpdatedAt().UnixMilli(),
		})
	}
}

func del(svc Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		convID, ok := transport.PathID(c)
		if !ok {
			return
		}
		msgID, ok := messageIDParam(c)
		if !ok {
			return
		}
		if err := svc.ClearMessageFeedback(c.Request.Context(), convID, msgID); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	}
}

// messageIDParam reads the :messageId segment under the same path-safe
// rule the conversation id gets.
func messageIDParam(c *gin.Context) (string, bool) {
	msgID := c.Param("messageId")
	if err := valueobject.ValidID(msgID); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid message id", err))
		return "", false
	}
	return msgID, true
}
