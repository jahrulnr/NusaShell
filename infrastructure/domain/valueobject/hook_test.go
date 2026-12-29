package valueobject

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func hookSetFor(t *testing.T, event enum.HookEvent, matchers ...string) HookSet {
	t.Helper()
	set := HookSet{Events: map[enum.HookEvent][]HookGroup{}}
	for _, m := range matchers {
		pattern, err := NewHookPattern(m)
		if err != nil {
			t.Fatalf("pattern %q: %v", m, err)
		}
		set.Events[event] = append(set.Events[event], HookGroup{
			Matcher:  m,
			Pattern:  pattern,
			Commands: []HookCommand{{Command: "cmd:" + m, Timeout: DefaultHookTimeout}},
		})
	}
	return set
}

// TestHookMatcherWholeName pins ADR-0023 §3: a matcher must match the whole
// tool name, so exec does not also match exec_session, and empty, missing, or
// "*" matches everything.
func TestHookMatcherWholeName(t *testing.T) {
	set := HookSet{Events: map[enum.HookEvent][]HookGroup{}}
	for _, m := range []string{"", "*", "exec", "mcp__github__.*"} {
		pattern, err := NewHookPattern(m)
		if err != nil {
			t.Fatalf("pattern %q: %v", m, err)
		}
		set.Events[enum.HookEventPreToolUse] = append(set.Events[enum.HookEventPreToolUse], HookGroup{
			Matcher:  m,
			Pattern:  pattern,
			Commands: []HookCommand{{Command: "cmd:" + m, Timeout: DefaultHookTimeout}},
		})
	}
	names := func(tool string) []string {
		var out []string
		for _, m := range set.Match(enum.HookEventPreToolUse, tool) {
			out = append(out, m.Command)
		}
		return out
	}
	if got := names("exec"); !slices.Equal(got, []string{"cmd:", "cmd:*", "cmd:exec"}) {
		t.Fatalf("exec matched %v", got)
	}
	if got := names("exec_session"); !slices.Equal(got, []string{"cmd:", "cmd:*"}) {
		t.Fatalf("exec_session matched %v", got)
	}
	if got := names("mcp__github__list_issues"); !slices.Equal(got, []string{"cmd:", "cmd:*", "cmd:mcp__github__.*"}) {
		t.Fatalf("mcp tool matched %v", got)
	}
	if _, err := NewHookPattern("("); err == nil {
		t.Fatal("a bad matcher compiled")
	}
}

// TestHookMatcherIgnoredForNonToolEvents pins that UserPromptSubmit and Stop
// run every group whatever the matcher says.
func TestHookMatcherIgnoredForNonToolEvents(t *testing.T) {
	for _, event := range []enum.HookEvent{enum.HookEventUserPromptSubmit, enum.HookEventStop} {
		set := hookSetFor(t, event, "exec")
		if got := set.Match(event, ""); len(got) != 1 {
			t.Fatalf("%s: matcher was consulted: %v", event, got)
		}
	}
	for _, event := range []enum.HookEvent{enum.HookEventPreToolUse, enum.HookEventPostToolUse} {
		set := hookSetFor(t, event, "exec")
		if got := set.Match(event, "exec_session"); len(got) != 0 {
			t.Fatalf("%s: matcher was ignored: %v", event, got)
		}
	}
}

// TestHookMatchDedupesCommands pins that an identical command runs once per
// event, keeping the first group's matcher.
func TestHookMatchDedupesCommands(t *testing.T) {
	set := HookSet{Events: map[enum.HookEvent][]HookGroup{
		enum.HookEventPreToolUse: {
			{Matcher: "exec", Commands: []HookCommand{{Command: "same", Timeout: 60 * time.Second}, {Command: "first", Timeout: 60 * time.Second}}},
			{Matcher: "*", Commands: []HookCommand{{Command: "same", Timeout: 30 * time.Second}, {Command: "second", Timeout: 60 * time.Second}}},
		},
	}}
	got := set.Match(enum.HookEventPreToolUse, "exec")
	if len(got) != 3 {
		t.Fatalf("got %d commands: %v", len(got), got)
	}
	if got[0].Command != "same" || got[0].Matcher != "exec" || got[0].Timeout != 60*time.Second {
		t.Fatalf("first occurrence did not win: %+v", got[0])
	}
	if got[2].Command != "second" || got[2].Matcher != "*" {
		t.Fatalf("unexpected tail: %+v", got[2])
	}
	if len(HookSet{Disabled: true, Events: set.Events}.Match(enum.HookEventPreToolUse, "exec")) != 0 {
		t.Fatal("a disabled set matched")
	}
}

