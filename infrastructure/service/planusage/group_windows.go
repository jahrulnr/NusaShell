//go:build windows

package planusage

import (
	"os/exec"
	"strconv"
)

// startInOwnGroup is a no-op on Windows: there are no POSIX process groups.
func startInOwnGroup(*exec.Cmd) {}

// killGroup hard-kills the child and its children: taskkill /T reaches the
// tree; the direct kill is the fallback when taskkill cannot run.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if err := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run(); err != nil {
		_ = cmd.Process.Kill()
	}
}
