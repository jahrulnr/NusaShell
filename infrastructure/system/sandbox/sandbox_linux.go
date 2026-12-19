//go:build linux

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	return Capabilities{
		Available:       true,
		Backend:         "landlock",
		ABI:             abi,
		NetworkConfined: abi >= 4,
	}
}

// Command returns a command that runs name with args under policy. self is
// the NusaShell binary; the command starts as `self sandbox-exec -- name
// args...`. It returns ErrUnavailable when Probe reports the host cannot
// confine, and an error wrapping ErrPolicy for a relative path or a policy
// with no ReadWrite directory. It never returns an unconfined command.
func Command(ctx context.Context, self string, policy Policy, name string, args ...string) (*exec.Cmd, error) {
	if err := validatePolicy(policy); err != nil {
		return nil, err
	}
	if !Probe().Available {
		return nil, ErrUnavailable
	}
	env, err := childEnv(policy)
	if err != nil {
		return nil, err
	}
	argv := append([]string{"sandbox-exec", "--", name}, args...)
	cmd := exec.CommandContext(ctx, self, argv...)
	cmd.Env = env
	return cmd, nil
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

	// The policy has done its job; the command must not see it.
	os.Unsetenv(PolicyEnv)
	name := args[0]
	path, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("sandbox: %s: %w", name, err)
	}
	return syscall.Exec(path, append([]string{name}, args[1:]...), os.Environ())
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
	roSystemDirs  = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/opt", "/sys", "/dev"}
	roProcFiles   = []string{"/proc/cpuinfo", "/proc/meminfo", "/proc/stat", "/proc/loadavg", "/proc/uptime", "/proc/version", "/proc/filesystems"}
	rwSystemFiles = []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/tty", "/dev/random", "/dev/urandom"}
	rwSystemDirs  = []string{"/dev/pts", "/dev/shm"}
)

func pathRules(p Policy, selfProc string) ([]landlock.Rule, error) {
	roDirs := append(append([]string{}, roSystemDirs...), "/proc/sys", selfProc)
	var roFiles, rwDirs []string
	roFiles = append(roFiles, roProcFiles...)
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
