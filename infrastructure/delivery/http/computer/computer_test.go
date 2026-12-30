package computer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appcomputer "github.com/jahrulnr/nusashell/application/computer"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type fakeService struct {
	installErr error
}

func (f *fakeService) Status(context.Context) (appcomputer.Status, error) {
	return appcomputer.Status{}, nil
}
func (f *fakeService) Install(context.Context) error { return f.installErr }
func (f *fakeService) Remove(context.Context) error  { return nil }
func (f *fakeService) RequestPermissions(context.Context) (appcomputer.Readiness, error) {
	return appcomputer.Readiness{}, nil
}

func newServer(t *testing.T, svc Service) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), svc)
	return r
}

func post(t *testing.T, r *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
	return w
}

// A manual host blocker is a 412 problem carrying the requirement the
// dialog renders — stable code, media type, and wire shape.
func TestInstallRequirementIs412(t *testing.T) {
	req := &dservice.ComputerInstallRequirement{
		Name:     "Microsoft Visual C++ Redistributable (x64)",
		Guidance: "On the Windows computer running NusaShell, run Microsoft's x64 installer and approve the administrator prompt. On a managed computer, ask your IT administrator to install it.",
		URL:      "https://aka.ms/vc14/vc_redist.x64.exe",
	}
	r := newServer(t, &fakeService{installErr: req})

	w := post(t, r, "/api/computer/install")
	if w.Code != 412 {
		t.Fatalf("status = %d, want 412 (%s)", w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content type = %q, want application/problem+json", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body not JSON: %v (%s)", err, w.Body)
	}
	if body["code"] != "computer_install_requirements" {
		t.Fatalf("code = %v", body["code"])
	}
	if body["status"] != float64(412) {
		t.Fatalf("status field = %v", body["status"])
	}
	wantDetail := "Complete this requirement on the machine running NusaShell, then check again."
	if body["detail"] != wantDetail {
		t.Fatalf("detail = %v, want %q", body["detail"], wantDetail)
	}
	got, ok := body["requirement"].(map[string]any)
	if !ok {
		t.Fatalf("requirement missing or wrong shape: %v", body["requirement"])
	}
	if got["name"] != req.Name || got["guidance"] != req.Guidance || got["url"] != req.URL {
		t.Fatalf("requirement = %v", got)
	}
}

// The same route still answers 202 when the install was scheduled.
func TestInstallSuccessIs202(t *testing.T) {
	r := newServer(t, &fakeService{})
	w := post(t, r, "/api/computer/install")
	if w.Code != 202 {
		t.Fatalf("status = %d, want 202 (%s)", w.Code, w.Body)
	}
}

// An internal check failure is not the 412 contract — it stays a plain
// problem with the safe detail the app produced.
func TestInstallInternalErrorIsNot412(t *testing.T) {
	r := newServer(t, &fakeService{installErr: errors.New("probe exploded")})
	w := post(t, r, "/api/computer/install")
	if w.Code == 412 {
		t.Fatalf("internal error mapped to 412: %s", w.Body)
	}
	if !strings.Contains(w.Body.String(), "internal") {
		t.Fatalf("body = %s", w.Body)
	}
}
