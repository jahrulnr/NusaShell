//go:build !linux && !darwin && !windows

package system

import (
	"context"
	"errors"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// NewPortListeners returns the host port table for this OS.
func NewPortListeners() dservice.PortListeners { return portListeners{} }

type portListeners struct{}

var errPortListenersUnsupported = errors.New("system: no port listener table on this OS")

func (portListeners) Listen(context.Context) ([]dservice.ListeningPort, error) {
	return nil, errPortListenersUnsupported
}

func (portListeners) Holders(context.Context, []dservice.ListeningPort) (map[uint64][]dservice.PortHolder, error) {
	return nil, errPortListenersUnsupported
}
