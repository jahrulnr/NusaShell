//go:build linux

package workload

import (
	"os"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// linuxBackend drives transient systemd --user scopes through
// infrastructure/system's scope verbs. Each lease's scope lives in its
// own child slice of the shared workload slice — the slice persists
// after the scope dies, so its memory.events stays readable as the
// lease's OOM record.
type linuxBackend struct{ slice string }

func newPlatformBackend() hostBackend { return linuxBackend{slice: system.WorkloadSlice} }

func (b linuxBackend) Probe() error { return system.ProbeWorkloadScope(b.slice) }

// sliceName derives the lease's slice unit name from its scope unit. The
// name nests directly under the shared slice — dashes would imply
// intermediate slices, so the unit's are stripped — keeping the shared
// CPU quota in force for the workload.
func (b linuxBackend) sliceName(unit string) string {
	return strings.TrimSuffix(b.slice, ".slice") + "-" + strings.ReplaceAll(unit, "-", "") + ".slice"
}

func (b linuxBackend) Argv(unit string, memoryMax int64, argv []string) []string {
	return system.ScopeArgv(b.sliceName(unit), unit, memoryMax, argv)
}

func (b linuxBackend) EnsureSlice(unit string) error { return system.StartSlice(b.sliceName(unit)) }

func (b linuxBackend) SliceCgroup(unit string) (string, error) {
	return system.SliceCgroup(b.sliceName(unit))
}

func (b linuxBackend) Events(cgroup string) (uint64, uint64, error) {
	return system.MemoryEvents(cgroup)
}

func (b linuxBackend) Stop(unit string) { system.ScopeStop(unit) }

func (b linuxBackend) StopSlice(unit string) error { return system.SliceStop(b.sliceName(unit)) }

func (b linuxBackend) HostMemory() int64 { return system.HostMemoryBytes() }

func (b linuxBackend) RuntimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}
