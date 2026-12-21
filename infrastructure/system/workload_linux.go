//go:build linux

package system

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// WorkloadSlice is shared by NusaShell workloads in one systemd user manager.
const WorkloadSlice = "nusashellworkloads.slice"

// Workload scope mechanics: transient systemd --user scopes inside a
// shared CPU-capped slice, each carrying a cgroup v2 memory limit. The
// scope's main process is the workload itself — systemd-run execs it —
// so pid, process groups, stdio, cwd, env and signal semantics pass
// through unchanged. Manager vocabulary (systemd-run, systemctl,
// memory.events) stays inside this file.

// ScopeArgv wraps argv in a transient user scope inside slice, enforcing
// memoryMax bytes of memory with swap disabled and a group OOM kill — a
// workload that exceeds its budget is killed by the kernel OOM killer
// instead of thrashing in swap. unit must be a valid transient unit name;
// --collect garbage-collects the unit once it dies.
func ScopeArgv(slice, unit string, memoryMax int64, argv []string) []string {
	return append([]string{
		"systemd-run", "--user", "--scope",
		"--slice=" + slice,
		"--unit=" + unit + ".scope",
		"--collect", "--quiet",
		"-p", "MemoryMax=" + strconv.FormatInt(memoryMax, 10),
		"-p", "MemorySwapMax=0",
		"-p", "OOMPolicy=kill",
		"--",
	}, argv...)
}

// scopeExecTimeout bounds every user-manager call — a wedged bus must
// not stall a workload's exit path, which reads these results inline.
const scopeExecTimeout = 10 * time.Second

// ProbeWorkloadScope configures a shared CPU cap when the operator has not set
// one and checks the actual cgroup limits through the workload launch path.
func ProbeWorkloadScope(slice string) error {
	out, code, err := scopeExec("systemctl", "--user", "show", "--property=CPUQuotaPerSecUSec", "--value", slice)
	if err != nil {
		return fmt.Errorf("read CPU quota for %s: %w", slice, err)
	}
	if code != 0 {
		return fmt.Errorf("read CPU quota for %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
	}
	quota := strings.TrimSpace(string(out))
	if quota == "" || quota == "infinity" {
		// systemd expresses CPUQuota as a percentage of one logical CPU.
		quota = strconv.Itoa(runtime.NumCPU()*50) + "%"
		out, code, err = scopeExec("systemctl", "--user", "set-property", "--runtime", slice, "CPUQuota="+quota)
		if err != nil {
			return fmt.Errorf("set CPU quota for %s: %w", slice, err)
		}
		if code != 0 {
			return fmt.Errorf("set CPU quota for %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
		}
	}
	// A setting accepted by the manager is not proof the controllers were
	// delegated. Check the parent CPU quota and the scope's own memory cap.
	const capBytes = 16 << 20
	const probe = `
IFS=: read -r hierarchy controllers cgroup < /proc/self/cgroup || exit 1
parent=${cgroup%/*}
if [ "$hierarchy" != 0 ] || [ "${parent##*/}" != "$1" ]; then
    echo 'workload is not in its cgroup v2 slice' >&2
    exit 1
fi
if ! IFS=' ' read -r quota period < "/sys/fs/cgroup$parent/cpu.max" || [ "$quota" = max ] || [ -z "$quota" ]; then
    echo 'workload slice has no effective CPU quota; check CPU controller delegation' >&2
    exit 1
fi
if ! IFS= read -r limit < "/sys/fs/cgroup$cgroup/memory.max" || [ "$limit" != "$2" ]; then
    echo 'workload scope has no effective memory limit; check memory controller delegation' >&2
    exit 1
fi
`
	unit := "nswork-probe-" + randHex(6)
	argv := ScopeArgv(slice, unit, capBytes, []string{"/bin/sh", "-c", probe, "probe", slice, strconv.Itoa(capBytes)})
	out, code, err = scopeExec(argv[0], argv[1:]...)
	if err != nil {
		return fmt.Errorf("launch workload scope in %s: %w", slice, err)
	}
	if code != 0 {
		return fmt.Errorf("probe workload scope in %s (exit %d): %s", slice, code, strings.TrimSpace(string(out)))
	}
	return nil
}

// ScopeCgroup resolves a live scope unit's cgroup path —
// "/user.slice/.../nusashellworkloads.slice/nswork-x.scope" — by walking the user manager's
// cgroupfs subtree for the unit's directory. The filesystem is the same
// source memory.events is read from, and it appears with the scope
// rather than after a bus round-trip, so resolution keeps pace with
// fast-lived workloads. It answers "" while the scope has not appeared
// or is already gone.
func ScopeCgroup(unit string) (string, error) {
	return unitCgroup(unit + ".scope")
}

// SliceCgroup resolves a live slice unit's cgroup path with the same
// cgroupfs walk ScopeCgroup does, matched on the slice's unit name. A
// slice outlives the scopes placed in it, so its memory.events stays
// readable after a workload dies — the per-lease OOM record.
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

// ScopeStop asks the user manager to stop a scope unit — the reap path
// for a workload whose owner is gone. Best-effort by contract: callers
// ignore the error.
func ScopeStop(unit string) {
	_, _, _ = scopeExec("systemctl", "--user", "stop", unit+".scope")
}

// StartSlice realizes a slice unit ahead of the scopes placed in it. An
// empty slice persists until stopped — that is what lets a lease read
// the slice's memory.events after its scope has died.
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

// SliceStop asks the user manager to stop a slice unit — the reap path
// for a lease's per-lease slice once its events are read. Unlike
// ScopeStop it reports failure so the caller can log a leaked slice.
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

// MemoryEvents reads the memory.events counters of a cgroup — the only
// authoritative record of an OOM kill. cgroup is the path ScopeCgroup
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

// HostMemoryBytes reports MemTotal — the aggregate budget's base.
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
