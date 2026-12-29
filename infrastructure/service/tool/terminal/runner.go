package toolexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
)

type LocalRunner struct {
	environment dservice.CommandEnvironment
	workloads   *workload.Supervisor
	self        string
}

func NewLocalRunner(environment dservice.CommandEnvironment, workloads *workload.Supervisor, self string) dservice.CommandRunner {
	return LocalRunner{environment: environment, workloads: workloads, self: self}
}

func (r LocalRunner) Run(ctx context.Context, command, workspace string, stdin io.Reader, output io.Writer) (dservice.ProcessExit, error) {
	var cmd *exec.Cmd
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
		ownProcessGroup(cmd)
	} else {
		cmd = ShellCommand(ctx, command)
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
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	// Sharing the writer makes os/exec merge stdout and stderr in arrival order.
	cmd.Stdout = output
	cmd.Stderr = output
	// The workload boundary wraps the launch — a systemd scope on Linux,
	// nested Job Objects on Windows — so pipes, process group and exit
	// status are unchanged. A refused launch (unavailable boundary)
	// surfaces as the run's error.
	lease, err := r.workloads.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		return dservice.ProcessExit{}, err
	}
	if err := lease.Start(cmd); err != nil {
		lease.Finish(nil)
		return dservice.ProcessExit{}, err
	}
	err = cmd.Wait()
	// The slice's oom counters are the only OOM-kill evidence; the flag
	// rides every non-clean outcome so the status line can name it.
	oomKilled := lease.Finish(err)
	// WaitDelay fires when a descendant still holds the inherited pipe
	// after the leader has exited. A successful process state is the
	// leader's real status — the delay is not a command failure.
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		return dservice.ProcessExit{Code: 0}, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if code := exitErr.ExitCode(); code > 0 {
			return dservice.ProcessExit{Code: code, KilledByMemoryLimit: oomKilled}, nil
		}
		return dservice.ProcessExit{Signal: exitErr.Error(), KilledByMemoryLimit: oomKilled}, nil
	}
	return dservice.ProcessExit{Err: err, KilledByMemoryLimit: oomKilled}, nil
}
