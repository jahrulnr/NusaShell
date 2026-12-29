package hook

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type testEnv []string

func (e testEnv) Environ() []string { return e }

func runHook(t *testing.T, r *Runner, event enum.HookEvent, command string, timeout time.Duration, payload []byte, dir string) service.HookRunResult {
	t.Helper()
	return r.Run(context.Background(), service.HookRunRequest{
		Event: event, Matcher: "", Command: valueobject.HookCommand{Command: command, Timeout: timeout},
		Payload: payload, Dir: dir,
	})
}

func TestRunnerFeedsEventJSONOnStdin(t *testing.T) {
	r := New(testEnv(os.Environ()), nil)
	dir := t.TempDir()
	res := runHook(t, r, enum.HookEventPreToolUse, `cat > got.json; echo '{"hookSpecificOutput":{"additionalContext":"saw it"}}'`, 10*time.Second, []byte(`{"hook_event_name":"PreToolUse"}`), dir)
	if res.Verdict.Outcome != valueobject.HookOutcomeOK || len(res.Verdict.Contexts) != 1 || res.Verdict.Contexts[0] != "saw it" {
		t.Fatalf("verdict: %+v", res.Verdict)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "got.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil || got["hook_event_name"] != "PreToolUse" {
		t.Fatalf("stdin was %q (%v)", raw, err)
	}
	// The last run is remembered under event, matcher, and command.
	runs := r.LastRuns()
	rec, ok := runs[service.HookRunKey{Event: enum.HookEventPreToolUse, Command: `cat > got.json; echo '{"hookSpecificOutput":{"additionalContext":"saw it"}}'`}]
	if !ok || rec.Outcome != valueobject.HookOutcomeOK || rec.DurationMs < 0 || rec.At.IsZero() {
		t.Fatalf("last run: %+v", runs)
	}
}

func TestRunnerExitTwoIsABlockWithStderr(t *testing.T) {
	r := New(testEnv(os.Environ()), nil)
	res := runHook(t, r, enum.HookEventPreToolUse, `echo "rm -rf is not allowed" >&2; exit 2`, 10*time.Second, []byte(`{}`), t.TempDir())
	if res.Verdict.Outcome != valueobject.HookOutcomeBlocked || !res.Verdict.Block || res.Verdict.Reason != "rm -rf is not allowed" {
		t.Fatalf("verdict: %+v", res.Verdict)
	}
}

func TestRunnerIgnoresClosedStdin(t *testing.T) {
	r := New(testEnv(os.Environ()), nil)
	// A hook that never reads stdin and exits 0 must not fail on EPIPE.
	res := runHook(t, r, enum.HookEventStop, `true`, 10*time.Second, []byte(strings.Repeat("x", 1<<16)), t.TempDir())
	if res.Verdict.Outcome != valueobject.HookOutcomeOK {
		t.Fatalf("verdict: %+v", res.Verdict)
	}
	res = runHook(t, r, enum.HookEventStop, `exit 0`, 10*time.Second, []byte(strings.Repeat("y", 1<<16)), t.TempDir())
	if res.Verdict.Outcome != valueobject.HookOutcomeOK {
		t.Fatalf("verdict after exit 0: %+v", res.Verdict)
	}
}

func TestRunnerTimeoutKillsTheTree(t *testing.T) {
	r := New(testEnv(os.Environ()), nil)
	dir := t.TempDir()
	// A shell that starts a grandchild holding a marker file and sleeps: past
	// the timeout neither may survive.
	res := runHook(t, r, enum.HookEventPreToolUse, `(sleep 30; echo late > late.txt) & sleep 30`, time.Second, []byte(`{}`), dir)
	if res.Verdict.Outcome != valueobject.HookOutcomeFailed || !strings.Contains(res.Verdict.Detail, "timed out after 1s") {
		t.Fatalf("verdict: %+v", res.Verdict)
	}
	if _, err := os.Stat(filepath.Join(dir, "late.txt")); !os.IsNotExist(err) {
		t.Fatalf("a grandchild outlived the timeout: %v", err)
	}
}

