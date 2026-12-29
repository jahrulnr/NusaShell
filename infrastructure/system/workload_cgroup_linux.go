//go:build linux

package system

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Workload cgroup v2 backend: where no systemd user manager answers,
// NusaShell builds the same boundary itself through cgroupfs (#503).
// The shared nusashellworkloads cgroup carries half the usable CPUs, the
// per-instance cgroup under it carries the total memory cap every lease
// shares, and each lease is its own cgroup with swap disabled and the OOM
// policy set. A workload joins its lease cgroup through the hidden
// `nusashell workload-exec` helper — systemd-run played that role.
const (
	// workloadsCgroup holds every instance's workload cgroups under the
	// base; two NusaShell instances share it, each under its own instance
	// cgroup. WorkloadCoreCgroup (workload_core.go) is the sibling that
	// holds this host's own processes.
	workloadsCgroup = "nusashellworkloads"
)

// helperPath is how every workload launch goes through NusaShell itself:
// the parent's binary, so a server replaced on disk by an update still
// launches workloads with the binary it was started from.
const helperPath = "/proc/self/exe"

// probeEnv marks the process Setup's probe launches. A binary that does not
// handle workload-exec would run its own main there, reach Setup again and
// launch itself without end; Setup refuses when it finds the mark.
const probeEnv = "NUSASHELL_WORKLOAD_PROBE"

// WorkloadExecArgv wraps a workload argv in the hidden workload-exec
// helper: the helper moves itself into dir's cgroup and then execs argv
// unchanged. It is the one place the helper's argv is spelled out — the
// lease launch and the setup probe both use it.
func WorkloadExecArgv(dir string, argv []string) []string {
	return append([]string{helperPath, "workload-exec", dir, "--"}, argv...)
}

// WorkloadCgroup is the host's own cgroup v2 tree behind that backend.
// The fields are paths and probes so tests drive a scratch tree instead
// of the host's /sys/fs/cgroup.
type WorkloadCgroup struct {
	cgroupRoot string // /sys/fs/cgroup
	// selfCgroup is the unified hierarchy path of this process — the 0::
	// line of /proc/self/cgroup; "" re-reads it.
	selfCgroup string
	// systemdBooted is whether /run/systemd/system exists: systemd owns
	// every cgroup it did not delegate there.
	systemdBooted bool
	// openrcBooted is whether OpenRC booted this machine: OpenRC then owns
	// every cgroup, and only the one it gave the NusaShell service may be
	// used (openrcServiceCgroup).
	openrcBooted bool
}

// NewWorkloadCgroup answers this host's own-cgroup backend: the cgroup v2
// mount, this process's cgroup, and whether systemd or OpenRC booted the
// host.
func NewWorkloadCgroup() WorkloadCgroup {
	w := WorkloadCgroup{cgroupRoot: "/sys/fs/cgroup", selfCgroup: readSelfCgroup(), openrcBooted: openrcBooted()}
	if _, err := os.Stat("/run/systemd/system"); err == nil {
		w.systemdBooted = true
	}
	return w
}

// root is the cgroup v2 mount the backend works from.
func (w WorkloadCgroup) root() string {
	if w.cgroupRoot == "" {
		return "/sys/fs/cgroup"
	}
	return w.cgroupRoot
}

// readSelfCgroup answers the 0::<path> line of /proc/self/cgroup — the
// unified hierarchy's path for this process. "" means the host has no
// unified hierarchy entry (cgroup v1) or the file is unreadable.
func readSelfCgroup() string {
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, "0::"); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

