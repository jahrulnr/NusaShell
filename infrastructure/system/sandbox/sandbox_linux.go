//go:build linux

package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"

	"github.com/landlock-lsm/go-landlock/landlock"
	llsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
)

// landlockABI reports the kernel's Landlock ABI version. It is a package
// variable so tests can stand in for a kernel without Landlock.
var landlockABI = func() (int, error) {
	return llsyscall.LandlockGetABIVersion()
}

// Probe reports what this host can enforce.
func Probe() Capabilities {
	abi, err := landlockABI()
	if err != nil {
		return Capabilities{Reason: fmt.Sprintf("landlock ABI probe failed: %v", err)}
	}
	if abi < 1 {
		return Capabilities{Reason: "the kernel reports Landlock ABI 0: no Landlock support"}
	}
	if !seccompSupported() {
		return Capabilities{Reason: "no socket filter for " + runtime.GOARCH}
	}
	return Capabilities{
		Available:       true,
		Backend:         "landlock",
		ABI:             abi,
		NetworkConfined: abi >= 4,
	}
}

// Main is the `nusashell sandbox-exec` entry point. It reads PolicyEnv,
// applies the policy to this process, removes PolicyEnv from the
// environment, resolves name on PATH, and replaces itself with the
// command. It returns only on failure.
func Main(args []string) error {
	if len(args) == 0 {
		return errors.New("sandbox: no command given")
	}
	raw := os.Getenv(PolicyEnv)
	if raw == "" {
		return fmt.Errorf("sandbox: %s is not set", PolicyEnv)
	}
	var policy Policy
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		return fmt.Errorf("sandbox: cannot read the policy: %w", err)
	}
	if err := validatePolicy(policy); err != nil {
		return err
	}
	abi, err := landlockABI()
	if err != nil {
		return fmt.Errorf("sandbox: landlock ABI probe failed: %w", err)
	}
	if abi < 1 {
		return errors.New("sandbox: the kernel reports Landlock ABI 0: refusing to run unconfined")
	}

	// /proc/self resolves to this process's pid directory, which the
	// exec'd command keeps: it may inspect itself, never its siblings.
	selfProc, err := os.Readlink("/proc/self")
	if err != nil {
		return fmt.Errorf("sandbox: cannot resolve /proc/self: %w", err)
	}
	rules, err := pathRules(policy, "/proc/"+selfProc)
	if err != nil {
		return err
	}
	cfg := landlock.V5.BestEffort()
	if err := cfg.RestrictPaths(rules...); err != nil {
		return fmt.Errorf("sandbox: cannot restrict the filesystem: %w", err)
	}
	if abi >= 4 {
		ports := policy.ConnectPorts
		if ports == nil {
			ports = []int{80, 443}
		}
		var net []landlock.Rule
		for _, port := range ports {
			net = append(net, landlock.ConnectTCP(uint16(port)))
		}
		if err := cfg.RestrictNet(net...); err != nil {
			return fmt.Errorf("sandbox: cannot restrict the network: %w", err)
		}
	}
	// Landlock ABI 6 adds the scoped restrictions — signals and abstract
	// Unix sockets reach only a domain at least as privileged — which is
	// what stops a confined command signalling or socket-pairing with a
	// process outside it. BestEffort makes it a no-op below ABI 6.
	if err := landlock.V11.BestEffort().RestrictScoped(); err != nil {
		return fmt.Errorf("sandbox: cannot restrict IPC scopes: %w", err)
	}
	// The seccomp filter of ADR-0019 §2: no AF_UNIX socket(2), no
	// io_uring_setup, no foreign-arch calls. Landlock cannot see
	// connect(2) on a Unix socket file, so this is the layer that keeps
	// /var/run/docker.sock and the user's systemd out of reach.
	if err := installSocketFilter(); err != nil {
		return err
	}

	// The policy has done its job; the command must not see it.
	os.Unsetenv(PolicyEnv)
	name := args[0]
	path, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("sandbox: %s: %w", name, err)
	}
	return syscall.Exec(path, append([]string{name}, args[1:]...), os.Environ())
}

// CanRead reports whether a policy naming path in ReadOnly can be honored
// on this host (ADR-0019 §7).
func CanRead(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// The filesystem rules of ADR-0019 §2: the system trees read-only, the
// device files a command needs writable, and the policy's own paths —
// ReadOnly entries as file or directory, ReadWrite entries as directories.
// /proc is granted only as the amended §2 lists it: the system-wide files,
// /proc/sys, and the sandbox-exec child's own pid directory (selfProc),
// because a whole-/proc grant would expose every same-uid process's
// environ and cmdline. Paths missing on the host are skipped by
// IgnoreIfMissing.
var (
	roSystemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/opt", "/sys", "/dev"}
	// roEtcTargets are the /etc files that are often symlinks out of /etc: a
	// rule on the link grants the file it names. systemd-resolved, for one,
	// keeps resolv.conf under /run, and without it no name resolves.
	roEtcTargets  = []string{"/etc/resolv.conf"}
	roProcFiles   = []string{"/proc/cpuinfo", "/proc/meminfo", "/proc/stat", "/proc/loadavg", "/proc/uptime", "/proc/version", "/proc/filesystems"}
	rwSystemFiles = []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/tty", "/dev/random", "/dev/urandom"}
	rwSystemDirs  = []string{"/dev/pts", "/dev/shm"}
)

func pathRules(p Policy, selfProc string) ([]landlock.Rule, error) {
	roDirs := append(append([]string{}, roSystemDirs...), "/proc/sys", selfProc)
	var roFiles, rwDirs []string
	roFiles = append(roFiles, roProcFiles...)
	roFiles = append(roFiles, roEtcTargets...)
	rwFiles := append([]string{}, rwSystemFiles...)
	rwDirs = append(rwDirs, rwSystemDirs...)
	rwDirs = append(rwDirs, p.ReadWrite...)
	for _, path := range p.ReadOnly {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("sandbox: cannot stat %s: %w", path, err)
		}
		if info.IsDir() {
			roDirs = append(roDirs, path)
		} else {
			roFiles = append(roFiles, path)
		}
	}
	var rules []landlock.Rule
	if len(roDirs) > 0 {
		rules = append(rules, landlock.RODirs(roDirs...).IgnoreIfMissing())
	}
	if len(roFiles) > 0 {
		rules = append(rules, landlock.ROFiles(roFiles...).IgnoreIfMissing())
	}
	if len(rwFiles) > 0 {
		rules = append(rules, landlock.RWFiles(rwFiles...).IgnoreIfMissing())
	}
	if len(rwDirs) > 0 {
		rules = append(rules, landlock.RWDirs(rwDirs...).IgnoreIfMissing())
	}
	return rules, nil
}
