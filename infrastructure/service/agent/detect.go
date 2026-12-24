package agent

import (
	"context"
	"regexp"
	"slices"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// knownCLI is a popular agent CLI that speaks ACP over stdio. Candidates
// are tried in order; the first binary found on PATH wins. Each candidate
// is an argv slice: the binary name, then its ACP-mode arguments.
type knownCLI struct {
	id, name, description string
	candidates            [][]string
}

// knownCLIs follows the ACP registry invocations, ordered by preference.
var knownCLIs = []knownCLI{
	{"devin", "Devin", "Cognition Devin over ACP", [][]string{{"devin", "acp"}}},
	{"claude", "Claude Agent", "Anthropic Claude via the ACP adapter", [][]string{{"claude-agent-acp"}, {"claude-code-acp"}}},
	// The Codex CLI itself is not an ACP server; `codex acp` is a TUI prompt.
	{"codex", "Codex", "OpenAI Codex via the ACP adapter", [][]string{{"codex-acp"}}},
	{"gemini", "Gemini CLI", "Google Gemini CLI in ACP mode", [][]string{{"gemini", "--acp"}, {"gemini", "--experimental-acp"}}},
	{"copilot", "GitHub Copilot", "GitHub Copilot CLI in ACP mode", [][]string{{"copilot", "--acp"}}},
	{"opencode", "OpenCode", "OpenCode agent in ACP mode", [][]string{{"opencode", "acp"}}},
	{"auggie", "Auggie", "Augment Code Auggie in ACP mode", [][]string{{"auggie", "--acp"}}},
	{"goose", "goose", "Block goose agent in ACP mode", [][]string{{"goose", "acp"}}},
	{"kimi", "Kimi CLI", "Moonshot AI Kimi CLI in ACP mode", [][]string{{"kimi", "acp"}}},
	{"cursor", "Cursor", "Cursor agent CLI in ACP mode", [][]string{{"cursor-agent", "acp"}}},
	{"kilo", "Kilo", "Kilo Code agent in ACP mode", [][]string{{"kilo", "acp"}}},
	{"qwen", "Qwen Code", "Alibaba Qwen Code in ACP mode", [][]string{{"qwen", "--acp"}}},
	{"vibe", "Mistral Vibe", "Mistral Vibe ACP agent", [][]string{{"vibe-acp"}}},
	{"kiro", "Kiro CLI", "AWS Kiro CLI in ACP mode", [][]string{
		{"kiro-cli", "acp", "--agent-engine=v3"},
		{"kiro-cli-chat", "acp", "--agent-engine=v3"},
	}},
	{"agy", "Antigravity CLI", "Google Antigravity CLI in ACP mode", [][]string{{"agy", "acp"}}},
}

// Detector looks up known agent CLIs on PATH. Run executes the version
// probe — the same process-runner shape planusage injects — and LoginPath
// is the PATH that probe's environment carries; a nil Run answers known
// without running anything.
type Detector struct {
	Run func(ctx context.Context, env []string, dir string, name string, args ...string) (stdout, stderr []byte, err error)
	// RunOutput runs the CLI's own updater and hands over its output as it
	// arrives; nil refuses self-updates.
	RunOutput func(ctx context.Context, env []string, dir string, onOutput func([]byte), name string, args ...string) (stdout, stderr []byte, err error)
	LoginPath func() string
}

var _ dservice.AgentDetector = Detector{}

// Detect returns each known CLI found on PATH, in catalog order.
func (Detector) Detect() []dservice.AgentCandidate {
	lookup := detectLookup()
	var out []dservice.AgentCandidate
	for _, k := range knownCLIs {
		for _, argv := range k.candidates {
			path, err := lookup(argv[0])
			if err != nil {
				continue
			}
			out = append(out, dservice.AgentCandidate{
				ID: k.id, Name: k.name, Description: k.description,
				Command: path, Args: slices.Clone(argv[1:]),
			})
			break
		}
	}
	return out
}

// versionTimeout bounds one `--version` probe.
const versionTimeout = 10 * time.Second

// versionPattern is the first version-shaped token a CLI's --version
// output carries: digits and dots, optionally a prerelease suffix.
var versionPattern = regexp.MustCompile(`\d+(?:\.\d+)+(?:-[0-9A-Za-z.]+)?`)

// Version asks a known agent CLI for its version by running
// `<command> --version` with the login PATH. The command's base name —
// without .exe, .cmd, or .bat — must be the binary of a knownCLIs
// candidate, or nothing runs and known is false. A nil Run reports known
// without running. A probe that fails or prints no version-shaped token
// answers "", true: the CLI is known, its version is not.
func (d Detector) Version(ctx context.Context, command string) (string, bool) {
	base := cliBase(command)
	known := false
	for _, k := range knownCLIs {
		for _, argv := range k.candidates {
			if argv[0] == base {
				known = true
				break
			}
		}
		if known {
			break
		}
	}
	if !known {
		return "", false
	}
	if d.Run == nil {
		return "", true
	}
	vctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	var env []string
	if d.LoginPath != nil {
		if path := d.LoginPath(); path != "" {
			env = []string{"PATH=" + path}
		}
	}
	out, err := AgentVersion(vctx, d.Run, env, command)
	if err != nil {
		return "", true
	}
	if match := versionPattern.FindString(out); match != "" {
		return match, true
	}
	return "", true
}
