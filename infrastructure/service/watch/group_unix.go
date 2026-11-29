//go:build !windows

package watch

import (
	"os/exec"
	"syscall"
)

// group runs the command in a process group of its own, so a timeout kills
// what it started too.
func group(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
