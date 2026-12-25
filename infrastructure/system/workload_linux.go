//go:build linux

package system

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WorkloadSlice is shared by NusaShell workloads in one systemd user manager.
const WorkloadSlice = "nusashellworkloads.slice"

// Workload scope mechanics: transient systemd --user scopes inside a
// shared CPU-capped slice, nested under a per-instance slice that carries
// the total memory cap every workload shares. The scope's main process
// is the workload itself — systemd-run execs it — so pid, process
// groups, stdio, cwd, env and signal semantics pass through unchanged.
// Manager vocabulary (systemd-run, systemctl, busctl, memory.events)
// stays inside this file.

// keepArgv is the option that makes systemd-run pass a scope's command as it
// is. systemd 254 added the option with expansion off for scopes, and a later
// release (seen in 259, Ubuntu 26.04) turned it on, so systemd-run replaces
// every ${...} meant for the command's own shell. Older releases never expand
// and refuse the option, so systemd-run itself is asked whether it knows it.
var keepArgv = sync.OnceValue(func() []string {
	const option = "--expand-environment=no"
	if _, code, err := scopeExec("systemd-run", option, "--version"); err != nil || code != 0 {
		return nil
	}
	return []string{option}
})

// ScopeArgv wraps argv in a transient user scope inside slice, with the
// scope's OOM policy: "kill" ends every process of the scope when the
// kernel runs out of memory, "continue" ends only the process it
// picked. unit must be a valid transient unit name; --collect
// garbage-collects the unit once it dies. The memory bound lives on the
// instance slice above the lease's, not on the scope.
func ScopeArgv(slice, unit, oomPolicy string, argv []string) []string {
	scope := append([]string{
		"systemd-run", "--user", "--scope",
		"--slice=" + slice,
		"--unit=" + unit + ".scope",
		"--collect", "--quiet",
		"-p", "OOMPolicy=" + oomPolicy,
	}, keepArgv()...)
	return append(append(scope, "--"), argv...)
}

// scopeExecTimeout bounds every user-manager call — a wedged bus must
// not stall a workload's exit path, which reads these results inline.
const scopeExecTimeout = 10 * time.Second

// ProbeWorkloadScope configures the shared slice's CPU cap when the
// operator has not set one, realizes the instance slice, applies the
// total memory cap to it, and checks the actual cgroup limits through
// the workload launch path.
func ProbeWorkloadScope(shared, instance string, memoryMax int64) error {
	out, code, err := scopeExec("systemctl", "--user", "show", "--property=CPUQuotaPerSecUSec", "--value", shared)
	if err != nil {
		return fmt.Errorf("read CPU quota for %s: %w", shared, err)
	}
	if code != 0 {
		return fmt.Errorf("read CPU quota for %s (exit %d): %s", shared, code, strings.TrimSpace(string(out)))
	}
	quota := strings.TrimSpace(string(out))
	if quota == "" || quota == "infinity" {
		// systemd expresses CPUQuota as a percentage of one logical CPU.
		quota = strconv.Itoa(runtime.NumCPU()*50) + "%"
		out, code, err = scopeExec("systemctl", "--user", "set-property", "--runtime", shared, "CPUQuota="+quota)
		if err != nil {
			return fmt.Errorf("set CPU quota for %s: %w", shared, err)
		}
		if code != 0 {
			return fmt.Errorf("set CPU quota for %s (exit %d): %s", shared, code, strings.TrimSpace(string(out)))
		}
	}
	if err := StartSlice(instance); err != nil {
		return err
	}
	// memory.max has page granularity — the kernel rounds what is written
	// — so the value set here is the value the probe compares against.
	page := int64(os.Getpagesize())
	memoryMax -= memoryMax % page
	out, code, err = scopeExec("systemctl", "--user", "set-property", "--runtime", instance, "MemoryMax="+strconv.FormatInt(memoryMax, 10))
	if err != nil {
		return fmt.Errorf("set memory cap for %s: %w", instance, err)
	}
	if code != 0 {
		return fmt.Errorf("set memory cap for %s (exit %d): %s", instance, code, strings.TrimSpace(string(out)))
	}
	// A setting accepted by the manager is not proof the controllers were
	// delegated. Check the shared slice's CPU quota and the instance
	// slice's memory cap from inside a probe scope.
	const probe = `
IFS=: read -r hierarchy controllers cgroup < /proc/self/cgroup || exit 1
parent=${cgroup%/*}
grandparent=${parent%/*}
if [ "$hierarchy" != 0 ] || [ "${parent##*/}" != "$1" ] || [ "${grandparent##*/}" != "$2" ]; then
    echo 'workload probe is not inside its cgroup v2 slices' >&2
    exit 1
fi
if ! IFS=' ' read -r quota period < "/sys/fs/cgroup$grandparent/cpu.max" || [ "$quota" = max ] || [ -z "$quota" ]; then
    echo 'workload slice has no effective CPU quota; check CPU controller delegation' >&2
    exit 1
fi
if ! IFS= read -r limit < "/sys/fs/cgroup$parent/memory.max" || [ "$limit" != "$3" ]; then
    echo 'workload slice has no effective memory limit; check memory controller delegation' >&2
    exit 1
fi
`
	unit := "nswork-probe-" + randHex(6)
	argv := ScopeArgv(instance, unit, "kill", []string{"/bin/sh", "-c", probe, "probe", instance, shared, strconv.FormatInt(memoryMax, 10)})
	out, code, err = scopeExec(argv[0], argv[1:]...)
	if err != nil {
		return fmt.Errorf("launch workload scope in %s: %w", instance, err)
	}
	if code != 0 {
		return fmt.Errorf("probe workload scope in %s (exit %d): %s", instance, code, strings.TrimSpace(string(out)))
	}
	return nil
}

