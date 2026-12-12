// Package planusage reads subscription usage from the providers behind the
// configured ACP agent CLIs and API providers. It reads existing sign-in
// state only; it never refreshes or writes a credential.
package planusage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	maxBody        = 1 << 20
	requestTimeout = 15 * time.Second

	defaultClaudeURL   = "https://api.anthropic.com"
	defaultCodexURL    = "https://chatgpt.com"
	defaultCursorURL   = "https://api2.cursor.sh"
	defaultOpenCodeURL = "https://opencode.ai"
)

// Options carries the adapter's endpoint overrides and process runner. The
// zero values are the production endpoints and exec.CommandContext.
type Options struct {
	ClaudeURL   string
	CodexURL    string
	CursorURL   string
	OpenCodeURL string
	// Run executes a local keyring command. env entries overlay the process
	// environment (the Linux secret-tool path uses it for the session bus).
	Run func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)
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
	if opts.ClaudeURL == "" {
		opts.ClaudeURL = defaultClaudeURL
	}
	if opts.CodexURL == "" {
		opts.CodexURL = defaultCodexURL
	}
	if opts.CursorURL == "" {
		opts.CursorURL = defaultCursorURL
	}
	if opts.OpenCodeURL == "" {
		opts.OpenCodeURL = defaultOpenCodeURL
	}
	if opts.Run == nil {
		opts.Run = func(ctx context.Context, overlay []string, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			env := os.Environ()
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
			cmd.Env = env
			return cmd.Output()
		}
	}
	return &Source{client: client, files: files, opts: opts}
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
	brand := agentBrand(agent.Command(), agent.Args())
	env := agent.Env()
	var usage valueobject.PlanUsage
	var err error
	switch brand {
	case "claude":
		usage, err = s.readClaude(ctx, env)
	case "codex":
		usage, err = s.readCodex(ctx, env)
	case "cursor":
		usage, err = s.readCursor(ctx, env)
	case "opencode":
		usage, err = s.readOpenCodeAgent(ctx, env)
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

func credentialPath(env map[string]string, dirEnv, direct string, fallback ...string) string {
	if dir := envValue(env, dirEnv); dir != "" {
		return filepath.Join(dir, direct)
	}
	home := homeDir(env)
	if home == "" {
		return ""
	}
	parts := append([]string{home}, fallback...)
	return filepath.Join(parts...)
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
	req.Header.Set("User-Agent", "nusashell")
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

func (s *Source) readClaude(ctx context.Context, env map[string]string) (valueobject.PlanUsage, error) {
	// A configured setup token means Claude turns never touch the OAuth
	// credential file, so that file's state says nothing about this agent's
	// sign-in. Name the real cause instead of reporting a misleading expiry.
	if _, ok := env["CLAUDE_CODE_OAUTH_TOKEN"]; ok {
		return valueobject.PlanUsage{}, errors.New("this agent signs in with CLAUDE_CODE_OAUTH_TOKEN, a setup token that cannot read plan usage — remove it from the agent's environment and use claude auth login")
	}
	path := credentialPath(env, "CLAUDE_CONFIG_DIR", ".credentials.json", ".claude", ".credentials.json")
	raw, missing, err := s.readCredential(ctx, path)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	if missing {
		if runtime.GOOS != "darwin" {
			return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
		}
		raw, err = s.opts.Run(ctx, nil, "security", "find-generic-password", "-s", "Claude Code-credentials", "-w")
		if err != nil {
			return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
		}
	}
	var cred struct {
		OAuth struct {
			AccessToken      string `json:"accessToken"`
			ExpiresAt        int64  `json:"expiresAt"`
			SubscriptionType string `json:"subscriptionType"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(raw, &cred); err != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Claude credential decode: %w", err)
	}
	if cred.OAuth.AccessToken == "" {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
	}
	if cred.OAuth.ExpiresAt > 0 && time.UnixMilli(cred.OAuth.ExpiresAt).Before(time.Now()) {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageExpired
	}
	var answer struct {
		FiveHour *struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    string  `json:"resets_at"`
		} `json:"five_hour"`
		SevenDay *struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    string  `json:"resets_at"`
		} `json:"seven_day"`
	}
	err = s.doJSON(ctx, "Claude", http.MethodGet, strings.TrimRight(s.opts.ClaudeURL, "/")+"/api/oauth/usage", nil, map[string]string{
		"Authorization":  "Bearer " + cred.OAuth.AccessToken,
		"anthropic-beta": "oauth-2025-04-20",
	}, &answer)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	usage := valueobject.PlanUsage{Provider: "claude", Plan: cred.OAuth.SubscriptionType}
	if answer.FiveHour != nil {
		resets, err := parseResetRFC3339(answer.FiveHour.ResetsAt)
		if err != nil {
			return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Claude five_hour resets_at: %w", err)
		}
		usage.Primary = &valueobject.UsageWindow{UsedPercent: clampPercent(answer.FiveHour.Utilization), Window: 5 * time.Hour, ResetsAt: resets}
	}
	if answer.SevenDay != nil {
		resets, err := parseResetRFC3339(answer.SevenDay.ResetsAt)
		if err != nil {
			return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Claude seven_day resets_at: %w", err)
		}
		usage.Secondary = &valueobject.UsageWindow{UsedPercent: clampPercent(answer.SevenDay.Utilization), Window: 7 * 24 * time.Hour, ResetsAt: resets}
	}
	return usage, nil
}

func (s *Source) readCodex(ctx context.Context, env map[string]string) (valueobject.PlanUsage, error) {
	path := credentialPath(env, "CODEX_HOME", "auth.json", ".codex", "auth.json")
	raw, missing, err := s.readCredential(ctx, path)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
	if missing {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
	}
	var cred struct {
		Tokens *struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &cred); err != nil {
		return valueobject.PlanUsage{}, fmt.Errorf("plan usage: Codex credential decode: %w", err)
	}
	if cred.Tokens == nil || cred.Tokens.AccessToken == "" {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
	}
	if cred.Tokens.AccountID == "" {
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
	err = s.doJSON(ctx, "Codex", http.MethodGet, strings.TrimRight(s.opts.CodexURL, "/")+"/backend-api/wham/usage", nil, map[string]string{
		"Authorization":      "Bearer " + cred.Tokens.AccessToken,
		"ChatGPT-Account-Id": cred.Tokens.AccountID,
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
func (s *Source) ReadProvider(ctx context.Context, provider *aggregate.Provider) (valueobject.PlanUsage, error) {
	if provider == nil {
		return valueobject.PlanUsage{}, dservice.ErrPlanUsageUnsupported
	}
	brand := providerBrand(provider.Endpoint())
	endpoint, err := url.Parse(provider.Endpoint())
	if err != nil || !strings.EqualFold(endpoint.Hostname(), "opencode.ai") ||
		(!strings.HasPrefix(endpoint.Path, "/zen/go") && !strings.HasPrefix(endpoint.Path, "/inference/go")) {
		return valueobject.PlanUsage{Provider: brand}, dservice.ErrPlanUsageUnsupported
	}
	key := strings.TrimSpace(provider.ApiKey())
	if key == "" {
		return valueobject.PlanUsage{Provider: "opencode"}, dservice.ErrPlanUsageSignedOut
	}
	usage, readErr := s.readOpenCodeGo(ctx, key)
	if usage.Provider == "" {
		usage.Provider = "opencode"
	}
	return usage, readErr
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
		out, err := s.opts.Run(ctx, overlay, "secret-tool", "search", "service", "cursor-credentials", "account", "cursor-user")
		if err != nil {
			return "", dservice.ErrPlanUsageSignedOut
		}
		secret := ""
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "secret = ") {
				secret = strings.TrimSpace(strings.TrimPrefix(line, "secret = "))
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
		out, err := s.opts.Run(ctx, nil, "security", "find-generic-password", "-a", "cursor-user", "-s", "cursor-access-token", "-w")
		if err != nil {
			return "", dservice.ErrPlanUsageSignedOut
		}
		if token := strings.TrimSpace(string(out)); token != "" {
			return token, nil
		}
	}
	return "", dservice.ErrPlanUsageSignedOut
}

func (s *Source) readCursor(ctx context.Context, env map[string]string) (valueobject.PlanUsage, error) {
	token, err := s.cursorToken(ctx, env)
	if err != nil {
		return valueobject.PlanUsage{}, err
	}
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

var _ dservice.PlanUsageSource = (*Source)(nil)
