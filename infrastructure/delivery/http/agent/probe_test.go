package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
)

// scriptedProbe is an AgentRuntime whose Probe returns a canned verdict.
type scriptedProbe struct {
	dservice.AgentRuntime
	result dservice.AgentProbe
	err    error
}

func (s *scriptedProbe) Probe(context.Context, *aggregate.Agent) (dservice.AgentProbe, error) {
	return s.result, s.err
}

func (s *scriptedProbe) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func postProbe(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/agents/probe", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	return rec
}

func TestAgentProbeAnswersTheWizardShape(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		result dservice.AgentProbe
		err    error
		want   []string
		absent []string
	}{
		{"usable", dservice.AgentProbe{Models: []string{"a", "b"}}, nil,
			[]string{`"ok":true`, `"authNeeded":false`, `"models":["a","b"]`},
			[]string{`"error"`}},
		{"auth needed", dservice.AgentProbe{AuthNeeded: true, AuthMethods: []dservice.AgentAuthMethod{
			{ID: "oauth", Name: "OAuth"},
		}}, nil,
			[]string{`"ok":false`, `"authNeeded":true`, `"authMethods":[{"id":"oauth","name":"OAuth"}]`}, nil},
		{"no models", dservice.AgentProbe{}, nil,
			[]string{`"ok":false`, `"the agent answered but offers no models"`}, nil},
		{"runtime failure", dservice.AgentProbe{},
			apperror.New(502, "agent failed to start", errors.New("boom")),
			[]string{`"ok":false`, `agent failed to start`}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := appagent.New(repoagent.New(t.TempDir(), nil), &scriptedProbe{result: tc.result, err: tc.err}, nil, nil)
			r := gin.New()
			Register(r.Group("/api"), app)
			rec := postProbe(t, r, `{"command":"cursor-agent","args":["--acp"],"env":{"API_KEY":"x"}}`)
			if rec.Code != 200 {
				t.Fatalf("status %d %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			for _, w := range tc.want {
				if !strings.Contains(body, w) {
					t.Errorf("body missing %s: %s", w, body)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(body, a) {
					t.Errorf("body carries %s: %s", a, body)
				}
			}
		})
	}
}

func TestAgentProbeRejectsAnEmptyCommand(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := appagent.New(repoagent.New(t.TempDir(), nil), &scriptedProbe{}, nil, nil)
	r := gin.New()
	Register(r.Group("/api"), app)
	rec := postProbe(t, r, `{"command":""}`)
	if rec.Code != 400 {
		t.Fatalf("status %d %s, want 400", rec.Code, rec.Body.String())
	}
}

func TestAgentProbeWithoutRuntimeIsUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := appagent.New(repoagent.New(t.TempDir(), nil), nil, nil, nil)
	r := gin.New()
	Register(r.Group("/api"), app)
	rec := postProbe(t, r, `{"command":"cursor-agent"}`)
	if rec.Code != 503 {
		t.Fatalf("status %d %s, want 503", rec.Code, rec.Body.String())
	}
}

// captureService proves the wire body reaches the application input whole.
type captureService struct {
	Service
	got appagent.ProbeInput
}

func (s *captureService) Probe(_ context.Context, in appagent.ProbeInput) (appagent.ProbeResult, error) {
	s.got = in
	return appagent.ProbeResult{OK: true, Models: []string{"m"}}, nil
}

func TestAgentProbePassesTheCandidateThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &captureService{}
	r := gin.New()
	Register(r.Group("/api"), svc)
	rec := postProbe(t, r, `{"command":"cursor-agent","args":["--acp","--verbose"],"env":{"API_KEY":"x","REGION":"id"}}`)
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	if svc.got.Command != "cursor-agent" || len(svc.got.Args) != 2 || svc.got.Args[1] != "--verbose" ||
		svc.got.Env["API_KEY"] != "x" || svc.got.Env["REGION"] != "id" {
		t.Fatalf("probe input = %+v", svc.got)
	}
}

// The stored-id form reaches the service whole; the handler forwards both
// fields and leaves the exactly-one rule to the use case.
func TestAgentProbePassesTheStoredIDThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &captureService{}
	r := gin.New()
	Register(r.Group("/api"), svc)

	rec := postProbe(t, r, `{"id":"x"}`)
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	if svc.got.ID != "x" || svc.got.Command != "" {
		t.Fatalf("probe input = %+v, want id only", svc.got)
	}

	rec = postProbe(t, r, `{"id":"x","command":"y"}`)
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	if svc.got.ID != "x" || svc.got.Command != "y" {
		t.Fatalf("probe input = %+v, want both fields forwarded unvalidated", svc.got)
	}
}

// timedOutService answers the way AgentApp.Probe does when its own deadline
// expires: a 200 verdict that names the server's bound, not a transport
// failure — the wizard reads timedOut to say so.
type timedOutService struct {
	Service
}

func (s timedOutService) Probe(context.Context, appagent.ProbeInput) (appagent.ProbeResult, error) {
	return appagent.ProbeResult{TimedOut: true, Error: "the agent did not answer within 1m30s"}, nil
}

func TestAgentProbeSerializesTheTimeoutVerdict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), timedOutService{})
	rec := postProbe(t, r, `{"command":"cursor-agent"}`)
	if rec.Code != 200 {
		t.Fatalf("status %d %s, want the timeout as a 200 answer", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"timedOut":true`) || !strings.Contains(body, "did not answer within") {
		t.Fatalf("body = %s, want timedOut and the deadline named", body)
	}
}
