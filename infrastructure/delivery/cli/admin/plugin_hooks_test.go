package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/migration"
)

const cliHooksDocument = `{"hooks":{
 "PreToolUse":[{"matcher":"exec","hooks":[
   {"type":"command","command":"\"${CLAUDE_PLUGIN_ROOT}/hooks/check.sh\""},
   {"type":"command","command":"args.sh","args":["--read-only"]}
 ]}],
 "SessionStart":[{"hooks":[{"type":"command","command":"ignored.sh"}]}]
}}`

// hooksCLIStorage prepares a storage with one installed package — hooky when
// hooksText is non-empty, otherwise one without any hook document — and
// points CONFIG_PATH at it, the way the owner's CLI finds it.
func hooksCLIStorage(t *testing.T, hooksText string) string {
	t.Helper()
	storageDir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	raw, err := json.Marshal(map[string]any{"storage": map[string]string{"dir": storageDir}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_PATH", cfgPath)
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(storageDir, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := reposecret.New(filepath.Join(storageDir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	files := repoplugin.New(db, filepath.Join(storageDir, "plugins"))
	app := appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: serviceplugin.NewFetcher(nil), Secrets: secrets})
	pkg := t.TempDir()
	if err := os.MkdirAll(filepath.Join(pkg, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, ".claude-plugin", "plugin.json"), []byte(`{"name":"hooky","version":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if hooksText != "" {
		if err := os.MkdirAll(filepath.Join(pkg, "hooks"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkg, "hooks", "hooks.json"), []byte(hooksText), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.Install(ctx, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: pkg}, ""); err != nil {
		t.Fatal(err)
	}
	return storageDir
}

func runPluginCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Plugin(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

// TestPluginHooksAllowBlockAndShow pins ADR-0023 §9 in the CLI: allow prints
// every command before asking, --yes answers for the owner, show reports the
// hooks state with the rows and the not-used parts, and block withdraws the
// answer.
func TestPluginHooksAllowBlockAndShow(t *testing.T) {
	hooksCLIStorage(t, cliHooksDocument)
	// show before any answer: off, one runnable hook, two not-used parts.
	code, out, errOut := runPluginCLI(t, "", "show", "hooky@direct")
	if code != 0 {
		t.Fatalf("show = %d: %s", code, errOut)
	}
	if !strings.Contains(out, "hooks: off") {
		t.Fatalf("show output = %q", out)
	}
	if !strings.Contains(out, `PreToolUse [exec]  "${CLAUDE_PLUGIN_ROOT}/hooks/check.sh"`) {
		t.Fatalf("hook line missing: %q", out)
	}
	for _, want := range []string{`not used: hooks/hooks.json: hooks.PreToolUse[0].hooks[1].args`, `not used: hooks/hooks.json: hooks.SessionStart`} {
		if !strings.Contains(out, want) {
			t.Fatalf("show output missing %q: %q", want, out)
		}
	}
	// The hooks components line is gone: the state line is the only one that
	// starts with "  hooks:".
	var hookLines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "  hooks:") {
			hookLines = append(hookLines, line)
		}
	}
	if len(hookLines) != 1 || hookLines[0] != "  hooks: off" {
		t.Fatalf("show printed %d hooks: lines (%v), want the state line alone: %q", len(hookLines), hookLines, out)
	}

	code, out, errOut = runPluginCLI(t, "", "hooks", "allow", "hooky@direct", "--yes")
	if code != 0 {
		t.Fatalf("allow = %d: %s", code, errOut)
	}
	if !strings.Contains(out, "hooky@direct wants to run these commands during every thread's turn. They run as you, with no sandbox.") {
		t.Fatalf("allow summary = %q", out)
	}
	if !strings.Contains(out, `  PreToolUse [exec]  "${CLAUDE_PLUGIN_ROOT}/hooks/check.sh"`) {
		t.Fatalf("allow hook line = %q", out)
	}
	if !strings.Contains(out, "hooks: allowed") {
		t.Fatalf("allow output = %q", out)
	}
	// The row now carries the answer; show reads it back.
	if code, out, errOut = runPluginCLI(t, "", "show", "hooky@direct"); code != 0 || !strings.Contains(out, "hooks: allowed") {
		t.Fatalf("show after allow = %d %q %q", code, out, errOut)
	}

	code, out, errOut = runPluginCLI(t, "", "hooks", "block", "hooky@direct")
	if code != 0 || !strings.Contains(out, "hooks: off") {
		t.Fatalf("block = %d %q %q", code, out, errOut)
	}
	if code, out, _ = runPluginCLI(t, "", "show", "hooky@direct", "--json"); code != 0 {
		t.Fatalf("show --json = %d", code)
	}
	var view struct {
		Hooks *struct {
			State string `json:"state"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil || view.Hooks == nil || view.Hooks.State != "off" {
		t.Fatalf("show --json = %q (%v)", out, err)
	}
}

// TestPluginHooksAllowWithoutATerminalRefuses pins the refusal an allow
// without --yes gets when stdin is not a terminal: exit 2, the code
// `plugin enable` uses for the same refusal, and the command list is printed
// first so a script log shows what was refused.
func TestPluginHooksAllowWithoutATerminalRefuses(t *testing.T) {
	hooksCLIStorage(t, cliHooksDocument)
	code, out, errOut := runPluginCLI(t, "", "hooks", "allow", "hooky@direct")
	if code != 2 {
		t.Fatalf("non-terminal allow = %d, want 2", code)
	}
	if !strings.Contains(errOut, "plugin hooks allow needs --yes when stdin is not a terminal") {
		t.Fatalf("stderr = %q", errOut)
	}
	if !strings.Contains(out, "hooky@direct wants to run these commands during every thread's turn.") || !strings.Contains(out, `PreToolUse [exec]`) {
		t.Fatalf("a refused allow printed no command list: %q", out)
	}
	if strings.Contains(out, "Allow? [y/N]") {
		t.Fatalf("a non-terminal allow asked a question: %q", out)
	}
	if code, out, _ := runPluginCLI(t, "", "show", "hooky@direct"); code != 0 || !strings.Contains(out, "hooks: off") {
		t.Fatalf("a refused allow stored an answer: %q", out)
	}
}

// TestPluginHooksAllowRefusesAPluginWithoutHooks pins finding 3: a plugin
// with nothing to allow is never asked about — no summary line, no question,
// no terminal check — and the app's refusal is printed instead, with and
// without --yes and with and without a terminal.
func TestPluginHooksAllowRefusesAPluginWithoutHooks(t *testing.T) {
	hooksCLIStorage(t, "")
	for _, args := range [][]string{
		{"hooks", "allow", "hooky@direct", "--yes"},
		{"hooks", "allow", "hooky@direct"},
		{"hooks", "allow", "hooky@direct", "--json"},
		{"hooks", "allow", "hooky@direct", "--yes", "--json"},
	} {
		code, out, errOut := runPluginCLI(t, "", args...)
		if code != 1 {
			t.Fatalf("%v: exit = %d, want 1 (%q)", args, code, errOut)
		}
		if !strings.Contains(errOut, "This plugin has no hooks NusaShell can run.") {
			t.Fatalf("%v: stderr = %q", args, errOut)
		}
		for _, stream := range []string{out, errOut} {
			if strings.Contains(stream, "wants to run these commands") || strings.Contains(stream, "Allow? [y/N]") || strings.Contains(stream, "needs --yes") {
				t.Fatalf("%v: a plugin with nothing to allow was offered a prompt: out=%q err=%q", args, out, errOut)
			}
		}
	}
	// A hook document with a problem has nothing runnable either.
	hooksCLIStorage(t, `{"hooks":{"PreToolUse":[`)
	code, out, errOut := runPluginCLI(t, "", "hooks", "allow", "hooky@direct", "--yes")
	if code != 1 || !strings.Contains(errOut, "This plugin has no hooks NusaShell can run.") {
		t.Fatalf("broken hooks document = %d %q %q", code, out, errOut)
	}
	if strings.Contains(out, "wants to run these commands") {
		t.Fatalf("a broken hook document was offered for allow: %q", out)
	}
}

// TestPluginHooksAllowJSONKeepsStdoutClean pins finding 4: with --json stdout
// holds the JSON document alone — the command list, the question, and a
// declined answer go to stderr.
func TestPluginHooksAllowJSONKeepsStdoutClean(t *testing.T) {
	hooksCLIStorage(t, cliHooksDocument)
	code, out, errOut := runPluginCLI(t, "", "hooks", "allow", "hooky@direct", "--yes", "--json")
	if code != 0 {
		t.Fatalf("allow --json = %d: %q", code, errOut)
	}
	var view struct {
		ID    string `json:"id"`
		Hooks *struct {
			State string `json:"state"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil || view.ID != "hooky@direct" || view.Hooks == nil || view.Hooks.State != "allowed" {
		t.Fatalf("stdout is not the view alone: %q (%v)", out, err)
	}
	if strings.Contains(out, "wants to run these commands") || strings.Contains(out, "hooks: allowed") {
		t.Fatalf("stdout carries prose beside the JSON: %q", out)
	}
	if !strings.Contains(errOut, "hooky@direct wants to run these commands during every thread's turn.") || !strings.Contains(errOut, `PreToolUse [exec]`) {
		t.Fatalf("the command list did not go to stderr: %q", errOut)
	}
}

func TestPluginHooksUsageAndUnknown(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Plugin([]string{"hooks"}, strings.NewReader(""), &out, &errb); code != 2 || !strings.Contains(errb.String(), "plugin hooks <allow|block>") {
		t.Fatalf("bare hooks = %d %q", code, errb.String())
	}
	errb.Reset()
	if code := Plugin([]string{"hooks", "nope", "hooky@direct"}, strings.NewReader(""), &out, &errb); code != 2 || !strings.Contains(errb.String(), "unknown plugin hooks command") {
		t.Fatalf("unknown op = %d %q", code, errb.String())
	}
	errb.Reset()
	if code := Plugin([]string{"hooks", "allow", "not-a-plugin-id", "--yes"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("bad id = %d %q", code, errb.String())
	}
}
