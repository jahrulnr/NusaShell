// Package workload supervises local child processes inside one shared
// memory boundary and a shared CPU budget. One Supervisor serves every
// launch path — exec, exec sessions, owner shells, agent terminals and
// agent processes — so the kernel bounds their total memory without
// including the NusaShell server. On Linux the boundary is transient
// systemd --user scopes when a user manager answers (per-lease child
// slices of a per-instance slice inside the shared workload slice — the
// lease slice outlives its scope, so its memory.events stays readable as
// the OOM record), and NusaShell's own cgroup v2 tree when none does;
// Windows enrolls each process in nested Job Objects.
//
// The domain rule (mode, the out-of-memory policy) lives in
// infrastructure/domain/service; the host mechanics (systemd-run
// scopes, cgroup memory.events, Job Objects) live in
// infrastructure/system. This package is the lease lifecycle between
// them: launch, watch a surviving workload for kernel OOM kills,
// confirm the outcome, release.
package workload

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// scopeResolveInterval paces cgroup resolution retries — the slice's
// directory appears in cgroupfs within milliseconds of launch, so a
// fast cadence keeps resolution ahead of even quick workloads.
const scopeResolveInterval = 5 * time.Millisecond

// survivesPollInterval paces the survives watcher's memory.events
// re-reads — once a second, since a workload that keeps running needs no
// tighter cadence. A var, not a const, so tests can shrink it.
var survivesPollInterval = time.Second

// scopeEventsTimeout bounds the post-exit memory.events read on the
// lease's slice. The slice's cgroup persists until Finish stops it, so
// the read succeeds on the first attempt in practice; the bound only
// covers cgroupfs resolution lag.
const scopeEventsTimeout = 2 * time.Second

const (
	// autoMemoryFraction is the share of host RAM all workloads may use
	// together when terminal.memory.max is left automatic (0).
	autoMemoryFraction = 0.8
	// fallbackMemoryBytes sizes the total cap when an automatic limit
	// meets an unreadable host-memory probe, so the kernel still gets a
	// finite boundary instead of a zero-byte one.
	fallbackMemoryBytes = 2 << 30
)

// hostBackend is the platform mechanism's host surface — probed once at
// construction with the resolved total memory cap.
type hostBackend interface {
	// Probe applies the total memory cap and the CPU bound, then
	// verifies the host enforces both.
	Probe(memoryMax int64) error
	// HostMemory is the base of the automatic total cap — MemTotal in bytes.
	HostMemory() int64
}

// nativeBackend is a hostBackend that enrolls each launched process in
// the workload boundary itself — Windows Job Objects suspend, assign,
// resume.
type nativeBackend interface {
	hostBackend
	// Start launches cmd inside the boundary and returns the stop that
	// reaps its descendants. start performs the launch itself, for a
	// process os/exec cannot create.
	Start(cmd *exec.Cmd, start func() error) (stop func(), err error)
}

// scopeBackend is the linux platform mechanism the supervisor drives —
// transient systemd scopes over infrastructure/system's scope verbs, or
// NusaShell's own cgroup v2 tree where no user manager answers; tests
// substitute a fake. Every lease gets its own cgroup that outlives its
// process: its memory.events is the lease's OOM record.
type scopeBackend interface {
	hostBackend
	// Argv wraps a workload argv in its launch inside the lease's
	// boundary, with the lease's OOM policy.
	Argv(unit string, oom dservice.WorkloadOOM, argv []string) []string
	// EnsureSlice realizes the lease's boundary — the slice unit, or the
	// lease cgroup — with swap disabled and the OOM policy, before the
	// launch.
	EnsureSlice(unit string, oom dservice.WorkloadOOM) error
	// SliceCgroup resolves the lease's cgroup path; "" while it is not
	// yet visible or already gone.
	SliceCgroup(unit string) (string, error)
	// Events reads a cgroup's oom_kill and oom_group_kill counters —
	// the only authoritative OOM-kill record.
	Events(cgroup string) (oomKill, oomGroupKill uint64, err error)
	// AllowSwap lifts the lease's swap limit.
	AllowSwap(unit string) error
	// PreferOOMKill makes the kernel choose pid before the server when
	// the host runs out.
	PreferOOMKill(pid int) error
	// StopSlice ends the lease's boundary once its events are read; an
	// error means the boundary may have leaked.
	StopSlice(unit string) error
	// Release stops the instance slice with everything still in it and
	// drops its memory cap, or removes the instance's cgroup tree.
	Release() error
	// RuntimeDir is the user runtime dir systemd-run --user resolves
	// the bus through, injected into scrubbed workload environments at
	// launch time; "" when the boundary needs no environment variable.
	RuntimeDir() string
}

