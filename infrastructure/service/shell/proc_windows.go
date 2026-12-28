//go:build windows

package shell

import "os/exec"

// killTree ends the shell's process; the workload Job Object and the
// pseudo console's teardown reap whatever it started.
func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