// TestHookSetWithAppendsPluginsAfterTheOwner pins ADR-0023 §9: With appends
// another set's groups after the receiver's, in that order, without changing
// either set, and a disabled set contributes nothing.
func TestHookSetWithAppendsPluginsAfterTheOwner(t *testing.T) {
	owner := HookSet{Events: map[enum.HookEvent][]HookGroup{
		enum.HookEventPreToolUse: {{Matcher: "exec", Commands: []HookCommand{{Command: "owner.sh", Timeout: 60 * time.Second}}}},
	}}
	plugin := HookSet{Events: map[enum.HookEvent][]HookGroup{
		enum.HookEventPreToolUse: {{Matcher: ".*", Commands: []HookCommand{{Command: "plugin.sh", Source: "p@direct", Env: map[string]string{"CLAUDE_PLUGIN_ROOT": "/plugins/p"}}}}},
		enum.HookEventStop:       {{Commands: []HookCommand{{Command: "stop.sh", Source: "p@direct"}}}},
	}}
	combined := owner.With(plugin)
	got := combined.Match(enum.HookEventPreToolUse, "exec")
	if len(got) != 2 || got[0].Command != "owner.sh" || got[0].Source != "" || got[1].Command != "plugin.sh" || got[1].Source != "p@direct" {
		t.Fatalf("PreToolUse match = %+v", got)
	}
	if got[1].Env["CLAUDE_PLUGIN_ROOT"] != "/plugins/p" {
		t.Fatalf("plugin environment lost: %+v", got[1])
	}
	if stop := combined.Match(enum.HookEventStop, ""); len(stop) != 1 || stop[0].Command != "stop.sh" {
		t.Fatalf("Stop match = %+v", stop)
	}
	// Neither input changed.
	if _, leaked := owner.Events[enum.HookEventStop]; leaked || len(owner.Match(enum.HookEventPreToolUse, "exec")) != 1 {
		t.Fatalf("With changed its receiver: %+v", owner)
	}
	if len(plugin.Match(enum.HookEventPreToolUse, "exec")) != 1 {
		t.Fatalf("With changed its argument: %+v", plugin)
	}
	// The combined set owns its command slices: editing it never edits the owner.
	combined.Events[enum.HookEventPreToolUse][0].Commands[0].Command = "changed.sh"
	if owner.Match(enum.HookEventPreToolUse, "exec")[0].Command != "owner.sh" {
		t.Fatal("With shared the receiver's command slice")
	}
}

func TestHookSetWithAndDisabled(t *testing.T) {
	plugin := HookSet{Events: map[enum.HookEvent][]HookGroup{
		enum.HookEventStop: {{Commands: []HookCommand{{Command: "stop.sh", Source: "p@direct"}}}},
	}}
	owner := HookSet{Events: map[enum.HookEvent][]HookGroup{
		enum.HookEventStop: {{Commands: []HookCommand{{Command: "owner.sh"}}}},
	}}
	// A disabled plugin set contributes nothing.
	got := owner.With(HookSet{Disabled: true, Events: plugin.Events})
	if got.Disabled || len(got.Match(enum.HookEventStop, "")) != 1 || got.Match(enum.HookEventStop, "")[0].Command != "owner.sh" {
		t.Fatalf("disabled plugin contributed: %+v", got)
	}
	// A disabled owner stays disabled and adds nothing.
	got = HookSet{Disabled: true, Events: owner.Events}.With(plugin)
	if !got.Disabled || len(got.Match(enum.HookEventStop, "")) != 0 {
		t.Fatalf("disabled owner matched: %+v", got)
	}
}

// TestHookMatchDedupesPerSource pins ADR-0023 §9: the same command text from
// the owner's file and from a plugin are two hooks and both run; the same
// command twice from one source runs once.
func TestHookMatchDedupesPerSource(t *testing.T) {
	set := HookSet{Events: map[enum.HookEvent][]HookGroup{
		enum.HookEventPreToolUse: {
			{Matcher: "exec", Commands: []HookCommand{{Command: "same.sh"}}},
			{Matcher: "exec", Commands: []HookCommand{{Command: "same.sh", Source: "a@direct"}, {Command: "same.sh", Source: "a@direct"}}},
			{Matcher: "exec", Commands: []HookCommand{{Command: "same.sh", Source: "b@direct"}}},
		},
	}}
	got := set.Match(enum.HookEventPreToolUse, "exec")
	if len(got) != 3 {
		t.Fatalf("match = %+v, want one per source", got)
	}
	if got[0].Source != "" || got[1].Source != "a@direct" || got[2].Source != "b@direct" {
		t.Fatalf("sources = %q, %q, %q", got[0].Source, got[1].Source, got[2].Source)
	}
}

