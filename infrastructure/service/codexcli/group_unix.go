//go:build !windows

package codexcli

import (
	"os/exec"
	"syscall"
)

// startInOwnGroup puts the login process in its own process group so a
// kill reaches the whole tree — a shell wrapper's children included.
func startInOwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup kills the login's process group when it has one, else the
// process alone.
func killGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return
	}
	_ = cmd.Process.Kill()
}