// base answers the cgroup directory this backend works under: this
// process's cgroup, or its parent when the process already sits inside
// nusashellcore — a restarted server, or one whose parent was moved
// there. An error means the host offers no cgroup v2 tree to work in:
// the unified mount is missing (v1 or hybrid), or this process has no
// unified cgroup path.
func (w WorkloadCgroup) base() (string, error) {
	root := w.root()
	if _, err := os.Stat(filepath.Join(root, "cgroup.controllers")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", cgroupUnusable{err: fmt.Errorf("no cgroup v2 hierarchy at %s", root)}
		}
		return "", err
	}
	self := w.selfCgroup
	if self == "" {
		self = readSelfCgroup()
	}
	if self == "" {
		return "", cgroupUnusable{err: errors.New("this process has no cgroup v2 path in /proc/self/cgroup")}
	}
	base := filepath.Join(root, strings.TrimPrefix(basePath(self), "/"))
	info, err := os.Stat(base)
	if err != nil {
		return "", cgroupUnusable{err: fmt.Errorf("this process's cgroup %s: %w", base, err)}
	}
	if !info.IsDir() {
		return "", cgroupUnusable{err: fmt.Errorf("this process's cgroup %s is not a directory", base)}
	}
	return base, nil
}

// basePath turns this process's cgroup path — the 0:: line of
// /proc/self/cgroup — into the base cgroup the backend works under: the
// path itself, or its parent when the process already sits inside
// nusashellcore. The answer keeps the leading slash ("/openrc.nusashell",
// "/" for the real root cgroup); base() and the OpenRC rule both read it.
func basePath(self string) string {
	trimmed := strings.Trim(strings.TrimSpace(self), "/")
	if trimmed == "" {
		return "/"
	}
	dirs := strings.Split(trimmed, "/")
	if dirs[len(dirs)-1] == WorkloadCoreCgroup {
		dirs = dirs[:len(dirs)-1]
	}
	if len(dirs) == 0 {
		return "/"
	}
	return "/" + strings.Join(dirs, "/")
}

// openrcCgroupAllowed reports whether a base cgroup path is the one OpenRC
// gave the NusaShell service. On a machine OpenRC booted no other cgroup
// may be used — OpenRC owns them all (openrc.sshd for sshd and the login
// shells it starts, openrc.<other> for another service, the root and
// /openrc for OpenRC itself). Both the preflight refusal and the "serve
// install" note read this one rule.
func openrcCgroupAllowed(base string) bool {
	return base == "/"+openrcServiceCgroup
}

// selfCgroupOrHost answers this process's cgroup path: the configured one,
// or the host's 0:: line when it is empty.
func (w WorkloadCgroup) selfCgroupOrHost() string {
	if w.selfCgroup != "" {
		return w.selfCgroup
	}
	return readSelfCgroup()
}

// Preflight is the cheap, no-write check that this backend can work here:
// cgroup v2 mounted, this process's cgroup a domain whose controllers
// hold cpu and memory, its control files writable, and — on a host
// systemd booted — the base carrying a delegation mark, because systemd
// owns every cgroup it did not delegate. On a host OpenRC booted only the
// cgroup OpenRC gave the NusaShell service (openrcServiceCgroup) may be
// used: OpenRC owns every other one. The real root cgroup has no
// cgroup.type file and the kernel exempts it from the rules below.
func (w WorkloadCgroup) Preflight() error {
	base, err := w.base()
	if err != nil {
		return err
	}
	if w.openrcBooted && !openrcCgroupAllowed(basePath(w.selfCgroupOrHost())) {
		return cgroupUnusable{err: fmt.Errorf("OpenRC owns cgroup %s, and only its NusaShell service may be used", base)}
	}
	raw, err := os.ReadFile(filepath.Join(base, "cgroup.type"))
	switch {
	case err == nil:
		if t := strings.TrimSpace(string(raw)); t != "domain" {
			return cgroupUnusable{err: fmt.Errorf("this process's cgroup %s is a %q cgroup, not a domain", base, t)}
		}
	case !errors.Is(err, os.ErrNotExist):
		return cgroupUnusable{err: fmt.Errorf("read cgroup.type of %s: %w", base, err)}
	}
	raw, err = os.ReadFile(filepath.Join(base, "cgroup.controllers"))
	if err != nil {
		return cgroupUnusable{err: fmt.Errorf("read cgroup.controllers of %s: %w", base, err)}
	}
	controllers := strings.Fields(string(raw))
	for _, want := range []string{"cpu", "memory"} {
		if !slices.Contains(controllers, want) {
			return cgroupUnusable{err: fmt.Errorf("this process's cgroup %s was not given the %s controller", base, want)}
		}
	}
	if err := unix.Access(base, unix.W_OK|unix.X_OK); err != nil {
		return cgroupUnusable{err: fmt.Errorf("cgroup %s is not writable: %w", base, err)}
	}
	for _, name := range []string{"cgroup.procs", "cgroup.subtree_control"} {
		path := filepath.Join(base, name)
		// EROFS from a read-only cgroupfs is "not writable" too, which
		// access(2) reports as its own error.
		if err := unix.Access(path, unix.W_OK); err != nil {
			return cgroupUnusable{err: fmt.Errorf("%s is not writable: %w", path, err)}
		}
	}
	if w.systemdBooted && !hasDelegateMark(base) {
		return cgroupUnusable{err: fmt.Errorf("systemd owns cgroup %s and did not delegate it (no user.delegate mark)", base)}
	}
	return nil
}

