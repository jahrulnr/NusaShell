//go:build windows

package workload

import (
	"context"
	"os/exec"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// windowsBackend drives Job Objects through infrastructure/system's
// workload group.
type windowsBackend struct{}

var windowsWorkloadGroup = sync.OnceValues(system.NewWindowsWorkloadGroup)

func newPlatformBackend() hostBackend { return windowsBackend{} }

func (windowsBackend) HostMemory() int64 { return system.WindowsHostMemoryBytes() }

func (b windowsBackend) Probe() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "cmd.exe", "/D", "/C", "exit 0")
	stop, err := b.Start(cmd, 64<<20)
	if err != nil {
		return err
	}
	defer stop()
	return cmd.Wait()
}

func (windowsBackend) Start(cmd *exec.Cmd, perJob int64) (func(), error) {
	group, err := windowsWorkloadGroup()
	if err != nil {
		return nil, err
	}
	return group.Start(cmd, perJob)
}
