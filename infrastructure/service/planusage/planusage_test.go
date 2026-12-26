package planusage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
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

func codexSource(server *httptest.Server, files fakeFiles) *Source {
	return New(server.Client(), files, Options{CodexURL: server.URL})
}

// fakeQuota is the AgentQuotaSource the claude/codex agent reads go
// through; calls counts the asks.
type fakeQuota struct {
	usage valueobject.PlanUsage
	err   error
	calls int
}

func (f *fakeQuota) Quota(context.Context, *aggregate.Agent) (valueobject.PlanUsage, error) {
	f.calls++
	return f.usage, f.err
}

// Claude and Codex agents report their own usage over ACP; the read asks
// the quota source and never opens the sign-in files their CLIs keep —
// guardFiles fails the test on any host file or database read.
func TestReadAgentClaudeAndCodexAskTheQuotaSource(t *testing.T) {
	quota := &fakeQuota{usage: valueobject.PlanUsage{Plan: "pro", Primary: &valueobject.UsageWindow{UsedPercent: 42, Window: 5 * time.Hour}}}
	src := New(http.DefaultClient, guardFiles{t}, Options{Quota: quota})
	for _, tc := range []struct{ command, brand string }{
		{"claude-agent-acp", "claude"},
		{"codex-acp", "codex"},
	} {
		usage, err := src.ReadAgent(context.Background(), testAgent(t, tc.command, map[string]string{}))
		if err != nil {
			t.Fatal(err)
		}
		if usage.Provider != tc.brand || usage.Plan != "pro" || usage.Primary == nil || usage.Primary.UsedPercent != 42 {
			t.Fatalf("%s usage = %+v", tc.command, usage)
		}
	}
	if quota.calls != 2 {
		t.Fatalf("quota calls = %d, want 2", quota.calls)
	}
}

func TestReadAgentClaudeWithoutQuotaSourceIsUnsupported(t *testing.T) {
	src := New(http.DefaultClient, guardFiles{t}, Options{})
	usage, err := src.ReadAgent(context.Background(), testAgent(t, "claude-agent-acp", map[string]string{}))
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("err = %v, want unsupported", err)
	}
	if usage.Provider != "claude" {
		t.Fatalf("provider = %q", usage.Provider)
	}
}

