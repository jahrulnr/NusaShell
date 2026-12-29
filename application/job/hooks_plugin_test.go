package job

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	servicehook "github.com/jahrulnr/nusashell/infrastructure/service/hook"
)

// pluginTurnHooks is the turn's hook port for one plugin's set: what the
// plugin projection answers for a plugin the owner allowed (ADR-0023 §9).
type pluginTurnHooks struct{ set valueobject.HookSet }

func (p pluginTurnHooks) TurnSet(context.Context) (valueobject.HookSet, error) {
	return p.set, nil
}

// TestPluginHookBlocksToolCallWithItsEnvironment pins ADR-0023 §9 through a
// real turn and the real runner: a plugin's hook in the turn set blocks a
// tool call, and its command runs with the plugin's own variables — this
// script blocks only when CLAUDE_PLUGIN_ROOT is set.
func TestPluginHookBlocksToolCallWithItsEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook script is a POSIX shell script")
	}
	scripts := t.TempDir()
	pluginRoot := t.TempDir()
	script := filepath.Join(scripts, "check.sh")
	const body = "#!/bin/sh\n" +
		"if [ -z \"$CLAUDE_PLUGIN_ROOT\" ]; then exit 0; fi\n" +
		"echo \"the plugin at $CLAUDE_PLUGIN_ROOT said no\" >&2\n" +
		"exit 2\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	pattern, err := valueobject.NewHookPattern("exec")
	if err != nil {
		t.Fatal(err)
	}
	set := valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{
		enum.HookEventPreToolUse: {{Matcher: "exec", Pattern: pattern, Commands: []valueobject.HookCommand{{
			Command: script, Timeout: 10 * time.Second, Source: "hooky@direct",
			Env: map[string]string{"CLAUDE_PLUGIN_ROOT": pluginRoot},
		}}}},
	}}
	runner := servicehook.New(nil, nil)
	svc := &hookScriptSvc{steps: []hookStep{
		{text: "let me run it", calls: []hookCall{{id: "call_1", name: "exec", input: `{"command":"echo hi"}`}}},
		{text: "understood, skipped"},
	}}
	d, bundle := hookDeps(t, svc, nil, runner)
	d.Hooks = pluginTurnHooks{set: set}
	tool := &hookTool{schema: allowlistSchema(t, "exec"), text: "ran"}
	bundle.Tools = map[string]dservice.Tool{"exec": tool}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "clean up")
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if tool.calls != 0 {
		t.Fatalf("a blocked call executed %d times", tool.calls)
	}
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	var out string
	failed := false
	for _, m := range loaded.Messages() {
		for _, c := range m.ToolCalls() {
			if c.ID() == "call_1" {
				out, failed = c.Output(), c.Failed()
			}
		}
	}
	want := "error: a PreToolUse hook blocked this call: the plugin at " + pluginRoot + " said no"
	if out != want || !failed {
		t.Fatalf("blocked result = %q failed=%v, want %q", out, failed, want)
	}
	if last := loaded.Last(); last == nil || last.Content() != "understood, skipped" {
		t.Fatalf("turn did not continue: %+v", loaded.Last())
	}
	// The last run is kept under the plugin as its source.
	runs := runner.LastRuns()
	rec, ok := runs[dservice.HookRunKey{Event: enum.HookEventPreToolUse, Matcher: "exec", Command: script, Source: "hooky@direct"}]
	if !ok || rec.Outcome != valueobject.HookOutcomeBlocked {
		t.Fatalf("last runs = %+v", runs)
	}
}