func TestRunnerStreamsAreCapped(t *testing.T) {
	r := New(testEnv(os.Environ()), nil)
	// 2 MiB on stdout and stderr: both streams stay bounded and the hook
	// still exits cleanly.
	res := runHook(t, r, enum.HookEventPreToolUse, `head -c 2097152 /dev/zero | tr '\0' 'a'; head -c 2097152 /dev/zero | tr '\0' 'b' >&2; exit 0`, 20*time.Second, []byte(`{}`), t.TempDir())
	if res.Verdict.Outcome != valueobject.HookOutcomeOK {
		t.Fatalf("verdict: %+v", res.Verdict)
	}
}

func TestRunnerLaunchFailureIsAVerdict(t *testing.T) {
	r := New(testEnv(os.Environ()), nil)
	// A working directory that does not exist makes the launch fail.
	res := runHook(t, r, enum.HookEventPreToolUse, `true`, 5*time.Second, []byte(`{}`), filepath.Join(t.TempDir(), "missing"))
	if res.Verdict.Outcome != valueobject.HookOutcomeFailed || res.Verdict.Detail == "" {
		t.Fatalf("verdict: %+v", res.Verdict)
	}
}

// TestRunnerHookEnvReachesTheProcessAndWins pins ADR-0023 §9: a command's
// own environment lands in the process, the plugin's variables expand in the
// shell, and a name the command sets wins over the inherited one of the same
// name instead of appearing twice.
func TestRunnerHookEnvReachesTheProcessAndWins(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shell script spelling is POSIX")
	}
	base := append(os.Environ(), "MY_VAR=inherited", "ONLY_INHERITED=yes")
	r := New(testEnv(base), nil)
	res := r.Run(context.Background(), service.HookRunRequest{
		Event: enum.HookEventUserPromptSubmit,
		Command: valueobject.HookCommand{
			Command: `printf '%s|%s|%s' "$MY_VAR" "$ONLY_INHERITED" "${CLAUDE_PLUGIN_ROOT}"`,
			Timeout: 10 * time.Second, Source: "hooky@direct",
			Env: map[string]string{"MY_VAR": "from-plugin", "CLAUDE_PLUGIN_ROOT": "/plugins/hooky"},
		},
		Payload: []byte(`{}`), Dir: t.TempDir(),
	})
	if res.Verdict.Outcome != valueobject.HookOutcomeOK {
		t.Fatalf("verdict: %+v", res.Verdict)
	}
	if len(res.Verdict.Contexts) != 1 || res.Verdict.Contexts[0] != "from-plugin|yes|/plugins/hooky" {
		t.Fatalf("contexts = %+v, want the plugin's value over the inherited one", res.Verdict.Contexts)
	}
	count := r.Run(context.Background(), service.HookRunRequest{
		Event: enum.HookEventUserPromptSubmit,
		Command: valueobject.HookCommand{
			Command: `env | grep -c '^MY_VAR='`, Timeout: 10 * time.Second,
			Env: map[string]string{"MY_VAR": "from-plugin"},
		},
		Payload: []byte(`{}`), Dir: t.TempDir(),
	})
	if len(count.Verdict.Contexts) != 1 || count.Verdict.Contexts[0] != "1" {
		t.Fatalf("MY_VAR appeared %+v times, want once", count.Verdict.Contexts)
	}
}

