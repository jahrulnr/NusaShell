package docker

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appdocker "github.com/jahrulnr/nusashell/application/docker"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fake notes which call reached it; a method it lacks is one no test uses.
type fake struct {
	Service
	said string
}

func (f *fake) Setup(_ context.Context, in dservice.DockerSetupRun) (appdocker.Job, error) {
	if !in.AcceptTerms {
		return appdocker.Job{}, apperror.New(400, "accept the terms first", nil)
	}
	f.said = "setup " + in.Action
	return appdocker.Job{ID: "setup"}, nil
}
func (f *fake) SignOut(_ context.Context, host string) error { f.said = "out " + host; return nil }
func (f *fake) Export(context.Context, string) (string, string, error) {
	return `Café "1".Dockerfile`, "FROM x\n", nil
}
func (f *fake) CreateContainer(_ context.Context, template, _ string) (appdocker.ContainerView, error) {
	return appdocker.ContainerView{}, apperror.NewCoded(409, "docker_not_built", "build the template "+template+" first", nil)
}
func (f *fake) DeleteContainer(_ context.Context, id string, forget bool) error {
	f.said = "delete " + id
	if forget {
		f.said += " forget"
	}
	return nil
}
func (f *fake) Download(context.Context, string) (string, io.ReadCloser, error) {
	return "box.tar", io.NopCloser(strings.NewReader("tar")), nil
}
func (f *fake) OpenPort(_ context.Context, _ string, port int) (appdocker.PortView, error) {
	return appdocker.PortView{Port: port, Local: 49152}, nil
}

func TestRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := &fake{}
	r := gin.New()
	Register(r.Group("/api"), f)
	for _, tc := range []struct {
		method, path, body string
		code               int
		said, answer       string
	}{
		{"POST", "/api/docker/setup", `{"action":"install"}`, 400, "", "accept the terms first"},
		{"POST", "/api/docker/setup", `{"action":"install","acceptTerms":true}`, 202, "setup install", `"id":"setup"`},
		{"DELETE", "/api/docker/registries?host=registry.example.com:5000/team", "", 204, "out registry.example.com:5000/team", ""},
		{"GET", "/api/docker/templates/t/export", "", 200, "", "FROM x"},
		{"POST", "/api/docker/containers", `{"templateId":"t"}`, 409, "", `"code":"docker_not_built"`},
		{"POST", "/api/docker/containers", `{`, 400, "", ""},
		{"DELETE", "/api/docker/containers/c", "", 204, "delete c", ""},
		{"DELETE", "/api/docker/containers/c?forget=true", "", 204, "delete c forget", ""},
		{"GET", "/api/docker/containers/c/files", "", 200, "", "tar"},
		{"PUT", "/api/docker/containers/c/ports/3000", "", 200, "", `"local":49152`},
	} {
		f.said = ""
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != tc.code || f.said != tc.said || !strings.Contains(w.Body.String(), tc.answer) {
			t.Errorf("%s %s = %d %q, said %q", tc.method, tc.path, w.Code, w.Body, f.said)
		}
		if strings.HasSuffix(tc.path, "/export") {
			if got := w.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment; filename*=utf-8''Caf%C3%A9") {
				t.Errorf("disposition = %q", got)
			}
		}
	}
}
