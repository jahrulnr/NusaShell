//go:build darwin || freebsd || netbsd || openbsd

package toolexec

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const interruptSignal = syscall.SIGINT

// sessionCommand mirrors the linux path — same group-kill discipline.
func sessionCommand(command string) (*exec.Cmd, *procHandle) {
	cmd := exec.Command(shProgram(), "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, &procHandle{gate: &procGate{}}
}

var errPTYUnsupported = errors.New("tty sessions are unsupported on this platform")

// PTY allocation is linux-only for now — darwin/BSD use different ioctls
// (TIOCPTYGNAME/TIOCPTYUNLK). Pipe sessions still work; tty requests get
// a clear refusal instead of a silent fallback.
func ptyCommand(command string, slave *os.File) (*exec.Cmd, *procHandle, error) {
	return nil, nil, errPTYUnsupported
}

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
