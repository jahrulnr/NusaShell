//go:build linux

package workload

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strconv"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// linuxBackend drives transient systemd --user scopes through
// infrastructure/system's scope verbs. Scopes live in per-lease slices
// under a per-instance slice inside the shared workload slice — the
// instance slice carries the total memory cap every workload shares,
// and the lease slice persists after the scope dies so its
// memory.events stays readable as the OOM record.
type linuxBackend struct {
	shared   string // e.g. nusashellworkloads.slice — the CPU budget
	instance string // e.g. nusashellworkloads-<id>.slice — the total cap
}

// instanceSliceName derives the per-instance slice's name: the shared
// slice's name plus the first 8 hex characters of sha256(instance), so
// two NusaShell installs never share a memory cap.
func instanceSliceName(shared, instance string) string {
	sum := sha256.Sum256([]byte(instance))
	id := hex.EncodeToString(sum[:])[:8]
	return strings.TrimSuffix(shared, ".slice") + "-" + id + ".slice"
}

func newPlatformBackend(instance string) hostBackend {
	return linuxBackend{shared: system.WorkloadSlice, instance: instanceSliceName(system.WorkloadSlice, instance)}
}

func (b linuxBackend) Probe(memoryMax int64) error {
	return system.ProbeWorkloadScope(b.shared, b.instance, memoryMax)
}

// sliceName derives the lease's slice unit name — a direct child of the
// instance slice. Dashes would imply intermediate slices, so the scope
// unit's are stripped.
func (b linuxBackend) sliceName(unit string) string {
	return strings.TrimSuffix(b.instance, ".slice") + "-" + strings.ReplaceAll(unit, "-", "") + ".slice"
}

func (b linuxBackend) Argv(unit string, oom dservice.WorkloadOOM, argv []string) []string {
	return system.ScopeArgv(b.sliceName(unit), unit, oomPolicy(oom), argv)
}

// oomPolicy maps the domain's out-of-memory policy onto systemd's
// OOMPolicy values.
func oomPolicy(oom dservice.WorkloadOOM) string {
	if oom == dservice.WorkloadSurvives {
		return "continue"
	}
	return "kill"
}

func (b linuxBackend) EnsureSlice(unit string) error {
	return system.StartSliceNoSwap(b.sliceName(unit))
}

func (b linuxBackend) SliceCgroup(unit string) (string, error) {
	return system.SliceCgroup(b.sliceName(unit))
}

func (b linuxBackend) Events(cgroup string) (uint64, uint64, error) {
	return system.MemoryEvents(cgroup)
}

func (b linuxBackend) AllowSwap(unit string) error {
	return system.SliceAllowSwap(b.sliceName(unit))
}

func (b linuxBackend) PreferOOMKill(pid int) error { return system.PreferOOMKill(pid) }

func (b linuxBackend) Release() error { return system.ReleaseInstanceSlice(b.instance) }

func (b linuxBackend) StopSlice(unit string) error { return system.SliceStop(b.sliceName(unit)) }

func (b linuxBackend) HostMemory() int64 { return system.HostMemoryBytes() }

func (b linuxBackend) RuntimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}
