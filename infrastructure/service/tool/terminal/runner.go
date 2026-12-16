package toolexec

import (
	"context"
	"errors"
	"io"
	"os/exec"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
)

type LocalRunner struct {
	environment dservice.CommandEnvironment
	workloads   *workload.Supervisor
}

func NewLocalRunner(environment dservice.CommandEnvironment, workloads *workload.Supervisor) dservice.CommandRunner {
	return LocalRunner{environment: environment, workloads: workloads}
}

func (r LocalRunner) Run(ctx context.Context, command, workspace string, stdin io.Reader, output io.Writer) (dservice.ProcessExit, error) {
	cmd := shellCommand(ctx, command)
	cmd.WaitDelay = waitDelay
	cmd.Dir = workspace
	if r.environment != nil {
		cmd.Env = r.environment.Environ()
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	// Sharing the writer makes os/exec merge stdout and stderr in arrival order.
	cmd.Stdout = output
	cmd.Stderr = output
	// The workload boundary wraps the launch — a systemd scope on Linux,
	// nested Job Objects on Windows — so pipes, process group and exit
	// status are unchanged. A refused launch (unavailable boundary or
	// spent aggregate budget) surfaces as the run's error.
	lease, err := r.workloads.Lease()
	if err != nil {
		return dservice.ProcessExit{}, err
	}
	if err := lease.Start(cmd); err != nil {
		lease.Finish()
		return dservice.ProcessExit{}, err
	}
	err = cmd.Wait()
	// The scope's oom counters are the only OOM-kill evidence; the flag
	// rides every non-clean outcome so the status line can name it.
	oomKilled := lease.Finish()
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