// hasDelegateMark reports whether base carries the delegation mark a
// delegating manager or an administrator puts on a delegated subtree.
func hasDelegateMark(base string) bool {
	buf := make([]byte, 16)
	for _, name := range []string{"user.delegate", "trusted.delegate"} {
		n, err := unix.Getxattr(base, name, buf)
		if err == nil && strings.TrimSpace(string(buf[:n])) == "1" {
			return true
		}
	}
	return false
}

// Setup builds the backend's cgroups under the base and proves them:
// nusashellcore holds this host's own processes so the base's
// subtree_control can take the controllers, nusashellworkloads carries
// half of the usable CPUs, and the instance cgroup carries the total
// memory cap every lease shares. Setup is idempotent — an existing tree
// is reused — and ends with a probe launch through the same lease and
// helper path the workloads use, reading the cgroup the kernel reports
// for it. Two NusaShell instances share nusashellworkloads, each under
// its own instance cgroup.
func (w WorkloadCgroup) Setup(instance string, memoryMax int64) error {
	if os.Getenv(probeEnv) != "" {
		return errors.New("this binary does not handle workload-exec")
	}
	if err := w.Preflight(); err != nil {
		return err
	}
	base, err := w.base()
	if err != nil {
		return err
	}
	// The real root cgroup has no cgroup.type file and the kernel exempts
	// it from the no-internal-process rule: nothing is moved there.
	_, typeErr := os.Stat(filepath.Join(base, "cgroup.type"))
	realRoot := errors.Is(typeErr, os.ErrNotExist)
	core := filepath.Join(base, WorkloadCoreCgroup)
	var retry func() error
	if !realRoot {
		if err := os.MkdirAll(core, 0o755); err != nil {
			return err
		}
		// Emptying the base is what enables its controllers: cgroup v2's
		// no-internal-process rule. Its processes move into nusashellcore.
		if err := evacuate(base, core); err != nil {
			return err
		}
		retry = func() error { return evacuate(base, core) }
	}
	if err := enableControllers(base, []string{"cpu", "memory"}, retry); err != nil {
		return err
	}
	workloads := filepath.Join(base, workloadsCgroup)
	cpuMax := w.cpuMaxLine(base)
	if err := createAndWrite(workloads, "cpu.max", cpuMax); err != nil {
		return err
	}
	if got, err := readCgroupFile(filepath.Join(workloads, "cpu.max")); err != nil {
		return err
	} else if got != cpuMax {
		return fmt.Errorf("cpu.max of %s reads %q after writing %q: the CPU limit is not enforced", workloads, got, cpuMax)
	}
	if err := enableControllers(workloads, []string{"memory"}, nil); err != nil {
		return err
	}
	inst := filepath.Join(workloads, instance)
	// memory.max has page granularity — the kernel rounds what is written
	// down — so the value written here is the page-rounded cap the read
	// back compares against.
	page := int64(os.Getpagesize())
	if memoryMax < page {
		return fmt.Errorf("memory cap %d is below one page (%d)", memoryMax, page)
	}
	memoryMax -= memoryMax % page
	wantMem := strconv.FormatInt(memoryMax, 10)
	if err := createAndWrite(inst, "memory.max", wantMem); err != nil {
		return err
	}
	if got, err := readCgroupFile(filepath.Join(inst, "memory.max")); err != nil {
		return err
	} else if got != wantMem {
		return fmt.Errorf("memory.max of %s reads %q after writing %q: the memory cap is not enforced", inst, got, wantMem)
	}
	if err := enableControllers(inst, []string{"memory"}, nil); err != nil {
		return err
	}
	return w.probeLease(inst)
}

