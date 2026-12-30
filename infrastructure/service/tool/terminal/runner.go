package toolexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
)

type LocalRunner struct {
	environment dservice.CommandEnvironment
	self        string
}

func NewLocalRunner(environment dservice.CommandEnvironment, self string) dservice.CommandRunner {
	return LocalRunner{environment: environment, self: self}
}

func (r LocalRunner) Run(ctx context.Context, command, workspace string, stdin io.Reader, output io.Writer) (dservice.ProcessExit, error) {
	var cmd *exec.Cmd
	var handle *procHandle
	sandboxed := false
	if scope, ok := dservice.SandboxFrom(ctx); ok {
		// A bound scope confines every exec of the turn (ADR-0019); there
		// is no unconfined fallback — a host that cannot confine refuses.
		sandboxed = true
		var err error
		name, args := sandboxShell(command)
		cmd, err = sandbox.Command(ctx, r.self, sandbox.Policy{
			ReadOnly:  scope.ReadOnly,
			ReadWrite: scope.ReadWrite,
			Path:      scope.Path,
		}, name, args...)
		if err != nil {
			return dservice.ProcessExit{}, fmt.Errorf("sandboxed exec is unavailable on this host: %w", err)
		}
		handle = ownProcessGroup(cmd)
	} else {
		cmd, handle = ShellCommand(ctx, command)
	}
	cmd.WaitDelay = waitDelay
	cmd.Dir = workspace
	// The sandbox builds the child's environment from scratch; only the
	// unconfined path takes the configured one.
	if !sandboxed {
		if r.environment != nil {
			cmd.Env = r.environment.Environ()
		} else {
			cmd.Env = system.LoginEnviron(os.Environ())
		}
		// The command's children mark their thread the way ACP terminals
		// do — a server it starts names the conversation it works for.
		cmd.Env = agentPageMarkerEnv(cmd.Env, dservice.ConversationID(ctx))
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	// Sharing the writer makes os/exec merge stdout and stderr in arrival order.
	cmd.Stdout = output
	cmd.Stderr = output
	// The launch carries the descendant lifecycle the workload boundary
	// used to give exec — a process group on unix, a kill-on-close Job
	// Object on Windows — with no CPU or memory limit and no supervisor
	// probe. A refused launch surfaces as the run's error.
	if err := launch(cmd, handle); err != nil {
		return dservice.ProcessExit{}, err
	}
	// wait ends whatever of the command's tree outlived its leader —
	// descendants that detached from the output pipes still answer to
	// the group or the job.
	err := wait(cmd, handle)
	// WaitDelay fires when a descendant still holds the inherited pipe
	// after the leader has exited. A successful process state is the
	// leader's real status — the delay is not a command failure.
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		return dservice.ProcessExit{Code: 0}, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if code := exitErr.ExitCode(); code > 0 {
			return dservice.ProcessExit{Code: code}, nil
		}
		return dservice.ProcessExit{Signal: exitErr.Error()}, nil
	}
	return dservice.ProcessExit{Err: err}, nil
}
