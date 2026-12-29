//go:build !windows

package system

import (
	"context"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// hostShutdownLog is the non-Windows reader: no shutdown-ending evidence is
// collected yet, so every boundary reads as unknown and callers keep their
// unsafe default — the same answer they had before the port existed.
type hostShutdownLog struct{}

// NewHostShutdownLog is this platform's shutdown-ending reader.
func NewHostShutdownLog() dservice.HostShutdownLog { return hostShutdownLog{} }

func (hostShutdownLog) Name() string { return "host shutdown log" }

func (hostShutdownLog) Ending(context.Context, time.Time, time.Time) (dservice.ShutdownEnding, error) {
	return dservice.ShutdownUnknown, nil
}
