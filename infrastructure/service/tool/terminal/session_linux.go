//go:build linux

package toolexec

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const interruptSignal = syscall.SIGINT

// sessionCommand is shellCommand minus the ctx binding — a session
// outlives its opening call, so exec.CommandContext is not used. Setpgid
// keeps the kill discipline identical: the child leads its own group and
// the gate's signals reach the whole tree.
func sessionCommand(command string) (*exec.Cmd, *procHandle) {
	cmd := exec.Command(shProgram(), "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, &procHandle{gate: &procGate{}}
}

// ptyCommand binds the slave side to 0/1/2 in a fresh session whose
// controlling terminal is that slave — Setsid makes the child a session
// leader (and process-group leader, so the gate's group signal still
// reaches its own group), Setctty/Ctty:0 attaches stdin as the ctty.
func ptyCommand(command string, slave *os.File) (*exec.Cmd, *procHandle, error) {
	cmd := exec.Command(shProgram(), "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	return cmd, &procHandle{gate: &procGate{}}, nil
}

// killGroup signals the whole process group — -pid targets the group the
// child leads. ESRCH means the tree is already gone, which is success.
func killGroup(pid int, sig syscall.Signal) error {
	if err := syscall.Kill(-pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

func (c *localChild) killTree() error {
	// The gate serializes against the reap: an observed exit refuses
	// the group signal, an unconfirmed seal falls back to the leader
	// pid. Already-gone is success — there is nothing left to kill —
	// while a real signal error still reaches the caller.
	err := c.handle.gate.signal(c.cmd, syscall.SIGKILL)
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