// createAndWrite makes dir and writes name=value into it right away —
// the smaller the gap between the two, the smaller the window in which
// another instance's release could remove the shared parent again. An
// ENOENT on that write (the shared parent vanished between the mkdir and
// the write) remakes the tree and tries again, bounded.
func createAndWrite(dir, name, value string) error {
	var err error
	for range 3 {
		if err = os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(dir, name), []byte(value), 0); err == nil {
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return err
}

// readCgroupFile reads a single-value cgroup file.
func readCgroupFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

// evacuate moves every process of dir into into, until dir is empty — a
// bounded number of rounds, so a process that outruns the move ends the
// loop with an error rather than spinning. A pid of 0 in cgroup.procs is
// an error: the file never names pid 0, so it is not what we think.
func evacuate(dir, into string) error {
	const rounds = 8
	target := filepath.Join(into, "cgroup.procs")
	empty := func(raw string) bool { return len(strings.Fields(raw)) == 0 }
	var raw []byte
	for range rounds {
		var err error
		if raw, err = os.ReadFile(filepath.Join(dir, "cgroup.procs")); err != nil {
			return err
		}
		if empty(string(raw)) {
			return nil
		}
		for pid := range strings.FieldsSeq(string(raw)) {
			if pid == "0" {
				return fmt.Errorf("cgroup.procs of %s lists pid 0", dir)
			}
			if err := os.WriteFile(target, []byte(pid), 0); err != nil && !errors.Is(err, syscall.ESRCH) {
				return err
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "cgroup.procs")); err == nil && empty(string(raw)) {
		return nil
	}
	return fmt.Errorf("cgroup %s still has processes after %d move rounds", dir, rounds)
}

// enableControllers turns controllers on for dir's children by writing
// "+name" into cgroup.subtree_control, then reads the file back: the
// kernel accepts a write it then ignores when the controller cannot be
// taken, so only the read back proves it. EBUSY is a process sitting in
// dir (the no-internal-process rule) — busy retries the escape the
// caller gave, bounded.
func enableControllers(dir string, controllers []string, busyRetry func() error) error {
	want := make([]string, 0, len(controllers))
	for _, c := range controllers {
		want = append(want, "+"+c)
	}
	line := strings.Join(want, " ")
	const attempts = 4
	var last error
	for attempt := range attempts {
		err := os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte(line), 0)
		if err == nil {
			raw, rerr := os.ReadFile(filepath.Join(dir, "cgroup.subtree_control"))
			if rerr != nil {
				return rerr
			}
			have := strings.Fields(string(raw))
			for _, c := range controllers {
				if !slices.Contains(have, c) {
					return fmt.Errorf("cgroup.subtree_control of %s reads %q after enabling %s: the controller is not delegated", dir, strings.TrimSpace(string(raw)), c)
				}
			}
			return nil
		}
		if errors.Is(err, syscall.EBUSY) && busyRetry != nil && attempt < attempts-1 {
			last = err
			if rerr := busyRetry(); rerr != nil {
				return rerr
			}
			continue
		}
		return err
	}
	return last
}

// usableCPUs answers how much CPU the tree grants this process: the
// machine's CPU count, lowered to the smallest quota/period among the
// cpu.max files from base up to the cgroup root — a host inside a
// "150000 100000" container is sized at 1.5 CPUs.
func (w WorkloadCgroup) usableCPUs(base string) float64 {
	usable := float64(runtime.NumCPU())
	for dir := base; ; {
		if got, err := readCgroupFile(filepath.Join(dir, "cpu.max")); err == nil {
			if fields := strings.Fields(got); len(fields) == 2 && fields[0] != "max" {
				quota, qerr := strconv.ParseFloat(fields[0], 64)
				period, perr := strconv.ParseFloat(fields[1], 64)
				if qerr == nil && perr == nil && quota > 0 && period > 0 {
					usable = min(usable, quota/period)
				}
			}
		}
		if dir == w.root() {
			return usable
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return usable
		}
		dir = parent
	}
}

// cpuMaxLine is the half-of-usable-CPUs quota line nusashellworkloads
// carries: "<quota> 100000", in whole microseconds, floored at the
// kernel's 1ms minimum. A fractional CPU budget is kept — 1.5 CPUs leave
// half of one, 75000.
func (w WorkloadCgroup) cpuMaxLine(base string) string {
	quota := int64(math.Round(w.usableCPUs(base) / 2 * 100000))
	if quota < 1000 {
		quota = 1000
	}
	return strconv.FormatInt(quota, 10) + " 100000"
}

// MemoryBase answers the base of the automatic total memory cap on this
// backend: MemTotal, lowered by the smallest numeric memory.max from base
// up to the cgroup root — a container's limit is the memory the host
// really has. Only this backend uses it; systemd mode keeps
// HostMemoryBytes.
func (w WorkloadCgroup) MemoryBase() int64 {
	base, err := w.base()
	if err != nil {
		return HostMemoryBytes()
	}
	total := HostMemoryBytes()
	for dir := base; ; {
		if got, err := readCgroupFile(filepath.Join(dir, "memory.max")); err == nil && got != "max" && got != "" {
			if n, nerr := strconv.ParseInt(got, 10, 64); nerr == nil && n > 0 && (total <= 0 || n < total) {
				total = n
			}
		}
		if dir == w.root() {
			return total
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return total
		}
		dir = parent
	}
}

// LeaseRoot answers this instance's cgroup directory under
// nusashellworkloads.
func (w WorkloadCgroup) LeaseRoot(instance string) (string, error) {
	base, err := w.base()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, workloadsCgroup, instance), nil
}

