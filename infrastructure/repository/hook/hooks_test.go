package repohook

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

const sampleHooks = `{
  "disableAllHooks": false,
  "hooks": {
    "PreToolUse": [
      {"matcher": "exec", "hooks": [{"type": "command", "command": "guard.sh", "timeout": 30}]},
      {"matcher": "", "hooks": [{"type": "command", "command": "all.sh"}]}
    ],
    "Stop": [{"hooks": [{"type": "command", "command": "keep-going.sh"}]}],
    "SessionStart": [{"hooks": [{"type": "command", "command": "ignored.sh"}]}],
    "PostToolUse": [{"matcher": "*", "hooks": [{"type": "prompt", "prompt": "nope"}, {"type": "command", "command": "log.sh", "async": true}]}]
  }
}`

func TestParseHooksBuildsSetAndIgnored(t *testing.T) {
	set, ignored, problem := ParseHooks(sampleHooks)
	if problem != nil {
		t.Fatalf("problem: %+v", problem)
	}
	pre := set.Match(enum.HookEventPreToolUse, "exec")
	if len(pre) != 2 || pre[0].Command != "guard.sh" || pre[0].Timeout.Seconds() != 30 || pre[1].Command != "all.sh" || pre[1].Timeout.Seconds() != 60 {
		t.Fatalf("PreToolUse match: %+v", pre)
	}
	if got := set.Match(enum.HookEventPreToolUse, "exec_session"); len(got) != 1 || got[0].Command != "all.sh" {
		t.Fatalf("exec_session match: %+v", got)
	}
	if got := set.Match(enum.HookEventStop, "whatever"); len(got) != 1 || got[0].Command != "keep-going.sh" {
		t.Fatalf("Stop match: %+v", got)
	}
	if got := set.Match(enum.HookEventPostToolUse, "read_file"); len(got) != 1 || got[0].Command != "log.sh" {
		t.Fatalf("PostToolUse match: %+v", got)
	}
	var wheres []string
	for _, ig := range ignored {
		wheres = append(wheres, ig.Where)
	}
	want := []string{
		"hooks.PostToolUse[0].hooks[0].type",
		"hooks.PostToolUse[0].hooks[1].async",
		"hooks.SessionStart",
	}
	slices.Sort(wheres)
	if !slices.Equal(wheres, want) {
		t.Fatalf("ignored %v, want %v", wheres, want)
	}
	for _, ig := range ignored {
		if ig.Why == "" {
			t.Fatalf("ignored entry without a reason: %+v", ig)
		}
	}
}

// TestParseHooksIgnoresHandlersWithArgsOrIf pins ADR-0023 §1: a command
// handler that declares args (a non-empty array) or if (a non-empty string)
// is kept in the file and listed as not used; an empty args array or empty if
// changes nothing, so that handler runs.
func TestParseHooksIgnoresHandlersWithArgsOrIf(t *testing.T) {
	text := `{"hooks":{"PreToolUse":[{"matcher":"exec","hooks":[
		{"type":"command","command":"args.sh","args":["--read-only"]},
		{"type":"command","command":"if.sh","if":"Write|Edit"},
		{"type":"command","command":"plain.sh","args":[],"if":""},
		{"type":"command","command":"bad-if.sh","if":false}
	]}]}}`
	set, ignored, problem := ParseHooks(text)
	if problem != nil {
		t.Fatalf("problem: %+v", problem)
	}
	got := set.Match(enum.HookEventPreToolUse, "exec")
	if len(got) != 1 || got[0].Command != "plain.sh" {
		t.Fatalf("match = %+v, want only plain.sh", got)
	}
	wheres := map[string]string{}
	for _, ig := range ignored {
		wheres[ig.Where] = ig.Why
	}
	want := map[string]string{
		"hooks.PreToolUse[0].hooks[0].args": `a handler with "args" is not used`,
		"hooks.PreToolUse[0].hooks[1].if":   `a handler with "if" is not used`,
		"hooks.PreToolUse[0].hooks[3].if":   `a handler with "if" is not used`,
	}
	for where, why := range want {
		if wheres[where] != why {
			t.Fatalf("ignored[%s] = %q, want %q (all: %v)", where, wheres[where], why, wheres)
		}
	}
	if len(wheres) != len(want) {
		t.Fatalf("ignored = %v, want exactly %v", wheres, want)
	}
	// A handler with args and no command is not used rather than a problem:
	// nothing would run its command anyway.
	set, ignored, problem = ParseHooks(`{"hooks":{"Stop":[{"hooks":[{"type":"command","args":["x"]}]}]}}`)
	if problem != nil {
		t.Fatalf("a handler with args and no command must not fail the file: %+v", problem)
	}
	if len(set.Match(enum.HookEventStop, "")) != 0 || len(ignored) != 1 || ignored[0].Where != "hooks.Stop[0].hooks[0].args" {
		t.Fatalf("args-only handler: set=%+v ignored=%+v", set, ignored)
	}
}

