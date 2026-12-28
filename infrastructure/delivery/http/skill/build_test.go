package skill

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// buildRouter mounts the skill routes with a Build dep the test scripts.
func buildRouter(t *testing.T, build func(context.Context, appskill.BuildRequest) (string, error)) *gin.Engine {
	return skillRouteFixture(t, func(d *Deps) { d.Build = build })
}

// submitRouter mounts the skill routes with only the Submit dep set.
func submitRouter(t *testing.T, submit func(context.Context, string) (drepo.SkillBuildOutcome, error)) *gin.Engine {
	return skillRouteFixture(t, func(d *Deps) { d.Submit = submit })
}

// skillRouteFixture mounts the skill routes over real stores; set adjusts
// the optional deps the test scripts.
func skillRouteFixture(t *testing.T, set func(*Deps)) *gin.Engine {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := gin.New()
	catalog := reposkill.NewLocal(t.TempDir(), t.TempDir(), t.TempDir(), nil)
	deletions := reposkill.NewDeletionsAt(db, catalog, t.TempDir())
	deps := Deps{
		Catalog:   catalog,
		Ownership: reposkill.NewOwnership(db),
		Proposals: reposkill.NewProposals(db),
		Decisions: reposkill.NewDecisions(db),
		Deletions: deletions,
		Resets:    deletions,
		Writer:    catalog,
		Resources: catalog,
		Folders:   oneWorkspace{},
		Library:   appskill.NewLibraryWrites(deletions),
	}
	set(&deps)
	Register(r.Group("/api"), deps)
	return r
}

func TestStartBuildRoute(t *testing.T) {
	var got appskill.BuildRequest
	r := buildRouter(t, func(_ context.Context, req appskill.BuildRequest) (string, error) {
		got = req
		return "c_build1", nil
	})
	w := post(t, r, "/api/skill-builds", `{"topic":"convert tables","brief":"why","project":"p_ref"}`)
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	var body struct {
		ConversationID string `json:"conversationId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.ConversationID != "c_build1" {
		t.Fatalf("conversationId = %q", body.ConversationID)
	}
	if got.Topic != "convert tables" || got.Brief != "why" || got.Project != "p_ref" || got.Source != "owner" {
		t.Fatalf("request = %+v", got)
	}
}

func TestStartBuildRouteErrors(t *testing.T) {
	bad := buildRouter(t, func(context.Context, appskill.BuildRequest) (string, error) {
		return "", apperror.New(400, "a build topic is one line of at most 200 characters", nil)
	})
	if w := post(t, bad, "/api/skill-builds", `{"topic":""}`); w.Code != http.StatusBadRequest {
		t.Fatalf("empty topic status = %d", w.Code)
	}

	busy := buildRouter(t, func(context.Context, appskill.BuildRequest) (string, error) {
		return "", apperror.NewCoded(409, "busy", "a skill build is already running in room c_first", nil)
	})
	w := post(t, busy, "/api/skill-builds", `{"topic":"t"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "busy") {
		t.Fatalf("busy status = %d body = %s", w.Code, w.Body)
	}
}

// Without the Build port the route is simply not mounted.
func TestStartBuildRouteUnwired(t *testing.T) {
	r := buildRouter(t, nil)
	if w := post(t, r, "/api/skill-builds", `{"topic":"t"}`); w.Code != http.StatusNotFound {
		t.Fatalf("unwired route status = %d, want 404", w.Code)
	}
}
