// Package enhance is the WebUI boundary for rewriting one of the owner's
// instruction texts with the utility model. It parses and renders only —
// the rewrite rule and the field limits live in the use case and the
// domain. *appenhance.App satisfies Service.
package enhance

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Service is the enhance use case.
type Service interface {
	Enhance(ctx context.Context, kind enum.EnhanceKind, text, name, projectID string) (string, error)
}

// Register mounts the route under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.POST("/enhance", post(svc))
}

func post(svc Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			Kind      string `json:"kind"`
			Text      string `json:"text"`
			Name      string `json:"name"`
			ProjectID string `json:"projectId"`
		}
		if !transport.DecodeJSON(c, &body) {
			return
		}
		kind, ok := enum.ParseEnhanceKind(body.Kind)
		if !ok {
			transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "unknown instruction kind")
			return
		}
		text, err := svc.Enhance(c.Request.Context(), kind, body.Text, body.Name, body.ProjectID)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"text": text})
	}
}