// EnsureLease creates one lease's cgroup and applies its policy: swap
// disabled, so a workload's memory stays inside the instance cap (a
// kernel without swap accounting has no memory.swap.max, and nothing can
// swap there), and the OOM policy — memory.oom.group 1 ends the whole
// workload, 0 only the process the kernel picked.
func (w WorkloadCgroup) EnsureLease(dir string, oom dservice.WorkloadOOM) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeIfPresent(filepath.Join(dir, "memory.swap.max"), "0"); err != nil {
		return err
	}
	group := "0"
	if oom != dservice.WorkloadSurvives {
		group = "1"
	}
	return os.WriteFile(filepath.Join(dir, "memory.oom.group"), []byte(group), 0)
}

// AllowLeaseSwap lifts a lease's swap limit so the pages it still holds
// can move to swap — the lift Finish writes before the lease's cgroup goes.
func (w WorkloadCgroup) AllowLeaseSwap(dir string) error {
	return writeIfPresent(filepath.Join(dir, "memory.swap.max"), "max")
}

// writeIfPresent writes value to path and ignores a missing file: a
// kernel without swap accounting has no memory.swap.max.
func writeIfPresent(path, value string) error {
	if err := os.WriteFile(path, []byte(value), 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// StopLease ends every process in a lease's cgroup and removes its
// cgroup tree — a command may have created nested cgroups of its own.
// cgroup.kill takes the whole subtree at once where the kernel has it
// (5.14+); older kernels get SIGKILL for every pid the cgroup.procs
// files still list. The removal retries EBUSY for up to two seconds while
// the kernel reaps the processes. A lease already gone is success.
func (w WorkloadCgroup) StopLease(dir string) error {
	if err := killCgroupTree(dir); err != nil {
		return err
	}
	return removeCgroupTree(dir)
}

// killCgroupTree kills everything inside dir's cgroup subtree.
func killCgroupTree(dir string) error {
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	err := os.WriteFile(filepath.Join(dir, "cgroup.kill"), []byte("1"), 0)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Kernel before 5.14: no cgroup.kill — signal every pid left in the
	// subtree and, bounded, wait for them to go.
	for range 40 {
		pids := subtreePids(dir)
		if len(pids) == 0 {
			return nil
		}
		for _, pid := range pids {
			if pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pids := subtreePids(dir); len(pids) > 0 {
		return fmt.Errorf("cgroup %s still lists %d process(es) after SIGKILL", dir, len(pids))
	}
	return nil
}

// subtreePids reads every pid listed by the cgroup.procs files in dir's
// subtree. The files are the kernel's live view, so a pid that exited
// between the read and the signal simply costs one ESRCH.
func subtreePids(dir string) []int {
	var pids []int
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "cgroup.procs" {
			return nil
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		for field := range strings.FieldsSeq(string(raw)) {
			if pid, perr := strconv.Atoi(field); perr == nil && pid > 0 {
				pids = append(pids, pid)
			}
		}
		return nil
	})
	return pids
}

// removeCgroupTree removes dir and every cgroup below it depth-first,
// retrying EBUSY for up to two seconds: EBUSY is a process still being
// reaped after the kill, or a nested cgroup still holding one.
func removeCgroupTree(top string) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := rmdirTree(top)
		if err == nil || errors.Is(err, syscall.ENOENT) {
			return nil
		}
		if !errors.Is(err, syscall.EBUSY) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// rmdirTree removes the cgroup directories below top depth-first, then
// top itself.
func rmdirTree(top string) error {
	entries, err := os.ReadDir(top)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		child := filepath.Join(top, e.Name())
		if err := rmdirTree(child); err != nil {
			return err
		}
		if err := syscall.Rmdir(child); err != nil && !errors.Is(err, syscall.ENOENT) {
			return err
		}
	}
	return syscall.Rmdir(top)
}

// Release removes one instance's cgroups — killing anything still inside
// — and then tries to remove nusashellworkloads itself: another instance
// may still hold it, which is ENOTEMPTY or EBUSY, not a failure. The
// base's settings and nusashellcore stay: they are the server's own and
// shared with every restart.
func (w WorkloadCgroup) Release(instance string) error {
	root, err := w.LeaseRoot(instance)
	if err != nil {
		return err
	}
	if err := killCgroupTree(root); err != nil {
		return err
	}
	if err := removeCgroupTree(root); err != nil {
		return err
	}
	if err := syscall.Rmdir(filepath.Dir(root)); err != nil &&
		!errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EBUSY) && !errors.Is(err, syscall.ENOENT) {
		return err
	}
	return nil
}

// CgroupPath answers dir as a kernel cgroup path — relative to the cgroup
// root with a leading slash, the form /proc/self/cgroup prints and
// memory.events is read through.
func (w WorkloadCgroup) CgroupPath(dir string) (string, error) {
	rel, err := filepath.Rel(w.root(), dir)
	if err != nil {
		return "", err
	}
	if rel == "." || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%s is not inside the cgroup root %s", dir, w.root())
	}
	return "/" + filepath.ToSlash(rel), nil
}

