package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// The skill-improvement pass wires CandidateDeps.Generate to the
// conversation app's utility seam (wire_skill_suggest.go). With no
// models.utility assigned — the default — that seam is a 409 before any
// provider is resolved, so the pass cannot reach the room's model or any
// other provider. This test drives the same Generate value the surface
// installs, over a real composed engine and a counting upstream.
func TestSkillImprovementGenerateCannotReachTheRoomModel(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	t.Cleanup(srv.Close)

	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	eng, err := compose(cfg, secrets, "", t.TempDir(), testCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		eng.conversations.Shutdown(context.Background())
		eng.logger.Close()
	})

	prov, err := aggregate.NewProvider("gw1", "stub", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	if err := eng.providerRepo.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}

	// The closure serve.go installs reads live config on every use and
	// answers empty while models.utility is unassigned — the shape under
	// test, over this engine's own config defaults.
	eng.conversations.UseUtility(func() appconversation.UtilityRole {
		c := config.NewConfig()
		if !c.Models.Utility.Assigned() {
			return appconversation.UtilityRole{}
		}
		return appconversation.UtilityRole{Provider: c.Models.Utility.Provider, Model: c.Models.Utility.Model}
	})
	deps := appskill.CandidateDeps{Generate: eng.conversations.Utility}
	if deps.Generate == nil {
		t.Fatal("the skill-improvement surface has no Generate")
	}

	_, err = deps.Generate(t.Context(), "room", "system", "user")
	ae, ok := errors.AsType[apperror.IAppError](err)
	if !ok || ae.StatusCode() != 409 {
		t.Fatalf("skill-improvement Generate without models.utility = %v, want the 409", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("provider calls = %d — the pass reached a model with no utility assigned", hits.Load())
	}

	// Control: the same seam does reach its provider once assigned, so the
	// zero above is the refusal, not a dead wire.
	eng.conversations.UseUtility(func() appconversation.UtilityRole { return appconversation.UtilityRole{Provider: "gw1", Model: "m1"} })
	got, err := deps.Generate(t.Context(), "room", "system", "user")
	if err != nil {
		t.Fatal(err)
	}
	if got != "pong" || hits.Load() != 1 {
		t.Fatalf("assigned utility = %q after %d calls, want pong after 1", got, hits.Load())
	}
}
