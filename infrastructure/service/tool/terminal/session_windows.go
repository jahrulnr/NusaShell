//go:build windows

package toolexec

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// Windows has no portable signal model — Interrupt reports unsupported;
// the pipes backend's stdin still carries everything else.
const interruptSignal = syscall.Signal(2)

func sessionCommand(command string) (*exec.Cmd, *procHandle) {
	cmd := exec.Command(cmdProgram())
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: cmdLine(command)}
	return cmd, &procHandle{}
}

var errPTYUnsupported = errors.New("tty sessions are unsupported on windows")

func ptyCommand(command string, slave *os.File) (*exec.Cmd, *procHandle, error) {
	return nil, nil, errPTYUnsupported
}

func killGroup(pid int, sig syscall.Signal) error {
	return errors.New("process-group signals are unsupported on windows")
}

func (c *localChild) killTree() error {
	err := c.cmd.Process.Kill()
	// Closing the job is what ends the tree — do it here rather than
	// waiting for the exit watcher's goroutine to be scheduled. The
	// close is idempotent, so a watcher that already ran is harmless.
	if c.handle != nil && c.handle.stop != nil {
		c.handle.stop()
	}
	return err
}