// Supervisor owns the workload memory policy for one process. New
// returns nil on platforms without workload isolation — callers then
// launch unwrapped, exactly the pre-boundary behavior. On linux and
// windows it always returns a supervisor: mode hard, or unavailable
// with launches refused.
type Supervisor struct {
	log       *slog.Logger
	backend   hostBackend
	memoryMax int64
	mode      dservice.WorkloadMode
	probeErr  error
	block     *dservice.WorkloadBlock // the diagnosis while unavailable

	mu     sync.Mutex
	leases map[*Lease]struct{}
	closed bool
	// lastProbe is when the boundary was last probed; an unavailable host
	// is probed again on the next Lease call or Check again, but never
	// more often than recheckInterval. Guarded by mu.
	lastProbe time.Time
	// recheckMu serializes probes so two callers asking at once run one.
	recheckMu sync.Mutex
	// sliceReleased marks that Close already stopped the instance slice —
	// finishes after it skip the per-lease slice teardown their slice no
	// longer needs.
	sliceReleased atomic.Bool
}

// New probes the host once and returns the process's workload
// supervisor. memoryMax bounds the total memory all workloads may use
// together — zero derives it from host memory (autoMemoryFraction of
// RAM); instance distinguishes this install's slice so two NusaShell
// installs never share a cap. A nil return means this platform has no
// workload boundary and callers must not consult one.
func New(memoryMax int64, instance string, log *slog.Logger) *Supervisor {
	return newSupervisor(newPlatformBackend(instance), memoryMax, log)
}

// newSupervisor is New with the platform backend injected, so tests can
// drive a scratch slice or a fake.
func newSupervisor(backend hostBackend, memoryMax int64, log *slog.Logger) *Supervisor {
	if log == nil {
		log = slog.Default()
	}
	if backend == nil {
		return nil
	}
	if memoryMax <= 0 {
		memoryMax = int64(float64(backend.HostMemory()) * autoMemoryFraction)
		if memoryMax <= 0 {
			log.Warn("host memory unknown — using the fallback total memory cap",
				"memory_max", fallbackMemoryBytes)
			memoryMax = fallbackMemoryBytes
		}
	}
	s := &Supervisor{
		log:       log,
		backend:   backend,
		memoryMax: memoryMax,
		mode:      dservice.WorkloadHard,
		leases:    map[*Lease]struct{}{},
	}
	s.probeOnce()
	return s
}

// recheckInterval is the least time between two probes of an unavailable
// host: a repeated Lease call, a terminal list read, or Check again asks
// again, but not in a tight loop — a probe launches a scope. A var so
// tests can shrink it.
var recheckInterval = 3 * time.Second

// probeOnce runs the host's boundary probe and records its verdict, mode
// and diagnosis together. The caller holds no lock: probeOnce takes mu to
// publish the result.
func (s *Supervisor) probeOnce() {
	// A zero-value supervisor (tests build one to read a refusal) has no
	// backend to probe: the boundary is unavailable, nothing more.
	var err error = dservice.ErrWorkloadUnavailable
	if s.backend != nil {
		err = s.backend.Probe(s.memoryMax)
	}
	block := blockOf(err)
	log := s.log
	if log == nil {
		log = slog.Default()
	}
	s.mu.Lock()
	prev := s.block
	s.lastProbe = time.Now()
	s.probeErr = err
	if block != nil {
		s.mode = dservice.WorkloadUnavailable
		s.block = block
		s.mu.Unlock()
		// An unavailable host is probed again on every list read and Lease
		// call; only a new diagnosis is worth a line — a recheck that finds
		// the same one stays quiet.
		if prev == nil || prev.Code != block.Code || prev.Message != block.Message {
			attrs := []any{"memory_max", s.memoryMax, "code", string(block.Code), "error", err}
			// A diagnosis that names a cause the sentence does not carry
			// (the cgroup error behind a container or bare-host block)
			// keeps it in the log line for whoever debugs the host.
			var be *dservice.WorkloadBlockError
			if errors.As(err, &be) && be.Cause != nil {
				attrs = append(attrs, "cause", be.Cause)
			}
			log.Warn("workload isolation unavailable — supervised workloads will be refused", attrs...)
		}
		return
	}
	recovered := s.block != nil
	s.mode = dservice.WorkloadHard
	s.block = nil
	s.mu.Unlock()
	if recovered {
		log.Info("workload isolation recovered", "mode", string(dservice.WorkloadHard),
			"memory_max", s.memoryMax)
		return
	}
	log.Info("workload isolation", "mode", string(dservice.WorkloadHard),
		"memory_max", s.memoryMax)
}