// Events reads a cgroup's memory.events counters through this backend's
// root — the OOM-kill record, read at the lease's own cgroup.
func (w WorkloadCgroup) Events(cgroup string) (uint64, uint64, error) {
	return memoryEventsAt(w.root(), cgroup)
}

// probeLease launches /bin/sh through the same helper path a lease uses
// and reads the cgroup the kernel reports for it, then removes the
// lease: the writes into the control files are only accepted, never
// proof they apply.
func (w WorkloadCgroup) probeLease(inst string) error {
	dir := filepath.Join(inst, "nswork-probe-"+randHex(6))
	if err := w.EnsureLease(dir, dservice.WorkloadEndsWhole); err != nil {
		return err
	}
	defer func() { _ = w.StopLease(dir) }()
	want, err := w.CgroupPath(dir)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	argv := WorkloadExecArgv(dir, []string{"/bin/sh", "-c", "cat /proc/self/cgroup"})
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), probeEnv+"=1")
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("probe launch in %s failed: %w (%s)", dir, err, strings.TrimSpace(out.String()))
	}
	got := ""
	for line := range strings.SplitSeq(out.String(), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			got = rest
		}
	}
	if got != want {
		return fmt.Errorf("probe launch landed in cgroup %q, want %q", got, want)
	}
	return nil
}

