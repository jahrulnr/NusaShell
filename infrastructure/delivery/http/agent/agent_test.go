package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
)

func TestAgentDefaultsRoundTripThroughAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := appagent.New(repoagent.New(t.TempDir(), nil), nil, nil, nil)
	r := gin.New()
	Register(r.Group("/api"), app)

	body := `{"name":"Claude","command":"claude-agent-acp","args":[],"env":{},"policy":"ask","autoStart":false,"defaults":[{"id":"thought_level","value":"high"},{"id":"mode","value":"plan"}]}`
	put := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/agents/claude", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(put, req)
	if put.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", put.Code, put.Body.String())
	}
	want := []valueobject.ConfigSelection{{ID: "thought_level", Value: "high"}, {ID: "mode", Value: "plan"}}
	var written struct {
		Defaults []valueobject.ConfigSelection `json:"defaults"`
	}
	if err := json.Unmarshal(put.Body.Bytes(), &written); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(written.Defaults, want) {
		t.Fatalf("PUT defaults = %v, want %v", written.Defaults, want)
	}

	get := httptest.NewRecorder()
	r.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/agents/claude", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", get.Code, get.Body.String())
	}
	var read struct {
		Defaults []valueobject.ConfigSelection `json:"defaults"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &read); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(read.Defaults, want) {
		t.Fatalf("GET defaults = %v, want %v", read.Defaults, want)
	}

	stored, err := app.Get(context.Background(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal([]valueobject.ConfigSelection(stored.Defaults), want) {
		t.Fatalf("stored defaults = %v, want %v", stored.Defaults, want)
	}
}

func TestAgentDefaultsObjectIsRejectedWithTheAcceptedShape(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := appagent.New(repoagent.New(t.TempDir(), nil), nil, nil, nil)
	r := gin.New()
	Register(r.Group("/api"), app)

	for name, defaults := range map[string]string{
		"object form":   `{"mode":"plan"}`,
		"unknown entry": `[{"id":"mode","value":"plan","extra":true}]`,
	} {
		t.Run(name, func(t *testing.T) {
			body := `{"command":"claude-agent-acp","defaults":` + defaults + `}`
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/agents/claude", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("PUT = %d %s, want 400", rec.Code, rec.Body.String())
			}
			var problem struct {
				Code   string `json:"code"`
				Detail string `json:"detail"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
				t.Fatal(err)
			}
			if problem.Code != "invalid_argument" || problem.Detail != "defaults must be an array of {id,value} entries" {
				t.Fatalf("problem = %+v", problem)
			}
		})
	}
}

type statusOnlyService struct {
	Service
	status appagent.Status
}

func (s statusOnlyService) Status(context.Context, string) (appagent.Status, error) {
	return s.status, nil
}

// The status wire shape carries env only for terminal methods: an object even
// when empty, with readable key names and redacted values.
func TestAgentStatusTerminalEnvWireShape(t *testing.T) {
	gin.SetMode(gin.TestMode)
	empty := map[string]string{}
	filled := map[string]string{"API_TOKEN": "***", "PATH": "/auth/bin:/usr/bin"}
	svc := statusOnlyService{status: appagent.Status{State: "running", AuthMethods: []appagent.AuthMethod{
		{ID: "oauth", Name: "OAuth"},
		{ID: "terminal-empty", Name: "Terminal empty", Type: "terminal", Env: &empty},
		{ID: "terminal-env", Name: "Terminal env", Type: "terminal", Env: &filled},
	}}}
	r := gin.New()
	Register(r.Group("/api"), svc)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/agents/fake/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		AuthMethods []map[string]any `json:"authMethods"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.AuthMethods) != 3 {
		t.Fatalf("methods = %s", rec.Body.String())
	}
	if _, present := body.AuthMethods[0]["env"]; present {
		t.Fatalf("non-terminal carries env: %s", rec.Body.String())
	}
	env, ok := body.AuthMethods[1]["env"].(map[string]any)
	if !ok || len(env) != 0 {
		t.Fatalf("empty terminal env = %#v, want an object", body.AuthMethods[1]["env"])
	}
	env, ok = body.AuthMethods[2]["env"].(map[string]any)
	if !ok || env["API_TOKEN"] != "***" || env["PATH"] != "/auth/bin:/usr/bin" {
		t.Fatalf("terminal env = %#v", body.AuthMethods[2]["env"])
	}
}
