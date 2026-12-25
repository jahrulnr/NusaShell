package conversation

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// HelloSurface is the first-run proof call: one connected model or agent
// answers with its first words, so the wizard can tell a working pick
// from a catalog entry. *appconversation.ConversationApp satisfies it.
type HelloSurface interface {
	Hello(ctx context.Context, in appconversation.HelloInput) (appconversation.HelloResult, error)
}

// sayHello answers POST /api/hello with body {providerId, agentId,
// modelId, language}. The request context drives the call — an abandoned
// request cancels it, and the application's own 90 s budget bounds it.
func (s *server) sayHello(c *gin.Context) {
	var body struct {
		ProviderID string `json:"providerId"`
		AgentID    string `json:"agentId"`
		ModelID    string `json:"modelId"`
		Language   string `json:"language"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	res, err := s.hello.Hello(c.Request.Context(), appconversation.HelloInput{
		ProviderID: body.ProviderID, AgentID: body.AgentID, ModelID: body.ModelID, Language: body.Language,
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"reply": res.Reply, "latencyMs": res.Latency.Milliseconds()})
}
