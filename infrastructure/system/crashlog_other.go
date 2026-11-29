//go:build !linux && !darwin && !windows

package system

import (
	"context"
	"errors"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type noCrashLog struct{}

// NewHostCrashLog is this platform's crash log reader: none.
func NewHostCrashLog() dservice.HostCrashLog { return noCrashLog{} }

func (noCrashLog) Name() string { return "host crash log" }

func (noCrashLog) Since(context.Context, time.Time) ([]dservice.HostCrash, string, error) {
	return nil, "", errors.New("NusaShell reads no crash log on this operating system")
}

// BootTime is not known on this platform.
func BootTime() (time.Time, error) {
	return time.Time{}, errors.New("boot time is not known on this platform")
}