// SliceCgroup resolves a live slice unit's cgroup path by walking the
// user manager's cgroupfs subtree for the unit's directory. The
// filesystem is the same source memory.events is read from, and it
// appears with the slice rather than after a bus round-trip, so
// resolution keeps pace with fast-lived workloads. A slice outlives the
// scopes placed in it, so its memory.events stays readable after a
// workload dies — the per-lease OOM record. It answers "" while the
// slice has not appeared or is already gone.
func SliceCgroup(slice string) (string, error) {
	return unitCgroup(slice)
}

// unitCgroup walks the user manager's cgroupfs subtree for the directory
// named name — a scope's "<unit>.scope" or a slice's "<unit>.slice".
func unitCgroup(name string) (string, error) {
	uid := os.Getuid()
	root := fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/user@%d.service", uid, uid)
	if _, err := os.Stat(root); err != nil {
		return "", nil
	}
	var found string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == name {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("walk %s for %s: %w", root, name, err)
	}
	if found == "" {
		return "", nil
	}
	rel, err := filepath.Rel("/sys/fs/cgroup", found)
	if err != nil {
		return "", err
	}
	return "/" + rel, nil
}

// StartSlice realizes a slice unit ahead of the scopes placed in it —
// the instance slice's form. An explicitly started slice persists until
// stopped.
func StartSlice(slice string) error {
	out, code, err := scopeExec("systemctl", "--user", "start", slice)
	if err != nil {
		return fmt.Errorf("start slice %s: %w", slice, err)
	}
	if code != 0 {
		return fmt.Errorf("start slice %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
	}
	return nil
}

// StartSliceNoSwap realizes a slice unit as a transient unit with swap
// disabled — the per-lease slice's form: while it lives its cgroup
// cannot swap, so a workload's memory stays inside the instance cap; the
// supervisor lifts the limit before stopping it. StartTransientUnit
// answers with a job rather than a started unit, but systemd orders the
// scope's start job after its slice's, so the scope launch cannot race
// a slice that is still coming up.
func StartSliceNoSwap(slice string) error {
	out, code, err := scopeExec("busctl", "--user", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1",
		"org.freedesktop.systemd1.Manager", "StartTransientUnit",
		"ssa(sv)a(sa(sv))", slice, "replace", "1", "MemorySwapMax", "t", "0", "0")
	if err != nil {
		return fmt.Errorf("start slice %s: %w", slice, err)
	}
	if code != 0 {
		return fmt.Errorf("start slice %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
	}
	return nil
}

// SliceStop asks the user manager to stop a slice unit — the reap path
// for a lease's per-lease slice once its events are read and swap is
// lifted. It reports failure so the caller can log a leaked slice.
func SliceStop(slice string) error {
	out, code, err := scopeExec("systemctl", "--user", "stop", slice)
	if err != nil {
		return fmt.Errorf("stop slice %s: %w", slice, err)
	}
	if code != 0 {
		return fmt.Errorf("stop slice %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
	}
	return nil
}

// ReleaseInstanceSlice stops the instance slice — everything still in it
// dies with it — then reverts it, dropping the runtime memory cap its
// drop-in carries.
func ReleaseInstanceSlice(slice string) error {
	out, code, err := scopeExec("systemctl", "--user", "stop", slice)
	if err != nil {
		return fmt.Errorf("stop slice %s: %w", slice, err)
	}
	if code != 0 {
		return fmt.Errorf("stop slice %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
	}
	out, code, err = scopeExec("systemctl", "--user", "revert", slice)
	if err != nil {
		return fmt.Errorf("revert slice %s: %w", slice, err)
	}
	if code != 0 {
		return fmt.Errorf("revert slice %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
	}
	return nil
}

// SliceAllowSwap lifts a slice unit's swap limit so the pages it still
// holds can move to swap. It goes through the manager, never the cgroup
// file: a daemon reload rewrites the file from the unit's properties and
// would put the old limit back.
func SliceAllowSwap(slice string) error {
	out, code, err := scopeExec("busctl", "--user", "call",
		"org.freedesktop.systemd1", "/org/freedesktop/systemd1",
		"org.freedesktop.systemd1.Manager", "SetUnitProperties",
		"sba(sv)", slice, "true", "1", "MemorySwapMax", "t", strconv.FormatUint(math.MaxUint64, 10))
	if err != nil {
		return fmt.Errorf("allow swap on %s: %w", slice, err)
	}
	if code != 0 {
		return fmt.Errorf("allow swap on %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
	}
	return nil
}

// MemoryEvents reads the memory.events counters of a cgroup — the only
// authoritative record of an OOM kill. cgroup is the path SliceCgroup
// returned; the file exists only while the cgroup does, so a miss means
// "unknown", never "no kill happened".
func MemoryEvents(cgroup string) (oomKill, oomGroupKill uint64, err error) {
	raw, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", cgroup, "memory.events"))
	if err != nil {
		return 0, 0, err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		n, convErr := strconv.ParseUint(fields[1], 10, 64)
		if convErr != nil {
			continue
		}
		switch fields[0] {
		case "oom_kill":
			oomKill = n
		case "oom_group_kill":
			oomGroupKill = n
		}
	}
	return oomKill, oomGroupKill, nil
}

// oomScoreBoost is how far above the server a workload's oom_score_adj
// sits: enough to outrank the server in the kernel's next victim choice,
// yet small enough — about a tenth of RAM plus swap — that an idle
// shell is not killed ahead of a large unrelated program.
const oomScoreBoost = 100

// PreferOOMKill biases the kernel's OOM victim choice toward pid: the
// target's score becomes this process's own oom_score_adj plus
// oomScoreBoost, clamped to the maximum. Children inherit the score at
// fork, so the whole workload carries it.
func PreferOOMKill(pid int) error {
	raw, err := os.ReadFile("/proc/self/oom_score_adj")
	if err != nil {
		return err
	}
	own, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return err
	}
	score := own + oomScoreBoost
	if score > 1000 {
		score = 1000
	}
	return os.WriteFile(fmt.Sprintf("/proc/%d/oom_score_adj", pid), []byte(strconv.Itoa(score)), 0)
}

// HostMemoryBytes reports MemTotal — the automatic total cap's base.
func HostMemoryBytes() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			kb, err := strconv.ParseInt(fields[1], 10, 64)
			if err == nil {
				return kb * 1024
			}
		}
	}
	return 0
}

// scopeExec runs a user-manager command with the bus environment a
// service-managed process may lack.
func scopeExec(name string, args ...string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), scopeExecTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = scopeEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		return out, 0, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return out, exitErr.ExitCode(), nil
	}
	return out, -1, err
}

// scopeEnv is the process environment plus the user-bus variables
// systemd-run --user needs when the server itself was launched without
// them. XDG_RUNTIME_DIR alone reaches the bus; the address is added for
// managers that require it.
func scopeEnv() []string {
	env := os.Environ()
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = "/run/user/" + strconv.Itoa(os.Getuid())
	}
	env = setEnv(env, "XDG_RUNTIME_DIR", dir)
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		env = setEnv(env, "DBUS_SESSION_BUS_ADDRESS", "unix:path="+dir+"/bus")
	}
	return env
}

// setEnv replaces key's value or appends it — exec env is last-wins.
func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

// randHex returns n random bytes as hex — unit-name entropy without a
// dependency.
func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// Fall back to time+pid uniqueness; unit names only need to not
		// collide within the manager's lifetime.
		return strconv.FormatInt(int64(os.Getpid())<<32|int64(n), 36)
	}
	return fmt.Sprintf("%x", b)
}
