// Package planusage reads subscription usage from the configured ACP
// agents and API providers. An agent that reports its own usage is asked
// over its protocol; the rest are read through the sign-in state their
// CLIs keep. It never refreshes or writes a credential.
package planusage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/cursortrust"
	serviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const (
	maxBody        = 1 << 20
	requestTimeout = 15 * time.Second

	defaultCodexURL      = "https://chatgpt.com"
	defaultCursorURL     = "https://api2.cursor.sh"
	defaultOpenCodeURL   = "https://opencode.ai"
	defaultOpenRouterURL = "https://openrouter.ai/api"
	defaultDeepSeekURL   = "https://api.deepseek.com"
	defaultMoonshotURL   = "https://api.moonshot.ai"
	defaultMoonshotCNURL = "https://api.moonshot.cn"
	defaultVercelURL     = "https://ai-gateway.vercel.sh"
	defaultDevinURL      = "https://server.codeium.com"
)

// Options carries the adapter's endpoint overrides, process runner, and
// the agent quota source. The zero values are the production endpoints,
// exec.CommandContext, and no agent quota reads.
type Options struct {
	// Quota asks an agent for its own plan usage; agents whose brand is
	// claude or codex read through it. Nil leaves those subjects
	// unsupported.
	Quota         dservice.AgentQuotaSource
	CodexURL      string
	CursorURL     string
	DevinURL      string
	OpenCodeURL   string
	OpenRouterURL string
	DeepSeekURL   string
	MoonshotURL   string
	MoonshotCNURL string
	VercelURL     string
	// Run executes a local command. env entries overlay the process
	// environment (the Linux secret-tool path uses it for the session bus);
	// dir is the working directory ("" inherits). It returns what the
	// command wrote to stdout and stderr, each kept to the first
	// maxRunOutput bytes.
	Run func(ctx context.Context, env []string, dir string, name string, args ...string) (stdout, stderr []byte, err error)
}

// Source is the provider plan-usage adapter.
type Source struct {
	client *http.Client
	files  drepo.HostCredentials
	opts   Options
}

// New binds the adapter. nil client/files are not valid; tests inject both.
func New(client *http.Client, files drepo.HostCredentials, opts Options) *Source {
	if client == nil {
		client = http.DefaultClient
	}
	if opts.CodexURL == "" {
		opts.CodexURL = defaultCodexURL
	}
	if opts.CursorURL == "" {
		opts.CursorURL = defaultCursorURL
	}
	if opts.DevinURL == "" {
		opts.DevinURL = defaultDevinURL
	}
	if opts.OpenCodeURL == "" {
		opts.OpenCodeURL = defaultOpenCodeURL
	}
	if opts.OpenRouterURL == "" {
		opts.OpenRouterURL = defaultOpenRouterURL
	}
	if opts.DeepSeekURL == "" {
		opts.DeepSeekURL = defaultDeepSeekURL
	}
	if opts.MoonshotURL == "" {
		opts.MoonshotURL = defaultMoonshotURL
	}
	if opts.MoonshotCNURL == "" {
		opts.MoonshotCNURL = defaultMoonshotCNURL
	}
	if opts.VercelURL == "" {
		opts.VercelURL = defaultVercelURL
	}
	if opts.Run == nil {
		opts.Run = RunCommand
	}
	return &Source{client: client, files: files, opts: opts}
}

// RunCommand is the default process runner: it executes name with args in
// dir, overlays env entries on the login environment, and returns what
// the command wrote to stdout and stderr, each kept to the first
// maxRunOutput bytes. A context deadline kills the whole process group.
func RunCommand(ctx context.Context, overlay []string, dir string, name string, args ...string) ([]byte, []byte, error) {
	return RunCommandOutput(ctx, overlay, dir, nil, name, args...)
}

// RunCommandOutput is RunCommand that also hands onOutput every chunk the
// command writes, as it arrives and past the capture limit. stdout and
// stderr arrive on separate goroutines, so onOutput must be safe for
// concurrent use and must not keep the slice.
func RunCommandOutput(ctx context.Context, overlay []string, dir string, onOutput func([]byte), name string, args ...string) ([]byte, []byte, error) {
	env := system.LoginEnviron(os.Environ())
	for _, kv := range overlay {
		key, _, _ := strings.Cut(kv, "=")
		replaced := false
		for i, existing := range env {
			if strings.HasPrefix(existing, key+"=") {
				env[i] = kv
				replaced = true
				break
			}
		}
		if !replaced {
			env = append(env, kv)
		}
	}
	resolved, err := system.LookPathInEnv(name, env)
	if err != nil {
		return nil, nil, fmt.Errorf("%s was not found on the login PATH: %w", name, err)
	}
	cmd := exec.Command(resolved, args...)
	cmd.Dir = dir
	cmd.Env = env
	// The child gets its own process group so a deadline kill reaches
	// the whole tree; on Windows KillGroup falls back to taskkill /T.
	startInOwnGroup(cmd)
	cmd.WaitDelay = waitDelay
	out := &cappedOutput{limit: maxRunOutput, kill: func() { killGroup(cmd) }, tap: onOutput}
	errOut := &cappedOutput{limit: maxRunOutput, kill: func() { killGroup(cmd) }, tap: onOutput}
	if needles, ok := ctx.Value(killOnOutputKey{}).([]string); ok {
		for _, needle := range needles {
			out.needles = append(out.needles, []byte(needle))
			errOut.needles = append(errOut.needles, []byte(needle))
		}
	}
	cmd.Stdout, cmd.Stderr = out, errOut
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	wait := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		// A leftover child can hold the output pipes open past the
		// command's exit; Wait then reports ErrWaitDelay. A clean exit is
		// not a failure.
		if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
			err = nil
		}
		wait <- err
	}()
	select {
	case err := <-wait:
		return out.buf.Bytes(), errOut.buf.Bytes(), err
	case <-ctx.Done():
		killGroup(cmd)
		<-wait
		return out.buf.Bytes(), errOut.buf.Bytes(), ctx.Err()
	}
}

// maxRunOutput bounds what the default Run keeps of each output stream; the
// rest is drained and dropped so the child never blocks on a full pipe.
const maxRunOutput = 512 << 10

// waitDelay bounds how long Wait may block on output pipes a leftover
// child still holds after the command itself exited.
var waitDelay = 10 * time.Second