// blockOf is the diagnosis an error carries: the block a probe or preflight
// named, or the failure as "other" — a plain sentence naming the cause.
func blockOf(err error) *dservice.WorkloadBlock {
	if err == nil {
		return nil
	}
	if b := dservice.BlockedBy(err); b != nil {
		return b
	}
	return &dservice.WorkloadBlock{
		Code:    dservice.WorkloadBlockOther,
		Message: "NusaShell could not set up limits for supervised workloads on this host: " + err.Error(),
	}
}

// Blocked answers the host's diagnosis while the workload boundary is
// unavailable — nil when local workloads run, and nil on a nil supervisor.
func (s *Supervisor) Blocked() *dservice.WorkloadBlock {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode == dservice.WorkloadHard || s.block == nil {
		return nil
	}
	block := *s.block
	block.Commands = append([]string(nil), s.block.Commands...)
	return &block
}

// Recheck probes an unavailable host again, at most once every
// recheckInterval — the "check again" a terminal read, a Lease call, or
// the WebUI's own refresh runs. A host that was fixed recovers without a
// server restart. A hard host is not probed again.
func (s *Supervisor) Recheck() {
	if s == nil {
		return
	}
	s.recheckMu.Lock()
	defer s.recheckMu.Unlock()
	s.mu.Lock()
	skip := s.closed || s.mode == dservice.WorkloadHard || time.Since(s.lastProbe) < recheckInterval
	s.mu.Unlock()
	if skip {
		return
	}
	s.probeOnce()
}

// Mode reports the effective isolation mode.
func (s *Supervisor) Mode() dservice.WorkloadMode {
	if s == nil {
		return ""
	}
	return s.mode
}

var defaultSupervisor atomic.Pointer[Supervisor]

// SetDefault installs s as the process-wide supervisor that paths which
// cannot take an injected one (shell.Local) consult. Nil is a no-op.
func SetDefault(s *Supervisor) {
	if s != nil {
		defaultSupervisor.Store(s)
	}
}

// Default returns the process-wide supervisor, or nil when none was
// installed (non-serve commands, tests, non-linux builds).
func Default() *Supervisor { return defaultSupervisor.Load() }

// Lease returns one workload's boundary handle under the oom policy the
// caller names. A nil supervisor answers a nil lease — the caller's
// unwrapped legacy path. Mode unavailable refuses with an error naming
// the cause.
func (s *Supervisor) Lease(oom dservice.WorkloadOOM) (*Lease, error) {
	if s == nil {
		return nil, nil
	}
	// An unavailable host is asked again — a boundary fixed since the last
	// probe recovers here, rate-limited so a burst of launches pays one
	// probe. Unavailable still refuses: the block names the cause.
	s.Recheck()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("%w: workload supervisor is shut down", dservice.ErrWorkloadUnavailable)
	}
	if s.mode != dservice.WorkloadHard {
		block := dservice.WorkloadBlock{Code: dservice.WorkloadBlockOther, Message: "supervised workloads are unavailable on this host"}
		if s.block != nil {
			block = *s.block
			block.Commands = append([]string(nil), s.block.Commands...)
		}
		return nil, &dservice.WorkloadBlockError{Block: block}
	}
	l := &Lease{
		sup:      s,
		unit:     newUnitName(),
		oom:      oom,
		done:     make(chan struct{}),
		pollDone: make(chan struct{}),
	}
	s.leases[l] = struct{}{}
	return l, nil
}

