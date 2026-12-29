package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
)

// catalogDetectorFake scripts Detect and RunInstall for the catalog
// routes; the rest of the detector port is unused here.
type catalogDetectorFake struct {
	dservice.AgentDetector
	mu         sync.Mutex
	candidates []dservice.AgentCandidate
	runInstall func(ctx context.Context, command string, onOutput func(int)) (string, error)
}

func (f *catalogDetectorFake) Detect() []dservice.AgentCandidate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dservice.AgentCandidate(nil), f.candidates...)
}

func (f *catalogDetectorFake) RunInstall(ctx context.Context, command string, onOutput func(int)) (string, error) {
	f.mu.Lock()
	fn := f.runInstall
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, command, onOutput)
	}
	return "", nil
}

// The catalog is app knowledge plus this host's standing: it answers with
// no runtime behind it, and a fresh AgentApp with a nil detector still
// serves every entry — Command empty, install idle.
func TestAgentCatalogListsTheCuratedHarnesses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := appagent.New(repoagent.New(t.TempDir(), nil), nil, nil, nil)
	r := gin.New()
	Register(r.Group("/api"), app)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/agents/catalog", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var body catalogBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not the catalog shape: %v\n%s", err, rec.Body.String())
	}
	if body.HostPlatform != appagent.PlatformOf(runtime.GOOS) {
		t.Fatalf("hostPlatform = %q, want the server's %q", body.HostPlatform, appagent.PlatformOf(runtime.GOOS))
	}
	if len(body.Data) != 3 {
		t.Fatalf("entries = %d, want the three verified harnesses", len(body.Data))
	}

	// The wire shape: the new keys are present and binaries is gone.
	var raw struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"id", "label", "installCommand", "command", "install",
		"login", "acpArgs", "freeLabel", "quotaNote", "termsNote", "docsUrl", "verifiedAt"}
	for _, key := range wantKeys {
		if _, ok := raw.Data[0][key]; !ok {
			t.Fatalf("entry missing key %q: %s", key, rec.Body.String())
		}
	}
	if _, ok := raw.Data[0]["binaries"]; ok {
		t.Fatalf("entry still carries binaries: %s", rec.Body.String())
	}
	install, ok := raw.Data[0]["install"].(map[string]any)
	if !ok {
		t.Fatalf("install is not an object: %s", rec.Body.String())
	}
	for _, key := range []string{"state", "progress", "elapsedSeconds", "message", "output"} {
		if _, ok := install[key]; !ok {
			t.Fatalf("install missing key %q: %s", key, rec.Body.String())
		}
	}

	agy := body.Data[0]
	if agy.ID != "agy" || agy.Label != "Antigravity CLI (Google)" ||
		!slices.Equal(agy.ACPArgs, []string{"acp"}) ||
		agy.Login != "agy acp --login" || agy.FreeLabel != "Free tier" ||
		agy.QuotaNote == "" || agy.TermsNote == "" || agy.VerifiedAt != "2026-12-29" ||
		!strings.HasPrefix(agy.DocsURL, "https://") {
		t.Fatalf("agy entry = %+v", agy)
	}
	wantAgyInstall := "curl -fsSL https://antigravity.google/cli/install.sh | bash"
	if appagent.PlatformOf(runtime.GOOS) == "windows" {
		wantAgyInstall = "irm https://antigravity.google/cli/install.ps1 | iex"
	}
	if agy.InstallCommand != wantAgyInstall || agy.Command != "" ||
		agy.Install.State != "idle" {
		t.Fatalf("agy install fields = %+v", agy)
	}
	oc := body.Data[1]
	if oc.ID != "opencode" || oc.FreeLabel != "Open source" || oc.Login != "opencode auth login" ||
		oc.InstallCommand == "" {
		t.Fatalf("opencode entry = %+v", oc)
	}
	kiro := body.Data[2]
	if kiro.ID != "kiro" || kiro.FreeLabel != "Free tier" || kiro.Login != "kiro-cli" ||
		!slices.Equal(kiro.ACPArgs, []string{"acp", "--agent-engine=v3"}) ||
		kiro.InstallCommand == "" {
		t.Fatalf("kiro entry = %+v", kiro)
	}
}

// The platform the wizard follows is the server host's, not the browser's:
// an app answering as Windows serves hostPlatform "windows" with the same
// three entries.
func TestAgentCatalogAnswersTheServerHostPlatform(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := appagent.New(repoagent.New(t.TempDir(), nil), nil, nil, nil, appagent.WithHostOS("windows"))
	r := gin.New()
	Register(r.Group("/api"), app)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/agents/catalog", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var body catalogBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not the catalog shape: %v\n%s", err, rec.Body.String())
	}
	if body.HostPlatform != "windows" {
		t.Fatalf("hostPlatform = %q, want windows", body.HostPlatform)
	}
	if len(body.Data) != 3 {
		t.Fatalf("entries = %d, want the three verified harnesses", len(body.Data))
	}
	if body.Data[0].InstallCommand != "irm https://antigravity.google/cli/install.ps1 | iex" {
		t.Fatalf("agy installCommand on windows = %q", body.Data[0].InstallCommand)
	}
}

// POST starts the install and answers 202 installing; DELETE cancels it
// and answers 200 idle. Neither reads a body.
func TestAgentCatalogInstallPostAndDelete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	hold := make(chan struct{})
	var closeOnce sync.Once
	release := func() { closeOnce.Do(func() { close(hold) }) }
	defer release()
	det := &catalogDetectorFake{runInstall: func(ctx context.Context, command string, onOutput func(int)) (string, error) {
		select {
		case <-hold:
			return "", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}}
	app := appagent.New(repoagent.New(t.TempDir(), nil), nil, det, nil)
	r := gin.New()
	Register(r.Group("/api"), app)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/agents/catalog/agy/install", nil))
	if rec.Code != 202 {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"state":"installing"`) {
		t.Fatalf("POST body = %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/agents/catalog/agy/install", nil))
	if rec.Code != 200 {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"state":"idle"`) {
		t.Fatalf("DELETE body = %s", rec.Body.String())
	}
}

func TestAgentCatalogInstallUnknownID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := appagent.New(repoagent.New(t.TempDir(), nil), nil, &catalogDetectorFake{}, nil)
	r := gin.New()
	Register(r.Group("/api"), app)

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, "/api/agents/catalog/not-an-agent/install", nil))
		if rec.Code != 404 {
			t.Fatalf("%s = %d %s, want 404", method, rec.Code, rec.Body.String())
		}
	}
}

func TestAgentCatalogInstallAlreadyInstalled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	det := &catalogDetectorFake{candidates: []dservice.AgentCandidate{
		{ID: "agy", Name: "Antigravity CLI", Command: "/usr/local/bin/agy"},
	}}
	app := appagent.New(repoagent.New(t.TempDir(), nil), nil, det, nil)
	r := gin.New()
	Register(r.Group("/api"), app)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/agents/catalog/agy/install", nil))
	if rec.Code != 409 {
		t.Fatalf("POST = %d %s, want 409", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"code":"agent_installed"`, "already installed"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}
