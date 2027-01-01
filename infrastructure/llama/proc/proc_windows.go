//go:build windows

package proc

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// start puts the family in a Job Object, which also ends it when this app
// dies without a chance to clean up.
func start(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return system.StartProcessJob(cmd, cmd.Start)
}

// interrupt does nothing: a windowless program gets no Ctrl+C. Ending the
// job is safe, since llama-server writes nothing it would lose.
func interrupt(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