func TestHookTimeoutClamps(t *testing.T) {
	cases := []struct {
		in   int
		want time.Duration
	}{
		{0, 60 * time.Second}, {-5, 60 * time.Second}, {1, time.Second}, {45, 45 * time.Second},
		{600, 600 * time.Second}, {601, 600 * time.Second}, {99999, 600 * time.Second},
	}
	for _, c := range cases {
		if got := HookTimeout(c.in); got != c.want {
			t.Fatalf("HookTimeout(%d) = %s, want %s", c.in, got, c.want)
		}
	}
}

// TestHookVerdictTable walks the ADR-0023 §5 table, answer by answer.
func TestHookVerdictTable(t *testing.T) {
	cases := []struct {
		name string
		ev   enum.HookEvent
		run  HookRunResult
		want HookVerdict
	}{
		{name: "exit 0 no output", ev: enum.HookEventPreToolUse, run: HookRunResult{}, want: HookVerdict{Outcome: HookOutcomeOK}},
		{name: "exit 0 stdout ignored on tool event", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: "just words\n"}, want: HookVerdict{Outcome: HookOutcomeOK}},
		{name: "exit 0 plain text context on prompt", ev: enum.HookEventUserPromptSubmit, run: HookRunResult{Stdout: "branch: main\n"}, want: HookVerdict{Outcome: HookOutcomeOK, Contexts: []string{"branch: main"}}},
		{name: "empty json object is no answer", ev: enum.HookEventPostToolUse, run: HookRunResult{Stdout: "{}\n"}, want: HookVerdict{Outcome: HookOutcomeOK}},
		{name: "decision block", ev: enum.HookEventUserPromptSubmit, run: HookRunResult{Stdout: `{"decision":"block","reason":"no secrets"}`}, want: HookVerdict{Outcome: HookOutcomeBlocked, Block: true, Reason: "no secrets", Detail: "no secrets"}},
		{name: "decision block without reason", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: `{"decision":"block"}`}, want: HookVerdict{Outcome: HookOutcomeBlocked, Block: true}},
		{name: "continue false blocks with stopReason", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: `{"continue":false,"stopReason":"drop it"}`}, want: HookVerdict{Outcome: HookOutcomeBlocked, Block: true, Reason: "drop it", Detail: "drop it"}},
		{name: "continue false ends Stop", ev: enum.HookEventStop, run: HookRunResult{Stdout: `{"continue":false,"stopReason":"done"}`}, want: HookVerdict{Outcome: HookOutcomeOK, End: true, Detail: "done"}},
		{name: "continue false on Stop wins over block", ev: enum.HookEventStop, run: HookRunResult{Stdout: `{"decision":"block","reason":"keep going","continue":false}`}, want: HookVerdict{Outcome: HookOutcomeOK, End: true}},
		{name: "permission allow is no objection", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: `{"hookSpecificOutput":{"permissionDecision":"allow","permissionDecisionReason":"fine"}}`}, want: HookVerdict{Outcome: HookOutcomeOK}},
		{name: "permission deny blocks", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: `{"hookSpecificOutput":{"permissionDecision":"deny","permissionDecisionReason":"not here"}}`}, want: HookVerdict{Outcome: HookOutcomeBlocked, Block: true, Reason: "not here", Detail: "not here"}},
		{name: "permission ask blocks", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: `{"hookSpecificOutput":{"permissionDecision":"ask","permissionDecisionReason":"confirm first"}}`}, want: HookVerdict{Outcome: HookOutcomeBlocked, Block: true, Reason: "confirm first", Detail: "confirm first"}},
		{name: "permissionDecision ignored off PreToolUse", ev: enum.HookEventPostToolUse, run: HookRunResult{Stdout: `{"hookSpecificOutput":{"permissionDecision":"deny"}}`}, want: HookVerdict{Outcome: HookOutcomeOK}},
		{name: "additionalContext", ev: enum.HookEventPostToolUse, run: HookRunResult{Stdout: `{"hookSpecificOutput":{"additionalContext":"tests fail"}}`}, want: HookVerdict{Outcome: HookOutcomeOK, Contexts: []string{"tests fail"}}},
		{name: "block and context together", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: `{"decision":"block","reason":"nope","hookSpecificOutput":{"additionalContext":"see the policy"}}`}, want: HookVerdict{Outcome: HookOutcomeBlocked, Block: true, Reason: "nope", Detail: "nope", Contexts: []string{"see the policy"}}},
		{name: "exit 2 blocks with stderr", ev: enum.HookEventPreToolUse, run: HookRunResult{ExitCode: 2, Stderr: "rm -rf is not allowed\n"}, want: HookVerdict{Outcome: HookOutcomeBlocked, Block: true, Reason: "rm -rf is not allowed", Detail: "rm -rf is not allowed"}},
		{name: "exit 2 with empty stderr still blocks", ev: enum.HookEventPreToolUse, run: HookRunResult{ExitCode: 2}, want: HookVerdict{Outcome: HookOutcomeBlocked, Block: true}},
		{name: "other exit fails", ev: enum.HookEventPreToolUse, run: HookRunResult{ExitCode: 1, Stderr: "boom\ntrace"}, want: HookVerdict{Outcome: HookOutcomeFailed, Detail: "exit 1: boom"}},
		{name: "other exit without stderr fails", ev: enum.HookEventPreToolUse, run: HookRunResult{ExitCode: 3}, want: HookVerdict{Outcome: HookOutcomeFailed, Detail: "exit 3"}},
		{name: "timeout fails", ev: enum.HookEventPreToolUse, run: HookRunResult{TimedOut: true, Timeout: 60 * time.Second}, want: HookVerdict{Outcome: HookOutcomeFailed, Detail: "timed out after 60s"}},
		{name: "launch failure fails", ev: enum.HookEventPreToolUse, run: HookRunResult{LaunchError: "exec: \"sh\": not found"}, want: HookVerdict{Outcome: HookOutcomeFailed, Detail: `could not start: exec: "sh": not found`}},
		{name: "broken json fails", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: `{"decision":`}, want: HookVerdict{Outcome: HookOutcomeFailed, Detail: "invalid JSON output: unexpected end of JSON input"}},
		{name: "json array is not an answer object", ev: enum.HookEventPreToolUse, run: HookRunResult{Stdout: `[1]`}, want: HookVerdict{Outcome: HookOutcomeOK}},
		{name: "signal fails", ev: enum.HookEventPreToolUse, run: HookRunResult{Signal: "signal: killed"}, want: HookVerdict{Outcome: HookOutcomeFailed, Detail: "signal: killed"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := InterpretHookRun(c.ev, c.run)
			if got.Outcome != c.want.Outcome || got.Block != c.want.Block || got.Reason != c.want.Reason || got.End != c.want.End || got.Detail != c.want.Detail || !slices.Equal(got.Contexts, c.want.Contexts) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestHookContextCappedRuneSafe(t *testing.T) {
	long := strings.Repeat("é", HookContextRunes+50)
	v := InterpretHookRun(enum.HookEventUserPromptSubmit, HookRunResult{Stdout: `{"hookSpecificOutput":{"additionalContext":"` + long + `"}}`})
	if len(v.Contexts) != 1 {
		t.Fatalf("no context: %+v", v)
	}
	got := v.Contexts[0]
	if n := len([]rune(got)); n > HookContextRunes {
		t.Fatalf("context is %d runes, want at most %d", n, HookContextRunes)
	}
	if !strings.HasPrefix(got, "ééé") || !strings.HasSuffix(got, "…") {
		t.Fatalf("a cut rune or a missing ellipsis: %q…", got[:10])
	}
}

func TestHookDetailCapped(t *testing.T) {
	v := InterpretHookRun(enum.HookEventPreToolUse, HookRunResult{ExitCode: 1, Stderr: strings.Repeat("x", 2000)})
	if n := len([]rune(v.Detail)); n > HookDetailRunes {
		t.Fatalf("detail is %d runes: want at most %d", n, HookDetailRunes)
	}
}

// TestMergeHookVerdicts pins ADR-0023 §5's merge: one block is enough,
// reasons and contexts join in file order, and a Stop continue:false ends
// the turn whatever another hook says.
func TestMergeHookVerdicts(t *testing.T) {
	d := MergeHookVerdicts([]HookVerdict{
		{Outcome: HookOutcomeOK, Contexts: []string{"first"}},
		{Outcome: HookOutcomeBlocked, Block: true, Reason: "no"},
		{Outcome: HookOutcomeFailed, Detail: "exit 1"},
		{Outcome: HookOutcomeBlocked, Block: true, Reason: "and no"},
		{Outcome: HookOutcomeOK, Contexts: []string{"second"}},
	})
	if !d.Block || d.End {
		t.Fatalf("merged flags wrong: %+v", d)
	}
	if d.Reason() != "no\nand no" {
		t.Fatalf("reasons %q", d.Reason())
	}
	if !slices.Equal(d.Contexts, []string{"first", "second"}) {
		t.Fatalf("contexts %v", d.Contexts)
	}
	end := MergeHookVerdicts([]HookVerdict{
		{Outcome: HookOutcomeBlocked, Block: true, Reason: "keep going", Contexts: []string{"c"}},
		{Outcome: HookOutcomeOK, End: true},
	})
	if !end.End || end.Block || end.Reason() != "" {
		t.Fatalf("continue:false did not end the turn: %+v", end)
	}
	if !slices.Equal(end.Contexts, []string{"c"}) {
		t.Fatalf("contexts dropped on End: %v", end.Contexts)
	}
	ok := MergeHookVerdicts([]HookVerdict{{Outcome: HookOutcomeOK}})
	if ok.Block || ok.End || len(ok.Contexts) != 0 {
		t.Fatalf("clean decision: %+v", ok)
	}
}
