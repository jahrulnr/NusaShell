package fusion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	appfusion "github.com/jahrulnr/nusashell/application/fusion"
	repofusion "github.com/jahrulnr/nusashell/infrastructure/repository/fusion"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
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

// fusionAPI mounts the fusion routes over the real use case and store, so a
// test proves the wire contract end to end.
func fusionAPI(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := gin.New()
	Register(r.Group("/api"), appfusion.New(repofusion.New(db), nil, nil))
	return r
}

func putFusion(t *testing.T, r *gin.Engine, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/fusions/"+id, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	return rec
}

// The critic crosses the HTTP boundary as part of the whole fusion: a view
// without one omits the key, a set one reads back, leaving it out on a PUT
// clears it, and a half-set side is a 400.
func TestFusionCriticOverHTTP(t *testing.T) {
	r := fusionAPI(t)

	rec := postFusion(t, r, `{"name":"Pair","lead":{"agentId":"claude","modelId":"opus"},"sidekick":{"providerId":"gw","modelId":"m1"}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"critic"`) {
		t.Fatalf("a fusion without a critic carried the key: %s", rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// Setting the critic saves and reads back through the list.
	rec = putFusion(t, r, created.ID, `{"name":"Pair","lead":{"agentId":"claude","modelId":"opus"},"sidekick":{"providerId":"gw","modelId":"m1"},"critic":{"providerId":"gw","modelId":"m1","effort":"high"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set critic = %d: %s", rec.Code, rec.Body.String())
	}
	var view appfusion.View
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	// The critic may repeat the sidekick's own model.
	if view.Critic == nil || view.Critic.ProviderID != "gw" || view.Critic.ModelID != "m1" || view.Critic.Effort != "high" {
		t.Fatalf("set critic view = %+v", view.Critic)
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/fusions", nil)
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"critic"`) {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body.String())
	}

	// A null critic on a PUT clears it again.
	rec = putFusion(t, r, created.ID, `{"name":"Pair","lead":{"agentId":"claude","modelId":"opus"},"sidekick":{"providerId":"gw","modelId":"m1"},"critic":null}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"critic"`) {
		t.Fatalf("clear critic = %d: %s", rec.Code, rec.Body.String())
	}

	// A half-set critic side is a 400 naming critic and stores nothing.
	rec = putFusion(t, r, created.ID, `{"name":"Pair","lead":{"agentId":"claude","modelId":"opus"},"sidekick":{"providerId":"gw","modelId":"m1"},"critic":{"agentId":"claude","providerId":"gw","modelId":"m1"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "critic") {
		t.Fatalf("mixed critic = %d: %s", rec.Code, rec.Body.String())
	}
	rec = putFusion(t, r, created.ID, `{"name":"Pair","lead":{"agentId":"claude","modelId":"opus"},"sidekick":{"providerId":"gw","modelId":"m1"},"critic":{"providerId":"gw"}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("provider-only critic = %d: %s", rec.Code, rec.Body.String())
	}
}
