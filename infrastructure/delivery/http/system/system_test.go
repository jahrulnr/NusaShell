package system

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func engine(t *testing.T, d Deps) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), d)
	return r
}

func serve(r http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHealth(t *testing.T) {
	r := engine(t, Deps{})
	rec := serve(r, http.MethodGet, "/api/health")
	if rec.Code != 200 || rec.Body.String() != `{"status":"ok"}` {
		t.Fatalf("GET /api/health = %d %q", rec.Code, rec.Body.String())
	}
}

func TestStopRunsShutdownAndAnswers202(t *testing.T) {
	var calls atomic.Int32
	r := engine(t, Deps{Shutdown: func() { calls.Add(1) }})
	rec := serve(r, http.MethodPost, "/api/system/stop")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/system/stop = %d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != `{"stopping":true}` {
		t.Fatalf("body = %q", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("shutdown ran %d times", calls.Load())
	}
}

func TestStopUnregisteredWithoutShutdown(t *testing.T) {
	r := engine(t, Deps{})
	rec := serve(r, http.MethodPost, "/api/system/stop")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /api/system/stop = %d, want 404", rec.Code)
	}
}
