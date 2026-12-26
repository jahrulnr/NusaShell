package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

var _ dservice.AgentQuotaSource = (*Runtime)(nil)

// Quota reads the agent's own plan usage over ACP. quota/status needs no
// prompt and spends none of the plan it reports. Claude reads its usage
// only through a live session: with none it repeats its last answer, or
// an empty one, so a process that holds no session is asked through a
// throwaway session, opened and discarded like Models' catalog probe.
func (r *Runtime) Quota(ctx context.Context, a *aggregate.Agent) (valueobject.PlanUsage, error) {
	p, end, err := r.acquireProc(ctx, a)
	if err != nil {
		var rpcErr *acp.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == acp.CodeAuthRequired {
			return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
		}
		return valueobject.PlanUsage{}, err
	}
	defer end()
	caps := p.client.Capabilities()
	if !caps.SupportsQuota() {
		return valueobject.PlanUsage{}, errors.New("this agent version does not report plan usage — update the agent")
	}
	plan := ""
	if caps.SupportsAuthStatus() {
		// The auth answer names the plan but also carries account labels
		// and ids; only the plan string is read, and nothing here logs.
		if status, err := p.client.AuthStatus(ctx); err == nil {
			if status.State == "unauthenticated" {
				return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
			}
			plan = quotaPlan(status)
		}
	}
	// ask opens a throwaway session, asks quota/status once, and discards
	// the session on every path — the shape Models' catalog probe uses.
	ask := func() (acp.QuotaStatus, error) {
		probeCwd := os.TempDir()
		r.ensureWorkspaceTrust(ctx, a, probeCwd)
		state, err := p.client.NewSession(ctx, acp.NewSessionRequest{Cwd: probeCwd})
		if err != nil {
			if acp.IsAuthRequired(err) {
				r.noteFailure(p.agentID, err)
				return acp.QuotaStatus{}, dservice.ErrPlanUsageSignedOut
			}
			return acp.QuotaStatus{}, apperror.New(502, "agent could not open a session", err)
		}
		status, qerr := p.client.QuotaStatus(ctx)
		discardCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = p.client.DiscardSession(discardCtx, state.SessionID)
		cancel()
		if qerr != nil {
			return acp.QuotaStatus{}, quotaStatusError(qerr)
		}
		return status, nil
	}
	// A process holding no session cannot refresh its usage: quota/status
	// would only repeat the last snapshot, so the ask goes through a
	// throwaway session instead of being made at all.
	p.mu.Lock()
	held := len(p.sessions) > 0
	p.mu.Unlock()
	var status acp.QuotaStatus
	if held {
		var qerr error
		status, qerr = p.client.QuotaStatus(ctx)
		if qerr != nil {
			return valueobject.PlanUsage{}, quotaStatusError(qerr)
		}
	}
	usage := quotaUsage(status, plan)
	if !quotaHasWindow(usage) {
		var aerr error
		status, aerr = ask()
		if aerr != nil {
			return valueobject.PlanUsage{}, aerr
		}
		usage = quotaUsage(status, plan)
	}
	if !quotaHasWindow(usage) {
		return valueobject.PlanUsage{}, errors.New("the agent reported no plan usage")
	}
	return usage, nil
}

// quotaStatusError maps a failed quota/status call: an agent-side RPC
// error is a bad gateway, anything else (a dead process, a cancelled
// context) keeps its own identity.
func quotaStatusError(err error) error {
	var rpcErr *acp.RPCError
	if errors.As(err, &rpcErr) {
		return apperror.New(502, "the agent could not report its plan usage", err)
	}
	return err
}

func quotaHasWindow(usage valueobject.PlanUsage) bool {
	return usage.Primary != nil || usage.Secondary != nil || len(usage.Others) > 0
}

