package conversation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeSideStops is the SideStopper double: a scripted outcome and
// the (lead, sidekick) pairs it was asked to stop.
type fakeSideStops struct {
	err     error
	stopped [][2]string
}

func (f *fakeSideStops) StopSide(_ context.Context, leadID, sideID string) error {
	f.stopped = append(f.stopped, [2]string{leadID, sideID})
	return f.err
}

func sideRouter(f *fakeSideStops) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{SideStops: f})
	return r
}

func postSideStop(r *gin.Engine, lead, sidekick string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/conversations/"+lead+"/sides/"+sidekick+"/stop", nil))
	return rec
}

// The route answers 204 once the use case accepts the cancel, and passes
// the path's room and the exact side id through — a stale row's id
// reaches the use case, which is what refuses it.
func TestSideStopRoute(t *testing.T) {
	f := &fakeSideStops{}
	r := sideRouter(f)
	rec := postSideStop(r, "c_lead", "c_side")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body.String())
	}
	if len(f.stopped) != 1 || f.stopped[0] != [2]string{"c_lead", "c_side"} {
		t.Fatalf("stopped = %v", f.stopped)
	}
}

// The use case's errors carry the contract: a stale attachment is 404,
// an attached side with no live turn is 409.
func TestSideStopRouteErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"stale link", apperror.New(404, "the sidekick is no longer attached to this room", nil), http.StatusNotFound},
		{"not working", apperror.New(409, "the sidekick is no longer working", nil), http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := postSideStop(sideRouter(&fakeSideStops{err: tc.err}), "c_lead", "c_side")
			if rec.Code != tc.want {
				t.Fatalf("stop = %d %s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

// Without the use case the route is not registered — the surface stays
// optional like every other dep.
func TestSideStopRouteUnregistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{})
	rec := postSideStop(r, "c_lead", "c_side")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unregistered stop = %d, want 404", rec.Code)
	}
}
