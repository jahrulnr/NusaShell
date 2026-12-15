package planusage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type fakeFiles map[string]string

func (f fakeFiles) ReadFile(_ context.Context, path string) ([]byte, error) {
	if body, ok := f[path]; ok {
		return []byte(body), nil
	}
	return nil, apperror.NewNotFoundError("credential file "+path, errors.New("missing"))
}

func (f fakeFiles) QuerySQLite(_ context.Context, path, _ string, _ ...any) ([]string, error) {
	if body, ok := f["sqlite:"+path]; ok {
		return []string{body}, nil
	}
	return nil, apperror.NewNotFoundError("sqlite credential row "+path, errors.New("missing"))
}

func testAgent(t *testing.T, command string, env map[string]string) *aggregate.Agent {
	t.Helper()
	a, err := aggregate.NewAgent("agent", "Agent", command, nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetEnv(env); err != nil {
		t.Fatal(err)
	}
	return &a
}

func claudeSource(server *httptest.Server, files fakeFiles) *Source {
	return New(server.Client(), files, Options{ClaudeURL: server.URL})
}

func TestClaudeSendsOAuthHeadersAndMapsWindows(t *testing.T) {
	var sawAuth, sawBeta, sawAgent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/oauth/usage" {
			t.Errorf("path %s", r.URL.Path)
		}
		sawAuth, sawBeta, sawAgent = r.Header.Get("Authorization"), r.Header.Get("anthropic-beta"), r.Header.Get("User-Agent")
		fmt.Fprint(w, `{"five_hour":{"utilization":16.0,"resets_at":"2026-12-06T17:40:00.890483+00:00"},"seven_day":{"utilization":9.0,"resets_at":"2026-12-12T13:00:00.890507+00:00"},"seven_day_opus":null}`)
	}))
	defer srv.Close()
	expires := time.Now().Add(time.Hour).UnixMilli()
	files := fakeFiles{"/claude/.credentials.json": fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"tok","expiresAt":%d,"subscriptionType":"pro"}}`, expires)}
	usage, err := claudeSource(srv, files).ReadAgent(context.Background(), testAgent(t, "claude-agent-acp", map[string]string{"CLAUDE_CONFIG_DIR": "/claude"}))
	if err != nil {
		t.Fatal(err)
	}
	if sawAuth != "Bearer tok" || sawBeta != "oauth-2025-04-20" || sawAgent != "nusashell" {
		t.Fatalf("headers auth=%q beta=%q ua=%q", sawAuth, sawBeta, sawAgent)
	}
	if usage.Provider != "claude" || usage.Plan != "pro" || usage.Primary == nil || usage.Secondary == nil {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Primary.UsedPercent != 16 || usage.Primary.Window != 5*time.Hour || usage.Secondary.UsedPercent != 9 || usage.Secondary.Window != 7*24*time.Hour {
		t.Fatalf("windows = %+v / %+v", usage.Primary, usage.Secondary)
	}
	if usage.Primary.ResetsAt.IsZero() || usage.Secondary.ResetsAt.IsZero() {
		t.Fatal("reset times were not parsed")
	}
}

func TestClaudeSetupTokenEnvExplainsUsageIsUnreadable(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1) }))
	defer srv.Close()
	// The credential path is deliberately missing: reaching the file at all
	// would answer signed-out, so the setup-token text proves the env check
	// runs first.
	env := map[string]string{"CLAUDE_CONFIG_DIR": "/missing", "CLAUDE_CODE_OAUTH_TOKEN": "secret:claude-setup"}
	usage, err := claudeSource(srv, fakeFiles{}).ReadAgent(context.Background(), testAgent(t, "claude-agent-acp", env))
	want := "this agent signs in with CLAUDE_CODE_OAUTH_TOKEN, a setup token that cannot read plan usage — remove it from the agent's environment and use claude auth login"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if errors.Is(err, dservice.ErrPlanUsageUnsupported) || errors.Is(err, dservice.ErrPlanUsageSignedOut) || errors.Is(err, dservice.ErrPlanUsageExpired) {
		t.Fatalf("err = %v must stay a plain error so the ring keeps its error dot", err)
	}
	if usage.Provider != "claude" {
		t.Fatalf("usage = %+v, want provider claude", usage)
	}
	if calls.Load() != 0 {
		t.Fatalf("endpoint called %d times", calls.Load())
	}
}

func TestClaudeExpiredCredentialMakesNoRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1) }))
	defer srv.Close()
	files := fakeFiles{"/claude/.credentials.json": `{"claudeAiOauth":{"accessToken":"tok","expiresAt":1,"subscriptionType":"pro"}}`}
	_, err := claudeSource(srv, files).ReadAgent(context.Background(), testAgent(t, "claude-agent-acp", map[string]string{"CLAUDE_CONFIG_DIR": "/claude"}))
	if !errors.Is(err, dservice.ErrPlanUsageExpired) {
		t.Fatalf("err = %v, want expired", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("endpoint called %d times", calls.Load())
	}
}

func TestClaude401IsExpired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer srv.Close()
	expires := time.Now().Add(time.Hour).UnixMilli()
	files := fakeFiles{"/claude/.credentials.json": fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"tok","expiresAt":%d}}`, expires)}
	_, err := claudeSource(srv, files).ReadAgent(context.Background(), testAgent(t, "claude-agent-acp", map[string]string{"CLAUDE_CONFIG_DIR": "/claude"}))
	if !errors.Is(err, dservice.ErrPlanUsageExpired) {
		t.Fatalf("err = %v, want expired", err)
	}
}

func TestClaudeMissingCredentialIsSignedOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	usage, err := claudeSource(srv, fakeFiles{}).ReadAgent(context.Background(), testAgent(t, "claude-agent-acp", map[string]string{"CLAUDE_CONFIG_DIR": "/missing"}))
	if !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
		t.Fatalf("err = %v, want signed out", err)
	}
	if usage.Provider != "claude" {
		t.Fatalf("provider on failed read = %q", usage.Provider)
	}
}

func TestCredentialPathFallsBackToUserProfile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"five_hour":{"utilization":1,"resets_at":null},"seven_day":null}`)
	}))
	defer srv.Close()
	expires := time.Now().Add(time.Hour).UnixMilli()
	files := fakeFiles{"/winhome/.claude/.credentials.json": fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"tok","expiresAt":%d}}`, expires)}
	env := map[string]string{"HOME": "", "USERPROFILE": "/winhome", "CLAUDE_CONFIG_DIR": ""}
	usage, err := claudeSource(srv, files).ReadAgent(context.Background(), testAgent(t, "claude-agent-acp", env))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "claude" || usage.Primary == nil {
		t.Fatalf("usage = %+v", usage)
	}
}

func codexSource(server *httptest.Server, files fakeFiles) *Source {
	return New(server.Client(), files, Options{CodexURL: server.URL})
}

const codexCred = `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"access_token":"tok","account_id":"acct-1"}}`

func TestCodexSendsAccountIDAndSingleLongWindowIsSecondary(t *testing.T) {
	var sawAuth, sawAccount string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/wham/usage" {
			t.Errorf("path %s", r.URL.Path)
		}
		sawAuth, sawAccount = r.Header.Get("Authorization"), r.Header.Get("ChatGPT-Account-Id")
		fmt.Fprint(w, `{"plan_type":"free","rate_limit":{"primary_window":{"used_percent":84,"limit_window_seconds":2592000,"reset_after_seconds":1897805,"reset_at":1798474106},"secondary_window":null}}`)
	}))
	defer srv.Close()
	files := fakeFiles{"/codex/auth.json": codexCred}
	usage, err := codexSource(srv, files).ReadAgent(context.Background(), testAgent(t, "codex-acp", map[string]string{"CODEX_HOME": "/codex"}))
	if err != nil {
		t.Fatal(err)
	}
	if sawAuth != "Bearer tok" || sawAccount != "acct-1" {
		t.Fatalf("headers auth=%q account=%q", sawAuth, sawAccount)
	}
	if usage.Plan != "free" || usage.Primary != nil || usage.Secondary == nil {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Secondary.UsedPercent != 84 || usage.Secondary.Window != 30*24*time.Hour || usage.Secondary.ResetsAt != time.Unix(1798474106, 0) {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
}

func TestCodexOrdersTwoWindowsByDuration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":80,"limit_window_seconds":2592000,"reset_at":1798474106},"secondary_window":{"used_percent":12,"limit_window_seconds":18000,"reset_at":1795700000}}}`)
	}))
	defer srv.Close()
	usage, err := codexSource(srv, fakeFiles{"/codex/auth.json": codexCred}).ReadAgent(context.Background(), testAgent(t, "codex-acp", map[string]string{"CODEX_HOME": "/codex"}))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Primary == nil || usage.Secondary == nil || usage.Primary.Window != 5*time.Hour || usage.Secondary.Window != 30*24*time.Hour {
		t.Fatalf("windows = %+v / %+v", usage.Primary, usage.Secondary)
	}
	if usage.Primary.UsedPercent != 12 || usage.Secondary.UsedPercent != 80 {
		t.Fatalf("percents = %+v / %+v", usage.Primary, usage.Secondary)
	}
}

