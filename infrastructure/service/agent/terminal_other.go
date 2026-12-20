//go:build !windows

package agent

import "os/exec"

// windowsShellCommand exists only so terminalCommand compiles on every
// platform; the runtime.GOOS branch that calls it never runs here.
func windowsShellCommand(command string) *exec.Cmd {
	panic("windows only")
}