// Close stops every live scope and refuses new leases. On linux it first
// releases the instance slice — everything still inside dies with it and
// its memory cap drops — then finishes the leases, which skip the
// per-lease slice teardown their gone slice no longer needs. Process
// death already ends a scope; this is the backstop for a workload whose
// owner is gone at shutdown. Idempotent; nil-safe.
func (s *Supervisor) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	leases := make([]*Lease, 0, len(s.leases))
	for l := range s.leases {
		leases = append(leases, l)
	}
	s.mu.Unlock()
	if s.mode == dservice.WorkloadHard {
		if b, ok := s.backend.(scopeBackend); ok {
			err := b.Release()
			s.sliceReleased.Store(true)
			if err != nil {
				s.log.Warn("workload instance slice release failed", "error", err)
			}
		}
	}
	for _, l := range leases {
		l.finish(nil)
	}
}

// Lease is one workload's memory boundary. Obtain one from
// Supervisor.Lease; every method is nil-safe so call sites stay uniform
// whether or not a supervisor is installed.
type Lease struct {
	sup  *Supervisor
	unit string
	oom  dservice.WorkloadOOM

	done     chan struct{}
	pollDone chan struct{}

	finishOnce sync.Once
	started    atomic.Bool

	// startMu serializes launch and finish — a Start in flight and a
	// Finish (or Close's finish) cannot interleave.
	startMu    sync.Mutex
	finished   bool
	launched   bool
	nativeStop func()
	sliceReady bool

	// killed is Finish's answer, written inside finishOnce so repeat
	// calls return the same verdict.
	killed bool

	// command and pid name the workload in OOM warnings — the program
	// name only, never its arguments, which may carry secrets.
	command string
	pid     int

	// seenOOM is the lease slice's oom_kill count the survives watcher
	// last reported — Finish compares its final read against it.
	seenOOM atomic.Uint64
}

// Start launches cmd inside the lease's boundary. A nil lease starts it
// directly on platforms without native workload isolation.
func (l *Lease) Start(cmd *exec.Cmd) error { return l.StartWith(cmd, cmd.Start) }

// StartWith is Start with the launch itself done by start, for a process
// os/exec cannot create: start must create the process cmd describes, with
// its creation flags, and set cmd.Process.
func (l *Lease) StartWith(cmd *exec.Cmd, start func() error) error {
	if l == nil {
		return start()
	}
	l.startMu.Lock()
	defer l.startMu.Unlock()
	if l.finished {
		return fmt.Errorf("%w: workload lease already finished", dservice.ErrWorkloadUnavailable)
	}
	if l.launched {
		return fmt.Errorf("%w: workload lease already started", dservice.ErrWorkloadUnavailable)
	}
	l.launched = true
	l.command = workloadName(cmd)
	switch b := l.sup.backend.(type) {
	case nativeBackend:
		var err error
		l.nativeStop, err = b.Start(cmd, start)
		if err == nil {
			l.pid = cmd.Process.Pid
		}
		return err
	case scopeBackend:
		if err := b.EnsureSlice(l.unit, l.oom); err != nil {
			return fmt.Errorf("workload boundary for %s: %w", l.unit, err)
		}
		l.sliceReady = true
		l.applyScope(cmd, b)
		if err := start(); err != nil {
			return err
		}
		l.pid = cmd.Process.Pid
		// Children inherit the score, so the whole workload outranks
		// the server in the kernel's next victim choice. A failure only
		// weakens the preference — it does not fail the launch.
		if err := b.PreferOOMKill(l.pid); err != nil {
			l.sup.log.Warn("workload oom_score_adj adjust failed",
				"pid", l.pid, "error", err)
		}
		l.startEventsWatch(b)
		return nil
	default:
		return dservice.ErrWorkloadUnavailable
	}
}

// workloadName is the program name a workload OOM warning carries —
// never its arguments, which may hold secrets.
func workloadName(cmd *exec.Cmd) string {
	if cmd.Path != "" {
		return filepath.Base(cmd.Path)
	}
	if len(cmd.Args) > 0 {
		return filepath.Base(cmd.Args[0])
	}
	return ""
}