// cappedOutput keeps the first limit bytes of a stream. When the context
// carries killOnOutput needles, the first stream that shows one kills the
// child — the sign-in probe's early exit. tap, when set, sees every byte
// the stream writes, past the capture limit.
type cappedOutput struct {
	buf     bytes.Buffer
	limit   int
	needles [][]byte
	kill    func()
	tap     func([]byte)
	fired   bool
}

func (c *cappedOutput) Write(p []byte) (int, error) {
	if c.tap != nil {
		c.tap(p)
	}
	if rem := c.limit - c.buf.Len(); rem > 0 {
		if rem > len(p) {
			rem = len(p)
		}
		c.buf.Write(p[:rem])
	}
	if !c.fired && c.kill != nil {
		for _, needle := range c.needles {
			if bytes.Contains(c.buf.Bytes(), needle) {
				c.fired = true
				c.kill()
				break
			}
		}
	}
	return len(p), nil
}

// killOnOutputKey carries the output needles that make the default Run kill
// the child as soon as a stream shows one.
type killOnOutputKey struct{}

func killOnOutput(ctx context.Context, needles ...string) context.Context {
	return context.WithValue(ctx, killOnOutputKey{}, needles)
}

// agentBrand is the subject's product identity. It deliberately includes
// agents whose plan usage this adapter cannot read: the web still needs the
// right mark when a reading or read error carries the subject's identity.
func agentBrand(command string, args []string) string {
	token := strings.ToLower(filepath.Base(command))
	if isLauncher(token) {
		launcher := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(token, ".exe"), ".cmd"), ".bat")
		token = ""
		for _, arg := range args {
			arg = strings.TrimSpace(arg)
			if arg == "" || strings.HasPrefix(arg, "-") {
				continue
			}
			if launcher == "pnpm" && (arg == "dlx" || arg == "exec" || arg == "run") {
				continue
			}
			token = arg
			break
		}
		if token != "" {
			// A package may be scoped and version-pinned
			// (@scope/name@latest); its brand is the package basename.
			token = strings.ToLower(filepath.Base(token))
			if at := strings.LastIndex(token, "@"); at > 0 {
				token = token[:at]
			}
		}
	}
	for _, suffix := range []string{".exe", ".cmd", ".mjs", ".cjs", ".js"} {
		token = strings.TrimSuffix(token, suffix)
	}
	switch token {
	case "claude-agent-acp", "claude-code-acp", "claude":
		return "claude"
	case "codex-acp", "codex":
		return "codex"
	case "cursor-agent":
		return "cursor"
	case "opencode", "devin", "gemini", "qwen", "goose", "kimi", "copilot", "amp", "cline", "openhands":
		return token
	case "auggie":
		return "augment"
	case "kiro-cli", "kiro-cli-chat":
		return "kiro"
	case "agy", "antigravity":
		return "antigravity"
	case "kilo":
		return "kilocode"
	default:
		return ""
	}
}

// agentUsageBrand picks the usage reader identity for an agent. A launcher
// named agent that resolves to cursor-agent is Cursor even when agentBrand
// does not recognize the command name.
func agentUsageBrand(agent *aggregate.Agent) string {
	if agent == nil {
		return ""
	}
	brand := agentBrand(agent.Command(), agent.Args())
	if brand == "cursor" {
		return "cursor"
	}
	if brand != "" {
		return brand
	}
	resolved, err := resolveAgentCommand(agent)
	if err != nil {
		return ""
	}
	if cursortrust.IsCursorAgent(agent.Command(), resolved) {
		return "cursor"
	}
	return ""
}

// cursorCommandRenews reports whether the configured executable may run
// `models` to renew an expired sign-in. Launchers such as npx that merely
// wrap cursor-agent read usage but must not run renew.
func cursorCommandRenews(agent *aggregate.Agent) bool {
	if agent == nil {
		return false
	}
	resolved, err := resolveAgentCommand(agent)
	if err != nil {
		return cursortrust.IsCursorAgent(agent.Command(), "")
	}
	return cursortrust.IsCursorAgent(agent.Command(), resolved)
}

func isLauncher(base string) bool {
	switch strings.ToLower(base) {
	case "npx", "npx.exe", "npx.cmd", "bunx", "bunx.exe", "bunx.cmd", "pnpm", "pnpm.exe", "pnpm.cmd", "node", "node.exe", "node.cmd", "uvx", "uvx.exe", "uvx.cmd":
		return true
	default:
		return false
	}
}

// providerBrand is the endpoint's product identity. Usage support is a
// separate question: an OpenAI-compatible host can be recognizable even when
// it exposes no subscription-usage reader.
func providerBrand(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "opencode.ai" && (strings.HasPrefix(u.Path, "/zen/go") || strings.HasPrefix(u.Path, "/inference/go")) {
		return "opencode"
	}
	switch host {
	case "api.openai.com":
		return "openai"
	case "openrouter.ai":
		return "openrouter"
	case "api.anthropic.com":
		return "claude"
	case "api.deepseek.com":
		return "deepseek"
	case "generativelanguage.googleapis.com":
		return "gemini"
	case "api.mistral.ai":
		return "mistral"
	case "api.groq.com":
		return "groq"
	case "api.x.ai":
		return "grok"
	case "api.moonshot.ai", "api.moonshot.cn":
		return "kimi"
	case "ai-gateway.vercel.sh":
		return "vercel"
	case "open.bigmodel.cn", "api.z.ai":
		return "zhipu"
	}
	if strings.HasPrefix(host, "dashscope") && strings.HasSuffix(host, ".aliyuncs.com") {
		return "qwen"
	}
	if u.Port() == "11434" {
		return "ollama"
	}
	return ""
}

// ReadAgent picks the usage reader from the agent's product identity. A
// recognizable agent without such a reader still carries its brand on the
// unsupported result.
func (s *Source) ReadAgent(ctx context.Context, agent *aggregate.Agent) (valueobject.PlanUsage, error) {
	if agent == nil {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageUnsupported
	}
	brand := agentUsageBrand(agent)
	env := agent.Env()
	var usage valueobject.PlanUsage
	var err error
	switch brand {
	case "claude", "codex":
		// These agents report their own usage over their protocol; the
		// sign-in files their CLIs keep are never read.
		if s.opts.Quota == nil {
			return valueobject.PlanUsage{Provider: brand}, dservice.ErrPlanUsageUnsupported
		}
		usage, err = s.opts.Quota.Quota(ctx, agent)
	case "cursor":
		usage, err = s.readCursor(ctx, agent)
	case "devin":
		usage, err = s.readDevin(ctx, env)
	case "opencode":
		usage, err = s.readOpenCodeAgent(ctx, env)
	case "antigravity":
		usage, err = s.readAntigravity(ctx, agent)
	default:
		return valueobject.PlanUsage{Provider: brand}, dservice.ErrPlanUsageUnsupported
	}
	if usage.Provider == "" {
		usage.Provider = brand
	}
	return usage, err
}

