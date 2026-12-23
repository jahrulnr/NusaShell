package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

func quotaStatusOf(t *testing.T, raw string) acp.QuotaStatus {
	t.Helper()
	var status acp.QuotaStatus
	if err := json.Unmarshal([]byte(raw), &status); err != nil {
		t.Fatal(err)
	}
	return status
}

// The verbatim quota/status answer claude-agent-acp 0.119.1 gave on a Pro
// account: a plan pool with a 5-hour and a weekly meter, plus an
// unavailable extra-usage pool that carries no meter.
func TestQuotaUsageMapsTheClaudeAnswer(t *testing.T) {
	status := quotaStatusOf(t, `{"pools":[
		{"poolId":"plan","label":"Plan usage","url":"https://claude.ai/settings/usage","state":"available","meters":[
			{"meterId":"five_hour","label":"5-hour limit","usedPercent":71,"window":"PT5H","resetsAt":"2026-12-22T23:40:00.000Z"},
			{"meterId":"seven_day","label":"Weekly limit","usedPercent":5.2,"window":"P7D","resetsAt":"2026-12-26T13:00:00.000Z"}]},
		{"poolId":"extra_usage","label":"Extra usage","state":"unavailable","meters":[]}]}`)
	usage := quotaUsage(status, "pro")
	if usage.Plan != "pro" {
		t.Fatalf("plan = %q", usage.Plan)
	}
	if usage.Primary == nil || usage.Primary.UsedPercent != 71 || usage.Primary.Window != 5*time.Hour ||
		usage.Primary.ResetsAt != time.Date(2026, 12, 22, 23, 40, 0, 0, time.UTC) || usage.Primary.Label != "" {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	if usage.Secondary == nil || usage.Secondary.UsedPercent != 5.2 || usage.Secondary.Window != 7*24*time.Hour ||
		usage.Secondary.ResetsAt != time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC) || usage.Secondary.Label != "" {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
	if len(usage.Others) != 0 {
		t.Fatalf("others = %+v, want empty", usage.Others)
	}
}

// The verbatim quota/status answer codex-acp 2.14.1 gave: a codex pool
// whose primary meter is over its window and a credits pool whose balance
// meter reports no percentage — it is not a ring.
func TestQuotaUsageMapsTheCodexAnswer(t *testing.T) {
	status := quotaStatusOf(t, `{"pools":[
		{"poolId":"codex","state":"exhausted","meters":[
			{"meterId":"primary","usedPercent":100,"window":"PT5H","resetsAt":"2026-12-22T20:50:16.000Z","status":"exceeded"},
			{"meterId":"secondary","usedPercent":63,"window":"P7D","resetsAt":"2026-12-26T21:55:33.000Z"}]},
		{"poolId":"credits","label":"Credits","state":"exhausted","meters":[
			{"meterId":"balance","remaining":0,"unit":"credits","status":"exceeded"}]}]}`)
	usage := quotaUsage(status, "")
	if usage.Primary == nil || usage.Primary.UsedPercent != 100 || usage.Primary.Window != 5*time.Hour ||
		usage.Primary.ResetsAt != time.Date(2026, 12, 22, 20, 50, 16, 0, time.UTC) {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	if usage.Secondary == nil || usage.Secondary.UsedPercent != 63 || usage.Secondary.Window != 7*24*time.Hour ||
		usage.Secondary.ResetsAt != time.Date(2026, 12, 26, 21, 55, 33, 0, time.UTC) {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
	if len(usage.Others) != 0 {
		t.Fatalf("others = %+v, want the credits balance skipped", usage.Others)
	}
}

// A second model's pool is not a headline: its meter lands in Others
// under the pool's own label.
func TestQuotaUsagePutsOtherPoolsInOthers(t *testing.T) {
	status := quotaStatusOf(t, `{"pools":[
		{"poolId":"plan","meters":[{"meterId":"five_hour","usedPercent":71,"window":"PT5H"}]},
		{"poolId":"seven_day_opus","label":"Opus weekly","state":"available","meters":[
			{"meterId":"seven_day","label":"Weekly limit","usedPercent":10,"window":"P7D"}]}]}`)
	usage := quotaUsage(status, "")
	if usage.Primary == nil || usage.Primary.UsedPercent != 71 || usage.Primary.Window != 5*time.Hour {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	if usage.Secondary != nil {
		t.Fatalf("secondary = %+v, want nil — the opus pool is not the headline", usage.Secondary)
	}
	if len(usage.Others) != 1 {
		t.Fatalf("others = %+v", usage.Others)
	}
	other := usage.Others[0]
	if other.Label != "Opus weekly" || other.UsedPercent != 10 || other.Window != 7*24*time.Hour {
		t.Fatalf("other = %+v", other)
	}
}

func TestQuotaUsageWeeklyOnlyAndToleratesBadFields(t *testing.T) {
	// A pool whose only window is a week: secondary ring, no primary.
	status := quotaStatusOf(t, `{"pools":[{"poolId":"plan","meters":[
		{"meterId":"seven_day","label":"Weekly limit","usedPercent":5,"window":"P7D","resetsAt":"2026-12-26T13:00:00Z"}]}]}`)
	usage := quotaUsage(status, "")
	if usage.Primary != nil || usage.Secondary == nil || usage.Secondary.Window != 7*24*time.Hour {
		t.Fatalf("usage = %+v", usage)
	}
	// A meter with a window the parser does not know and a reset time it
	// cannot read still maps; it just carries no window and no reset.
	status = quotaStatusOf(t, `{"pools":[{"poolId":"plan","meters":[
		{"meterId":"seven_day","label":"Weekly limit","usedPercent":5,"window":"P7D"},
		{"meterId":"odd","label":"Odd window","usedPercent":30,"window":"P1Y","resetsAt":"soon"}]}]}`)
	usage = quotaUsage(status, "")
	if usage.Secondary == nil || usage.Secondary.Window != 7*24*time.Hour {
		t.Fatalf("secondary = %+v", usage.Secondary)
	}
	if len(usage.Others) != 1 {
		t.Fatalf("others = %+v", usage.Others)
	}
	odd := usage.Others[0]
	if odd.Label != "Odd window" || odd.Window != 0 || !odd.ResetsAt.IsZero() || odd.UsedPercent != 30 {
		t.Fatalf("odd = %+v", odd)
	}
}

// quota/status answers {"pools":[]} until the process holds a session;
// Quota opens one throwaway session — exactly like Models' catalog
// probe — and discards it. No prompt is ever sent.
func TestQuotaReadsThroughAThrowawaySession(t *testing.T) {
	t.Setenv("FAKE_ACP_QUOTA", `{"pools":[{"poolId":"plan","meters":[{"meterId":"five_hour","usedPercent":42,"window":"PT5H","resetsAt":"2027-01-01T00:00:00Z"}]}]}`)
	tracePath := filepath.Join(t.TempDir(), "trace.log")
	t.Setenv("FAKE_ACP_TRACE", tracePath)
	t.Setenv("FAKE_ACP_TRACE_SESSION_PROMPT", "1")
	rt, in := setup(t, "hello")
	usage, err := rt.Quota(context.Background(), in.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Plan != "pro" {
		t.Fatalf("plan = %q, want the auth/status account's pro", usage.Plan)
	}
	if usage.Primary == nil || usage.Primary.UsedPercent != 42 || usage.Primary.Window != 5*time.Hour {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	raw, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	trace := string(raw)
	for _, want := range []string{"session_new", "session_delete"} {
		if !strings.Contains(trace, want) {
			t.Fatalf("trace lacks %q:\n%s", want, trace)
		}
	}
	if strings.Contains(trace, "prompt_start") || strings.Contains(trace, "session/prompt") {
		t.Fatalf("a prompt was sent:\n%s", trace)
	}
}

func TestQuotaWithoutTheCapabilityAsksForAnUpdate(t *testing.T) {
	rt, in := setup(t, "hello")
	_, err := rt.Quota(context.Background(), in.Agent)
	if err == nil || err.Error() != "this agent version does not report plan usage — update the agent" {
		t.Fatalf("err = %v", err)
	}
}

func TestQuotaSignedOutAgentIsSignedOut(t *testing.T) {
	t.Setenv("FAKE_ACP_QUOTA", `{"pools":[{"poolId":"plan","meters":[{"meterId":"five_hour","usedPercent":42,"window":"PT5H"}]}]}`)
	t.Setenv("FAKE_ACP_AUTH", "1")
	rt, in := setup(t, "hello")
	_, err := rt.Quota(context.Background(), in.Agent)
	if !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
		t.Fatalf("err = %v, want signed out", err)
	}
}

func TestQuotaEmptyPoolsReportNoUsage(t *testing.T) {
	t.Setenv("FAKE_ACP_QUOTA", `{"pools":[]}`)
	rt, in := setup(t, "hello")
	_, err := rt.Quota(context.Background(), in.Agent)
	if err == nil || err.Error() != "the agent reported no plan usage" {
		t.Fatalf("err = %v", err)
	}
}

// The real agent refreshes its usage only through a live session: with
// none it repeats the last snapshot. Two Quota calls on one resident
// process must each read the file's current answer — the second call
// opens its own throwaway session rather than trusting the stale one.
func TestQuotaSecondReadSeesTheNewAnswer(t *testing.T) {
	quotaFile := filepath.Join(t.TempDir(), "quota.json")
	writeQuota := func(percent float64) {
		raw, err := json.Marshal(map[string]any{"pools": []any{map[string]any{
			"poolId": "plan",
			"meters": []any{map[string]any{
				"meterId": "five_hour", "usedPercent": percent, "window": "PT5H",
				"resetsAt": "2027-01-01T00:00:00Z",
			}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(quotaFile, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeQuota(42)
	t.Setenv("FAKE_ACP_QUOTA_FILE", quotaFile)
	rt, in := setup(t, "hello")
	ctx := context.Background()

	first, err := rt.Quota(ctx, in.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if first.Primary == nil || first.Primary.UsedPercent != 42 {
		t.Fatalf("first primary = %+v", first.Primary)
	}
	writeQuota(7)
	second, err := rt.Quota(ctx, in.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if second.Primary == nil || second.Primary.UsedPercent != 7 {
		t.Fatalf("second primary = %+v, want the new 7%% answer", second.Primary)
	}
}

// A process already holding a room's session asks quota/status directly:
// the live session refreshes the answer, so no throwaway session opens —
// and the room's session is left exactly as it was.
func TestQuotaUsesTheLiveSession(t *testing.T) {
	t.Setenv("FAKE_ACP_QUOTA", `{"pools":[{"poolId":"plan","meters":[{"meterId":"five_hour","usedPercent":42,"window":"PT5H"}]}]}`)
	tracePath := filepath.Join(t.TempDir(), "trace.log")
	t.Setenv("FAKE_ACP_TRACE", tracePath)
	rt, in := setup(t, "hello")
	ctx := context.Background()

	// The room's session: one prompt opens and uses it.
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	usage, err := rt.Quota(ctx, in.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Primary == nil || usage.Primary.UsedPercent != 42 {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	raw, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	trace := string(raw)
	if n := strings.Count(trace, "session_new"); n != 1 {
		t.Fatalf("session_new count = %d, want only the room's session:\n%s", n, trace)
	}
	if strings.Contains(trace, "session_delete") || strings.Contains(trace, "session_close") {
		t.Fatalf("the room's session was touched:\n%s", trace)
	}
	// The session still serves the room: a second prompt completes.
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatalf("the room's session was disturbed: %v", err)
	}
}

// A quota/status answer is process state, not turn state: while a turn
// runs on the same agent process the read still answers, and the turn
// completes untouched.
func TestQuotaAnswersDuringARunningTurn(t *testing.T) {
	t.Setenv("FAKE_ACP_QUOTA", `{"pools":[{"poolId":"plan","meters":[{"meterId":"five_hour","usedPercent":42,"window":"PT5H"}]}]}`)
	rt, in := setup(t, "slow after-tools-two-tools")
	ctx := context.Background()
	done := make(chan error, 1)
	go func() { done <- rt.Prompt(ctx, in, nil, nil) }()
	usage, err := rt.Quota(ctx, in.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Primary == nil || usage.Primary.UsedPercent != 42 {
		t.Fatalf("primary = %+v", usage.Primary)
	}
	if err := <-done; err != nil {
		t.Fatalf("the turn was disturbed: %v", err)
	}
}