func cursorServer(t *testing.T, usageStatus, planStatus int, usageBody, planBody string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var usageCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/aiserver.v1.DashboardService/GetCurrentPeriodUsage":
			usageCalls.Add(1)
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("usage request method/content-type = %s %q", r.Method, r.Header.Get("Content-Type"))
			}
			w.WriteHeader(usageStatus)
			fmt.Fprint(w, usageBody)
		case "/aiserver.v1.DashboardService/GetPlanInfo":
			w.WriteHeader(planStatus)
			fmt.Fprint(w, planBody)
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &usageCalls
}

func TestCursorAcceptsStringInt64sAndMapsSplitBuckets(t *testing.T) {
	srv, _ := cursorServer(t, http.StatusOK, http.StatusOK,
		`{"billingCycleStart":"1795695808000","billingCycleEnd":"1798287808000","planUsage":{"autoPercentUsed":64,"apiPercentUsed":22,"totalPercentUsed":40}}`,
		`{"planInfo":{"planName":"Pro","billingCycleEnd":"1798287808000","includedUsagePeriod":"INCLUDED_USAGE_PERIOD_MONTHLY"}}`)
	files := fakeFiles{"/cfg/cursor/auth.json": `{"accessToken":"cursor-token"}`}
	src := New(srv.Client(), files, Options{CursorURL: srv.URL})
	usage, err := src.ReadAgent(context.Background(), testAgent(t, "cursor-agent", map[string]string{"XDG_CONFIG_HOME": "/cfg"}))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "cursor" || usage.Plan != "Pro" || usage.Primary == nil || usage.Secondary == nil {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Primary.Label != "Auto" || usage.Primary.UsedPercent != 64 || usage.Secondary.Label != "API" || usage.Secondary.UsedPercent != 22 {
		t.Fatalf("buckets = %+v / %+v", usage.Primary, usage.Secondary)
	}
	if usage.Primary.Window != 30*24*time.Hour || usage.Primary.ResetsAt != time.UnixMilli(1798287808000) {
		t.Fatalf("cycle = %+v", usage.Primary)
	}
}

func TestCursorMergedPlanUsesTotalWithoutLabels(t *testing.T) {
	srv, _ := cursorServer(t, http.StatusOK, http.StatusOK,
		`{"billingCycleStart":1795695808000,"billingCycleEnd":1798287808000,"planUsage":{"autoPercentUsed":100,"apiPercentUsed":100,"totalPercentUsed":73}}`,
		`{"isMerged":true,"planInfo":{"planName":"Pro"}}`)
	files := fakeFiles{"/cfg/cursor/auth.json": `{"accessToken":"cursor-token"}`}
	usage, err := New(srv.Client(), files, Options{CursorURL: srv.URL}).ReadAgent(context.Background(), testAgent(t, "cursor-agent", map[string]string{"XDG_CONFIG_HOME": "/cfg"}))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Primary == nil || usage.Primary.Label != "" || usage.Primary.UsedPercent != 73 || usage.Secondary != nil {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestCursorReadsLinuxKeyringAndToleratesPlanInfoFailure(t *testing.T) {
	srv, _ := cursorServer(t, http.StatusOK, http.StatusInternalServerError,
		`{"billingCycleStart":"1795695808000","billingCycleEnd":"1798287808000","planUsage":{"autoPercentUsed":10,"apiPercentUsed":20,"totalPercentUsed":15}}`,
		`broken`)
	var sawAuth atomic.Value
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth.Store(r.Header.Get("Authorization"))
		if r.URL.Path == "/aiserver.v1.DashboardService/GetCurrentPeriodUsage" {
			fmt.Fprint(w, `{"billingCycleStart":"1795695808000","billingCycleEnd":"1798287808000","planUsage":{"autoPercentUsed":10,"apiPercentUsed":20,"totalPercentUsed":15}}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `broken`)
	})
	files := fakeFiles{"/cfg/cursor/auth.json": `{"storedIn":"os-secret-store"}`}
	var gotName string
	var gotArgs, gotEnv []string
	run := func(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
		gotName, gotArgs, gotEnv = name, append([]string(nil), args...), append([]string(nil), env...)
		return []byte("[list]\nsecret = {\"accessToken\":\"keyring-token\"}\n"), nil
	}
	src := New(srv.Client(), files, Options{CursorURL: srv.URL, Run: run})
	env := map[string]string{"XDG_CONFIG_HOME": "/cfg", "XDG_RUNTIME_DIR": "/run/user/1000", "DBUS_SESSION_BUS_ADDRESS": ""}
	usage, err := src.ReadAgent(context.Background(), testAgent(t, "cursor-agent", env))
	if err != nil {
		t.Fatal(err)
	}
	if gotName != "secret-tool" || strings.Join(gotArgs, " ") != "search service cursor-credentials account cursor-user" {
		t.Fatalf("run = %s %v", gotName, gotArgs)
	}
	if len(gotEnv) != 1 || gotEnv[0] != "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus" {
		t.Fatalf("run env = %v", gotEnv)
	}
	if sawAuth.Load() != "Bearer keyring-token" {
		t.Fatalf("authorization = %v", sawAuth.Load())
	}
	if usage.Primary == nil || usage.Primary.Label != "Auto" || usage.Plan != "" {
		t.Fatalf("usage after tolerated plan failure = %+v", usage)
	}
}

func TestUnknownAgentCommandIsUnsupported(t *testing.T) {
	src := New(http.DefaultClient, fakeFiles{}, Options{})
	_, err := src.ReadAgent(context.Background(), testAgent(t, "other-agent", nil))
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("err = %v, want unsupported", err)
	}
}

func testProvider(t *testing.T, endpoint, key string) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("opencodego", "OpenCodeGo", endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCredential(valueobject.NewAPIKeyCredential(key))
	return &p
}

func openCodeSource(server *httptest.Server, files fakeFiles) *Source {
	return New(server.Client(), files, Options{OpenCodeURL: server.URL})
}

const openCodeUsageBody = `{"usage":{"rolling":{"status":"ok","percent":1,"resetsAt":"2026-12-06T22:38:56.000Z"},"weekly":{"status":"ok","percent":71,"resetsAt":"2026-12-07T00:00:00.000Z"},"monthly":{"status":"ok","percent":89,"resetsAt":"2026-12-19T19:39:31.000Z"}}}`

func TestOpenCodeAgentReadsActiveCredentialAndMapsWindows(t *testing.T) {
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/zen/go/v1/usage" {
			t.Errorf("path %s", r.URL.Path)
		}
		sawAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, openCodeUsageBody)
	}))
	defer srv.Close()
	files := fakeFiles{"sqlite:/data/opencode/opencode.db": `{"type":"api","key":"go-key"}`}
	usage, err := openCodeSource(srv, files).ReadAgent(context.Background(), testAgent(t, "opencode", map[string]string{"XDG_DATA_HOME": "/data"}))
	if err != nil {
		t.Fatal(err)
	}
	if sawAuth != "Bearer go-key" {
		t.Fatalf("authorization = %q", sawAuth)
	}
	if usage.Provider != "opencode" || usage.Primary == nil || usage.Secondary == nil || len(usage.Others) != 1 {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Primary.UsedPercent != 1 || usage.Primary.Window != 5*time.Hour {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	if usage.Secondary.UsedPercent != 89 || usage.Secondary.Window != 30*24*time.Hour {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
	if usage.Others[0].UsedPercent != 71 || usage.Others[0].Window != 7*24*time.Hour {
		t.Fatalf("other = %+v", usage.Others[0])
	}
	if usage.Primary.ResetsAt.IsZero() || usage.Secondary.ResetsAt.IsZero() || usage.Others[0].ResetsAt.IsZero() {
		t.Fatal("reset times were not parsed")
	}
}

func TestOpenCodeLongWindowTieChoosesWeekly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"usage":{"rolling":null,"weekly":{"percent":70},"monthly":{"percent":70}}}`)
	}))
	defer srv.Close()
	files := fakeFiles{"sqlite:/data/opencode/opencode.db": `{"type":"api","key":"go-key"}`}
	usage, err := openCodeSource(srv, files).ReadAgent(context.Background(), testAgent(t, "opencode", map[string]string{"XDG_DATA_HOME": "/data"}))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Secondary == nil || usage.Secondary.Window != 7*24*time.Hour || len(usage.Others) != 1 || usage.Others[0].Window != 30*24*time.Hour {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestOpenCodeAgentWithoutGoCredentialIsUnsupported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	usage, err := openCodeSource(srv, fakeFiles{}).ReadAgent(context.Background(), testAgent(t, "opencode", map[string]string{"XDG_DATA_HOME": "/missing"}))
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("err = %v, want unsupported", err)
	}
	if usage.Provider != "opencode" {
		t.Fatalf("provider on failed read = %q", usage.Provider)
	}
}

func TestOpenCodeProviderReadsAPIKey(t *testing.T) {
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, openCodeUsageBody)
	}))
	defer srv.Close()
	usage, err := openCodeSource(srv, fakeFiles{}).ReadProvider(context.Background(), testProvider(t, "https://opencode.ai/inference/go/v1", "api-key"), "api-key")
	if err != nil {
		t.Fatal(err)
	}
	if sawAuth != "Bearer api-key" || usage.Provider != "opencode" || usage.Primary == nil || usage.Secondary == nil {
		t.Fatalf("auth=%q usage=%+v", sawAuth, usage)
	}
}

