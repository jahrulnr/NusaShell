//go:build darwin

package system

import (
	"context"
	"os/exec"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// NewPortListeners returns the host port table for this OS.
func NewPortListeners() dservice.PortListeners { return portListeners{} }

// hideConsoleWindow is a no-op off Windows.
func hideConsoleWindow(*exec.Cmd) {}

type portListeners struct{}

// Listen lists the TCP ports accepting connections now.
func (portListeners) Listen(ctx context.Context) ([]dservice.ListeningPort, error) {
	return netstatListeners(ctx)
}

// Holders answers nothing on macOS: netstat names no process, so every
// port reports an unreadable holder and only printed ports may open.
func (portListeners) Holders(context.Context, []dservice.ListeningPort) (map[uint64][]dservice.PortHolder, error) {
	return map[uint64][]dservice.PortHolder{}, nil
}
