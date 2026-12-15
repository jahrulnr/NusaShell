//go:build linux

package workload

import (
	"os"
	"strconv"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// linuxBackend drives transient systemd --user scopes through
// infrastructure/system's scope verbs.
type linuxBackend struct{}

func newScopeBackend() scopeBackend { return linuxBackend{} }

func (linuxBackend) Probe() error { return system.ProbeWorkloadScope() }

func (linuxBackend) Argv(unit string, memoryMax int64, argv []string) []string {
	return system.ScopeArgv(unit, memoryMax, argv)
}

func (linuxBackend) Cgroup(unit string) (string, error) { return system.ScopeCgroup(unit) }

func (linuxBackend) Events(cgroup string) (uint64, uint64, error) {
	return system.MemoryEvents(cgroup)
}

func (linuxBackend) Stop(unit string) { system.ScopeStop(unit) }

func (linuxBackend) HostMemory() int64 { return system.HostMemoryBytes() }

func (linuxBackend) RuntimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}
