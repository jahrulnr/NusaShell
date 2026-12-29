//go:build linux

package workload

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// managerReachable is the host fact the chooser picks by — the same rule
// the preflight reads in infrastructure/system; a var so tests drive
// either side without a host.
var managerReachable = system.WorkloadManagerReachable

// linuxBackend chooses the host boundary once, at the first HostMemory or
// Probe, then delegates every call to it: systemd transient scopes when a
// user manager answers, else NusaShell's own cgroup v2 tree. A hard host
// is never probed again, and a re-probe of an unavailable host picks by
// the host facts as they are then.
type linuxBackend struct {
	scopeBackend
	systemd scopeBackend
	own     scopeBackend
}

func newPlatformBackend(instance string) hostBackend {
	return &linuxBackend{
		systemd: systemdBackend{shared: system.WorkloadSlice, instance: instanceSliceName(system.WorkloadSlice, instance)},
		own:     &cgroupBackend{wc: system.NewWorkloadCgroup(), instance: instanceID(instance)},
	}
}

// pick installs the boundary the host facts choose and answers it.
func (b *linuxBackend) pick() scopeBackend {
	if managerReachable() {
		b.scopeBackend = b.systemd
	} else {
		b.scopeBackend = b.own
	}
	return b.scopeBackend
}

func (b *linuxBackend) Probe(memoryMax int64) error { return b.pick().Probe(memoryMax) }

func (b *linuxBackend) HostMemory() int64 { return b.pick().HostMemory() }

// instanceID derives the instance's identifier: the first 8 hex characters
// of sha256(instance), so two NusaShell installs never share a memory cap —
// the systemd instance slice and the own-cgroup instance directory both
// carry it.
func instanceID(instance string) string {
	sum := sha256.Sum256([]byte(instance))
	return hex.EncodeToString(sum[:])[:8]
}

// instanceSliceName derives the per-instance slice's name: the shared
// slice's name plus the instance id.
func instanceSliceName(shared, instance string) string {
	return strings.TrimSuffix(shared, ".slice") + "-" + instanceID(instance) + ".slice"
}

// systemdBackend drives transient systemd --user scopes through
// infrastructure/system's scope verbs. Scopes live in per-lease slices
// under a per-instance slice inside the shared workload slice — the
// instance slice carries the total memory cap every workload shares,
// and the lease slice persists after the scope dies so its
// memory.events stays readable as the OOM record.
type systemdBackend struct {
	shared   string // e.g. nusashellworkloads.slice — the CPU budget
	instance string // e.g. nusashellworkloads-<id>.slice — the total cap
}

func (b systemdBackend) Probe(memoryMax int64) error {
	return system.ProbeWorkloadScope(b.shared, b.instance, memoryMax)
}

// sliceName derives the lease's slice unit name — a direct child of the
// instance slice. Dashes would imply intermediate slices, so the scope
// unit's are stripped.
func (b systemdBackend) sliceName(unit string) string {
	return strings.TrimSuffix(b.instance, ".slice") + "-" + strings.ReplaceAll(unit, "-", "") + ".slice"
}

func (b systemdBackend) Argv(unit string, oom dservice.WorkloadOOM, argv []string) []string {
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

func (b systemdBackend) EnsureSlice(unit string, _ dservice.WorkloadOOM) error {
	return system.StartSliceNoSwap(b.sliceName(unit))
}

func (b systemdBackend) SliceCgroup(unit string) (string, error) {
	return system.SliceCgroup(b.sliceName(unit))
}

func (b systemdBackend) Events(cgroup string) (uint64, uint64, error) {
	return system.MemoryEvents(cgroup)
}

func (b systemdBackend) AllowSwap(unit string) error {
	return system.SliceAllowSwap(b.sliceName(unit))
}

func (b systemdBackend) PreferOOMKill(pid int) error { return system.PreferOOMKill(pid) }

func (b systemdBackend) Release() error { return system.ReleaseInstanceSlice(b.instance) }

func (b systemdBackend) StopSlice(unit string) error { return system.SliceStop(b.sliceName(unit)) }

func (b systemdBackend) HostMemory() int64 { return system.HostMemoryBytes() }

func (b systemdBackend) RuntimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}

// cgroupBackend is NusaShell's own cgroup v2 boundary (#503): the same
// boundary a systemd user manager gives, built and enforced directly
// through cgroupfs when no user manager answers. The instance cgroup
// carries the total memory cap, each lease is a child cgroup carrying the
// OOM policy and the per-lease memory.events, and a workload joins it
// through the `nusashell workload-exec` helper.
type cgroupBackend struct {
	wc       system.WorkloadCgroup
	instance string
	// leaseRoot is <base>/nusashellworkloads/<instance>, set by a
	// successful Probe; "" until then.
	leaseRoot string
}

func (b *cgroupBackend) Probe(memoryMax int64) error {
	if err := b.wc.Setup(b.instance, memoryMax); err != nil {
		// A host-caused refusal (a permission, a read-only cgroupfs, a
		// controller the container did not pass down) carries the
		// diagnosis a user can act on, with the cause for the log line.
		if block := system.WorkloadCgroupBlock(err); block != nil {
			return &dservice.WorkloadBlockError{Block: *block, Cause: err}
		}
		return err
	}
	root, err := b.wc.LeaseRoot(b.instance)
	if err != nil {
		return err
	}
	b.leaseRoot = root
	return nil
}

func (b *cgroupBackend) HostMemory() int64 { return b.wc.MemoryBase() }

// leaseDir is the lease's cgroup directory; "" before a successful Probe,
// and then no lease is handed out at all.
func (b *cgroupBackend) leaseDir(unit string) string {
	if b.leaseRoot == "" {
		return ""
	}
	return filepath.Join(b.leaseRoot, unit)
}

// Argv wraps a workload argv in the workload-exec helper: the helper joins
// the lease's cgroup and then execs argv unchanged.
func (b *cgroupBackend) Argv(unit string, oom dservice.WorkloadOOM, argv []string) []string {
	return system.WorkloadExecArgv(b.leaseDir(unit), argv)
}

func (b *cgroupBackend) EnsureSlice(unit string, oom dservice.WorkloadOOM) error {
	return b.wc.EnsureLease(b.leaseDir(unit), oom)
}

func (b *cgroupBackend) SliceCgroup(unit string) (string, error) {
	dir := b.leaseDir(unit)
	if dir == "" {
		return "", nil
	}
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return b.wc.CgroupPath(dir)
}

func (b *cgroupBackend) Events(cgroup string) (uint64, uint64, error) {
	return b.wc.Events(cgroup)
}

func (b *cgroupBackend) AllowSwap(unit string) error {
	return b.wc.AllowLeaseSwap(b.leaseDir(unit))
}

func (b *cgroupBackend) PreferOOMKill(pid int) error { return system.PreferOOMKill(pid) }

func (b *cgroupBackend) StopSlice(unit string) error {
	return b.wc.StopLease(b.leaseDir(unit))
}

func (b *cgroupBackend) Release() error { return b.wc.Release(b.instance) }

// RuntimeDir answers "" — an own-cgroup launch needs no environment
// variable at all.
func (b *cgroupBackend) RuntimeDir() string { return "" }