// applyScope rewrites cmd to launch inside the lease's boundary — the
// scope prefix or the workload-exec helper, with the lease's OOM policy
// — and gives it the user-bus environment systemd-run --user needs,
// read from the backend at launch time: XDG_RUNTIME_DIR is set and the
// session bus address naming that same bus is removed, so the workload
// cannot move itself into a scope of its own; the own-cgroup boundary
// injects nothing. exec.Cmd runs Path, not Args[0], so both are set:
// Path resolves the launcher, Args carries the full wrapped argv.
func (l *Lease) applyScope(cmd *exec.Cmd, b scopeBackend) {
	argv := b.Argv(l.unit, l.oom, cmd.Args)
	if path, err := system.LookPath(argv[0]); err == nil {
		cmd.Path = path
	} else {
		cmd.Path = argv[0]
	}
	cmd.Args = argv
	cmd.Env = userBusEnv(cmd.Env, b.RuntimeDir())
}

// startEventsWatch begins the survives watch: a once-a-second read of
// the lease slice's oom_kill so a kernel kill inside a workload that
// keeps running is still reported. EndsWhole workloads need no watch —
// the kernel ends them with their scope, and Finish's one read is the
// record.
func (l *Lease) startEventsWatch(b scopeBackend) {
	if l.oom != dservice.WorkloadSurvives {
		return
	}
	if !l.started.CompareAndSwap(false, true) {
		return
	}
	go l.watch(b)
}

// Finish ends the watch, reads the lease slice's oom counters once —
// the slice outlives the scope, so the read is authoritative — lifts
// swap so leftover tmpfs charges can drain, stops the slice, and
// forgets the lease. It returns whether the kernel OOM killer ended
// this workload: for WorkloadEndsWhole any recorded kill; for
// WorkloadSurvives a kill the watcher had not yet seen paired with a
// SIGKILL exit of the main process. waitErr is the error cmd.Wait
// returned; callers with no wait result pass nil. Idempotent; nil lease
// returns false.
func (l *Lease) Finish(waitErr error) bool { return l.finish(waitErr) }

func (l *Lease) finish(waitErr error) bool {
	if l == nil {
		return false
	}
	l.finishOnce.Do(func() {
		l.startMu.Lock()
		l.finished = true
		sliceReady := l.sliceReady
		if l.nativeStop != nil {
			l.nativeStop()
		}
		watching := l.started.Load()
		if watching {
			close(l.done)
		}
		l.startMu.Unlock()
		if watching {
			<-l.pollDone
		}
		// The slice outlives the scope, so its memory.events still holds
		// the kill record — read it, lift swap, then stop the slice so
		// no unit leaks. Once Close released the instance slice all of
		// this is moot: the lease forgets itself and reports no kill.
		if b, ok := l.sup.backend.(scopeBackend); ok && sliceReady && !l.sup.sliceReleased.Load() {
			oomKill, oomGroupKill, eventsOK := l.confirmSliceEvents(b)
			// Files a finished command left in a tmpfs such as /tmp stay
			// charged to its dead cgroup, and with swap still forbidden
			// there the kernel can never move them out, so they
			// permanently use up the total and the next command is
			// killed for them.
			if err := b.AllowSwap(l.unit); err != nil && !l.sup.sliceReleased.Load() {
				l.sup.log.Warn("workload slice swap lift failed",
					"unit", l.unit, "error", err)
			}
			if err := b.StopSlice(l.unit); err != nil && !l.sup.sliceReleased.Load() {
				l.sup.log.Warn("workload slice stop failed — the slice may leak",
					"unit", l.unit, "error", err)
			}
			switch l.oom {
			case dservice.WorkloadSurvives:
				// A kill the watcher already reported is not the lease's
				// outcome; only a kill landing between its last read and
				// this one can be — and only when it took the main process.
				if eventsOK && oomKill > l.seenOOM.Load() {
					if endedBySIGKILL(waitErr) {
						l.killed = true
					} else {
						l.sup.log.Warn("out of memory: the kernel killed a process inside a workload",
							"command", l.command, "pid", l.pid)
					}
				}
			default:
				l.killed = eventsOK && (oomKill > 0 || oomGroupKill > 0)
			}
		}
		l.sup.mu.Lock()
		delete(l.sup.leases, l)
		l.sup.mu.Unlock()
	})
	return l.killed
}

