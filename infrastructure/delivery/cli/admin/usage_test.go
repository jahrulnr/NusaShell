package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// usageServer answers the routes `usage` reads and records every call.
type usageServer struct {
	mu       sync.Mutex
	calls    []string
	readings string
	failPost string // a refresh path that answers 502
}

func (f *usageServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		w.Write([]byte(`{"required":false}`))
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/usage":
		w.Write([]byte(f.readings))
	case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
		w.Write([]byte(`{"data":[{"id":"claude"},{"id":"codex"}]}`))
	case r.Method == http.MethodGet && r.URL.Path == "/api/providers":
		w.Write([]byte(`{"data":[{"id":"zai"}],"page":{"hasMore":false}}`))
	case r.Method == http.MethodPost && r.URL.Path == f.failPost:
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte(`{"detail":"usage endpoint answered 401"}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/refresh"):
		w.Write([]byte(`{}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *usageServer) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func runUsage(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := Usage(args, &out, &errb)
	return code, out.String(), errb.String()
}

const usageFixture = `{"readings":[
 {"kind":"agent","id":"claude","name":"Claude Code","provider":"claude","plan":"max",
  "primary":{"label":"","usedPercent":42,"windowMinutes":300,"resetsAt":"2099-01-01T10:00:00Z"},
  "secondary":{"label":"","usedPercent":18.5,"windowMinutes":10080,"resetsAt":null},
  "others":[{"label":"Opus","usedPercent":7,"windowMinutes":null,"resetsAt":null}],
  "readAt":"2026-01-01T00:00:00Z","error":"","stale":false},
 {"kind":"agent","id":"gemini","name":"Gemini","provider":"","plan":"","primary":null,"secondary":null,"others":[],"readAt":null,"error":"","stale":false},
 {"kind":"provider","id":"zai","name":"Z.ai","provider":"zai","plan":"",
  "primary":{"label":"","usedPercent":90,"windowMinutes":300,"resetsAt":null},"secondary":null,"others":[],
  "readAt":"2026-01-01T00:00:00Z","error":"usage endpoint answered 401","stale":true}
]}`

func TestUsageListsEveryWindowWithoutRefreshing(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: usageFixture}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runUsage(t, srv)
	if code != 0 {
		t.Fatalf("usage: %d %s", code, errOut)
	}
	for _, want := range []string{
		"agent:claude  Claude Code  (claude max)",
		"5h        42.0% used  resets ",
		"7d        18.5% used",
		"Opus       7.0% used",
		"agent:gemini  Gemini\n  no usage meter",
		"provider:zai  Z.ai  (zai)",
		"90.0% used",
		"error: usage endpoint answered 401 — the windows above are stale",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if got := strings.Join(f.seen(), ","); got != "GET /api/usage" {
		t.Fatalf("calls = %s — without --refresh the command only reads the cache", got)
	}
}

func TestUsageRefreshAllAsksEverySubject(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: `{"readings":[]}`, failPost: "/api/usage/agent/codex/refresh"}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runUsage(t, srv, "--refresh")
	if code != 0 {
		t.Fatalf("a failed read stays in the reading, not the exit code: %d %s", code, errOut)
	}
	if !strings.Contains(out, "no usage readings yet") {
		t.Fatalf("out = %q", out)
	}
	calls := f.seen()
	for _, want := range []string{
		"POST /api/usage/agent/claude/refresh",
		"POST /api/usage/agent/codex/refresh",
		"POST /api/usage/provider/zai/refresh",
	} {
		if !slices.Contains(calls, want) {
			t.Fatalf("calls %v missing %s", calls, want)
		}
	}
	if calls[len(calls)-1] != "GET /api/usage" {
		t.Fatalf("readings must be read after the refreshes: %v", calls)
	}
}

func TestUsageNamedSubject(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: usageFixture, failPost: "/api/usage/provider/zai/refresh"}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, _ := runUsage(t, srv, "agent:claude", "--json")
	if code != 0 {
		t.Fatalf("json: %d", code)
	}
	var doc struct {
		Readings []struct {
			ID string `json:"id"`
		} `json:"readings"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Readings) != 1 || doc.Readings[0].ID != "claude" {
		t.Fatalf("json = %s (%v)", out, err)
	}

	// The refresh failed, so the command fails, but the last good reading
	// still shows beside the error.
	code, out, errOut := runUsage(t, srv, "provider:zai", "--refresh")
	if code != 1 || !strings.Contains(errOut, "usage endpoint answered 401") || !strings.Contains(out, "90.0% used") {
		t.Fatalf("failed refresh: %d out=%q err=%q", code, out, errOut)
	}

	code, _, errOut = runUsage(t, srv, "agent:nope")
	if code != 1 || !strings.Contains(errOut, "no usage reading for agent:nope") {
		t.Fatalf("unknown subject: %d %q", code, errOut)
	}
}

func TestUsageBadSubjectDoesNotCallTheServer(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: `{"readings":[]}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	for _, args := range [][]string{{"claude"}, {"model:x"}, {"agent:"}, {"agent:a", "agent:b"}} {
		if code, _, _ := runUsage(t, srv, args...); code != 2 {
			t.Fatalf("%v: code %d, want 2", args, code)
		}
	}
	if calls := f.seen(); len(calls) != 0 {
		t.Fatalf("a usage error called the server: %v", calls)
	}
}

