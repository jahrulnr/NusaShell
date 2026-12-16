package planusage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

func TestReadChatGPTSendsSignInBearerAndMapsWindows(t *testing.T) {
	var sawAuth, sawAccount string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/wham/usage" {
			t.Errorf("path %s", r.URL.Path)
		}
		sawAuth, sawAccount = r.Header.Get("Authorization"), r.Header.Get("ChatGPT-Account-Id")
		fmt.Fprint(w, `{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":42,"limit_window_seconds":18000,"reset_at":1795700000},"secondary_window":{"used_percent":10,"limit_window_seconds":604800,"reset_at":1796000000}}}`)
	}))
	defer srv.Close()
	usage, err := codexSource(srv, fakeFiles{}).ReadChatGPT(context.Background(), "vault-tok", "acct-9")
	if err != nil {
		t.Fatal(err)
	}
	if sawAuth != "Bearer vault-tok" || sawAccount != "acct-9" {
		t.Fatalf("headers auth=%q account=%q", sawAuth, sawAccount)
	}
	if usage.Provider != "codex" || usage.Plan != "plus" || usage.Primary == nil || usage.Secondary == nil {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Primary.UsedPercent != 42 || usage.Primary.Window != 5*time.Hour || usage.Secondary.UsedPercent != 10 || usage.Secondary.Window != 7*24*time.Hour {
		t.Fatalf("windows = %+v / %+v", usage.Primary, usage.Secondary)
	}
}

func TestReadChatGPTRefusedTokenIsExpired(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		usage, err := codexSource(srv, fakeFiles{}).ReadChatGPT(context.Background(), "vault-tok", "acct-9")
		srv.Close()
		if !errors.Is(err, dservice.ErrPlanUsageExpired) {
			t.Fatalf("status %d: err = %v, want expired", status, err)
		}
		if usage.Provider != "codex" {
			t.Fatalf("status %d: provider = %q", status, usage.Provider)
		}
	}
}

func TestReadChatGPTWithoutTokenIsSignedOutAndCallsNothing(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1) }))
	defer srv.Close()
	usage, err := codexSource(srv, fakeFiles{}).ReadChatGPT(context.Background(), "  ", "acct-9")
	if !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
		t.Fatalf("err = %v, want signed out", err)
	}
	if usage.Provider != "codex" {
		t.Fatalf("provider = %q", usage.Provider)
	}
	if calls.Load() != 0 {
		t.Fatalf("endpoint called %d times", calls.Load())
	}
}

func TestReadChatGPTWithoutAccountIDIsAnErrorAndCallsNothing(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1) }))
	defer srv.Close()
	_, err := codexSource(srv, fakeFiles{}).ReadChatGPT(context.Background(), "vault-tok", "")
	if err == nil || errors.Is(err, dservice.ErrPlanUsageSignedOut) || errors.Is(err, dservice.ErrPlanUsageExpired) || errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("err = %v, want a plain missing-account-id error", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("endpoint called %d times", calls.Load())
	}
}

// guardFiles fails the test on any host file or database read: the provider
// path works from the bearer it is handed and must never open the CLI's
// ~/.codex/auth.json or any other host credential.
type guardFiles struct{ t *testing.T }

func (g guardFiles) ReadFile(_ context.Context, path string) ([]byte, error) {
	g.t.Errorf("provider path read host file %s", path)
	return nil, apperror.NewNotFoundError("credential file "+path, errors.New("missing"))
}

func (g guardFiles) QuerySQLite(_ context.Context, path, _ string, _ ...any) ([]string, error) {
	g.t.Errorf("provider path queried host database %s", path)
	return nil, apperror.NewNotFoundError("sqlite credential row "+path, errors.New("missing"))
}

func TestReadChatGPTReadsNoHostCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":5,"limit_window_seconds":18000,"reset_at":1795700000},"secondary_window":{"used_percent":3,"limit_window_seconds":604800,"reset_at":1796000000}}}`)
	}))
	defer srv.Close()
	src := New(srv.Client(), guardFiles{t}, Options{CodexURL: srv.URL})
	usage, err := src.ReadChatGPT(context.Background(), "vault-tok", "acct-9")
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "codex" || usage.Primary == nil || usage.Secondary == nil {
		t.Fatalf("usage = %+v", usage)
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
	run := func(_ context.Context, env []string, _ string, name string, args ...string) ([]byte, []byte, error) {
		gotName, gotArgs, gotEnv = name, append([]string(nil), args...), append([]string(nil), env...)
		return []byte("[list]\nsecret = {\"accessToken\":\"keyring-token\"}\n"), nil, nil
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

// agyCall records one runner invocation for the Antigravity tests.
type agyCall struct {
	name string
	args []string
	env  []string
	dir  string
}

// agySource fakes the agent CLI: --version answers version, usage --json
// answers the canned streams. guardFiles proves the read never opens a host
// credential.
func agySource(t *testing.T, version, usageOut, usageErrOut string, usageErr error, calls *[]agyCall) *Source {
	t.Helper()
	run := func(_ context.Context, env []string, dir string, name string, args ...string) ([]byte, []byte, error) {
		*calls = append(*calls, agyCall{name: name, args: append([]string(nil), args...), env: append([]string(nil), env...), dir: dir})
		switch {
		case slices.Equal(args, []string{"--version"}):
			return []byte(version), nil, nil
		case slices.Equal(args, []string{"usage", "--json"}):
			return []byte(usageOut), []byte(usageErrOut), usageErr
		}
		return nil, nil, fmt.Errorf("unexpected args %v", args)
	}
	return New(http.DefaultClient, guardFiles{t}, Options{Run: run})
}

func agyAgent(t *testing.T, env map[string]string) *aggregate.Agent {
	t.Helper()
	return testAgent(t, "agy", env)
}

func TestAntigravityFreeAccountGeminiWeeklyOnly(t *testing.T) {
	var calls []agyCall
	out := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.7457,"reset_time":"2026-12-19T11:26:09Z","description":"","disabled":false}]}]}}}`
	usage, err := agySource(t, "1.5.30", out, "", nil, &calls).ReadAgent(context.Background(), agyAgent(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "antigravity" || usage.Plan != "" {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Primary != nil {
		t.Fatalf("primary = %+v, want nil on a weekly-only account", usage.Primary)
	}
	if usage.Secondary == nil {
		t.Fatal("secondary is nil, want the Gemini weekly window")
	}
	if usage.Secondary.Label != "Gemini" || usage.Secondary.Window != 7*24*time.Hour {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
	if math.Abs(usage.Secondary.UsedPercent-25.43) > 0.001 {
		t.Fatalf("used = %v, want ~25.43", usage.Secondary.UsedPercent)
	}
	if usage.Secondary.ResetsAt != time.Date(2026, 12, 19, 11, 26, 9, 0, time.UTC) {
		t.Fatalf("resets = %v", usage.Secondary.ResetsAt)
	}
	if len(usage.Others) != 0 {
		t.Fatalf("others = %+v, want empty", usage.Others)
	}
}

func TestAntigravityFullAnswerMapsFamilies(t *testing.T) {
	var calls []agyCall
	out := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"gemini-5h","window":"5h","remaining_fraction":0.5,"reset_time":"2026-12-16T12:00:00Z","description":"","disabled":false},
			{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.25,"reset_time":"2026-12-19T11:26:09Z","description":"","disabled":false},
			{"id":"gemini-off","window":"weekly","remaining_fraction":0.9,"disabled":true}
		]},
		{"name":"Claude and GPT","buckets":[
			{"id":"3p-5h","window":"5h","remaining_fraction":0.4,"description":"","disabled":false},
			{"id":"3p-weekly","window":"weekly","remaining_fraction":0.8,"reset_time":"2026-12-20T00:00:00Z","description":"","disabled":false}
		]},
		{"name":"Gemini Argon","buckets":[
			{"id":"gemini-argon-5h","window":"5h","remaining_fraction":0.3,"reset_time":"1970-01-01T00:00:00Z","description":"","disabled":false},
			{"id":"gemini-argon-weekly","window":"weekly","remaining_fraction":1,"reset_time":"2027-01-01T00:00:00Z","description":"","disabled":false}
		]},
		{"name":"Gemini Carbon","buckets":[
			{"id":"gemini-carbon-weekly","window":"weekly","remaining_fraction":0.6,"reset_time":"2026-12-21T00:00:00Z","description":"","disabled":false}
		]},
		{"name":"Other Group","buckets":[
			{"id":"custom-bucket","window":"5h","remaining_fraction":0.2,"reset_time":"2026-12-17T00:00:00Z","description":"","disabled":false}
		]}
	]}}}`
	usage, err := agySource(t, "agy version 1.5.30", out, "", nil, &calls).ReadAgent(context.Background(), agyAgent(t, nil))
	if err != nil {
		t.Fatal(err)
	}

	if usage.Primary == nil || usage.Primary.Label != "Gemini" || usage.Primary.Window != 5*time.Hour ||
		math.Abs(usage.Primary.UsedPercent-50) > 0.001 || usage.Primary.ResetsAt.IsZero() {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	if usage.Secondary == nil || usage.Secondary.Label != "Gemini" || usage.Secondary.Window != 7*24*time.Hour ||
		math.Abs(usage.Secondary.UsedPercent-75) > 0.001 {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
	if len(usage.Others) != 6 {
		t.Fatalf("others = %+v", usage.Others)
	}
	byLabel := map[string][]valueobject.UsageWindow{}
	for _, w := range usage.Others {
		byLabel[w.Label] = append(byLabel[w.Label], w)
	}
	// 3p: 5h then weekly, both labelled "Claude & GPT".
	if got := byLabel["Claude & GPT"]; len(got) != 2 || got[0].Window != 5*time.Hour || got[1].Window != 7*24*time.Hour {
		t.Fatalf("3p others = %+v", got)
	}
	// Argon: the 1970 reset and the untouched reset both drop.
	if got := byLabel["Gemini Argon"]; len(got) != 2 || !got[0].ResetsAt.IsZero() || !got[1].ResetsAt.IsZero() {
		t.Fatalf("argon others = %+v", got)
	}
	if got := byLabel["Gemini Carbon"]; len(got) != 1 || got[0].Window != 7*24*time.Hour || got[0].ResetsAt.IsZero() {
		t.Fatalf("carbon others = %+v", got)
	}
	if got := byLabel["Other Group"]; len(got) != 1 || got[0].Label != "Other Group" {
		t.Fatalf("other group = %+v", got)
	}
	for _, w := range usage.Others {
		if w.Label == "" {
			t.Fatalf("other window without label = %+v", w)
		}
	}
}

// TestAntigravityRealCLIAnswer is the verbatim `agy usage --json` output of
// agy 1.5.31 on a free account, captured 2026-12-16: the answer carries
// top-level conversation_id/num_turns/response fields the parser must ignore.
func TestAntigravityRealCLIAnswer(t *testing.T) {
	var calls []agyCall
	out := `{"conversation_id":"","status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t75%\t2026-12-19T11:26:09Z\n","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"description":"Within each group, models share a weekly limit.","groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Hydrogen","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","description":"You have used some of your weekly limit, it will fully refresh in 3 days, 10 hours.","window":"weekly","remaining_fraction":0.7457320094108582,"reset_time":"2026-12-19T11:26:09Z"}]}]}}}`
	usage, err := agySource(t, "1.5.31", out, "", nil, &calls).ReadAgent(context.Background(), agyAgent(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Primary != nil || usage.Secondary == nil || len(usage.Others) != 0 {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Secondary.Label != "Gemini" || usage.Secondary.Window != 7*24*time.Hour {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
	if math.Abs(usage.Secondary.UsedPercent-25.43) > 0.01 {
		t.Fatalf("used = %v, want ~25.43", usage.Secondary.UsedPercent)
	}
}

func TestAntigravityBelowMinimumVersionIsUnsupportedAndNeverRunsUsage(t *testing.T) {
	var calls []agyCall
	_, err := agySource(t, "1.5.21", `{"status":"SUCCESS"}`, "", nil, &calls).ReadAgent(context.Background(), agyAgent(t, nil))
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("err = %v, want unsupported", err)
	}
	for _, call := range calls {
		if slices.Equal(call.args, []string{"usage", "--json"}) {
			t.Fatalf("usage ran on an old CLI: %+v", call)
		}
	}
	if len(calls) != 1 || !slices.Equal(calls[0].args, []string{"--version"}) {
		t.Fatalf("calls = %+v, want only --version", calls)
	}
}

func TestAntigravityMinimumVersionRunsUsageJSON(t *testing.T) {
	var calls []agyCall
	out := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.5,"disabled":false}]}]}}}`
	usage, err := agySource(t, "1.5.22", out, "", nil, &calls).ReadAgent(context.Background(), agyAgent(t, map[string]string{"AGY_FLAG": "1"}))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "antigravity" || usage.Secondary == nil {
		t.Fatalf("usage = %+v", usage)
	}
	var usageCall *agyCall
	for i := range calls {
		for _, arg := range calls[i].args {
			if arg == "-p" {
				t.Fatalf("runner saw a prompt arg: %+v", calls[i])
			}
		}
		if slices.Equal(calls[i].args, []string{"usage", "--json"}) {
			usageCall = &calls[i]
		}
	}
	if usageCall == nil {
		t.Fatalf("calls = %+v, want usage --json", calls)
	}
	if usageCall.name != "agy" {
		t.Fatalf("command = %q, want agy", usageCall.name)
	}
	if !slices.Contains(usageCall.env, "AGY_FLAG=1") {
		t.Fatalf("env = %v, want the agent's AGY_FLAG", usageCall.env)
	}
	if usageCall.dir == "" {
		t.Fatal("usage ran without a scratch dir")
	}
	if _, err := os.Stat(usageCall.dir); !os.IsNotExist(err) {
		t.Fatalf("scratch dir %s still exists after the read (err=%v)", usageCall.dir, err)
	}
}

func TestAntigravitySignInPromptIsSignedOut(t *testing.T) {
	for _, tc := range []struct{ name, out, errOut string }{
		{"stdout", "Authentication required", ""},
		{"stderr", "", "Please sign in to continue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []agyCall
			usage, err := agySource(t, "1.5.30", tc.out, tc.errOut, nil, &calls).ReadAgent(context.Background(), agyAgent(t, nil))
			if !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
				t.Fatalf("err = %v, want signed out", err)
			}
			if usage.Provider != "antigravity" {
				t.Fatalf("provider = %q", usage.Provider)
			}
		})
	}
}

func TestAntigravityBilledPromptAnswerIsAnError(t *testing.T) {
	var calls []agyCall
	out := `{"num_turns":1,"conversation_id":"c_123","response":"hi"}`
	usage, err := agySource(t, "1.5.30", out, "", nil, &calls).ReadAgent(context.Background(), agyAgent(t, nil))
	if err == nil || errors.Is(err, dservice.ErrPlanUsageSignedOut) || errors.Is(err, dservice.ErrPlanUsageUnsupported) || errors.Is(err, dservice.ErrPlanUsageExpired) {
		t.Fatalf("err = %v, want a plain billed-prompt error", err)
	}
	if usage.Primary != nil || usage.Secondary != nil || len(usage.Others) != 0 {
		t.Fatalf("billed output was used: %+v", usage)
	}
}

func TestAntigravityDeadlineReturnsAnError(t *testing.T) {
	var calls []agyCall
	run := func(ctx context.Context, _ []string, _ string, _ string, args ...string) ([]byte, []byte, error) {
		calls = append(calls, agyCall{args: append([]string(nil), args...)})
		if slices.Equal(args, []string{"--version"}) {
			return []byte("1.5.30"), nil, nil
		}
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	src := New(http.DefaultClient, guardFiles{t}, Options{Run: run})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := src.ReadAgent(ctx, agyAgent(t, nil))
	if err == nil {
		t.Fatal("err = nil, want the deadline error")
	}
	if errors.Is(err, dservice.ErrPlanUsageSignedOut) || errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("err = %v, want the run failure", err)
	}
}

// agyScript writes a fake agy CLI and returns its path. On usage it prints
// usageOut on stdout, usageErrOut on stderr, then sleeps forever unless
// sleep is 0.
func agyScript(t *testing.T, usageOut, usageErrOut string, sleep time.Duration) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake CLI is a POSIX shell script")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "agy")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo 1.5.30; exit 0; fi\n" +
		"if [ \"$1\" = \"usage\" ]; then\n" +
		"  printf '%s' '" + usageOut + "'\n" +
		"  printf '%s' '" + usageErrOut + "' >&2\n"
	if sleep > 0 {
		script += "  sleep " + fmt.Sprint(int(sleep.Seconds())) + "\n"
	}
	script += "  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAntigravityKillsTheProcessOnASignInPrompt(t *testing.T) {
	path := agyScript(t, "", "Authentication required", 30*time.Second)
	start := time.Now()
	_, err := New(http.DefaultClient, guardFiles{t}, Options{}).ReadAgent(context.Background(), testAgent(t, path, nil))
	if !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
		t.Fatalf("err = %v, want signed out", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("read took %v; the sign-in prompt did not kill the child", elapsed)
	}
}

func TestAntigravityDeadlineKillsTheProcessTree(t *testing.T) {
	path := agyScript(t, `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`, "", 30*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := New(http.DefaultClient, guardFiles{t}, Options{}).ReadAgent(ctx, testAgent(t, path, nil))
	if err == nil {
		t.Fatal("err = nil, want the deadline error")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("read took %v; the deadline did not kill the child", elapsed)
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

// --- billing-balance readers (#280 chapter A) ---

func balanceOpts(srv *httptest.Server) Options {
	return Options{
		OpenRouterURL: srv.URL,
		DeepSeekURL:   srv.URL,
		MoonshotURL:   srv.URL,
		MoonshotCNURL: srv.URL,
		VercelURL:     srv.URL,
	}
}

func TestReadBalanceOpenRouterKeyLimit(t *testing.T) {
	var sawPath, sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath, sawAuth = r.URL.Path, r.Header.Get("Authorization")
		fmt.Fprint(w, `{"data":{"limit":100,"limit_remaining":75,"usage":25,"usage_daily":0.30,"usage_monthly":12.00}}`)
	}))
	defer srv.Close()
	src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
	usage, err := src.ReadBalance(context.Background(), "https://openrouter.ai/api/v1", "or-key")
	if err != nil {
		t.Fatal(err)
	}
	if sawPath != "/v1/key" || sawAuth != "Bearer or-key" {
		t.Fatalf("request = %s %q", sawPath, sawAuth)
	}
	if usage.Provider != "openrouter" {
		t.Fatalf("provider = %q", usage.Provider)
	}
	if usage.Balance == nil || usage.Balance.Amount != "75" || usage.Balance.Currency != "USD" || usage.Balance.AsOf.IsZero() {
		t.Fatalf("balance = %+v", usage.Balance)
	}
	if usage.Primary == nil || usage.Primary.Label != "Key limit" || usage.Primary.UsedPercent != 25 || usage.Primary.Window != 0 {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	if usage.Spend == nil || usage.Spend.Today != "0.30" || usage.Spend.Month != "12.00" || usage.Spend.Currency != "USD" {
		t.Fatalf("spend = %+v", usage.Spend)
	}
}

func TestReadBalanceOpenRouterNoLimitIsSpendOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":{"limit":null,"limit_remaining":null,"usage":12.3,"usage_daily":0.30,"usage_monthly":12.00}}`)
	}))
	defer srv.Close()
	src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
	usage, err := src.ReadBalance(context.Background(), "https://openrouter.ai/api/v1", "or-key")
	if err != nil {
		t.Fatal(err)
	}
	if usage.Balance != nil || usage.Primary != nil || usage.Secondary != nil {
		t.Fatalf("usage = %+v, want balance and windows nil", usage)
	}
	if usage.Spend == nil || usage.Spend.Today != "0.30" || usage.Spend.Month != "12.00" || usage.Spend.Currency != "USD" {
		t.Fatalf("spend = %+v", usage.Spend)
	}
}

