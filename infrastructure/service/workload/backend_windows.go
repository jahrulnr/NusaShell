//go:build windows

package workload

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// windowsBackend drives Job Objects through infrastructure/system's
// workload group — created at Probe with the total memory cap and kept
// on the backend for the process's lifetime.
type windowsBackend struct{ group *system.WindowsWorkloadGroup }

func newPlatformBackend(_ string) hostBackend { return &windowsBackend{} }

func (b *windowsBackend) HostMemory() int64 { return system.WindowsHostMemoryBytes() }

func (b *windowsBackend) Probe(memoryMax int64) error {
	group, err := system.NewWindowsWorkloadGroup(memoryMax)
	if err != nil {
		return err
	}
	b.group = group
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "cmd.exe", "/D", "/C", "exit 0")
	stop, err := b.Start(cmd, cmd.Start)
	if err != nil {
		return err
	}
	defer stop()
	return cmd.Wait()
}

func (b *windowsBackend) Start(cmd *exec.Cmd, start func() error) (func(), error) {
	if b.group == nil {
		return nil, errors.New("windows workload group not probed")
	}
	return b.group.Start(cmd, start)
}