func TestParseHooksDisableAll(t *testing.T) {
	set, _, problem := ParseHooks(`{"disableAllHooks": true, "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "x"}]}]}}`)
	if problem != nil {
		t.Fatalf("problem: %+v", problem)
	}
	if !set.Disabled || len(set.Match(enum.HookEventStop, "")) != 0 {
		t.Fatalf("disableAllHooks did not turn hooks off: %+v", set)
	}
}

// TestParseHooksProblems pins ADR-0023 §2: a file that does not parse, a bad
// matcher, or an empty command is a problem, and a problem loads no hooks.
func TestParseHooksProblems(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		message    string
		line, col  int
		wantNoLine bool
	}{
		{name: "broken json", text: "{\n  \"hooks\": {\n    \"Stop\": [ }\n}", message: "not valid JSON", line: 3, col: 15},
		{name: "bad regexp", text: `{"hooks":{"PreToolUse":[{"matcher":"(","hooks":[{"type":"command","command":"x"}]}]}}`, message: "not a valid pattern"},
		{name: "empty command", text: `{"hooks":{"PreToolUse":[{"matcher":"exec","hooks":[{"type":"command","command":"   "}]}]}}`, message: "command is empty"},
		{name: "missing command", text: `{"hooks":{"Stop":[{"hooks":[{"type":"command"}]}]}}`, message: "command is empty"},
		{name: "hooks not object", text: `{"hooks":[]}`, message: `"hooks" must be an object`},
		{name: "root not object", text: `[]`, message: "must be a JSON object"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			set, _, problem := ParseHooks(c.text)
			if problem == nil {
				t.Fatal("no problem reported")
			}
			if !strings.Contains(problem.Message, c.message) {
				t.Fatalf("message %q, want it to contain %q", problem.Message, c.message)
			}
			if c.line != 0 && (problem.Line != c.line || problem.Column != c.col) {
				t.Fatalf("line %d col %d, want %d:%d", problem.Line, problem.Column, c.line, c.col)
			}
			if len(set.Match(enum.HookEventStop, "")) != 0 || len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 {
				t.Fatalf("a file with a problem loaded hooks: %+v", set)
			}
		})
	}
	// The reported line and column point at the bad token.
	_, _, problem := ParseHooks("{\n  \"hooks\": {\n    \"Stop\": [ }\n}")
	if problem == nil || problem.Line != 3 || problem.Column != 15 {
		t.Fatalf("problem position: %+v", problem)
	}
}

func TestStoreMissingFileIsEmpty(t *testing.T) {
	store := New(t.TempDir())
	file, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if file.Exists || file.Text != "" || file.Revision != "" || file.Problem != nil || len(file.Set.Events) != 0 {
		t.Fatalf("missing file: %+v", file)
	}
}