// TestRunnerLastRunKeyedPerSource pins the last-run key: the same command
// text from the owner's file and from a plugin are two hooks with their own
// record.
func TestRunnerLastRunKeyedPerSource(t *testing.T) {
	r := New(testEnv(os.Environ()), nil)
	for _, source := range []string{"", "a@direct", "b@direct"} {
		res := r.Run(context.Background(), service.HookRunRequest{
			Event:   enum.HookEventPreToolUse,
			Command: valueobject.HookCommand{Command: "true", Timeout: 10 * time.Second, Source: source},
			Payload: []byte(`{}`), Dir: t.TempDir(),
		})
		if res.Verdict.Outcome != valueobject.HookOutcomeOK {
			t.Fatalf("source %q verdict: %+v", source, res.Verdict)
		}
	}
	runs := r.LastRuns()
	if len(runs) != 3 {
		t.Fatalf("last runs = %+v, want one per source", runs)
	}
	for _, source := range []string{"", "a@direct", "b@direct"} {
		rec, ok := runs[service.HookRunKey{Event: enum.HookEventPreToolUse, Command: "true", Source: source}]
		if !ok || rec.Outcome != valueobject.HookOutcomeOK {
			t.Fatalf("last run for source %q: %+v", source, runs)
		}
	}
}

// TestExpandWindowsVars pins the Windows-only ${NAME} fill (ADR-0023 §9) as
// a pure function, so every platform runs the same rule: a name the
// command's own environment carries is replaced, anything else stays as
// written, and cmd's own %NAME% spelling is left to cmd.
func TestExpandWindowsVars(t *testing.T) {
	env := map[string]string{"CLAUDE_PLUGIN_ROOT": `C:\plugins\hooky`, "NAME": "x"}
	cases := []struct {
		name    string
		command string
		env     map[string]string
		want    string
	}{
		{name: "plugin root", command: `"${CLAUDE_PLUGIN_ROOT}/hooks/check.sh" --flag`, env: env, want: `"C:\plugins\hooky/hooks/check.sh" --flag`},
		{name: "several", command: "${NAME}${NAME}", env: env, want: "xx"},
		{name: "unknown name stays", command: "echo ${OTHER} ${NAME}", env: env, want: "echo ${OTHER} x"},
		{name: "cmd spelling untouched", command: "echo %NAME%", env: env, want: "echo %NAME%"},
		{name: "no env leaves text", command: "echo ${NAME}", env: nil, want: "echo ${NAME}"},
		{name: "no variable", command: "echo plain", env: env, want: "echo plain"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := expandWindowsVars(c.command, c.env); got != c.want {
				t.Fatalf("expandWindowsVars(%q) = %q, want %q", c.command, got, c.want)
			}
		})
	}
}

// TestMergeHookEnv pins the environment merge: the command's names win over
// inherited ones (case-insensitively when the platform says so) and the
// extras land sorted at the end.
func TestMergeHookEnv(t *testing.T) {
	base := []string{"PATH=/bin", "MY_VAR=inherited", "OTHER=1"}
	out := mergeHookEnv(base, map[string]string{"MY_VAR": "from-plugin", "A_NEW": "n"}, false)
	want := []string{"PATH=/bin", "OTHER=1", "A_NEW=n", "MY_VAR=from-plugin"}
	if !slices.Equal(out, want) {
		t.Fatalf("mergeHookEnv = %v, want %v", out, want)
	}
	if got := mergeHookEnv(base, nil, false); !slices.Equal(got, base) {
		t.Fatalf("no extras changed the env: %v", got)
	}
	// Windows compares environment names without case: my_var is the same
	// name as MY_VAR there, and a different one elsewhere.
	folded := mergeHookEnv([]string{"my_var=inherited", "PATH=/bin"}, map[string]string{"MY_VAR": "x"}, true)
	if !slices.Equal(folded, []string{"PATH=/bin", "MY_VAR=x"}) {
		t.Fatalf("folded merge = %v", folded)
	}
	caseSensitive := mergeHookEnv([]string{"my_var=inherited", "PATH=/bin"}, map[string]string{"MY_VAR": "x"}, false)
	if !slices.Equal(caseSensitive, []string{"my_var=inherited", "PATH=/bin", "MY_VAR=x"}) {
		t.Fatalf("case-sensitive merge = %v", caseSensitive)
	}
}
