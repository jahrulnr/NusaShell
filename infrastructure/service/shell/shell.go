// Package shell runs the owner's terminals on a pseudo-terminal: their
// login shell in a thread's folder, or a command such as an agent's
// interactive sign-in.
package shell

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// Local opens shells on this machine. Env is the environment they start
// with (nil for the login environment); TERM is set for xterm.
type Local struct {
	Env []string
	// loginShell is a test seam: nil means the platform's loginShell.
	loginShell func() string
}

func (l Local) Open(ctx context.Context, sc dservice.ShellCommand, cols, rows int) (dservice.Shell, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	argv := sc.Argv
	var histEnv map[string]string
	if len(argv) == 0 {
		detect := l.loginShell
		if detect == nil {
			detect = loginShell
		}
		argv, histEnv = loginCommand(runtime.GOOS, detect(), sc.History, l.getenv)
	}
	env := l.Env
	if env == nil {
		env = system.LoginEnviron(os.Environ())
	}
	env = append([]string(nil), env...)
	env = system.MergeEnv(env, sc.Env)
	env = system.MergeEnv(env, histEnv)
	program, err := system.LookPathInEnv(argv[0], env)
	if err != nil {
		return nil, err
	}
	dir := sc.Dir
	if dir == "" {
		if dir, err = os.UserHomeDir(); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(program, argv[1:]...)
	cmd.Dir = dir
	// Later entries win, so the terminal's own settings come last.
	cmd.Env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	// The process-wide supervisor wraps the shell in its workload
	// boundary — a systemd scope on Linux — so the pty, session
	// leadership and process group are unchanged. A nil supervisor
	// (non-serve commands, tests) leaves the launch unwrapped.
	lease, err := workload.Default().Lease(dservice.WorkloadSurvives)
	if err != nil {
		return nil, err
	}
	con, err := start(cmd, lease, cols, rows)
	if err != nil {
		lease.Finish(nil)
		return nil, err
	}
	return &session{cmd: cmd, con: con, lease: lease}, nil
}

// Blocked answers the host's workload diagnosis for owner terminals: nil
// while local commands run, the diagnosis while they are refused. The
// process-wide supervisor is nil outside a server, which reads as clear.
func (Local) Blocked() *dservice.WorkloadBlock { return workload.Default().Blocked() }

// Recheck probes the host's workload boundary again, so a machine fixed
// while the server runs opens terminals without a restart.
func (Local) Recheck() { workload.Default().Recheck() }

// getenv reads the environment the shell will start with: l.Env when set,
// the process environment otherwise — non-PATH variables pass through the
// login environment unchanged, the same choice Open makes below.
func (l Local) getenv(k string) string {
	if l.Env == nil {
		return os.Getenv(k)
	}
	prefix := k + "="
	for i := len(l.Env) - 1; i >= 0; i-- {
		if strings.HasPrefix(l.Env[i], prefix) {
			return l.Env[i][len(prefix):]
		}
	}
	return ""
}

// loginCommand is how the owner's login shell starts. With a history, a
// shell NusaShell knows is pointed at that history once the owner's own
// startup files have run; any other shell starts as it always does.
func loginCommand(goos, program string, h *valueobject.TerminalHistory, getenv func(string) string) (argv []string, env map[string]string) {
	kind := shellKind(program)
	// cmd has no login flags and no history to redirect.
	if kind == "cmd" {
		return []string{program}, nil
	}
	plain := []string{program, "-l"}
	if h == nil {
		switch {
		case kind == "powershell" || (kind == "pwsh" && goos == "windows"):
			// -l is not a PowerShell flag; without a history file the
			// shell still drops its logo.
			return []string{program, "-NoLogo"}, nil
		case kind == "bash" && goos == "windows":
			// Git Bash's profile keeps the starting folder only when told to.
			return plain, map[string]string{"CHERE_INVOKING": "1"}
		default:
			return plain, nil
		}
	}
	bashPath := func(p string) string {
		if goos == "windows" {
			// Git Bash takes forward slashes; filepath.ToSlash is a no-op
			// on the Linux hosts the table test runs on.
			return strings.ReplaceAll(p, `\`, "/")
		}
		return p
	}
	switch kind {
	case "bash":
		histEnv := map[string]string{"NUSASHELL_HISTFILE": bashPath(filepath.Join(h.Dir, "bash_history"))}
		if goos == "windows" {
			// Git Bash's profile keeps the starting folder only when told to.
			histEnv["CHERE_INVOKING"] = "1"
			return []string{program, "--init-file", bashPath(filepath.Join(h.Integration, "bashrc")), "-i"}, histEnv
		}
		return []string{program, "--init-file", filepath.Join(h.Integration, "bashrc"), "-i"},
			map[string]string{"NUSASHELL_HISTFILE": filepath.Join(h.Dir, "bash_history")}
	case "zsh":
		env := map[string]string{
			"ZDOTDIR":            h.Integration,
			"NUSASHELL_HISTFILE": filepath.Join(h.Dir, "zsh_history"),
		}
		if z := getenv("ZDOTDIR"); z != "" {
			env["NUSASHELL_ZDOTDIR"] = z
		}
		return plain, env
	case "fish":
		return []string{program, "-l", "-C",
				`set -q fish_history; and test -z "$fish_history"; or set -g fish_history nusashell_` + h.Key},
			nil
	case "pwsh", "powershell":
		argv := []string{program}
		if kind == "pwsh" && goos != "windows" {
			argv = append(argv, "-Login")
		}
		argv = append(argv, "-NoLogo", "-NoExit", "-Command",
			`if (Get-Command Set-PSReadLineOption -ErrorAction SilentlyContinue) { Set-PSReadLineOption -HistorySavePath $env:NUSASHELL_HISTFILE }; Remove-Item Env:NUSASHELL_HISTFILE -ErrorAction SilentlyContinue`)
		return argv, map[string]string{"NUSASHELL_HISTFILE": filepath.Join(h.Dir, "powershell_history.txt")}
	default:
		return plain, nil
	}
}

// shellKind is the lower-cased base name of program without a trailing
// ".exe" — it names the shell on any host, so a Windows path still reads
// on a Linux test machine.
func shellKind(program string) string {
	base := program
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	return strings.TrimSuffix(strings.ToLower(base), ".exe")
}

// console is the owner's end of a running terminal.
type console interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
}

type session struct {
	cmd   *exec.Cmd
	con   console
	lease *workload.Lease
	once  sync.Once
}

func (s *session) Read(p []byte) (int, error)  { return s.con.Read(p) }
func (s *session) Write(p []byte) (int, error) { return s.con.Write(p) }
func (s *session) Resize(cols, rows int) error { return s.con.Resize(cols, rows) }
func (s *session) Wait() error {
	err := s.cmd.Wait()
	// The slice's oom counters — not the bare signal — confirm the
	// kernel OOM killer ended the shell under the shared memory cap; the
	// owner sees the cause, not "signal: killed".
	if s.lease.Finish(err) {
		return errors.New("killed: out of memory")
	}
	return err
}

func (s *session) Close() error {
	s.once.Do(func() {
		killTree(s.cmd)
		_ = s.con.Close()
		// Close can land without a Wait — release the boundary and stop
		// its events watch either way.
		s.lease.Finish(nil)
	})
	return nil
}
