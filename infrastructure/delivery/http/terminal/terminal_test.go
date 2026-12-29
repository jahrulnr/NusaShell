package terminal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// rosterService answers one roster, block included.
type rosterService struct {
	roster *appconversation.TerminalRoster
}

func (s *rosterService) TerminalSessions(context.Context, appconversation.Place) (*appconversation.TerminalRoster, error) {
	return s.roster, nil
}

func (s *rosterService) KillTerminal(context.Context, appconversation.Place, string) error {
	return nil
}

// The list carries the host's workload diagnosis when local commands are
// refused (a browser cannot read the body of a refused WebSocket), and
// leaves the field out while they run.
func TestListCarriesTheWorkloadBlock(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &rosterService{roster: &appconversation.TerminalRoster{
		Sessions: []appconversation.TerminalInfo{},
		Blocked: &dservice.WorkloadBlock{
			Code:     dservice.WorkloadBlockCPUNotDelegated,
			Message:  "systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands.",
			Commands: []string{"sudo systemctl restart user@1000.service"},
			Note:     "The last command restarts user@1000.service.",
		},
	}}
	r := gin.New()
	Register(r.Group("/api"), Deps{Terminals: svc})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/terminal/sessions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	var body struct {
		Data    []appconversation.TerminalInfo `json:"data"`
		Blocked *dservice.WorkloadBlock        `json:"blocked"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Blocked == nil || body.Blocked.Code != dservice.WorkloadBlockCPUNotDelegated || len(body.Blocked.Commands) != 1 {
		t.Fatalf("blocked = %+v, want the diagnosis", body.Blocked)
	}

	svc.roster = &appconversation.TerminalRoster{Sessions: []appconversation.TerminalInfo{}}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/terminal/sessions", nil))
	if body := w.Body.String(); len(body) == 0 || strings.Contains(body, `"blocked"`) {
		t.Fatalf("body = %s, want no blocked field while commands run", body)
	}
}
