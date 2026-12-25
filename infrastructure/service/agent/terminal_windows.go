//go:build windows

package agent

import (
	"os/exec"
	"syscall"
)

// windowsShellCommand runs command through cmd.exe the way ADR-0019 §3
// requires: cmd does not parse by the C runtime rules os/exec escapes for,
// so the line is passed verbatim and /S strips only the outer quotes.
func windowsShellCommand(command string) *exec.Cmd {
	c := exec.Command("cmd.exe")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /S /C "` + command + `"`}
	return c
}
