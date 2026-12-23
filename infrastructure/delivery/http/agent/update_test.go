package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// updateRuntimeFake scripts Command and holds Exclusive behind a gate.
type updateRuntimeFake struct {
	dservice.AgentRuntime
	mu        sync.Mutex
	exclusive func(ctx context.Context, executable string, fn func(context.Context) error) error
}

func (r *updateRuntimeFake) Command(*aggregate.Agent) (string, error) {
	return "/usr/local/bin/claude-agent-acp", nil
}

func (r *updateRuntimeFake) Exclusive(ctx context.Context, executable string, fn func(context.Context) error) error {
	r.mu.Lock()
	f := r.exclusive
	r.mu.Unlock()
	if f != nil {
		return f(ctx, executable, fn)
	}
	return fn(ctx)
}

func (r *updateRuntimeFake) Reload(string) {}
func (r *updateRuntimeFake) Warm(context.Context, *aggregate.Agent) error {
	return nil
}

type installationsFake struct {
	inst drepo.AgentInstallation
}

func (f installationsFake) Inspect(string) (drepo.AgentInstallation, bool, error) {
	return f.inst, true, nil
}

type packagesFake struct {
	mu       sync.Mutex
	latestFn func(ctx context.Context, pkg string) (string, error)
}

func (f *packagesFake) Latest(ctx context.Context, pkg string) (string, error) {
	f.mu.Lock()
	fn := f.latestFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, pkg)
	}
	return "2.0.0", nil
}

func (f *packagesFake) Install(context.Context, string, string, string) error { return nil }

// updateApp wires an AgentApp with the update ports faked, registers the
// routes, and stores one agent.
func updateApp(t *testing.T, withUpdates bool) (*gin.Engine, *packagesFake, *updateRuntimeFake) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rt := &updateRuntimeFake{}
	pkgs := &packagesFake{}
	app := appagentNew(t, rt, pkgs, withUpdates)
	r := gin.New()
	Register(r.Group("/api"), app)
	return r, pkgs, rt
}

func appagentNew(t *testing.T, rt *updateRuntimeFake, pkgs *packagesFake, withUpdates bool) Service {
	t.Helper()
	secrets, err := reposecret.New(t.TempDir() + "/secrets.db")
	if err != nil {
		t.Fatal(err)
	}
	repo := repoagent.New(t.TempDir()+"/agents", secrets)
	var opts []appagent.Option
	if withUpdates {
		opts = append(opts, appagent.WithUpdates(
			installationsFake{inst: drepo.AgentInstallation{
				Package:    "@agentclientprotocol/claude-agent-acp",
				Version:    "1.0.0",
				Prefix:     "/usr/local",
				Executable: "/usr/local/bin/claude-agent-acp",
			}}, pkgs))
	}
	app := appagent.New(repo, rt, nil, nil, opts...)
	if _, err := app.Upsert(context.Background(), appagent.Input{ID: "claude", Command: "claude-agent-acp"}); err != nil {
		t.Fatal(err)
	}
	return app
}

func doUpdate(t *testing.T, r *gin.Engine, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, "/api/agents/"+path+"/update", nil)
	r.ServeHTTP(rec, req)
	return rec
}

func TestUpdateGetAnswersChecking(t *testing.T) {
	r, _, _ := updateApp(t, true)
	rec := doUpdate(t, r, http.MethodGet, "claude")
	if rec.Code != 200 {
		t.Fatalf("GET status = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"state":"checking"`, `"installedVersion"`, `"latestVersion"`, `"message"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestUpdatePostAnswersAccepted(t *testing.T) {
	r, pkgs, rt := updateApp(t, true)
	// Reach available first.
	deadline := 0
	for i := 0; i < 200; i++ {
		rec := doUpdate(t, r, http.MethodGet, "claude")
		if strings.Contains(rec.Body.String(), `"state":"available"`) {
			break
		}
		deadline++
	}
	if deadline == 200 {
		t.Fatal("never reached available")
	}
	_ = pkgs
	// Hold the barrier so the claimed state stays waiting.
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	defer release()
	rt.mu.Lock()
	rt.exclusive = func(ctx context.Context, _ string, fn func(context.Context) error) error {
		<-hold
		return fn(ctx)
	}
	rt.mu.Unlock()

	rec := doUpdate(t, r, http.MethodPost, "claude")
	if rec.Code != 202 {
		t.Fatalf("POST status = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"state":"waiting"`) {
		t.Fatalf("POST body = %s", rec.Body.String())
	}
}

func TestUpdatePostConflictCarriesCode(t *testing.T) {
	r, pkgs, _ := updateApp(t, true)
	// Park the check mid-flight so the record stays checking.
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	defer release()
	pkgs.mu.Lock()
	pkgs.latestFn = func(ctx context.Context, pkg string) (string, error) {
		<-gate
		return "2.0.0", nil
	}
	pkgs.mu.Unlock()

	doUpdate(t, r, http.MethodGet, "claude") // starts the check
	rec := doUpdate(t, r, http.MethodPost, "claude")
	if rec.Code != 409 {
		t.Fatalf("POST status = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"code":"agent_update_running"`, "already running"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestUpdateUnknownAgentIs404(t *testing.T) {
	r, _, _ := updateApp(t, true)
	rec := doUpdate(t, r, http.MethodGet, "missing")
	if rec.Code != 404 {
		t.Fatalf("GET status = %d %s", rec.Code, rec.Body.String())
	}
	rec = doUpdate(t, r, http.MethodPost, "missing")
	if rec.Code != 404 {
		t.Fatalf("POST status = %d %s", rec.Code, rec.Body.String())
	}
}

func TestUpdateUnavailableWithoutPorts(t *testing.T) {
	r, _, _ := updateApp(t, false)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := doUpdate(t, r, method, "claude")
		if rec.Code != 503 {
			t.Fatalf("%s status = %d %s", method, rec.Code, rec.Body.String())
		}
	}
}
