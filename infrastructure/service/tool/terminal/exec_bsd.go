//go:build darwin || freebsd || netbsd || openbsd

package toolexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ShellCommand uses a process group so cancellation reaches the shell tree.
func ShellCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, shProgram(), "-c", command)
	ownProcessGroup(cmd)
	return cmd
}

// ownProcessGroup gives cmd its own process group so Cancel can SIGKILL
// the whole tree — a plain Process.Kill would only reap the shell and
// orphan whatever it spawned. The sandboxed path applies the same helper
// so the confined and unconfined runs cannot drift.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
}

// sandboxShell is the shell a sandboxed exec runs under (ADR-0019 §3), the
// same one the unconfined path uses.
func sandboxShell(command string) (string, []string) {
	return "sh", []string{"-c", command}
}