func TestReadChatGPTSendsSignInBearerAndMapsWindows(t *testing.T) {
	var sawAuth, sawAccount, sawUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/wham/usage" {
			t.Errorf("path %s", r.URL.Path)
		}
		sawAuth, sawAccount = r.Header.Get("Authorization"), r.Header.Get("ChatGPT-Account-Id")
		sawUA = r.Header.Get("User-Agent")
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
	if sawUA != wire.UserAgent() {
		t.Fatalf("User-Agent = %q, want %q", sawUA, wire.UserAgent())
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

// Every reader that goes through doJSON maps a 429 the same way: the
// error carries the provider's Retry-After for the application's quiet.
func TestChatGPT429CarriesTheProviderWait(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{
		{"471", 471 * time.Second},
		{"0", 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", tc.header)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		_, err := codexSource(srv, fakeFiles{}).ReadChatGPT(context.Background(), "vault-tok", "acct-9")
		srv.Close()
		ae := apperror.As(err)
		var delayed interface{ RetryAfter() time.Duration }
		var retry time.Duration
		if errors.As(err, &delayed) {
			retry = delayed.RetryAfter()
		}
		if ae.StatusCode() != http.StatusTooManyRequests || !ae.IsUpstream() || retry != tc.want {
			t.Fatalf("Retry-After %q: status=%d upstream=%v retry=%v", tc.header, ae.StatusCode(), ae.IsUpstream(), retry)
		}
		if err.Error() != "Codex is limiting usage checks; NusaShell will try again later" {
			t.Fatalf("err = %q", err.Error())
		}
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

// cursorUsageServer answers the usage endpoint through decide — which
// sees the bearer token — and counts the calls; the plan endpoint always
// answers planBody.
func cursorUsageServer(t *testing.T, decide func(token string) (int, string), planBody string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/aiserver.v1.DashboardService/GetCurrentPeriodUsage":
			calls.Add(1)
			status, body := decide(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			w.WriteHeader(status)
			fmt.Fprint(w, body)
		case "/aiserver.v1.DashboardService/GetPlanInfo":
			fmt.Fprint(w, planBody)
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

const cursorUsageOK = `{"billingCycleStart":"1795695808000","billingCycleEnd":"1798287808000","planUsage":{"totalPercentUsed":40}}`

// cursorRenewFiles starts with old-token in the agent's auth.json; the Run
// stub swaps in new-token, like `cursor-agent models` rewriting the store.
func cursorRenewFiles() fakeFiles {
	return fakeFiles{"/cfg/cursor/auth.json": `{"accessToken":"old-token"}`}
}

func cursorRenewEnv() map[string]string {
	return map[string]string{"XDG_CONFIG_HOME": "/cfg", "ZZZ": "last", "AAA": "first"}
}

func TestCursorExpiredTokenRenewsThroughModels(t *testing.T) {
	files := cursorRenewFiles()
	srv, usageCalls := cursorUsageServer(t, func(token string) (int, string) {
		if token == "new-token" {
			return http.StatusOK, cursorUsageOK
		}
		return http.StatusUnauthorized, `{}`
	}, `{"planInfo":{"planName":"Pro"}}`)
	var runs atomic.Int32
	var runName, runDir string
	var runArgs, runEnv []string
	run := func(_ context.Context, env []string, dir string, name string, args ...string) ([]byte, []byte, error) {
		runs.Add(1)
		runName, runArgs, runEnv, runDir = name, append([]string(nil), args...), append([]string(nil), env...), dir
		files["/cfg/cursor/auth.json"] = `{"accessToken":"new-token"}`
		return []byte("renewed"), nil, nil
	}
	src := New(srv.Client(), files, Options{CursorURL: srv.URL, Run: run})
	usage, err := src.ReadAgent(context.Background(), testAgent(t, "cursor-agent", cursorRenewEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "cursor" || usage.Plan != "Pro" || usage.Primary == nil || usage.Primary.UsedPercent != 40 {
		t.Fatalf("usage = %+v", usage)
	}
	if runs.Load() != 1 || runName != "cursor-agent" || strings.Join(runArgs, " ") != "models" {
		t.Fatalf("run = %d %s %v", runs.Load(), runName, runArgs)
	}
	wantEnv := []string{"AAA=first", "XDG_CONFIG_HOME=/cfg", "ZZZ=last"}
	if !slices.Equal(runEnv, wantEnv) {
		t.Fatalf("run env = %v, want %v", runEnv, wantEnv)
	}
	if runDir != os.TempDir() {
		t.Fatalf("run dir = %q", runDir)
	}
	if usageCalls.Load() != 2 {
		t.Fatalf("usage calls = %d, want 2", usageCalls.Load())
	}
}

func TestCursorRenewalIgnoresTheRunError(t *testing.T) {
	files := cursorRenewFiles()
	srv, _ := cursorUsageServer(t, func(token string) (int, string) {
		if token == "new-token" {
			return http.StatusOK, cursorUsageOK
		}
		return http.StatusUnauthorized, `{}`
	}, `{"planInfo":{"planName":"Pro"}}`)
	var runs atomic.Int32
	run := func(_ context.Context, _ []string, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		runs.Add(1)
		files["/cfg/cursor/auth.json"] = `{"accessToken":"new-token"}`
		return nil, []byte("exit status 1"), errors.New("exit status 1")
	}
	src := New(srv.Client(), files, Options{CursorURL: srv.URL, Run: run})
	usage, err := src.ReadAgent(context.Background(), testAgent(t, "cursor-agent", cursorRenewEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Primary == nil || usage.Primary.UsedPercent != 40 || runs.Load() != 1 {
		t.Fatalf("usage = %+v runs = %d", usage, runs.Load())
	}
}

func TestCursorUnchangedTokenStaysExpired(t *testing.T) {
	files := cursorRenewFiles()
	srv, usageCalls := cursorUsageServer(t, func(string) (int, string) {
		return http.StatusUnauthorized, `{}`
	}, `{"planInfo":{"planName":"Pro"}}`)
	var runs atomic.Int32
	run := func(_ context.Context, _ []string, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		runs.Add(1)
		return nil, nil, nil
	}
	src := New(srv.Client(), files, Options{CursorURL: srv.URL, Run: run})
	_, err := src.ReadAgent(context.Background(), testAgent(t, "cursor-agent", cursorRenewEnv()))
	if !errors.Is(err, dservice.ErrPlanUsageExpired) {
		t.Fatalf("err = %v, want expired", err)
	}
	if runs.Load() != 1 || usageCalls.Load() != 1 {
		t.Fatalf("runs = %d usage calls = %d, want 1 and 1", runs.Load(), usageCalls.Load())
	}
}

func TestCursorRenewalOnlyRunsOnExpired(t *testing.T) {
	for _, tc := range []struct {
		name      string
		files     fakeFiles
		decide    func(string) (int, string)
		wantErr   error
		wantCalls int32
	}{
		{"success", cursorRenewFiles(), func(string) (int, string) { return http.StatusOK, cursorUsageOK }, nil, 1},
		{"signed out", fakeFiles{}, nil, dservice.ErrPlanUsageSignedOut, 0},
		{"rate limited", cursorRenewFiles(), func(string) (int, string) { return http.StatusTooManyRequests, `{}` }, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, usageCalls := cursorUsageServer(t, tc.decide, `{"planInfo":{"planName":"Pro"}}`)
			var runs atomic.Int32
			run := func(_ context.Context, _ []string, _ string, _ string, _ ...string) ([]byte, []byte, error) {
				runs.Add(1)
				return nil, nil, nil
			}
			src := New(srv.Client(), tc.files, Options{CursorURL: srv.URL, Run: run})
			_, err := src.ReadAgent(context.Background(), testAgent(t, "cursor-agent", cursorRenewEnv()))
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			} else if tc.name == "rate limited" {
				if err == nil {
					t.Fatal("want a rate-limit error")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if runs.Load() != 0 {
				t.Fatalf("renewal ran %d times", runs.Load())
			}
			if usageCalls.Load() != tc.wantCalls {
				t.Fatalf("usage calls = %d, want %d", usageCalls.Load(), tc.wantCalls)
			}
		})
	}
}

func TestCursorSecondExpiredAnswerIsReturned(t *testing.T) {
	files := cursorRenewFiles()
	srv, usageCalls := cursorUsageServer(t, func(token string) (int, string) {
		return http.StatusUnauthorized, `{}`
	}, `{"planInfo":{"planName":"Pro"}}`)
	var runs atomic.Int32
	run := func(_ context.Context, _ []string, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		runs.Add(1)
		files["/cfg/cursor/auth.json"] = `{"accessToken":"new-token"}`
		return nil, nil, nil
	}
	src := New(srv.Client(), files, Options{CursorURL: srv.URL, Run: run})
	_, err := src.ReadAgent(context.Background(), testAgent(t, "cursor-agent", cursorRenewEnv()))
	if !errors.Is(err, dservice.ErrPlanUsageExpired) {
		t.Fatalf("err = %v, want expired", err)
	}
	if runs.Load() != 1 || usageCalls.Load() != 2 {
		t.Fatalf("runs = %d usage calls = %d, want 1 and 2", runs.Load(), usageCalls.Load())
	}
}

// An npx-style launcher resolves to the cursor brand for the read, but the
// renewal run needs the cursor-agent command itself.
func cursorAgentLauncher(t *testing.T) (command string, cleanup func()) {
	t.Helper()
	dir := t.TempDir()
	cursor := filepath.Join(dir, "cursor-agent")
	if err := os.WriteFile(cursor, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(dir, "agent")
	if err := os.Symlink(cursor, launcher); err != nil {
		t.Skip("symlink:", err)
	}
	return launcher, func() {}
}

func TestReadAgentAgentSymlinkResolvesToCursor(t *testing.T) {
	command, _ := cursorAgentLauncher(t)
	files := fakeFiles{"/cfg/cursor/auth.json": `{"accessToken":"live-token"}`}
	srv, _ := cursorUsageServer(t, func(string) (int, string) {
		return http.StatusOK, cursorUsageOK
	}, `{"planInfo":{"planName":"Pro"}}`)
	src := New(srv.Client(), files, Options{CursorURL: srv.URL})
	usage, err := src.ReadAgent(context.Background(), testAgent(t, command, map[string]string{"XDG_CONFIG_HOME": "/cfg"}))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Provider != "cursor" || usage.Primary == nil || usage.Primary.UsedPercent != 40 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestReadAgentAgentNotResolvingToCursorStaysUnsupported(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "not-cursor")
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(dir, "agent")
	if err := os.Symlink(other, launcher); err != nil {
		t.Skip("symlink:", err)
	}
	src := New(http.DefaultClient, fakeFiles{}, Options{})
	usage, err := src.ReadAgent(context.Background(), testAgent(t, launcher, nil))
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("err = %v, want unsupported", err)
	}
	if usage.Provider != "" {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestCursorRenewRunsConfiguredAgentLauncher(t *testing.T) {
	command, _ := cursorAgentLauncher(t)
	files := cursorRenewFiles()
	srv, _ := cursorUsageServer(t, func(token string) (int, string) {
		if token == "new-token" {
			return http.StatusOK, cursorUsageOK
		}
		return http.StatusUnauthorized, `{}`
	}, `{"planInfo":{"planName":"Pro"}}`)
	var runName string
	var runArgs []string
	run := func(_ context.Context, _ []string, _ string, name string, args ...string) ([]byte, []byte, error) {
		runName = name
		runArgs = append([]string(nil), args...)
		files["/cfg/cursor/auth.json"] = `{"accessToken":"new-token"}`
		return nil, nil, nil
	}
	src := New(srv.Client(), files, Options{CursorURL: srv.URL, Run: run})
	usage, err := src.ReadAgent(context.Background(), testAgent(t, command, cursorRenewEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if usage.Primary == nil || usage.Primary.UsedPercent != 40 {
		t.Fatalf("usage = %+v", usage)
	}
	if runName != command || strings.Join(runArgs, " ") != "models" {
		t.Fatalf("renew run = %q %v, want %q [models]", runName, runArgs, command)
	}
}

func TestCursorLauncherDoesNotRenew(t *testing.T) {
	files := cursorRenewFiles()
	srv, usageCalls := cursorUsageServer(t, func(string) (int, string) {
		return http.StatusUnauthorized, `{}`
	}, `{"planInfo":{"planName":"Pro"}}`)
	var runs atomic.Int32
	run := func(_ context.Context, _ []string, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		runs.Add(1)
		return nil, nil, nil
	}
	src := New(srv.Client(), files, Options{CursorURL: srv.URL, Run: run})
	a, err := aggregate.NewAgent("agent", "Agent", "npx", []string{"cursor-agent"}, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetEnv(cursorRenewEnv()); err != nil {
		t.Fatal(err)
	}
	_, err = src.ReadAgent(context.Background(), &a)
	if !errors.Is(err, dservice.ErrPlanUsageExpired) {
		t.Fatalf("err = %v, want expired", err)
	}
	if runs.Load() != 0 || usageCalls.Load() != 1 {
		t.Fatalf("runs = %d usage calls = %d, want 0 and 1", runs.Load(), usageCalls.Load())
	}
}

// devinEnv isolates the read from the host's variables: envValue prefers
// the agent env map even when a value is empty.
func devinEnv(extra map[string]string) map[string]string {
	env := map[string]string{"WINDSURF_API_KEY": "", "XDG_DATA_HOME": "", "HOME": "", "APPDATA": ""}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

func devinTLSServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func devinCred(serverURL, key string) string {
	return fmt.Sprintf("windsurf_api_key = %q\napi_server_url = %q\n", key, serverURL)
}

func TestDevinMapsThePlanStatusAnswer(t *testing.T) {
	var sawPath, sawMethod, sawToken, sawConnect string
	var sawBody []byte
	srv := devinTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath, sawMethod = r.URL.Path, r.Method
		sawToken, sawConnect = r.Header.Get("x-auth-token"), r.Header.Get("Connect-Protocol-Version")
		sawBody, _ = io.ReadAll(r.Body)
		fmt.Fprint(w, `{"planStatus":{"dailyQuotaRemainingPercent":100,"weeklyQuotaRemainingPercent":98,"dailyQuotaResetAtUnix":"1798012800","weeklyQuotaResetAtUnix":"1798358400","planInfo":{"planName":"Pro","billingStrategy":"BILLING_STRATEGY_QUOTA"}}}`)
	}))
	files := fakeFiles{"/xdg/devin/credentials.toml": devinCred(srv.URL, "devin-token")}
	src := New(srv.Client(), files, Options{DevinURL: "https://unused.invalid"})
	usage, err := src.ReadAgent(context.Background(), testAgent(t, "devin", devinEnv(map[string]string{"XDG_DATA_HOME": "/xdg"})))
	if err != nil {
		t.Fatal(err)
	}
	if sawPath != "/exa.seat_management_pb.SeatManagementService/GetPlanStatus" || sawMethod != http.MethodPost {
		t.Fatalf("request = %s %s", sawMethod, sawPath)
	}
	if sawToken != "devin-token" || sawConnect != "1" || string(sawBody) != "{}" {
		t.Fatalf("headers/body = token %q connect %q body %q", sawToken, sawConnect, sawBody)
	}
	if usage.Provider != "devin" || usage.Plan != "Pro" || usage.Primary == nil || usage.Secondary == nil {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Primary.UsedPercent != 0 || usage.Primary.Window != 24*time.Hour || !usage.Primary.ResetsAt.Equal(time.Unix(1798012800, 0)) {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	if usage.Secondary.UsedPercent != 2 || usage.Secondary.Window != 7*24*time.Hour || !usage.Secondary.ResetsAt.Equal(time.Unix(1798358400, 0)) {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
}

func TestDevinWindowRules(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr bool
		check   func(t *testing.T, u valueobject.PlanUsage)
	}{
		{
			"omitted percent with a reset is fully used",
			`{"planStatus":{"dailyQuotaResetAtUnix":"1798012800","weeklyQuotaRemainingPercent":98,"weeklyQuotaResetAtUnix":"1798358400","planInfo":{"planName":"Pro"}}}`,
			false,
			func(t *testing.T, u valueobject.PlanUsage) {
				if u.Primary == nil || u.Primary.UsedPercent != 100 || u.Primary.Window != 24*time.Hour || !u.Primary.ResetsAt.Equal(time.Unix(1798012800, 0)) {
					t.Fatalf("primary = %+v", u.Primary)
				}
				if u.Secondary == nil || u.Secondary.UsedPercent != 2 {
					t.Fatalf("secondary = %+v", u.Secondary)
				}
			},
		},
		{
			"percent without a reset still windows",
			`{"planStatus":{"dailyQuotaRemainingPercent":40,"planInfo":{"planName":"Pro"}}}`,
			false,
			func(t *testing.T, u valueobject.PlanUsage) {
				if u.Primary == nil || u.Primary.UsedPercent != 60 || !u.Primary.ResetsAt.IsZero() {
					t.Fatalf("primary = %+v", u.Primary)
				}
				if u.Secondary != nil {
					t.Fatalf("secondary = %+v", u.Secondary)
				}
			},
		},
		{
			"hidden daily leaves only the weekly window",
			`{"planStatus":{"dailyQuotaRemainingPercent":100,"dailyQuotaResetAtUnix":"1798012800","weeklyQuotaRemainingPercent":98,"weeklyQuotaResetAtUnix":"1798358400","planInfo":{"planName":"Pro","hideDailyQuota":true}}}`,
			false,
			func(t *testing.T, u valueobject.PlanUsage) {
				if u.Primary != nil {
					t.Fatalf("primary = %+v", u.Primary)
				}
				if u.Secondary == nil || u.Secondary.UsedPercent != 2 {
					t.Fatalf("secondary = %+v", u.Secondary)
				}
			},
		},
		{
			"absent percent and reset means no window",
			`{"planStatus":{"weeklyQuotaRemainingPercent":98,"weeklyQuotaResetAtUnix":"1798358400","planInfo":{"planName":"Pro"}}}`,
			false,
			func(t *testing.T, u valueobject.PlanUsage) {
				if u.Primary != nil {
					t.Fatalf("primary = %+v", u.Primary)
				}
				if u.Secondary == nil || u.Secondary.UsedPercent != 2 {
					t.Fatalf("secondary = %+v", u.Secondary)
				}
			},
		},
		{
			"no windows is unsupported",
			`{"planStatus":{"planInfo":{"planName":"Pro"}}}`,
			true,
			func(t *testing.T, u valueobject.PlanUsage) {
				if u.Provider != "devin" {
					t.Fatalf("provider = %q", u.Provider)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := devinTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			files := fakeFiles{"/xdg/devin/credentials.toml": devinCred(srv.URL, "devin-token")}
			src := New(srv.Client(), files, Options{})
			usage, err := src.ReadAgent(context.Background(), testAgent(t, "devin", devinEnv(map[string]string{"XDG_DATA_HOME": "/xdg"})))
			if tc.wantErr {
				if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
					t.Fatalf("err = %v, want unsupported", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, usage)
		})
	}
}

func TestDevinCredentialFailures(t *testing.T) {
	t.Run("missing file is signed out", func(t *testing.T) {
		src := New(http.DefaultClient, fakeFiles{}, Options{})
		_, err := src.ReadAgent(context.Background(), testAgent(t, "devin", devinEnv(map[string]string{"XDG_DATA_HOME": "/xdg"})))
		if !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
			t.Fatalf("err = %v, want signed out", err)
		}
	})
	t.Run("empty key is signed out", func(t *testing.T) {
		files := fakeFiles{"/xdg/devin/credentials.toml": "windsurf_api_key = \"\"\napi_server_url = \"https://x\"\n"}
		src := New(http.DefaultClient, files, Options{})
		_, err := src.ReadAgent(context.Background(), testAgent(t, "devin", devinEnv(map[string]string{"XDG_DATA_HOME": "/xdg"})))
		if !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
			t.Fatalf("err = %v, want signed out", err)
		}
	})
	t.Run("broken toml does not leak the file", func(t *testing.T) {
		marker := "SUPER-SECRET-MARKER"
		files := fakeFiles{"/xdg/devin/credentials.toml": "windsurf_api_key = \"" + marker + "\"\nbroken === [\n"}
		src := New(http.DefaultClient, files, Options{})
		_, err := src.ReadAgent(context.Background(), testAgent(t, "devin", devinEnv(map[string]string{"XDG_DATA_HOME": "/xdg"})))
		if err == nil || errors.Is(err, dservice.ErrPlanUsageSignedOut) {
			t.Fatalf("err = %v", err)
		}
		if !strings.Contains(err.Error(), "could not be read") || strings.Contains(err.Error(), marker) {
			t.Fatalf("err = %q", err.Error())
		}
	})
}

func TestDevin401IsExpiredAnd429KeepsTheWait(t *testing.T) {
	cred := func(srv *httptest.Server) fakeFiles {
		return fakeFiles{"/xdg/devin/credentials.toml": devinCred(srv.URL, "devin-token")}
	}
	env := devinEnv(map[string]string{"XDG_DATA_HOME": "/xdg"})

	srv401 := devinTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	_, err := New(srv401.Client(), cred(srv401), Options{}).ReadAgent(context.Background(), testAgent(t, "devin", env))
	if !errors.Is(err, dservice.ErrPlanUsageExpired) {
		t.Fatalf("401 err = %v, want expired", err)
	}

	for _, header := range []string{"90", "0"} {
		srv := devinTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", header)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		_, err := New(srv.Client(), cred(srv), Options{}).ReadAgent(context.Background(), testAgent(t, "devin", env))
		ae := apperror.As(err)
		var delayed interface{ RetryAfter() time.Duration }
		var retry time.Duration
		if errors.As(err, &delayed) {
			retry = delayed.RetryAfter()
		}
		want := 90 * time.Second
		if header == "0" {
			want = 0
		}
		if ae.StatusCode() != http.StatusTooManyRequests || !ae.IsUpstream() || retry != want {
			t.Fatalf("Retry-After %q: status=%d upstream=%v retry=%v", header, ae.StatusCode(), ae.IsUpstream(), retry)
		}
		if err.Error() != "Devin is limiting usage checks; NusaShell will try again later" {
			t.Fatalf("err = %q", err.Error())
		}
	}
}

func TestDevinRejectsAPlainHTTPServer(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(srv.Close)
	files := fakeFiles{"/xdg/devin/credentials.toml": devinCred(srv.URL, "devin-token")}
	src := New(srv.Client(), files, Options{})
	_, err := src.ReadAgent(context.Background(), testAgent(t, "devin", devinEnv(map[string]string{"XDG_DATA_HOME": "/xdg"})))
	if err == nil || !strings.Contains(err.Error(), "not https") {
		t.Fatalf("err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("server saw %d requests", hits.Load())
	}
}

func TestDevinTokenNeverFollowsARedirect(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(target.Close)
	srv := devinTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", target.URL+r.URL.Path)
		w.WriteHeader(http.StatusFound)
	}))
	files := fakeFiles{"/xdg/devin/credentials.toml": devinCred(srv.URL, "devin-token")}
	src := New(srv.Client(), files, Options{})
	_, err := src.ReadAgent(context.Background(), testAgent(t, "devin", devinEnv(map[string]string{"XDG_DATA_HOME": "/xdg"})))
	if err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("redirect target saw %d requests", hits.Load())
	}
}

func TestDevinEnvKeyWinsOverTheFile(t *testing.T) {
	var sawToken string
	srv := devinTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawToken = r.Header.Get("x-auth-token")
		fmt.Fprint(w, `{"planStatus":{"dailyQuotaRemainingPercent":100,"dailyQuotaResetAtUnix":"1798012800","planInfo":{"planName":"Pro"}}}`)
	}))
	files := fakeFiles{"/xdg/devin/credentials.toml": devinCred("https://decoy.invalid", "file-token")}
	src := New(srv.Client(), files, Options{DevinURL: srv.URL})
	env := devinEnv(map[string]string{"WINDSURF_API_KEY": "env-token", "XDG_DATA_HOME": "/xdg"})
	if _, err := src.ReadAgent(context.Background(), testAgent(t, "devin", env)); err != nil {
		t.Fatal(err)
	}
	if sawToken != "env-token" {
		t.Fatalf("x-auth-token = %q, want env-token", sawToken)
	}
}

func TestDevinCredentialPaths(t *testing.T) {
	answer := `{"planStatus":{"dailyQuotaRemainingPercent":100,"dailyQuotaResetAtUnix":"1798012800","planInfo":{"planName":"Pro"}}}`
	for _, tc := range []struct {
		name string
		path string
		env  map[string]string
	}{
		{"xdg data home", "/xdg/devin/credentials.toml", map[string]string{"XDG_DATA_HOME": "/xdg"}},
		{"home fallback", "/home/u/.local/share/devin/credentials.toml", map[string]string{"HOME": "/home/u"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := devinTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, answer)
			}))
			files := fakeFiles{tc.path: devinCred(srv.URL, "devin-token")}
			src := New(srv.Client(), files, Options{})
			usage, err := src.ReadAgent(context.Background(), testAgent(t, "devin", devinEnv(tc.env)))
			if err != nil {
				t.Fatal(err)
			}
			if usage.Provider != "devin" || usage.Primary == nil {
				t.Fatalf("usage = %+v", usage)
			}
		})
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
	usage, err := s.ReadAgent(context.Background(), testAgent(t, "gemini", nil))
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) || usage.Provider != "gemini" {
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

// RunCommandOutput hands every chunk to onOutput as the command writes
// it — while the command still runs, and past the capture limit the
// returned buffers keep.
func TestRunCommandOutputStreamsPastTheCaptureLimit(t *testing.T) {
	var mu sync.Mutex
	var chunks [][]byte
	var firstAt time.Duration
	start := time.Now()
	done := make(chan error, 1)
	var stdout, stderr []byte
	go func() {
		var err error
		stdout, stderr, err = RunCommandOutput(context.Background(), nil, "", func(b []byte) {
			mu.Lock()
			defer mu.Unlock()
			if firstAt == 0 {
				firstAt = time.Since(start)
			}
			chunks = append(chunks, append([]byte(nil), b...))
		}, "sh", "-c",
			"echo start; head -c 600000 /dev/zero | tr '\\0' 'x'; echo; sleep 2; echo end")
		done <- err
	}()
	err := <-done
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunCommandOutput: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	// The first chunk arrived while the command was still running: a
	// runner that buffered output until exit would report it at ~elapsed.
	if firstAt == 0 || firstAt > elapsed/2 {
		t.Fatalf("first chunk at %v of a %v run; output was not streamed", firstAt, elapsed)
	}
	var total int
	for _, c := range chunks {
		total += len(c)
	}
	if total <= maxRunOutput {
		t.Fatalf("onOutput saw %d bytes, want more than the %d-byte capture limit", total, maxRunOutput)
	}
	if len(stdout) != maxRunOutput {
		t.Fatalf("captured stdout = %d bytes, want the %d-byte cap", len(stdout), maxRunOutput)
	}
	if len(stderr) != 0 {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
}

// A command that exits cleanly while a leftover child still holds its
// output pipes open returns nil once WaitDelay passes — the stray child
// does not turn a finished command into an error.
func TestRunCommandOutputLeftoverChild(t *testing.T) {
	old := waitDelay
	waitDelay = 200 * time.Millisecond
	defer func() { waitDelay = old }()

	start := time.Now()
	_, _, err := RunCommandOutput(context.Background(), nil, "", nil, "sh", "-c", "sleep 30 & echo done")
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v; the leftover child held Wait open", d)
	}
}