// quotaPlan is the plan label the auth answer carries: the active
// account's _meta.claudeCode.plan when it is a string, empty otherwise.
func quotaPlan(status acp.AuthStatus) string {
	for _, account := range status.Accounts {
		if !account.Active {
			continue
		}
		var meta struct {
			ClaudeCode struct {
				Plan string `json:"plan"`
			} `json:"claudeCode"`
		}
		if json.Unmarshal(account.Meta, &meta) == nil {
			return meta.ClaudeCode.Plan
		}
		return ""
	}
	return ""
}

// quotaUsage maps a quota/status answer onto the plan-usage shape. Only
// meters that report a percentage count; pools that report none — a
// credits balance, an unavailable pool — are skipped. The first pool
// holding a windowed meter is the headline: its shortest window is the
// primary ring when it spans a day or less, its longest the secondary
// when it spans more, and every other meter lands in Others.
func quotaUsage(status acp.QuotaStatus, plan string) valueobject.PlanUsage {
	type meter struct {
		win        valueobject.UsageWindow
		meterLabel string
		poolLabel  string
	}
	pools := make([][]meter, len(status.Pools))
	headline := -1
	for i, pool := range status.Pools {
		for _, m := range pool.Meters {
			if m.UsedPercent == nil {
				continue
			}
			win := valueobject.UsageWindow{
				UsedPercent: max(0, min(100, *m.UsedPercent)),
				Window:      quotaWindowDuration(m.Window),
				ResetsAt:    quotaResetsAt(m.ResetsAt),
			}
			pools[i] = append(pools[i], meter{win: win, meterLabel: m.Label, poolLabel: pool.Label})
			if headline < 0 && win.Window > 0 {
				headline = i
			}
		}
	}
	usage := valueobject.PlanUsage{Plan: plan}
	if headline < 0 {
		return usage
	}
	shortIdx, longIdx := -1, -1
	for i, m := range pools[headline] {
		if m.win.Window <= 0 {
			continue
		}
		if shortIdx < 0 || m.win.Window < pools[headline][shortIdx].win.Window {
			shortIdx = i
		}
		if longIdx < 0 || m.win.Window > pools[headline][longIdx].win.Window {
			longIdx = i
		}
	}
	primaryIdx, secondaryIdx := -1, -1
	if shortIdx >= 0 && pools[headline][shortIdx].win.Window <= 24*time.Hour {
		primaryIdx = shortIdx
	}
	if longIdx >= 0 && pools[headline][longIdx].win.Window > 24*time.Hour {
		secondaryIdx = longIdx
	}
	for i, pool := range pools {
		for j, m := range pool {
			switch {
			case i == headline && j == primaryIdx:
				win := m.win
				usage.Primary = &win
			case i == headline && j == secondaryIdx:
				win := m.win
				usage.Secondary = &win
			case i == headline:
				win := m.win
				win.Label = m.meterLabel
				usage.Others = append(usage.Others, win)
			default:
				win := m.win
				win.Label = m.poolLabel
				if win.Label == "" {
					win.Label = m.meterLabel
				}
				usage.Others = append(usage.Others, win)
			}
		}
	}
	return usage
}

// quotaWindowDuration parses the ISO 8601 durations agents report —
// whole weeks, days, hours, and minutes: P1W, P7D, PT5H, PT90M,
// P1DT12H. Anything else is an unknown window.
var quotaDurationPattern = regexp.MustCompile(`^P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?)?$`)

func quotaWindowDuration(window string) time.Duration {
	m := quotaDurationPattern.FindStringSubmatch(window)
	if m == nil || (strings.Contains(window, "T") && m[3] == "" && m[4] == "") {
		return 0
	}
	var total time.Duration
	for i, unit := range []time.Duration{7 * 24 * time.Hour, 24 * time.Hour, time.Hour, time.Minute} {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.ParseInt(m[i+1], 10, 32)
		if err != nil || n > 100000 {
			return 0
		}
		total += time.Duration(n) * unit
	}
	return total
}

// quotaResetsAt parses the meter's reset time; an absent or unreadable
// value is an unknown reset, not a failed read.
func quotaResetsAt(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	reset, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return reset
}