const moneyFixture = `{"readings":[
 {"kind":"provider","id":"openrouter","name":"OpenRouter","provider":"openrouter","plan":"",
  "primary":null,"secondary":null,"others":[],
  "balance":{"amount":"4.21","currency":"USD","asOf":"2026-01-01T00:00:00Z","tone":"neutral"},
  "readAt":"2026-01-01T00:00:00Z","error":"","stale":false},
 {"kind":"provider","id":"deepseek","name":"DeepSeek","provider":"deepseek","plan":"",
  "primary":null,"secondary":null,"others":[],
  "balance":{"amount":"-0.50","currency":"USD","asOf":"2026-01-01T00:00:00Z","tone":"bad"},
  "readAt":"2026-01-01T00:00:00Z","error":"","stale":false},
 {"kind":"provider","id":"kimi","name":"Kimi","provider":"kimi","plan":"",
  "primary":null,"secondary":null,"others":[],
  "balance":{"amount":"12","currency":"CNY","asOf":"2026-01-01T00:00:00Z","tone":"warn"},
  "readAt":"2026-01-01T00:00:00Z","error":"","stale":false},
 {"kind":"provider","id":"vercel","name":"Vercel","provider":"vercel","plan":"",
  "primary":null,"secondary":null,"others":[],
  "spend":{"today":"0.30","month":"12.00","currency":"USD"},
  "readAt":"2026-01-01T00:00:00Z","error":"","stale":false},
 {"kind":"provider","id":"local","name":"Local","provider":"ollama","plan":"",
  "primary":null,"secondary":null,"others":[],
  "balance":{"amount":"5","currency":"EUR","asOf":"2026-01-01T00:00:00Z","tone":"neutral"},
  "readAt":"2026-01-01T00:00:00Z","error":"","stale":false},
 {"kind":"provider","id":"nocurr","name":"NoCurr","provider":"","plan":"",
  "primary":null,"secondary":null,"others":[],
  "balance":{"amount":"5","currency":"","asOf":"2026-01-01T00:00:00Z","tone":"neutral"},
  "readAt":"2026-01-01T00:00:00Z","error":"","stale":false},
 {"kind":"provider","id":"plain","name":"Plain","provider":"","plan":"",
  "primary":null,"secondary":null,"others":[],
  "readAt":null,"error":"","stale":false},
 {"kind":"provider","id":"failing","name":"Failing","provider":"","plan":"",
  "primary":null,"secondary":null,"others":[],
  "readAt":null,"error":"usage endpoint answered 500","stale":false}
]}`

func TestUsageTextPrintsBalance(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: moneyFixture}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runUsage(t, srv, "provider:openrouter")
	if code != 0 {
		t.Fatalf("usage: %d %s", code, errOut)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 2 || lines[0] != "provider:openrouter  OpenRouter  (openrouter)" || lines[1] != "  balance $4.21" {
		t.Fatalf("head then balance line:\n%s", out)
	}
	if strings.Contains(out, "no usage meter") {
		t.Fatalf("a balance reading is not a bare meter:\n%s", out)
	}
}

func TestUsageTextPrintsToneSuffix(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: moneyFixture}
	srv := httptest.NewServer(f)
	defer srv.Close()

	for _, want := range []struct{ subject, line string }{
		{"provider:deepseek", "  balance -$0.50 (bad)"},
		{"provider:kimi", "  balance ¥12 (warn)"},
	} {
		code, out, errOut := runUsage(t, srv, want.subject)
		if code != 0 {
			t.Fatalf("%s: %d %s", want.subject, code, errOut)
		}
		if !strings.Contains(out, want.line+"\n") {
			t.Fatalf("%s missing %q:\n%s", want.subject, want.line, out)
		}
	}
}

func TestUsageTextPrintsSpend(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: moneyFixture}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runUsage(t, srv, "provider:vercel")
	if code != 0 {
		t.Fatalf("usage: %d %s", code, errOut)
	}
	if !strings.Contains(out, "  spend today $0.30 · this month $12.00\n") {
		t.Fatalf("spend line missing:\n%s", out)
	}
	if strings.Contains(out, "no usage meter") {
		t.Fatalf("a spend reading is not a bare meter:\n%s", out)
	}
}

func TestUsageTextSymbols(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: moneyFixture}
	srv := httptest.NewServer(f)
	defer srv.Close()

	for _, want := range []struct{ subject, line string }{
		{"provider:local", "  balance EUR 5\n"},
		{"provider:nocurr", "  balance 5\n"},
	} {
		code, out, errOut := runUsage(t, srv, want.subject)
		if code != 0 {
			t.Fatalf("%s: %d %s", want.subject, code, errOut)
		}
		if !strings.Contains(out, want.line) {
			t.Fatalf("%s missing %q:\n%s", want.subject, want.line, out)
		}
	}
}

func TestUsageTextNoMeterOnlyWithoutAnyFigure(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &usageServer{readings: moneyFixture}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runUsage(t, srv, "provider:plain")
	if code != 0 {
		t.Fatalf("usage: %d %s", code, errOut)
	}
	if !strings.Contains(out, "  no usage meter\n") {
		t.Fatalf("a figure-less reading still prints no usage meter:\n%s", out)
	}

	code, out, errOut = runUsage(t, srv, "provider:failing")
	if code != 0 {
		t.Fatalf("usage: %d %s", code, errOut)
	}
	if !strings.Contains(out, "  error: usage endpoint answered 500\n") || strings.Contains(out, "no usage meter") {
		t.Fatalf("the error path is unchanged:\n%s", out)
	}
}
