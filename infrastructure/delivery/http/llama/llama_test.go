package llama

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appllama "github.com/jahrulnr/nusashell/application/llama"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fake notes which call reached it; a method it lacks is one no test uses.
type fake struct {
	Service
	said string
}

func (f *fake) InstallModel(_ context.Context, r appllama.InstallRequest) (appllama.Job, error) {
	f.said = "install " + r.Repo + " " + r.Kind
	if r.Force {
		f.said += " force"
	}
	return appllama.Job{ID: "j1"}, nil
}
func (f *fake) AddFile(_ context.Context, path, projector string, use bool) (appllama.Job, error) {
	f.said = "file " + path
	return appllama.Job{ID: "j2"}, nil
}
func (f *fake) RemoveModel(ctx context.Context, id string, force bool) error {
	if _, limited := ctx.Deadline(); !limited || ctx.Err() != nil {
		return apperror.New(500, "a removal hangs on the page that asked", nil)
	}
	if !force {
		return apperror.NewCodedExtra(409, "model_in_use", "In use.", map[string]any{"roles": []string{"Embedding"}}, nil)
	}
	f.said = "remove " + id
	return nil
}
func (f *fake) CheckLatest(_ context.Context, force bool) (dservice.LlamaRelease, error) {
	return dservice.LlamaRelease{Version: "1.3.0", Tag: map[bool]string{true: "asked", false: "kept"}[force]}, nil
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
		{"POST", "/api/llama/models", `{"repo":"a/b","kind":"llm","force":true}`, 202, "install a/b llm force", `"id":"j1"`},
		{"POST", "/api/llama/models", `{"path":"/x.gguf"}`, 202, "file /x.gguf", `"id":"j2"`},
		{"POST", "/api/llama/models", `{`, 400, "", ""},
		{"DELETE", "/api/llama/models/m", "", 409, "", `"roles":["Embedding"]`},
		{"DELETE", "/api/llama/models/m?force=true", "", 204, "remove m", ""},
		{"GET", "/api/llama/latest?refresh=true", "", 200, "", `"tag":"asked"`},
		{"GET", "/api/llama/latest", "", 200, "", `"tag":"kept"`},
	} {
		f.said = ""
		// The page is already gone: what it asked for happens all the same.
		ctx, gone := context.WithCancel(t.Context())
		gone()
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != tc.code || f.said != tc.said || !strings.Contains(w.Body.String(), tc.answer) {
			t.Errorf("%s %s: %d, %q, %s", tc.method, tc.path, w.Code, f.said, w.Body)
		}
	}
}
