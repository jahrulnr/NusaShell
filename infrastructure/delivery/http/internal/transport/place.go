package transport

import (
	"strings"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Place reads where the owner is working from the query: a room, or a
// draft's project, workspace, SSH target and opened browser. A malformed id
// is answered here and ok is false.
func Place(c *gin.Context) (appconversation.Place, bool) {
	p := appconversation.Place{
		ConversationID: strings.TrimSpace(c.Query("conversationId")),
		ProjectID:      strings.TrimSpace(c.Query("projectId")),
		Workspace:      strings.TrimSpace(c.Query("workspace")),
		TargetID:       strings.TrimSpace(c.Query("environmentTargetId")),
		BrowserID:      strings.TrimSpace(c.Query("browserId")),
	}
	for _, id := range []string{p.ConversationID, p.ProjectID, p.TargetID, p.BrowserID} {
		if id == "" {
			continue
		}
		if err := valueobject.ValidID(id); err != nil {
			RespondError(c, apperror.New(400, "invalid id", err))
			return p, false
		}
	}
	return p, true
}