func TestOpenCodeProviderEmptyKeyIsSignedOutAndOthersUnsupported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	src := openCodeSource(srv, fakeFiles{})
	usage, err := src.ReadProvider(context.Background(), testProvider(t, "https://opencode.ai/inference/go/v1", ""), "")
	if !errors.Is(err, dservice.ErrPlanUsageSignedOut) || usage.Provider != "opencode" {
		t.Fatalf("empty key usage=%+v err=%v", usage, err)
	}
	usage, err = src.ReadProvider(context.Background(), testProvider(t, "https://example.com/v1", "api-key"), "api-key")
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) || usage.Provider != "" {
		t.Fatalf("unsupported usage=%+v err=%v", usage, err)
	}
}

func TestOpenCodeDatabasePathFollowsOpenCodeEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("OPENCODE_DB", "")
	if got, want := openCodeDatabasePath(nil), filepath.Join(home, ".local", "share", "opencode", "opencode.db"); got != want {
		t.Fatalf("default path = %q, want %q", got, want)
	}
	t.Setenv("XDG_DATA_HOME", "/xdg")
	t.Setenv("OPENCODE_DB", "custom.db")
	if got, want := openCodeDatabasePath(nil), "/xdg/opencode/custom.db"; got != want {
		t.Fatalf("custom path = %q, want %q", got, want)
	}
	t.Setenv("OPENCODE_DB", ":memory:")
	if got := openCodeDatabasePath(nil); got != "" {
		t.Fatalf("memory database path = %q, want none", got)
	}
}

