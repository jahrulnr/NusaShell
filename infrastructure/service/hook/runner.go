// Package hook runs the owner's lifecycle hook commands on the host NusaShell
// runs on (ADR-0023 §4): the host shell answerable to the same workload
// boundary, environment, and process-tree kill an exec gets, with the event
// as JSON on stdin. It also keeps the last run of each hook for Settings.
package hook

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/tool/terminal"
	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const (
	// streamCap bounds what one hook's stdout or stderr keeps. The reader
	// keeps draining past it, so a chatty hook never blocks on a full pipe.
	streamCap = 1 << 20
	// hookWaitDelay caps how long Wait blocks on a pipe a stray grandchild
	// inherited — the same limit an exec gets.
	hookWaitDelay = 5 * time.Second
)

// Runner executes hook commands on this host and remembers the last run of
// each (event, matcher, command).
type Runner struct {
	env       dservice.CommandEnvironment
	workloads *workload.Supervisor
	now       func() time.Time

	mu   sync.Mutex
	last map[dservice.HookRunKey]dservice.HookRunRecord
}

// New builds the runner. env is the environment an exec gets, so a hook sees
// the same PATH and runtime launchers; a nil supervisor launches unwrapped
// (tests, non-serve commands).
func New(env dservice.CommandEnvironment, workloads *workload.Supervisor) *Runner {
	return &Runner{env: env, workloads: workloads, now: time.Now, last: map[dservice.HookRunKey]dservice.HookRunRecord{}}
}

var _ dservice.HookRunner = (*Runner)(nil)

// Run executes one hook command with payload on stdin, in req.Dir, under the
// command's timeout. It never fails the turn: a launch error, a timeout, and
// a nonzero exit all come back as the run's verdict. A canceled parent ctx is
// not the hook's failure and records nothing.
func (r *Runner) Run(ctx context.Context, req dservice.HookRunRequest) dservice.HookRunResult {
	started := r.now()
	timeout := req.Command.Timeout
	if timeout <= 0 {
		timeout = valueobject.DefaultHookTimeout
	}
	if max := time.Duration(valueobject.MaxHookTimeoutSeconds) * time.Second; timeout > max {
		timeout = max
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdout := &capBuffer{limit: streamCap}
	stderr := &capBuffer{limit: streamCap}
	res := valueobject.HookRunResult{Timeout: timeout}
	command := req.Command.Command
	if runtime.GOOS == "windows" {
		// cmd does not know ${NAME}, so on Windows a plugin's variables
		// written that way are filled in before launch (ADR-0023 §9). A
		// POSIX shell expands them itself and the text stays as written.
		command = expandWindowsVars(command, req.Command.Env)
	}
	cmd, _ := toolexec.ShellCommand(runCtx, command)
	cmd.WaitDelay = hookWaitDelay
	if req.Dir != "" {
		cmd.Dir = req.Dir
	}
	base := system.LoginEnviron(os.Environ())
	if r.env != nil {
		base = r.env.Environ()
	}
	cmd.Env = mergeHookEnv(base, req.Command.Env, runtime.GOOS == "windows")
	cmd.Stdin = bytes.NewReader(req.Payload)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	lease, err := r.workloads.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		res.LaunchError = err.Error()
	} else if err := lease.Start(cmd); err != nil {
		lease.Finish(nil)
		res.LaunchError = err.Error()
	} else {
		waitErr := cmd.Wait()
		lease.Finish(waitErr)
		switch {
		case runCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil:
			res.TimedOut = true
		case ctx.Err() != nil:
			// The turn was canceled: not the hook's failure.
		case cmd.ProcessState != nil && cmd.ProcessState.Success():
			// A stdin copy that met a closed pipe (the hook ignored or
			// closed stdin early) is not the hook failing — the process
			// exited 0.
			res.ExitCode = 0
		case waitErr != nil:
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				if code := exitErr.ExitCode(); code >= 0 {
					res.ExitCode = code
				} else {
					res.Signal = exitErr.Error()
				}
			} else {
				res.Signal = waitErr.Error()
			}
		}
	}
	res.Stdout = stdout.String()
	res.Stderr = stderr.String()
	verdict := valueobject.InterpretHookRun(req.Event, res)
	elapsed := r.now().Sub(started)
	canceled := ctx.Err() != nil
	if !canceled {
		r.record(dservice.HookRunKey{Event: req.Event, Matcher: req.Matcher, Command: req.Command.Command, Source: req.Command.Source}, dservice.HookRunRecord{
			At: started, DurationMs: elapsed.Milliseconds(), Outcome: verdict.Outcome, Detail: valueobject.HookDetail(verdict.Detail),
		})
	} else {
		verdict = valueobject.HookVerdict{Outcome: valueobject.HookOutcomeFailed, Detail: "canceled"}
	}
	return dservice.HookRunResult{Verdict: verdict, DurationMs: elapsed.Milliseconds()}
}

// LastRuns answers a copy of every remembered last run.
func (r *Runner) LastRuns() map[dservice.HookRunKey]dservice.HookRunRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[dservice.HookRunKey]dservice.HookRunRecord, len(r.last))
	for k, v := range r.last {
		out[k] = v
	}
	return out
}

func (r *Runner) record(key dservice.HookRunKey, rec dservice.HookRunRecord) {
	r.mu.Lock()
	if r.last == nil {
		r.last = map[dservice.HookRunKey]dservice.HookRunRecord{}
	}
	r.last[key] = rec
	r.mu.Unlock()
}

// capBuffer keeps the first limit bytes written and counts the rest away: the
// writer never blocks, and a hook past the cap cannot grow this process's
// memory.
type capBuffer struct {
	limit int
	buf   bytes.Buffer
}

func (b *capBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *capBuffer) String() string { return b.buf.String() }

// hookVarPattern is the spelling of a plugin variable in a hook command,
// ${CLAUDE_PLUGIN_ROOT} and its kind (ADR-0023 §9).
var hookVarPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandWindowsVars fills ${NAME} in a hook command from the command's own
// environment (ADR-0023 §9): cmd does not know that spelling, so on Windows
// NusaShell writes the values in before launch, and a name the environment
// does not carry stays as written. It is a pure function so every platform
// tests the same rule.
func expandWindowsVars(command string, env map[string]string) string {
	if len(env) == 0 || !strings.Contains(command, "${") {
		return command
	}
	return hookVarPattern.ReplaceAllStringFunc(command, func(token string) string {
		parts := hookVarPattern.FindStringSubmatch(token)
		if len(parts) != 2 {
			return token
		}
		if value, ok := env[parts[1]]; ok {
			return value
		}
		return token
	})
}

// mergeHookEnv answers the environment a hook runs with: env with the
// command's own names set (ADR-0023 §9). A name in extra wins over an
// inherited one of the same name — compared case-insensitively on Windows,
// where the environment is — and the extra names are appended sorted so the
// environment cannot change order from one run to the next.
func mergeHookEnv(env []string, extra map[string]string, foldCase bool) []string {
	if len(extra) == 0 {
		return env
	}
	names := make([]string, 0, len(extra))
	for name := range extra {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(env)+len(names))
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if ok && hookEnvHas(extra, name, foldCase) {
			continue
		}
		out = append(out, entry)
	}
	for _, name := range names {
		out = append(out, name+"="+extra[name])
	}
	return out
}

// hookEnvHas reports whether extra sets name, folding case when the platform
// compares environment names that way.
func hookEnvHas(extra map[string]string, name string, foldCase bool) bool {
	if _, ok := extra[name]; ok {
		return true
	}
	if !foldCase {
		return false
	}
	for key := range extra {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}