func TestReadBalanceDeepSeekUsesFirstBalanceInfo(t *testing.T) {
	for _, tc := range []struct {
		name     string
		body     string
		amount   string
		currency string
	}{
		{"CNY first", `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"12.34"},{"currency":"USD","total_balance":"5.00"}]}`, "12.34", "CNY"},
		{"USD", `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"7.89"}]}`, "7.89", "USD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sawPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sawPath = r.URL.Path
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
			usage, err := src.ReadBalance(context.Background(), "https://api.deepseek.com/v1", "ds-key")
			if err != nil {
				t.Fatal(err)
			}
			if sawPath != "/user/balance" {
				t.Fatalf("path = %q", sawPath)
			}
			if usage.Provider != "deepseek" || usage.Balance == nil || usage.Balance.Amount != tc.amount || usage.Balance.Currency != tc.currency {
				t.Fatalf("usage = %+v", usage)
			}
			if usage.Primary != nil || usage.Spend != nil {
				t.Fatalf("usage = %+v, want no windows or spend", usage)
			}
		})
	}
}

func TestReadBalanceDeepSeekEmptyBalanceInfos(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"is_available":true,"balance_infos":[]}`)
	}))
	defer srv.Close()
	src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
	usage, err := src.ReadBalance(context.Background(), "https://api.deepseek.com/v1", "ds-key")
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "deepseek" || usage.Balance != nil {
		t.Fatalf("usage = %+v, want provider with no balance", usage)
	}
}

func TestReadBalanceKimiInternationalIsUSD(t *testing.T) {
	var sawPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		fmt.Fprint(w, `{"data":{"available_balance":-0.50,"cash_balance":1.25,"voucher_balance":2.50}}`)
	}))
	defer srv.Close()
	src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
	usage, err := src.ReadBalance(context.Background(), "https://api.moonshot.ai/v1", "kimi-key")
	if err != nil {
		t.Fatal(err)
	}
	if sawPath != "/v1/users/me/balance" {
		t.Fatalf("path = %q", sawPath)
	}
	if usage.Provider != "kimi" || usage.Balance == nil || usage.Balance.Amount != "-0.50" || usage.Balance.Currency != "USD" {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestReadBalanceKimiChinaIsCNY(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":{"available_balance":88.80,"cash_balance":80.00,"voucher_balance":8.80}}`)
	}))
	defer srv.Close()
	src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
	usage, err := src.ReadBalance(context.Background(), "https://api.moonshot.cn/v1", "kimi-key")
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "kimi" || usage.Balance == nil || usage.Balance.Amount != "88.80" || usage.Balance.Currency != "CNY" {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestReadBalanceVercelCredits(t *testing.T) {
	var sawPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		fmt.Fprint(w, `{"balance":"4.21","total_used":"0.79"}`)
	}))
	defer srv.Close()
	src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
	usage, err := src.ReadBalance(context.Background(), "https://ai-gateway.vercel.sh/v1", "vc-key")
	if err != nil {
		t.Fatal(err)
	}
	if sawPath != "/v1/credits" {
		t.Fatalf("path = %q", sawPath)
	}
	if usage.Provider != "vercel" || usage.Balance == nil || usage.Balance.Amount != "4.21" || usage.Balance.Currency != "USD" {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Primary != nil || usage.Secondary != nil || usage.Spend != nil {
		t.Fatalf("usage = %+v, want balance only", usage)
	}
}

