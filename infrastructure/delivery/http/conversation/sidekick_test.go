package conversation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeSidekickStops is the SidekickStopper double: a scripted outcome and
// the (lead, sidekick) pairs it was asked to stop.
type fakeSidekickStops struct {
	err     error
	stopped [][2]string
}

func (f *fakeSidekickStops) StopSidekick(_ context.Context, leadID, sidekickID string) error {
	f.stopped = append(f.stopped, [2]string{leadID, sidekickID})
	return f.err
}

func sidekickRouter(f *fakeSidekickStops) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{SidekickStops: f})
	return r
}

func postSidekickStop(r *gin.Engine, lead, sidekick string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/conversations/"+lead+"/sidekick/"+sidekick+"/stop", nil))
	return rec
}

// The route answers 204 once the use case accepts the cancel, and passes
// the path's room and the exact sidekick id through — a stale row's id
// reaches the use case, which is what refuses it.
func TestSidekickStopRoute(t *testing.T) {
	f := &fakeSidekickStops{}
	r := sidekickRouter(f)
	rec := postSidekickStop(r, "c_lead", "c_side")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body.String())
	}
	if len(f.stopped) != 1 || f.stopped[0] != [2]string{"c_lead", "c_side"} {
		t.Fatalf("stopped = %v", f.stopped)
	}
}

// The use case's errors carry the contract: a stale attachment is 404,
// an attached sidekick with no live turn is 409.
func TestSidekickStopRouteErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"stale link", apperror.New(404, "the sidekick is no longer attached to this room", nil), http.StatusNotFound},
		{"not working", apperror.New(409, "the sidekick is no longer working", nil), http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := postSidekickStop(sidekickRouter(&fakeSidekickStops{err: tc.err}), "c_lead", "c_side")
			if rec.Code != tc.want {
				t.Fatalf("stop = %d %s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

// Without the use case the route is not registered — the surface stays
// optional like every other dep.
func TestSidekickStopRouteUnregistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{})
	rec := postSidekickStop(r, "c_lead", "c_side")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unregistered stop = %d, want 404", rec.Code)
	}
}
