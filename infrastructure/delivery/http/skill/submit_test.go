package skill

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func submitPost(t *testing.T, r *gin.Engine, id string) *httptest.ResponseRecorder {
	t.Helper()
	return post(t, r, "/api/skill-builds/"+id+"/submit", "")
}

// The route answers the outcome the resubmit left — installed or refused,
// a second refusal is still a 200 because the answer is the result.
func TestSubmitBuildRouteOutcomes(t *testing.T) {
	at := time.Date(2026, 12, 28, 9, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		outcome drepo.SkillBuildOutcome
		want    string
	}{
		{"installed", drepo.SkillBuildOutcome{
			RoomID: "c_b1", Result: enum.SkillBuildInstalled, Skill: "md-to-csv",
			ChangeID: "sprop_9", At: at,
		}, `"result":"installed"`},
		{"refused", drepo.SkillBuildOutcome{
			RoomID: "c_b1", Result: enum.SkillBuildRefused, Skill: "md-to-csv",
			Reason: "the learned library is full", At: at,
		}, `"result":"refused"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := submitRouter(t, func(_ context.Context, id string) (drepo.SkillBuildOutcome, error) {
				if id != "c_b1" {
					t.Fatalf("room id = %q", id)
				}
				return tc.outcome, nil
			})
			w := submitPost(t, r, "c_b1")
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", w.Code, w.Body)
			}
			var body struct {
				Outcome struct {
					Result   string `json:"result"`
					Skill    string `json:"skill"`
					Reason   string `json:"reason"`
					ChangeID string `json:"changeId"`
					At       string `json:"at"`
				} `json:"outcome"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			o := body.Outcome
			if o.Result != tc.outcome.Result.String() || o.Skill != "md-to-csv" || o.At == "" {
				t.Fatalf("outcome = %+v", o)
			}
			if tc.name == "installed" {
				if o.ChangeID != "sprop_9" || o.Reason != "" {
					t.Fatalf("installed outcome = %+v", o)
				}
			} else if o.Reason != "the learned library is full" || o.ChangeID != "" {
				t.Fatalf("refused outcome = %+v", o)
			}
		})
	}
}

// The coded refusals pass through: an unknown or non-builder room is 404,
// a busy room and a build with nothing refused are both 409.
func TestSubmitBuildRouteErrors(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		want   string
	}{
		{"not a build", apperror.New(404, "no such skill build", nil), http.StatusNotFound, "no such skill build"},
		{"busy", apperror.NewCoded(409, "busy", "this build is still working; wait until it finishes", nil), http.StatusConflict, "busy"},
		{"nothing", apperror.NewCoded(409, "nothing_to_submit", "this build has no refused skill to submit", nil), http.StatusConflict, "nothing_to_submit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := submitRouter(t, func(context.Context, string) (drepo.SkillBuildOutcome, error) {
				return drepo.SkillBuildOutcome{}, tc.err
			})
			w := submitPost(t, r, "c_b1")
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("body lacks %q: %s", tc.want, w.Body)
			}
		})
	}
}

// Without the Submit dep the route is simply not mounted.
func TestSubmitBuildRouteUnwired(t *testing.T) {
	r := submitRouter(t, nil)
	w := submitPost(t, r, "c_b1")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for an unwired route", w.Code)
	}
}