func TestStoreSaveKeepsTextExactly(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	ctx := context.Background()
	file, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	text := "{\n  \"hooks\": {\"Stop\": [{\"hooks\": [{\"type\": \"command\", \"command\": \"keep-going.sh\"}]}]}\n}\n"
	saved, err := store.Save(ctx, text, file.Revision)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if !saved.Exists || saved.Text != text || saved.Revision == "" {
		t.Fatalf("saved file: %+v", saved)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != text {
		t.Fatalf("stored text differs:\n%q\n%q", raw, text)
	}
	info, err := os.Stat(filepath.Join(dir, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o, want 600", info.Mode().Perm())
	}
	// A second save from the stale revision is refused; the fresh one lands.
	if _, err := store.Save(ctx, text, file.Revision); !errors.Is(err, drepo.ErrHooksChanged) {
		t.Fatalf("stale save: %v", err)
	}
	fresh, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Text != text || fresh.Revision != saved.Revision || len(fresh.Set.Match(enum.HookEventStop, "")) != 1 {
		t.Fatalf("reloaded file: %+v", fresh)
	}
	next := `{"hooks":{"Stop":[]}}`
	if _, err := store.Save(ctx, next, fresh.Revision); err != nil {
		t.Fatalf("second save: %v", err)
	}
}

func TestStoreSaveRefusesInvalidText(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	ctx := context.Background()
	file, _ := store.Load(ctx)
	if _, err := store.Save(ctx, `{"hooks": {"Stop": [ }`, file.Revision); !errors.Is(err, drepo.ErrHooksInvalid) {
		t.Fatalf("invalid save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hooks.json")); !os.IsNotExist(err) {
		t.Fatalf("an invalid save wrote the file: %v", err)
	}
}

// TestParseHooksListsAnUnusedHandlerOnce pins ADR-0023 §1's one-reason rule: a
// handler that does not run is listed once — args before if — and its other
// unknown fields are not listed. A handler that runs still lists its unknown
// fields, and a top-level string description is known metadata.
func TestParseHooksListsAnUnusedHandlerOnce(t *testing.T) {
	text := `{"description":"Claude hooks for this plugin","hooks":{"PreToolUse":[{"matcher":"exec","hooks":[
		{"type":"command","command":"if.sh","if":"Write","async":true,"rewakeMessage":"x","timeoutMs":5},
		{"type":"command","command":"both.sh","args":["-x"],"if":"Write","async":true},
		{"type":"command","command":"runs.sh","async":true}
	]}]}}`
	set, ignored, problem := ParseHooks(text)
	if problem != nil {
		t.Fatalf("problem: %+v", problem)
	}
	got := set.Match(enum.HookEventPreToolUse, "exec")
	if len(got) != 1 || got[0].Command != "runs.sh" {
		t.Fatalf("match = %+v, want only runs.sh", got)
	}
	wheres := map[string]string{}
	for _, ig := range ignored {
		wheres[ig.Where] = ig.Why
	}
	want := map[string]string{
		"hooks.PreToolUse[0].hooks[0].if":    `a handler with "if" is not used`,
		"hooks.PreToolUse[0].hooks[1].args":  `a handler with "args" is not used`,
		"hooks.PreToolUse[0].hooks[2].async": `unknown field "async" is not used`,
	}
	if len(wheres) != len(want) {
		t.Fatalf("ignored = %v, want exactly %v", wheres, want)
	}
	for where, why := range want {
		if wheres[where] != why {
			t.Fatalf("ignored[%s] = %q, want %q (all: %v)", where, wheres[where], why, wheres)
		}
	}
	// A string description at the top of the file is known metadata.
	if _, ignored, problem := ParseHooks(`{"description":"hi","hooks":{}}`); problem != nil || len(ignored) != 0 {
		t.Fatalf("a string description was listed: %+v (%+v)", ignored, problem)
	}
	// Anything but a string is still an unknown field.
	_, ignored, problem = ParseHooks(`{"description":5,"hooks":{}}`)
	if problem != nil || len(ignored) != 1 || ignored[0].Where != "description" || ignored[0].Why != `unknown field "description" is not used` {
		t.Fatalf("a non-string description = %+v (%+v)", ignored, problem)
	}
}