// watch is the survives watcher: it resolves the lease slice's cgroup,
// then re-reads oom_kill once a second until the lease finishes. Each
// increase is a kernel kill inside a workload that keeps running — a
// warning, never the lease's outcome.
func (l *Lease) watch(b scopeBackend) {
	defer close(l.pollDone)
	// The slice registers asynchronously after systemd start — a fast
	// command can finish before the first lookup lands, so retry until
	// the lease ends rather than giving up on the first miss.
	var cgroup string
	for cgroup == "" {
		var err error
		cgroup, err = b.SliceCgroup(l.unit)
		if err != nil {
			l.sup.log.Debug("workload slice cgroup lookup failed", "unit", l.unit, "error", err)
		}
		if cgroup != "" {
			break
		}
		select {
		case <-l.done:
			return
		case <-time.After(scopeResolveInterval):
		}
	}
	tick := time.NewTicker(survivesPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-tick.C:
		}
		oomKill, _, err := b.Events(cgroup)
		if err != nil {
			continue // unreadable is "unknown", not "no kill"
		}
		if prev := l.seenOOM.Load(); oomKill > prev {
			l.seenOOM.Store(oomKill)
			l.sup.log.Warn("out of memory: the kernel killed a process inside a workload",
				"command", l.command, "pid", l.pid)
		}
	}
}

// confirmSliceEvents is Finish's authoritative OOM read: the scope has
// exited and the slice's memory.events still counts its kill, so the
// read retries only until the cgroup resolves — never a fixed sleep. It
// answers the counters and whether
// the read succeeded — a miss is "unknown", never "no kill".
func (l *Lease) confirmSliceEvents(b scopeBackend) (oomKill, oomGroupKill uint64, ok bool) {
	deadline := time.Now().Add(scopeEventsTimeout)
	for {
		cg, err := b.SliceCgroup(l.unit)
		if err == nil && cg != "" {
			k, g, evErr := b.Events(cg)
			if evErr == nil {
				return k, g, true
			}
		}
		if !time.Now().Before(deadline) {
			l.sup.log.Debug("workload slice events unreadable — OOM kill unconfirmed",
				"unit", l.unit)
			return 0, 0, false
		}
		time.Sleep(scopeResolveInterval)
	}
}

// endedBySIGKILL reports whether waitErr is a process exit caused by
// SIGKILL — the survives policy's proof that the kernel, not a signal
// sender, ended the workload's main process.
func endedBySIGKILL(waitErr error) bool {
	exitErr, ok := errors.AsType[*exec.ExitError](waitErr)
	if !ok {
		return false
	}
	status, ok := exitErr.ProcessState.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGKILL
}

// userBusEnv is the environment of a workload launched into a systemd user
// scope. systemd-run finds the user manager through XDG_RUNTIME_DIR. The
// command must not get DBUS_SESSION_BUS_ADDRESS for that same bus: Chrome
// reads the variable, asks the manager for a scope of its own, and leaves
// the workload's limits and cleanup. Other D-Bus clients find the bus
// through XDG_RUNTIME_DIR. An address that names another bus is kept.
func userBusEnv(env []string, dir string) []string {
	if dir == "" {
		return env
	}
	base := env
	if base == nil {
		base = system.LoginEnviron(os.Environ())
	}
	ownBus := "unix:path=" + dir + "/bus"
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if address, ok := strings.CutPrefix(kv, "DBUS_SESSION_BUS_ADDRESS="); ok &&
			(address == ownBus || strings.HasPrefix(address, ownBus+",")) {
			continue
		}
		out = append(out, kv)
	}
	return setEnv(out, "XDG_RUNTIME_DIR", dir)
}

// setEnv replaces key's value or appends it; exec env is last-wins.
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

// newUnitName mints a unique transient scope name.
func newUnitName() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("nswork-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("nswork-%s-%x", strconv.FormatInt(time.Now().UnixNano(), 36), b)
}