// RunWorkloadExec is the hidden `nusashell workload-exec <cgroup-dir> --
// <argv…>` command: the helper every workload launch starts as. It moves
// itself into the lease's cgroup — writing "0" into cgroup.procs means
// the writer — and replaces itself with argv, keeping argv and
// environment byte for byte. A helper exists because joining a cgroup v2
// after fork and before exec needs a program of our own: CLONE_INTO_CGROUP
// is refused where Docker's seccomp profile answers ENOSYS to clone3, and
// a shell wrapper would mangle environment entries it cannot re-express.
func RunWorkloadExec(args []string) error {
	if len(args) == 0 || args[0] == "" {
		return errors.New("workload-exec needs a cgroup directory")
	}
	dir, argv := args[0], args[1:]
	if len(argv) > 0 && argv[0] == "--" {
		argv = argv[1:]
	}
	if len(argv) == 0 {
		return errors.New("workload-exec needs a command")
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte("0"), 0); err != nil {
		return fmt.Errorf("join cgroup %s: %w", dir, err)
	}
	path, err := LookPathInEnv(argv[0], os.Environ())
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

// cgroupUnusable marks a refusal that comes from the host's cgroup setup
// rather than from NusaShell's own logic: a permission, a read-only
// cgroupfs, or a controller the process was not given. Those are the
// refusals the diagnosis names as container_cgroup or no_user_manager.
type cgroupUnusable struct{ err error }

func (e cgroupUnusable) Error() string { return e.err.Error() }
func (e cgroupUnusable) Unwrap() error { return e.err }

// cgroupUnusableCause reports whether err is the host's cgroup setup
// refusing: a permission or a read-only cgroupfs. Preflight wraps every
// missing-file or busy refusal it diagnoses itself, so a later ENOENT
// (no /bin/sh, say) or EBUSY is not the host's cgroup setup talking — it
// must reach the owner as an unnamed failure with its real text.
func cgroupUnusableCause(err error) bool {
	var u cgroupUnusable
	if errors.As(err, &u) {
		return true
	}
	for _, want := range []error{syscall.EACCES, syscall.EPERM, syscall.EROFS} {
		if errors.Is(err, want) {
			return true
		}
	}
	return errors.Is(err, os.ErrPermission)
}

// WorkloadCgroupBlock is the diagnosis an own-cgroup failure carries on a
// host without a user manager: a host-caused refusal is the container's
// cgroup setup (container_cgroup) inside a container, and a bare host
// without a usable user manager or cgroup tree otherwise
// (no_user_manager). Anything else — a value the read back did not
// match, a launch that failed — answers nil and stays an unnamed error
// ("other").
func WorkloadCgroupBlock(err error) *dservice.WorkloadBlock {
	return hostWorkloadFacts().cgroupBlock(err)
}

// cgroupBlock is WorkloadCgroupBlock over these facts, so tests name the
// container and bare-host diagnoses without a container.
func (f workloadHostFacts) cgroupBlock(err error) *dservice.WorkloadBlock {
	if err == nil || !cgroupUnusableCause(err) {
		return nil
	}
	return f.blockFor(f.cgroupBlockCode())
}