func envValue(env map[string]string, name string) string {
	if v, ok := env[name]; ok {
		return v
	}
	return os.Getenv(name)
}

func homeDir(env map[string]string) string {
	if home := envValue(env, "HOME"); home != "" {
		return home
	}
	return envValue(env, "USERPROFILE")
}

func (s *Source) readCredential(ctx context.Context, path string) ([]byte, bool, error) {
	if path == "" {
		return nil, true, nil
	}
	raw, err := s.files.ReadFile(ctx, path)
	if err == nil {
		return raw, false, nil
	}
	if apperror.As(err).StatusCode() == apperror.StatusNotFound {
		return nil, true, nil
	}
	return nil, false, err
}

func (s *Source) doJSON(ctx context.Context, provider, method, url string, body []byte, headers map[string]string, out any) error {
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, url, reader)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("plan usage: %s request: %w", provider, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return dservice.ErrPlanUsageExpired
	}
	if res.StatusCode == http.StatusTooManyRequests {
		return wire.WithRetryAfter(
			apperror.FromStatus(http.StatusTooManyRequests, provider+" is limiting usage checks; NusaShell will try again later", fmt.Errorf("plan usage: %s answered %s", provider, res.Status)),
			wire.RetryAfter(res.Header.Get("Retry-After")))
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("plan usage: %s answered %s", provider, res.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("plan usage: %s read: %w", provider, err)
	}
	if len(raw) > maxBody {
		return fmt.Errorf("plan usage: %s answer exceeds 1 MiB", provider)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("plan usage: %s decode: %w", provider, err)
	}
	return nil
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func parseResetRFC3339(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, value)
}

