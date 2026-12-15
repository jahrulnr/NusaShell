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
	"strconv"
	"strings"
	"time"
)

// Workload scope mechanics: transient systemd --user scopes carrying a
// cgroup v2 memory limit. The scope's main process is the workload
// itself — systemd-run execs it — so pid, process groups, stdio, cwd,
// env and signal semantics pass through unchanged. Manager vocabulary
// (systemd-run, systemctl, memory.events) stays inside this file.

// ScopeArgv wraps argv in a transient user scope enforcing memoryMax
// bytes of memory with swap disabled and a group OOM kill — a workload
// that exceeds its budget is killed by the kernel OOM killer instead of
// thrashing in swap. unit must be a valid transient unit name; --collect
// garbage-collects the unit once it dies.
func ScopeArgv(unit string, memoryMax int64, argv []string) []string {
	return append([]string{
		"systemd-run", "--user", "--scope",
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

// ProbeWorkloadScope verifies the user manager accepts a transient scope
// carrying memory properties — the same call every launch makes.
func ProbeWorkloadScope() error {
	unit := "nswork-probe-" + randHex(6)
	argv := ScopeArgv(unit, 1<<20, []string{"/bin/true"})
	ctx, cancel := context.WithTimeout(context.Background(), scopeExecTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = scopeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemd-run --user --scope failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ScopeCgroup resolves a live scope unit's cgroup path —
// "/user.slice/.../nswork-x.scope" — by walking the user manager's
// cgroupfs subtree for the unit's directory. The filesystem is the same
// source memory.events is read from, and it appears with the scope
// rather than after a bus round-trip, so resolution keeps pace with
// fast-lived workloads. It answers "" while the scope has not appeared
// or is already gone.
func ScopeCgroup(unit string) (string, error) {
	uid := os.Getuid()
	root := fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/user@%d.service", uid, uid)
	if _, err := os.Stat(root); err != nil {
		return "", nil
	}
	var found string
	name := unit + ".scope"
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

// MemoryEvents reads the memory.events counters of a cgroup — the only
// authoritative record of an OOM kill. cgroup is the path ScopeCgroup
// returned; the file exists only while the cgroup does, so a miss means
// "unknown", never "no kill happened".
func MemoryEvents(cgroup string) (oomKill, oomGroupKill uint64, err error) {
	raw, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", cgroup, "memory.events"))
	if err != nil {
		return 0, 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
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
	for _, line := range strings.Split(string(raw), "\n") {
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