func TestAgentBrandMapping(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		args    []string
		want    string
	}{
		{"claude acp", "claude-agent-acp", nil, "claude"},
		{"claude code acp", "claude-code-acp", nil, "claude"},
		{"scoped claude launcher", "npx", []string{"-y", "@zed-industries/claude-code-acp@latest"}, "claude"},
		{"claude direct", "claude", nil, "claude"},
		{"codex acp", "codex-acp", nil, "codex"},
		{"codex direct", "codex", nil, "codex"},
		{"cursor", "cursor-agent", nil, "cursor"},
		{"opencode", "opencode", nil, "opencode"},
		{"devin", "devin", []string{"acp"}, "devin"},
		{"gemini", "gemini", []string{"--acp"}, "gemini"},
		{"qwen", "qwen", nil, "qwen"},
		{"goose", "goose", nil, "goose"},
		{"kimi", "kimi", nil, "kimi"},
		{"copilot", "copilot", nil, "copilot"},
		{"auggie", "auggie", nil, "augment"},
		{"amp", "amp", nil, "amp"},
		{"kiro", "kiro-cli", nil, "kiro"},
		{"antigravity", "agy", []string{"acp"}, "antigravity"},
		{"antigravity named binary", "antigravity", nil, "antigravity"},
		{"kilocode", "kilo", []string{"acp"}, "kilocode"},
		{"kiro chat binary", "kiro-cli-chat", nil, "kiro"},
		{"cline", "cline", nil, "cline"},
		{"openhands", "openhands", nil, "openhands"},
		{"node launcher", "node", []string{"/opt/agents/gemini.js", "--acp"}, "gemini"},
		{"uvx launcher", "uvx", []string{"openhands"}, "openhands"},
		{"pnpm dlx launcher", "pnpm", []string{"dlx", "@zed-industries/claude-code-acp"}, "claude"},
		{"pnpm exec launcher", "pnpm", []string{"exec", "opencode"}, "opencode"},
		{"unknown", "some-agent", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentBrand(tc.command, tc.args); got != tc.want {
				t.Fatalf("agentBrand(%q, %v) = %q, want %q", tc.command, tc.args, got, tc.want)
			}
		})
	}
}