func TestReadBalanceEmptyKeyIsSignedOutWithoutHTTP(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{}`)
	}))
	defer srv.Close()
	src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
	for _, endpoint := range []string{
		"https://openrouter.ai/api/v1",
		"https://api.deepseek.com/v1",
		"https://api.moonshot.ai/v1",
		"https://api.moonshot.cn/v1",
		"https://ai-gateway.vercel.sh/v1",
	} {
		if _, err := src.ReadBalance(context.Background(), endpoint, "  "); !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
			t.Fatalf("ReadBalance(%q, blank) err = %v, want signed out", endpoint, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("HTTP calls = %d, want 0", calls.Load())
	}
}

func TestReadBalanceRefusedKeyIsExpired(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		for _, endpoint := range []string{
			"https://openrouter.ai/api/v1",
			"https://api.deepseek.com/v1",
			"https://api.moonshot.ai/v1",
			"https://api.moonshot.cn/v1",
			"https://ai-gateway.vercel.sh/v1",
		} {
			src := New(srv.Client(), guardFiles{t}, balanceOpts(srv))
			if _, err := src.ReadBalance(context.Background(), endpoint, "bad-key"); !errors.Is(err, dservice.ErrPlanUsageExpired) {
				t.Fatalf("status %d endpoint %q err = %v, want expired", status, endpoint, err)
			}
		}
		srv.Close()
	}
}

func TestReadBalanceUnmatchedEndpointIsUnsupported(t *testing.T) {
	src := New(http.DefaultClient, guardFiles{t}, Options{})
	if _, err := src.ReadBalance(context.Background(), "https://api.openai.com/v1", "key"); !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("err = %v, want unsupported", err)
	}
	if _, err := src.ReadBalance(context.Background(), "https://openrouter.ai.evil.example/v1", "key"); !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("lookalike err = %v, want unsupported", err)
	}
}