// fetchCodexWindows reads the Codex backend's wham/usage rate-limit windows
// with an already-resolved bearer token and account id — the ChatGPT
// sign-in provider reader's fetch.
func (s *Source) fetchCodexWindows(ctx context.Context, token, accountID string) (valueobject.PlanUsage, error) {
	if accountID == "" {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Codex credential has no account id")
	}
	type codexWindow struct {
		UsedPercent        float64 `json:"used_percent"`
		LimitWindowSeconds int64   `json:"limit_window_seconds"`
		ResetAt            int64   `json:"reset_at"`
	}
	var answer struct {
		PlanType  string `json:"plan_type"`
		RateLimit struct {
			Primary   *codexWindow `json:"primary_window"`
			Secondary *codexWindow `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	err := s.doJSON(ctx, "Codex", http.MethodGet, strings.TrimRight(s.opts.CodexURL, "/")+"/backend-api/wham/usage", nil, map[string]string{
		"Authorization":      "Bearer " + token,
		"ChatGPT-Account-Id": accountID,
	}, &answer)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	windows := make([]*valueobject.UsageWindow, 0, 2)
	for _, w := range []*codexWindow{answer.RateLimit.Primary, answer.RateLimit.Secondary} {
		if w == nil {
			continue
		}
		out := &valueobject.UsageWindow{
			UsedPercent: clampPercent(w.UsedPercent),
			Window:      time.Duration(w.LimitWindowSeconds) * time.Second,
		}
		if w.ResetAt != 0 {
			out.ResetsAt = time.Unix(w.ResetAt, 0)
		}
		windows = append(windows, out)
	}
	usage := valueobject.PlanUsage{Provider: "codex", Plan: answer.PlanType}
	if len(windows) == 2 && windows[1].Window < windows[0].Window {
		windows[0], windows[1] = windows[1], windows[0]
	}
	if len(windows) == 1 {
		if windows[0].Window <= 24*time.Hour {
			usage.Primary = windows[0]
		} else {
			usage.Secondary = windows[0]
		}
	} else if len(windows) == 2 {
		usage.Primary, usage.Secondary = windows[0], windows[1]
	}
	return usage, nil
}

// ReadProvider reads usage for an API provider whose endpoint is OpenCode Go.
// Other recognizable endpoints still carry their brand on the unsupported
// result; recognition and usage support are separate decisions.
func (s *Source) ReadProvider(ctx context.Context, provider *aggregate.Provider, key string) (valueobject.PlanUsage, error) {
	if provider == nil {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageUnsupported
	}
	brand := providerBrand(provider.Endpoint())
	endpoint, err := url.Parse(provider.Endpoint())
	if err != nil || !strings.EqualFold(endpoint.Hostname(), "opencode.ai") ||
		(!strings.HasPrefix(endpoint.Path, "/zen/go") && !strings.HasPrefix(endpoint.Path, "/inference/go")) {
		return valueobject.PlanUsage{Provider: brand}, dservice.ErrPlanUsageUnsupported
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return valueobject.PlanUsage{Provider: "opencode"}, dservice.ErrPlanUsageSignedOut
	}
	usage, readErr := s.readOpenCodeGo(ctx, key)
	if usage.Provider == "" {
		usage.Provider = "opencode"
	}
	return usage, readErr
}

// ReadChatGPT reads plan usage for a provider signed in with a ChatGPT
// account, through the same wham/usage endpoint and parser the Codex agent
// reader uses. token and accountID are the bearer material the provider's
// own sign-in holds; this path never reads the CLI's ~/.codex/auth.json.
func (s *Source) ReadChatGPT(ctx context.Context, token string, accountID string) (valueobject.PlanUsage, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return valueobject.PlanUsage{Provider: "codex"}, dservice.ErrPlanUsageSignedOut
	}
	usage, err := s.fetchCodexWindows(ctx, token, accountID)
	if usage.Provider == "" {
		usage.Provider = "codex"
	}
	return usage, err
}

// ReadBalance reads the billing balance of an API provider whose endpoint is
// a billing host — OpenRouter, DeepSeek, Kimi (Moonshot), or the Vercel AI
// Gateway. endpoint selects the provider's protocol; key is the resolved
// credential, sent only as the bearer token and never logged.
func (s *Source) ReadBalance(ctx context.Context, endpoint, key string) (valueobject.PlanUsage, error) {
	var reader func(context.Context, string) (valueobject.PlanUsage, error)
	switch {
	case enum.OpenRouter.MatchesEndpoint(endpoint):
		reader = s.readOpenRouterBalance
	case enum.Deepseek.MatchesEndpoint(endpoint):
		reader = s.readDeepSeekBalance
	case enum.Moonshot.MatchesEndpoint(endpoint):
		reader = func(ctx context.Context, key string) (valueobject.PlanUsage, error) {
			return s.readMoonshotBalance(ctx, key, s.opts.MoonshotURL, "USD")
		}
	case enum.MoonshotCN.MatchesEndpoint(endpoint):
		reader = func(ctx context.Context, key string) (valueobject.PlanUsage, error) {
			return s.readMoonshotBalance(ctx, key, s.opts.MoonshotCNURL, "CNY")
		}
	case enum.Vercel.MatchesEndpoint(endpoint):
		reader = s.readVercelBalance
	default:
		return valueobject.PlanUsage{Provider: providerBrand(endpoint)}, dservice.ErrPlanUsageUnsupported
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return valueobject.PlanUsage{Provider: providerBrand(endpoint)}, dservice.ErrPlanUsageSignedOut
	}
	usage, err := reader(ctx, key)
	if usage.Provider == "" {
		usage.Provider = providerBrand(endpoint)
	}
	return usage, err
}

func bearerHeader(key string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + key}
}

// readOpenRouterBalance reads GET /api/v1/key. A key with a limit reports
// limit_remaining as the balance and the limit as a "Key limit" window; a
// key without one reports only today's and the month's spend.
func (s *Source) readOpenRouterBalance(ctx context.Context, key string) (valueobject.PlanUsage, error) {
	var answer struct {
		Data struct {
			Limit          *json.Number `json:"limit"`
			LimitRemaining *json.Number `json:"limit_remaining"`
			UsageDaily     json.Number  `json:"usage_daily"`
			UsageMonthly   json.Number  `json:"usage_monthly"`
		} `json:"data"`
	}
	err := s.doJSON(ctx, "OpenRouter", http.MethodGet, strings.TrimRight(s.opts.OpenRouterURL, "/")+"/v1/key", nil, bearerHeader(key), &answer)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	usage := valueobject.PlanUsage{Provider: "openrouter"}
	if usage.Spend, err = valueobject.NewSpend(answer.Data.UsageDaily.String(), answer.Data.UsageMonthly.String(), "USD"); err != nil {
		return valueobject.PlanUsage{}, err
	}
	if answer.Data.Limit == nil || answer.Data.LimitRemaining == nil {
		return usage, nil
	}
	limit, err := answer.Data.Limit.Float64()
	if err != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: OpenRouter limit: %w", err)
	}
	remaining, err := answer.Data.LimitRemaining.Float64()
	if err != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: OpenRouter limit_remaining: %w", err)
	}
	if usage.Balance, err = valueobject.NewBalance(answer.Data.LimitRemaining.String(), "USD", time.Now()); err != nil {
		return valueobject.PlanUsage{}, err
	}
	used := 0.0
	if limit != 0 {
		used = 100 * (limit - remaining) / limit
	}
	usage.Primary = &valueobject.UsageWindow{Label: "Key limit", UsedPercent: clampPercent(used)}
	return usage, nil
}

// readDeepSeekBalance reads GET /user/balance and uses the first
// balance_infos entry; the provider can hold more than one currency and they
// are never summed.
func (s *Source) readDeepSeekBalance(ctx context.Context, key string) (valueobject.PlanUsage, error) {
	var answer struct {
		BalanceInfos []struct {
			Currency     string `json:"currency"`
			TotalBalance string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	err := s.doJSON(ctx, "DeepSeek", http.MethodGet, strings.TrimRight(s.opts.DeepSeekURL, "/")+"/user/balance", nil, bearerHeader(key), &answer)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	usage := valueobject.PlanUsage{Provider: "deepseek"}
	if len(answer.BalanceInfos) == 0 {
		return usage, nil
	}
	first := answer.BalanceInfos[0]
	if usage.Balance, err = valueobject.NewBalance(first.TotalBalance, first.Currency, time.Now()); err != nil {
		return valueobject.PlanUsage{}, err
	}
	return usage, nil
}

// readMoonshotBalance reads GET /v1/users/me/balance. The currency is the
// site's own: USD on api.moonshot.ai, CNY on api.moonshot.cn; the answer
// carries no currency field.
func (s *Source) readMoonshotBalance(ctx context.Context, key, base, currency string) (valueobject.PlanUsage, error) {
	var answer struct {
		Data struct {
			AvailableBalance json.Number `json:"available_balance"`
			CashBalance      json.Number `json:"cash_balance"`
			VoucherBalance   json.Number `json:"voucher_balance"`
		} `json:"data"`
	}
	err := s.doJSON(ctx, "Kimi", http.MethodGet, strings.TrimRight(base, "/")+"/v1/users/me/balance", nil, bearerHeader(key), &answer)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	usage := valueobject.PlanUsage{Provider: "kimi"}
	if usage.Balance, err = valueobject.NewBalance(answer.Data.AvailableBalance.String(), currency, time.Now()); err != nil {
		return valueobject.PlanUsage{}, err
	}
	return usage, nil
}

// readVercelBalance reads GET /v1/credits. The gateway reports no allowance,
// so the balance stands alone with no window and no percentage.
func (s *Source) readVercelBalance(ctx context.Context, key string) (valueobject.PlanUsage, error) {
	var answer struct {
		Balance   string `json:"balance"`
		TotalUsed string `json:"total_used"`
	}
	err := s.doJSON(ctx, "Vercel", http.MethodGet, strings.TrimRight(s.opts.VercelURL, "/")+"/v1/credits", nil, bearerHeader(key), &answer)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	usage := valueobject.PlanUsage{Provider: "vercel"}
	if usage.Balance, err = valueobject.NewBalance(answer.Balance, "USD", time.Now()); err != nil {
		return valueobject.PlanUsage{}, err
	}
	return usage, nil
}

func openCodeDatabasePath(env map[string]string) string {
	file := envValue(env, "OPENCODE_DB")
	if file == "" {
		file = "opencode.db"
	}
	if file == ":memory:" {
		return ""
	}
	dataHome := envValue(env, "XDG_DATA_HOME")
	if dataHome == "" {
		home := homeDir(env)
		if home == "" {
			return ""
		}
		dataHome = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dataHome, "opencode", file)
}

func (s *Source) readOpenCodeAgent(ctx context.Context, env map[string]string) (valueobject.PlanUsage, error) {
	path := openCodeDatabasePath(env)
	if path == "" {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageUnsupported
	}
	row, err := s.files.QuerySQLite(ctx, path, `SELECT value FROM credential WHERE integration_id = 'opencode-go' AND active = 1 ORDER BY time_updated DESC LIMIT 1`)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return valueobject.PlanUsage{}, dservice.ErrPlanUsageUnsupported
		}
		return valueobject.PlanUsage{}, err
	}
	if len(row) == 0 || strings.TrimSpace(row[0]) == "" {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageUnsupported
	}
	var cred struct {
		Type string `json:"type"`
		Key  string `json:"key"`
	}
	if err := json.Unmarshal([]byte(row[0]), &cred); err != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: OpenCode credential decode: %w", err)
	}
	key := strings.TrimSpace(cred.Key)
	if key == "" {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageUnsupported
	}
	return s.readOpenCodeGo(ctx, key)
}

func (s *Source) readOpenCodeGo(ctx context.Context, key string) (valueobject.PlanUsage, error) {
	type openCodeWindow struct {
		Status   string  `json:"status"`
		Percent  float64 `json:"percent"`
		ResetsAt string  `json:"resetsAt"`
	}
	var answer struct {
		Usage struct {
			Rolling *openCodeWindow `json:"rolling"`
			Weekly  *openCodeWindow `json:"weekly"`
			Monthly *openCodeWindow `json:"monthly"`
		} `json:"usage"`
	}
	err := s.doJSON(ctx, "OpenCode", http.MethodGet, strings.TrimRight(s.opts.OpenCodeURL, "/")+"/zen/go/v1/usage", nil, map[string]string{
		"Authorization": "Bearer " + key,
	}, &answer)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	window := func(w *openCodeWindow, duration time.Duration) (*valueobject.UsageWindow, error) {
		if w == nil {
			return nil, nil
		}
		resets, err := parseResetRFC3339(w.ResetsAt)
		if err != nil {
			return nil, fmt.Errorf("plan usage: OpenCode resetsAt: %w", err)
		}
		return &valueobject.UsageWindow{UsedPercent: clampPercent(w.Percent), Window: duration, ResetsAt: resets}, nil
	}
	usage := valueobject.PlanUsage{Provider: "opencode"}
	if usage.Primary, err = window(answer.Usage.Rolling, 5*time.Hour); err != nil {
		return valueobject.PlanUsage{}, err
	}
	weekly, err := window(answer.Usage.Weekly, 7*24*time.Hour)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	monthly, err := window(answer.Usage.Monthly, 30*24*time.Hour)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	switch {
	case weekly != nil && monthly != nil:
		usage.Secondary = weekly
		other := *monthly
		if monthly.UsedPercent > weekly.UsedPercent {
			usage.Secondary = monthly
			other = *weekly
		}
		usage.Others = []valueobject.UsageWindow{other}
	case weekly != nil:
		usage.Secondary = weekly
	case monthly != nil:
		usage.Secondary = monthly
	}
	return usage, nil
}

// stringInt64 accepts the protobuf JSON spelling Cursor uses for int64 fields:
// either a JSON number or its decimal string.
type stringInt64 int64

func (v *stringInt64) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(raw, []byte("null")) {
		return nil
	}
	text := string(raw)
	if len(raw) > 0 && raw[0] == '"' {
		unquoted, err := strconv.Unquote(text)
		if err != nil {
			return err
		}
		text = unquoted
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return err
	}
	*v = stringInt64(n)
	return nil
}

func (s *Source) cursorToken(ctx context.Context, env map[string]string) (string, error) {
	var path string
	switch runtime.GOOS {
	case "darwin":
		if home := homeDir(env); home != "" {
			path = filepath.Join(home, ".cursor", "auth.json")
		}
	case "windows":
		if appData := envValue(env, "APPDATA"); appData != "" {
			path = filepath.Join(appData, "Cursor", "auth.json")
		}
	default:
		configHome := envValue(env, "XDG_CONFIG_HOME")
		if configHome == "" {
			if home := homeDir(env); home != "" {
				configHome = filepath.Join(home, ".config")
			}
		}
		if configHome != "" {
			path = filepath.Join(configHome, "cursor", "auth.json")
		}
	}
	raw, missing, err := s.readCredential(ctx, path)
	if err != nil {
		return "", err
	}
	if missing {
		return "", dservice.ErrPlanUsageSignedOut
	}
	var cred struct {
		AccessToken string `json:"accessToken"`
		StoredIn    string `json:"storedIn"`
	}
	if err := json.Unmarshal(raw, &cred); err != nil {
		return "", fmt.Errorf("plan usage: Cursor credential decode: %w", err)
	}
	if cred.AccessToken != "" {
		return cred.AccessToken, nil
	}
	if cred.StoredIn != "os-secret-store" {
		return "", dservice.ErrPlanUsageSignedOut
	}
	switch runtime.GOOS {
	case "linux":
		var overlay []string
		if envValue(env, "DBUS_SESSION_BUS_ADDRESS") == "" {
			if runtimeDir := envValue(env, "XDG_RUNTIME_DIR"); runtimeDir != "" {
				overlay = append(overlay, "DBUS_SESSION_BUS_ADDRESS=unix:path="+filepath.Join(runtimeDir, "bus"))
			}
		}
		out, _, err := s.opts.Run(ctx, overlay, "", "secret-tool", "search", "service", "cursor-credentials", "account", "cursor-user")
		if err != nil {
			return "", dservice.ErrPlanUsageSignedOut
		}
		secret := ""
		for line := range strings.SplitSeq(string(out), "\n") {
			if after, ok := strings.CutPrefix(line, "secret = "); ok {
				secret = strings.TrimSpace(after)
				break
			}
		}
		if secret == "" {
			return "", dservice.ErrPlanUsageSignedOut
		}
		var stored struct {
			AccessToken string `json:"accessToken"`
		}
		if err := json.Unmarshal([]byte(secret), &stored); err != nil || stored.AccessToken == "" {
			return "", dservice.ErrPlanUsageSignedOut
		}
		return stored.AccessToken, nil
	case "darwin":
		out, _, err := s.opts.Run(ctx, nil, "", "security", "find-generic-password", "-a", "cursor-user", "-s", "cursor-access-token", "-w")
		if err != nil {
			return "", dservice.ErrPlanUsageSignedOut
		}
		if token := strings.TrimSpace(string(out)); token != "" {
			return token, nil
		}
	}
	return "", dservice.ErrPlanUsageSignedOut
}

// cursorRenewTimeout bounds the `cursor-agent models` run that renews an
// expired sign-in.
const cursorRenewTimeout = 10 * time.Second

func (s *Source) readCursor(ctx context.Context, agent *aggregate.Agent) (valueobject.PlanUsage, error) {
	env := agent.Env()
	token, err := s.cursorToken(ctx, env)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	usage, err := s.fetchCursor(ctx, token)
	if err == nil || !errors.Is(err, dservice.ErrPlanUsageExpired) || !cursorCommandRenews(agent) {
		return usage, err
	}
	// `cursor-agent models` renews an expired session and writes it back
	// to the agent's own store; status and about do not, and it sends no
	// prompt. It may exit non-zero and still have renewed, so the run's
	// result is ignored — only the token it leaves decides. Only the
	// cursor-agent command itself is run: an npx-style launcher is not.
	names := make([]string, 0, len(env))
	for k := range env {
		names = append(names, k)
	}
	slices.Sort(names)
	overlay := make([]string, 0, len(names))
	for _, k := range names {
		overlay = append(overlay, k+"="+env[k])
	}
	runCtx, cancel := context.WithTimeout(ctx, cursorRenewTimeout)
	_, _, _ = s.opts.Run(runCtx, overlay, os.TempDir(), agent.Command(), "models")
	cancel()
	if ctx.Err() != nil {
		return valueobject.PlanUsage{}, ctx.Err()
	}
	renewed, err := s.cursorToken(ctx, env)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	if renewed == token {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageExpired
	}
	return s.fetchCursor(ctx, renewed)
}

func (s *Source) fetchCursor(ctx context.Context, token string) (valueobject.PlanUsage, error) {
	base := strings.TrimRight(s.opts.CursorURL, "/")
	headers := map[string]string{
		"Authorization": "Bearer " + token,
		"Content-Type":  "application/json",
	}
	type usageAnswer struct {
		BillingCycleStart stringInt64 `json:"billingCycleStart"`
		BillingCycleEnd   stringInt64 `json:"billingCycleEnd"`
		PlanUsage         struct {
			AutoPercentUsed  *float64 `json:"autoPercentUsed"`
			APIPercentUsed   *float64 `json:"apiPercentUsed"`
			TotalPercentUsed *float64 `json:"totalPercentUsed"`
		} `json:"planUsage"`
	}
	type planAnswer struct {
		PlanInfo struct {
			PlanName string `json:"planName"`
		} `json:"planInfo"`
		IsMerged bool `json:"isMerged"`
	}
	type usageResult struct {
		doc usageAnswer
		err error
	}
	type planResult struct {
		doc planAnswer
		err error
	}
	usageCh := make(chan usageResult, 1)
	planCh := make(chan planResult, 1)
	go func() {
		var doc usageAnswer
		err := s.doJSON(ctx, "Cursor", http.MethodPost, base+"/aiserver.v1.DashboardService/GetCurrentPeriodUsage", []byte("{}"), headers, &doc)
		usageCh <- usageResult{doc: doc, err: err}
	}()
	go func() {
		var doc planAnswer
		err := s.doJSON(ctx, "Cursor", http.MethodPost, base+"/aiserver.v1.DashboardService/GetPlanInfo", []byte("{}"), headers, &doc)
		planCh <- planResult{doc: doc, err: err}
	}()
	usageRes, planRes := <-usageCh, <-planCh
	if usageRes.err != nil {
		return valueobject.PlanUsage{}, usageRes.err
	}
	planName, merged := "", false
	if planRes.err == nil {
		planName, merged = planRes.doc.PlanInfo.PlanName, planRes.doc.IsMerged
	}
	start, end := int64(usageRes.doc.BillingCycleStart), int64(usageRes.doc.BillingCycleEnd)
	var cycle time.Duration
	if end > start {
		cycle = time.Duration(end-start) * time.Millisecond
	}
	var resets time.Time
	if end > 0 {
		resets = time.UnixMilli(end)
	}
	window := func(label string, percent *float64) *valueobject.UsageWindow {
		if percent == nil {
			return nil
		}
		return &valueobject.UsageWindow{Label: label, UsedPercent: clampPercent(*percent), Window: cycle, ResetsAt: resets}
	}
	plan := usageRes.doc.PlanUsage
	usage := valueobject.PlanUsage{Provider: "cursor", Plan: planName}
	if !merged && (plan.AutoPercentUsed != nil || plan.APIPercentUsed != nil) {
		usage.Primary = window("Auto", plan.AutoPercentUsed)
		usage.Secondary = window("API", plan.APIPercentUsed)
	} else {
		usage.Primary = window("", plan.TotalPercentUsed)
	}
	return usage, nil
}

// devinCredentialPath locates the Devin CLI's credentials.toml: under
// XDG_DATA_HOME when set, %APPDATA% on Windows, and ~/.local/share
// elsewhere (macOS included).
func devinCredentialPath(env map[string]string) string {
	if xdg := envValue(env, "XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "devin", "credentials.toml")
	}
	if runtime.GOOS == "windows" {
		if appData := envValue(env, "APPDATA"); appData != "" {
			return filepath.Join(appData, "devin", "credentials.toml")
		}
		return ""
	}
	if home := homeDir(env); home != "" {
		return filepath.Join(home, ".local", "share", "devin", "credentials.toml")
	}
	return ""
}

// readDevin reads Devin's plan status. The sign-in is the Windsurf API
// key the Devin CLI keeps in credentials.toml, or WINDSURF_API_KEY in
// the agent's environment, which wins and skips the file. The answer
// comes from SeatManagementService/GetPlanStatus — the endpoint Devin's
// own CLI and web app call; it is not a documented API. GetPlanStatus is
// chosen over GetUserStatus because the latter carries account identity
// this read does not need.
func (s *Source) readDevin(ctx context.Context, env map[string]string) (valueobject.PlanUsage, error) {
	token := strings.TrimSpace(envValue(env, "WINDSURF_API_KEY"))
	server := strings.TrimRight(s.opts.DevinURL, "/")
	if token == "" {
		var cred struct {
			WindsurfAPIKey string `toml:"windsurf_api_key"`
			APIServerURL   string `toml:"api_server_url"`
		}
		raw, missing, err := s.readCredential(ctx, devinCredentialPath(env))
		if err != nil {
			return valueobject.PlanUsage{}, err
		}
		if missing {
			return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
		}
		if err := toml.Unmarshal(raw, &cred); err != nil {
			// A TOML error can quote the file's content, so the message
			// stays generic and the parse error is not wrapped.
			return valueobject.PlanUsage{}, errors.New("plan usage: Devin credential could not be read")
		}
		token = strings.TrimSpace(cred.WindsurfAPIKey)
		if token == "" {
			return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
		}
		if u := strings.TrimRight(strings.TrimSpace(cred.APIServerURL), "/"); u != "" {
			server = u
		}
	}
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return valueobject.PlanUsage{}, errors.New("plan usage: Devin credential names a server that is not https")
	}
	var doc struct {
		PlanStatus struct {
			DailyQuotaRemainingPercent  *float64    `json:"dailyQuotaRemainingPercent"`
			WeeklyQuotaRemainingPercent *float64    `json:"weeklyQuotaRemainingPercent"`
			DailyQuotaResetAtUnix       stringInt64 `json:"dailyQuotaResetAtUnix"`
			WeeklyQuotaResetAtUnix      stringInt64 `json:"weeklyQuotaResetAtUnix"`
			PlanInfo                    struct {
				PlanName        string `json:"planName"`
				HideDailyQuota  bool   `json:"hideDailyQuota"`
				HideWeeklyQuota bool   `json:"hideWeeklyQuota"`
			} `json:"planInfo"`
		} `json:"planStatus"`
	}
	// x-auth-token is not stripped on redirect the way Authorization is,
	// so this read uses a client that never follows one.
	noRedirect := *s.client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	safe := *s
	safe.client = &noRedirect
	err = safe.doJSON(ctx, "Devin", http.MethodPost,
		server+"/exa.seat_management_pb.SeatManagementService/GetPlanStatus",
		[]byte("{}"),
		map[string]string{
			"Content-Type":             "application/json",
			"Connect-Protocol-Version": "1",
			"x-auth-token":             token,
		}, &doc)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	// protojson omits zero values: a missing percent with a reset means
	// nothing remains (used 100); percent and reset both missing means
	// the plan has no such window at all.
	window := func(hidden bool, remaining *float64, reset int64, span time.Duration) *valueobject.UsageWindow {
		if hidden || (remaining == nil && reset <= 0) {
			return nil
		}
		used := 100.0
		if remaining != nil {
			used = clampPercent(100 - *remaining)
		}
		var resets time.Time
		if reset > 0 {
			resets = time.Unix(reset, 0)
		}
		return &valueobject.UsageWindow{UsedPercent: used, Window: span, ResetsAt: resets}
	}
	usage := valueobject.PlanUsage{
		Provider: "devin",
		Plan:     doc.PlanStatus.PlanInfo.PlanName,
	}
	usage.Primary = window(doc.PlanStatus.PlanInfo.HideDailyQuota,
		doc.PlanStatus.DailyQuotaRemainingPercent, int64(doc.PlanStatus.DailyQuotaResetAtUnix), 24*time.Hour)
	usage.Secondary = window(doc.PlanStatus.PlanInfo.HideWeeklyQuota,
		doc.PlanStatus.WeeklyQuotaRemainingPercent, int64(doc.PlanStatus.WeeklyQuotaResetAtUnix), 7*24*time.Hour)
	if usage.Primary == nil && usage.Secondary == nil {
		return valueobject.PlanUsage{Provider: "devin"}, dservice.ErrPlanUsageUnsupported
	}
	return usage, nil
}

// antigravityUsageTimeout bounds one `agy usage --json` run; the version
// probe shares the caller's context.
const antigravityUsageTimeout = 25 * time.Second

var antigravitySignInNeedles = []string{"Authentication required", "Please sign in"}

var antigravityVersionPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// antigravityVersionAtLeast reports whether a `--version` answer reaches the
// first release whose `usage --json` prints the quota answer. An answer with
// no semver at all fails the gate.
func antigravityVersionAtLeast(version string) bool {
	match := antigravityVersionPattern.FindStringSubmatch(version)
	if match == nil {
		return false
	}
	min := [3]int{1, 5, 22}
	for i := range min {
		part, err := strconv.Atoi(match[i+1])
		if err != nil {
			return false
		}
		if part != min[i] {
			return part > min[i]
		}
	}
	return true
}

// readAntigravity reads the Antigravity CLI's own plan usage by running
// `<command> usage --json` in a scratch directory. NusaShell never reads the
// vendor credential: the unmodified CLI holds its own sign-in (ADR-0017).
func (s *Source) readAntigravity(ctx context.Context, a *aggregate.Agent) (valueobject.PlanUsage, error) {
	command := a.Command()
	version, err := serviceagent.AgentVersion(ctx, s.opts.Run, nil, command)
	if err != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Antigravity version probe: %w", err)
	}
	if !antigravityVersionAtLeast(version) {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageUnsupported
	}
	dir, err := os.MkdirTemp("", "nusashell-agy-usage-")
	if err != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Antigravity scratch dir: %w", err)
	}
	defer os.RemoveAll(dir)

	env := make([]string, 0, len(a.Env()))
	for key, value := range a.Env() {
		env = append(env, key+"="+value)
	}
	usageCtx, cancel := context.WithTimeout(killOnOutput(ctx, antigravitySignInNeedles...), antigravityUsageTimeout)
	stdout, stderr, runErr := s.opts.Run(usageCtx, env, dir, command, "usage", "--json")
	runCtxErr := usageCtx.Err()
	cancel()

	output := strings.TrimSpace(string(stdout) + "\n" + string(stderr))
	if asksAntigravitySignIn(output) {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
	}
	if runCtxErr != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Antigravity usage read: %w", runCtxErr)
	}
	if antigravityAnswerRanPrompt(output) {
		slog.Warn("plan usage: the Antigravity CLI answered with a billed prompt; its output is not a usage answer")
		return valueobject.PlanUsage{}, errors.New("plan usage: the Antigravity CLI ran a prompt instead of reading usage")
	}
	if usage, ok := parseAntigravityUsage(output); ok {
		return usage, nil
	}
	if runErr != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Antigravity CLI failed: %w: %s", runErr, truncateRunOutput(output))
	}
	return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Antigravity CLI gave no usage answer: %s", truncateRunOutput(output))
}

func asksAntigravitySignIn(output string) bool {
	for _, needle := range antigravitySignInNeedles {
		if strings.Contains(output, needle) {
			return true
		}
	}
	return false
}

func truncateRunOutput(output string) string {
	if len(output) <= maxRunOutput {
		return output
	}
	return output[:maxRunOutput] + "…"
}

// antigravityJSONTexts yields the whole output and then each line that opens
// like a JSON object: the CLI may print log lines around its answer, and a
// pretty-printed answer still parses as one document.
func antigravityJSONTexts(output string) []string {
	texts := []string{output}
	for line := range strings.SplitSeq(output, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "{") {
			texts = append(texts, line)
		}
	}
	return texts
}

// antigravityAnswerRanPrompt reports whether any JSON answer in the output is
// a billed prompt's answer rather than the usage read. The usage answer
// itself is exempt: it is the read this function exists to find.
func antigravityAnswerRanPrompt(output string) bool {
	for _, text := range antigravityJSONTexts(output) {
		var answer struct {
			Status  string `json:"status"`
			Command struct {
				Name string `json:"name"`
			} `json:"command"`
			NumTurns       *float64 `json:"num_turns"`
			ConversationID string   `json:"conversation_id"`
		}
		if json.Unmarshal([]byte(text), &answer) != nil {
			continue
		}
		if answer.Status == "SUCCESS" && answer.Command.Name == "usage" {
			continue
		}
		if (answer.NumTurns != nil && *answer.NumTurns > 0) || strings.TrimSpace(answer.ConversationID) != "" {
			return true
		}
	}
	return false
}

type antigravityBucket struct {
	ID                string      `json:"id"`
	Window            string      `json:"window"`
	RemainingFraction json.Number `json:"remaining_fraction"`
	ResetTime         string      `json:"reset_time"`
	Description       string      `json:"description"`
	Disabled          bool        `json:"disabled"`
}

type antigravityGroup struct {
	Name    string              `json:"name"`
	Buckets []antigravityBucket `json:"buckets"`
}

type antigravityUsageAnswer struct {
	Status  string `json:"status"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []antigravityGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

func parseAntigravityUsage(output string) (valueobject.PlanUsage, bool) {
	for _, text := range antigravityJSONTexts(output) {
		var answer antigravityUsageAnswer
		if json.Unmarshal([]byte(text), &answer) != nil || answer.Status != "SUCCESS" || answer.Command.Name != "usage" {
			continue
		}
		return antigravityUsageFromGroups(answer.Command.Data.Groups), true
	}
	return valueobject.PlanUsage{}, false
}

// antigravityFamily names the quota family a bucket id belongs to, checked in
// the CLI's documented prefix order; an unknown id falls back to the group
// name the CLI reported.
func antigravityFamily(id, groupName string) (key, label string) {
	switch {
	case strings.HasPrefix(id, "gemini-argon-"):
		return "gemini-argon", "Gemini Argon"
	case strings.HasPrefix(id, "gemini-carbon-"):
		return "gemini-carbon", "Gemini Carbon"
	case strings.HasPrefix(id, "gemini-"):
		return "gemini", "Gemini"
	case strings.HasPrefix(id, "3p-"):
		return "3p", "Claude & GPT"
	}
	name := strings.TrimSpace(groupName)
	if name == "" {
		name = id
	}
	return "other:" + name, name
}

type antigravityFamilyUsage struct {
	label     string
	primary   *valueobject.UsageWindow
	secondary *valueobject.UsageWindow
}

var antigravityEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// antigravityBucketWindow maps one bucket to its family's window slot. It
// returns nil for buckets the spec skips: disabled, no window, an unknown
// window name, or a missing/non-finite remaining_fraction.
func antigravityBucketWindow(bucket antigravityBucket) (*valueobject.UsageWindow, string) {
	if bucket.Disabled || bucket.Window == "" || bucket.ID == "" {
		return nil, ""
	}
	remaining, err := bucket.RemainingFraction.Float64()
	if bucket.RemainingFraction == "" || err != nil || math.IsNaN(remaining) || math.IsInf(remaining, 0) {
		return nil, ""
	}
	var slot string
	var duration time.Duration
	switch bucket.Window {
	case "5h":
		slot, duration = "primary", 5*time.Hour
	case "weekly":
		slot, duration = "secondary", 7*24*time.Hour
	default:
		return nil, ""
	}
	window := &valueobject.UsageWindow{
		UsedPercent: clampPercent(100 - remaining*100),
		Window:      duration,
	}
	if resets, err := parseResetRFC3339(bucket.ResetTime); err == nil && !resets.Before(antigravityEpoch) &&
		!(remaining == 1 && strings.TrimSpace(bucket.Description) == "") {
		window.ResetsAt = resets
	}
	return window, slot
}

func antigravityUsageFromGroups(groups []antigravityGroup) valueobject.PlanUsage {
	families := map[string]*antigravityFamilyUsage{}
	order := []string{}
	for _, group := range groups {
		for _, bucket := range group.Buckets {
			window, slot := antigravityBucketWindow(bucket)
			if window == nil {
				continue
			}
			key, label := antigravityFamily(bucket.ID, group.Name)
			family := families[key]
			if family == nil {
				family = &antigravityFamilyUsage{label: label}
				families[key] = family
				order = append(order, key)
			}
			window.Label = label
			if slot == "primary" {
				if family.primary == nil {
					family.primary = window
				}
			} else if family.secondary == nil {
				family.secondary = window
			}
		}
	}

	// The Gemini family headlines the reading when it has a window; without
	// one the first family in CLI order that does.
	var headline *antigravityFamilyUsage
	for _, key := range order {
		family := families[key]
		if family.primary == nil && family.secondary == nil {
			continue
		}
		if key == "gemini" {
			headline = family
			break
		}
		if headline == nil {
			headline = family
		}
	}

	usage := valueobject.PlanUsage{}
	if headline != nil {
		usage.Primary, usage.Secondary = headline.primary, headline.secondary
	}
	for _, key := range order {
		family := families[key]
		if family == headline {
			continue
		}
		for _, window := range []*valueobject.UsageWindow{family.primary, family.secondary} {
			if window != nil {
				usage.Others = append(usage.Others, *window)
			}
		}
	}
	return usage
}

var _ dservice.PlanUsageSource = (*Source)(nil)
