package fusion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	appfusion "github.com/jahrulnr/nusashell/application/fusion"
)

// stubService records what the boundary hands the use case.
type stubService struct {
	creates atomic.Int32
	lastIn  appfusion.Input
}

func (s *stubService) List(context.Context) ([]appfusion.View, error) { return nil, nil }
func (s *stubService) Create(_ context.Context, in appfusion.Input) (appfusion.View, error) {
	s.creates.Add(1)
	s.lastIn = in
	return appfusion.View{ID: "fusion_x"}, nil
}
func (s *stubService) Update(context.Context, string, appfusion.Input) (appfusion.View, error) {
	return appfusion.View{}, nil
}
func (s *stubService) Delete(context.Context, string) error { return nil }

func postFusion(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/fusions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	return rec
}

// waitTargetMinutes is a whole number of minutes: a fractional value fails
// the strict decode before the use case runs.
func TestCreateRejectsFractionalWaitTarget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &stubService{}
	r := gin.New()
	Register(r.Group("/api"), svc)

	rec := postFusion(t, r, `{"name":"F","lead":{"agentId":"claude"},"sidekick":{"providerId":"gw","modelId":"m1"},"waitTargetMinutes":4.5}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var problem struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != "invalid_argument" {
		t.Fatalf("code = %q, want invalid_argument", problem.Code)
	}
	if got := svc.creates.Load(); got != 0 {
		t.Fatalf("Create calls = %d, want 0", got)
	}
}

// Explicit wait fields reach the use case as pointers — false stays false —
// and absent ones stay nil so the use case applies the defaults.
func TestCreatePassesWaitSettingsThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &stubService{}
	r := gin.New()
	Register(r.Group("/api"), svc)

	rec := postFusion(t, r, `{"waitTargetMinutes":30,"waitUnlimitedWithProgress":false}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	in := svc.lastIn
	if in.WaitTargetMinutes == nil || *in.WaitTargetMinutes != 30 {
		t.Fatalf("waitTargetMinutes = %v, want 30", in.WaitTargetMinutes)
	}
	if in.WaitUnlimitedWithProgress == nil || *in.WaitUnlimitedWithProgress {
		t.Fatalf("waitUnlimitedWithProgress = %v, want false", in.WaitUnlimitedWithProgress)
	}

	rec = postFusion(t, r, `{"name":"F"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	in = svc.lastIn
	if in.WaitTargetMinutes != nil || in.WaitUnlimitedWithProgress != nil {
		t.Fatalf("absent fields decoded as %v/%v, want nil", in.WaitTargetMinutes, in.WaitUnlimitedWithProgress)
	}
}
