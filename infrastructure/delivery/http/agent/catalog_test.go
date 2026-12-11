package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
)

// The catalog is app knowledge: it answers with no runtime and no detector
// behind it, so a fresh AgentApp with neither still serves it.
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
	agy := body.Data[0]
	if agy.ID != "agy" || agy.Label != "Antigravity CLI (Google)" ||
		!slices.Equal(agy.Binaries, []string{"agy"}) || !slices.Equal(agy.ACPArgs, []string{"acp"}) ||
		agy.Login != "agy acp --login" || agy.FreeLabel != "Free tier" ||
		agy.QuotaNote == "" || agy.TermsNote == "" || agy.VerifiedAt != "2026-12-11" ||
		!strings.HasPrefix(agy.DocsURL, "https://") {
		t.Fatalf("agy entry = %+v", agy)
	}
	if agy.Install.Darwin.Kind != appagent.InstallDownload ||
		agy.Install.Darwin.Text != "https://antigravity.google/download" ||
		agy.Install.Linux != agy.Install.Darwin || agy.Install.Windows != agy.Install.Darwin {
		t.Fatalf("agy install = %+v", agy.Install)
	}
	oc := body.Data[1]
	if oc.ID != "opencode" || oc.FreeLabel != "Open source" || oc.Login != "opencode auth login" {
		t.Fatalf("opencode entry = %+v", oc)
	}
	if oc.Install.Darwin.Kind != appagent.InstallCommand ||
		!strings.Contains(oc.Install.Darwin.Text, "opencode.ai/v2/install") ||
		oc.Install.Linux != oc.Install.Darwin ||
		oc.Install.Windows.Kind != appagent.InstallDownload ||
		!strings.Contains(oc.Install.Windows.Text, "opencode-windows-x64.zip") {
		t.Fatalf("opencode install = %+v", oc.Install)
	}
	kiro := body.Data[2]
	if kiro.ID != "kiro" || kiro.FreeLabel != "Free tier" || kiro.Login != "kiro-cli" ||
		!slices.Equal(kiro.ACPArgs, []string{"acp", "--agent-engine=v3"}) {
		t.Fatalf("kiro entry = %+v", kiro)
	}
	if kiro.Install.Darwin.Kind != appagent.InstallCommand ||
		!strings.Contains(kiro.Install.Darwin.Text, "cli.kiro.dev/install") ||
		kiro.Install.Linux != kiro.Install.Darwin ||
		kiro.Install.Windows.Kind != appagent.InstallCommand ||
		!strings.Contains(kiro.Install.Windows.Text, "irm 'https://cli.kiro.dev/install.ps1' | iex") {
		t.Fatalf("kiro install = %+v", kiro.Install)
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
}
