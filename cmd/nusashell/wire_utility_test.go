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
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// The utility seam answers the configured models.utility role and refuses
// with a 409 while none is assigned — before any provider is resolved, so
// a caller can never reach the room's model or any other provider through
// it. This test drives the seam over a real composed engine and a
// counting upstream.
func TestUtilityCannotReachTheRoomModel(t *testing.T) {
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
	eng := composeTest(t, cfg, secrets, "", t.TempDir(), testCredentials{})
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

	utility := appconversation.TextCall{Task: enum.TextTaskCommitMessage, ConversationID: "room", User: "user"}
	_, err = eng.conversations.RunText(t.Context(), utility)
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
	answer, err := eng.conversations.RunText(t.Context(), utility)
	if err != nil {
		t.Fatal(err)
	}
	got := answer.Text
	if got != "pong" || hits.Load() != 1 {
		t.Fatalf("assigned utility = %q after %d calls, want pong after 1", got, hits.Load())
	}
}