func TestProviderBrandMapping(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint string
		want     string
	}{
		{"OpenCode Go zen", "https://opencode.ai/zen/go/v1", "opencode"},
		{"OpenCode Go inference", "https://opencode.ai/inference/go/v1", "opencode"},
		{"OpenAI", "https://api.openai.com/v1", "openai"},
		{"OpenRouter", "https://openrouter.ai/api/v1", "openrouter"},
		{"Anthropic", "https://api.anthropic.com/v1", "claude"},
		{"DeepSeek", "https://api.deepseek.com/v1", "deepseek"},
		{"Gemini", "https://generativelanguage.googleapis.com/v1beta", "gemini"},
		{"Mistral", "https://api.mistral.ai/v1", "mistral"},
		{"Groq", "https://api.groq.com/openai/v1", "groq"},
		{"Grok", "https://api.x.ai/v1", "grok"},
		{"Kimi international", "https://api.moonshot.ai/v1", "kimi"},
		{"Kimi China", "https://api.moonshot.cn/v1", "kimi"},
		{"Zhipu bigmodel", "https://open.bigmodel.cn/api/paas/v4", "zhipu"},
		{"Zhipu z.ai", "https://api.z.ai/api/paas/v4", "zhipu"},
		{"Qwen", "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", "qwen"},
		{"Ollama", "http://127.0.0.1:11434/v1", "ollama"},
		{"unknown", "https://api.example.com/v1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := providerBrand(tc.endpoint); got != tc.want {
				t.Fatalf("providerBrand(%q) = %q, want %q", tc.endpoint, got, tc.want)
			}
		})
	}
}

func TestUnsupportedRecognizedSubjectsCarryTheirBrand(t *testing.T) {
	s := New(nil, fakeFiles{}, Options{})
	usage, err := s.ReadAgent(context.Background(), testAgent(t, "devin", nil))
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) || usage.Provider != "devin" {
		t.Fatalf("agent unsupported usage=%+v err=%v", usage, err)
	}
	prov, err := aggregate.NewProvider("openai", "OpenAI", "https://api.openai.com/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	usage, err = s.ReadProvider(context.Background(), &prov, "")
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) || usage.Provider != "openai" {
		t.Fatalf("provider unsupported usage=%+v err=%v", usage, err)
	}
}
