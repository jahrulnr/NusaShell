package enhance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeService is the use-case seam: it records the call and answers or
// fails as the test sets.
type fakeService struct {
	calls     int
	kind      enum.EnhanceKind
	text      string
	name      string
	projectID string
	answer    string
	err       error
}

func (f *fakeService) Enhance(_ context.Context, kind enum.EnhanceKind, text, name, projectID string) (string, error) {
	f.calls++
	f.kind, f.text, f.name, f.projectID = kind, text, name, projectID
	return f.answer, f.err
}

func router(svc Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), svc)
	return r
}

func do(t *testing.T, r http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/enhance", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestEnhanceRoute(t *testing.T) {
	t.Run("200 answers the rewritten text", func(t *testing.T) {
		svc := &fakeService{answer: "rewritten"}
		rec := do(t, router(svc), `{"kind":"persona","text":"draft","name":"Agent"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Text != "rewritten" {
			t.Fatalf("text = %q", out.Text)
		}
		if svc.kind != enum.EnhanceKindPersona || svc.text != "draft" || svc.name != "Agent" {
			t.Fatalf("service got kind=%q text=%q name=%q", svc.kind, svc.text, svc.name)
		}
	})

	t.Run("unknown kind is 400", func(t *testing.T) {
		svc := &fakeService{answer: "rewritten"}
		rec := do(t, router(svc), `{"kind":"bogus","text":"draft"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var p struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if p.Code != "invalid_argument" || !strings.Contains(p.Detail, "unknown instruction kind") {
			t.Fatalf("problem = %+v", p)
		}
		if svc.calls != 0 {
			t.Fatal("the service was called for an unknown kind")
		}
	})

	t.Run("unknown body field is 400", func(t *testing.T) {
		svc := &fakeService{answer: "rewritten"}
		rec := do(t, router(svc), `{"kind":"persona","text":"draft","extra":1}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("coded 409 reaches the wire", func(t *testing.T) {
		svc := &fakeService{err: apperror.NewCoded(409, "utility_unassigned", "no utility model is assigned — Settings → Models", nil)}
		rec := do(t, router(svc), `{"kind":"guard","text":"draft"}`)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var p struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if p.Code != "utility_unassigned" {
			t.Fatalf("code = %q, want utility_unassigned", p.Code)
		}
	})
}
