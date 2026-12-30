package toolexec

import (
	"context"
	"os/exec"
	"syscall"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// cmdLine is the raw command line that runs command through cmd.exe
// (ADR-0019 §3): cmd does not parse by the C runtime rules os/exec escapes
// for, so the line is passed verbatim and /S strips only the outer quotes.
func cmdLine(command string) string {
	return "cmd " + system.CmdArgs(command)
}

// cmdProgram resolves cmd.exe on the login PATH before exec.Command sees it;
// exec.Command would otherwise use the service's frozen process PATH.
func cmdProgram() string {
	if path, err := system.LookPath("cmd.exe"); err == nil {
		return path
	}
	return "cmd.exe"
}

// ShellCommand runs command via cmd /S /C. CommandContext's default Cancel
// kills only the immediate process — Windows has no portable
// process-group kill — but the launch's Job Object reaps the descendants
// after the leader exits. The returned handle carries the job's close
// callback from launch to wait.
func ShellCommand(ctx context.Context, command string) (*exec.Cmd, *procHandle) {
	cmd := exec.CommandContext(ctx, cmdProgram())
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: cmdLine(command)}
	return cmd, &procHandle{}
}

// ownProcessGroup is a no-op on Windows beyond the handle: there is no
// portable process-group kill, so the sandboxed path gets the same
// (default) cancellation the unconfined one does, and the launch's Job
// Object reaps descendants.
func ownProcessGroup(*exec.Cmd) *procHandle {
	return &procHandle{}
}

// launch starts cmd inside a private kill-on-close Job Object — the
// descendant lifecycle exec keeps without the shared workload boundary.
// The job takes the process before it resumes, so no descendant escapes
// it; its watcher closes the job the moment the leader exits, even while
// callers still wait on the pipes. The close callback lands on the
// handle so wait can invoke it synchronously before reporting the exit.
func launch(cmd *exec.Cmd, h *procHandle) error {
	stop, err := system.StartProcessJob(cmd, cmd.Start)
	if err != nil {
		return err
	}
	h.stop = stop
	return nil
}

// wait reaps the leader, then closes the job before returning. The
// close is idempotent — the exit watcher may already have run — but
// invoking it here guarantees no descendant outlives the reported exit,
// even when the watcher has not been scheduled.
func wait(cmd *exec.Cmd, h *procHandle) error {
	defer func() {
		if h != nil && h.stop != nil {
			h.stop()
		}
	}()
	return cmd.Wait()
}

// sandboxShell is the shell a sandboxed exec runs under (ADR-0019 §3), the
// same one the unconfined path uses.
func sandboxShell(command string) (string, []string) {
	return "cmd", []string{"/S", "/C", `"` + command + `"`}
}
