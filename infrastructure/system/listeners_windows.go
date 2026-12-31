//go:build windows

package system

import (
	"context"
	"os/exec"
	"syscall"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// NewPortListeners returns the host port table for this OS.
func NewPortListeners() dservice.PortListeners { return portListeners{} }

// hideConsoleWindow keeps netstat from flashing a console window — the
// same flags the repo's other Windows child processes use.
func hideConsoleWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

type portListeners struct{}

// Listen lists the TCP ports accepting connections now.
func (portListeners) Listen(ctx context.Context) ([]dservice.ListeningPort, error) {
	return netstatListeners(ctx)
}

// Holders answers nothing on Windows: netstat -an names no process, so
// every port reports an unreadable holder and only printed ports may
// open.
func (portListeners) Holders(context.Context, []dservice.ListeningPort) (map[uint64][]dservice.PortHolder, error) {
	return map[uint64][]dservice.PortHolder{}, nil
}
