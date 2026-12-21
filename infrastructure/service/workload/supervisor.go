// Package workload supervises local child processes inside per-job
// memory boundaries and a shared CPU budget. One Supervisor serves every
// launch path — exec, exec sessions, owner shells, agent terminals and
// agent processes — so the kernel enforces the limits without including
// the NusaShell server. Linux scopes live in per-lease child slices of a
// shared systemd user slice — the slice outlives its scope, so its
// memory.events stays readable as the OOM record; Windows enrolls each
// process in nested Job Objects.
//
// The domain rule (mode, limits, slot admission) lives in
// infrastructure/domain/service; the host mechanics (systemd-run scopes,
// cgroup memory.events, Job Objects) live in infrastructure/system. This
// package is the lease lifecycle between them: admit, wrap the launch,
// watch for a memory-limit kill while it runs, confirm or clear it,
// release.
package workload

import (
	"crypto/rand"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// scopeResolveInterval paces cgroup resolution retries — the scope's
// directory appears in cgroupfs within milliseconds of launch, so a
// fast cadence keeps resolution ahead of even quick workloads.
const scopeResolveInterval = 5 * time.Millisecond

// eventsPollInterval paces memory.events re-reads on a live scope. An
// OOM kill removes the whole cgroup within milliseconds, so reads run
// near-continuously: each read is a few microseconds and a scope lives
// orders of magnitude longer.
const eventsPollInterval = time.Millisecond

// scopeEventsTimeout bounds the post-exit memory.events read on the
// lease's slice. The slice's cgroup persists until Finish stops it, so
// the read succeeds on the first attempt in practice; the bound only
// covers cgroupfs resolution lag.
const scopeEventsTimeout = 2 * time.Second

const (
	// autoPerJobFraction is the share of host RAM one workload may reach
	// when terminal.memory.per_job_max is left automatic (0) — the hard
	// cap, swap excluded.
	autoPerJobFraction = 0.8
	// fallbackPerJobBytes sizes the hard cap when an automatic limit meets
	// an unreadable host-memory probe, so the kernel still gets a finite
	// boundary instead of a zero-byte one.
	fallbackPerJobBytes = 2 << 30
)

// hostBackend is the platform mechanism's host surface — probed once at
// construction, then read for the automatic per-job cap's memory base.
type hostBackend interface {
	// Probe verifies the host can apply the workload's CPU and memory bounds.
	Probe() error
	// HostMemory is the base of the automatic per-job cap — MemTotal in bytes.
	HostMemory() int64
}

// nativeBackend is a hostBackend that enrolls each launched process in the
// workload boundary itself — Windows Job Objects suspend, assign, resume.
type nativeBackend interface {
	hostBackend
	// Start launches cmd inside the boundary and returns the stop that
	// reaps its descendants.
	Start(cmd *exec.Cmd, perJob int64) (stop func(), err error)
}

// scopeBackend is the linux platform mechanism the supervisor drives —
// transient systemd scopes over infrastructure/system's scope verbs; tests
// substitute a fake. Every scope runs inside a per-lease child slice
// that outlives it: the slice's memory.events is the lease's OOM record.
type scopeBackend interface {
	hostBackend
	// Argv wraps a workload argv in its scope launch inside the lease's slice.
	Argv(unit string, memoryMax int64, argv []string) []string
	// EnsureSlice realizes the lease's slice unit before the scope launch.
	EnsureSlice(unit string) error
	// SliceCgroup resolves the lease slice's cgroup path; "" while it is
	// not yet visible or already gone.
	SliceCgroup(unit string) (string, error)
	// Events reads a cgroup's oom_kill and oom_group_kill counters —
	// the only authoritative OOM-kill record.
	Events(cgroup string) (oomKill, oomGroupKill uint64, err error)
	// Stop asks the manager to stop a scope unit; best-effort.
	Stop(unit string)
	// StopSlice asks the manager to stop the lease's slice unit once its
	// events are read; an error means the slice may have leaked.
	StopSlice(unit string) error
	// RuntimeDir is the user runtime dir systemd-run --user resolves
	// the bus through; injected into scrubbed workload environments.
	RuntimeDir() string
}

// Supervisor owns the workload memory policy for one process. New
// returns nil on platforms without workload isolation — callers then
// launch unwrapped, exactly the pre-boundary behavior. On linux and
// windows it always returns a supervisor: mode hard, or unavailable
// with launches refused.
type Supervisor struct {
	log        *slog.Logger
	backend    hostBackend
	limits     dservice.WorkloadLimits
	budget     *dservice.WorkloadBudget
	mode       dservice.WorkloadMode
	probeErr   error
	runtimeDir string

	mu     sync.Mutex
	leases map[*Lease]struct{}
	closed bool
}

// New probes the host once and returns the process's workload
// supervisor. perJobBytes caps one workload — zero derives it from host
// memory (autoPerJobFraction of RAM); maxWorkloads bounds how many may be
// live at once. A nil return means this platform has no workload boundary
// and callers must not consult one.
func New(perJobBytes int64, maxWorkloads int, log *slog.Logger) *Supervisor {
	return newSupervisor(newPlatformBackend(), perJobBytes, maxWorkloads, log)
}

// newSupervisor is New with the platform backend injected, so tests can
// drive a scratch slice or a fake.
func newSupervisor(backend hostBackend, perJobBytes int64, maxWorkloads int, log *slog.Logger) *Supervisor {
	if log == nil {
		log = slog.Default()
	}
	if backend == nil {
		return nil
	}
	perJob := perJobBytes
	if perJob <= 0 {
		perJob = int64(float64(backend.HostMemory()) * autoPerJobFraction)
		if perJob <= 0 {
			log.Warn("host memory unknown — using the fallback per-job memory cap",
				"per_job", fallbackPerJobBytes)
			perJob = fallbackPerJobBytes
		}
	}
	limits := dservice.WorkloadLimits{PerJob: perJob, MaxWorkloads: maxWorkloads}
	s := &Supervisor{
		log:     log,
		backend: backend,
		limits:  limits,
		budget:  dservice.NewWorkloadBudget(maxWorkloads),
		mode:    dservice.WorkloadHard,
		leases:  map[*Lease]struct{}{},
	}
	if b, ok := backend.(scopeBackend); ok {
		s.runtimeDir = b.RuntimeDir()
	}
	if err := backend.Probe(); err != nil {
		s.mode = dservice.WorkloadUnavailable
		s.probeErr = err
		log.Warn("workload isolation unavailable — local workloads will be refused",
			"per_job", perJob, "error", err)
	} else {
		log.Info("workload isolation", "mode", string(dservice.WorkloadHard),
			"per_job", perJob, "max_workloads", maxWorkloads)
	}
	return s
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

// Lease admits one workload under the memory budget and returns its
// boundary handle. A nil supervisor answers a nil lease — the caller's
// unwrapped legacy path. Mode unavailable and every workload slot taken
// refuse with errors naming the cause.
func (s *Supervisor) Lease() (*Lease, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("%w: workload supervisor is shut down", dservice.ErrWorkloadUnavailable)
	}
	if s.mode != dservice.WorkloadHard {
		return nil, fmt.Errorf("%w: %v", dservice.ErrWorkloadUnavailable, s.probeErr)
	}
	if err := s.budget.Admit(); err != nil {
		return nil, fmt.Errorf("%w: %d workloads live (max %d), per-job memory cap %d bytes",
			dservice.ErrWorkloadBudgetExhausted, s.budget.Used(), s.limits.MaxWorkloads, s.limits.PerJob)
	}
	l := &Lease{
		sup:      s,
		unit:     newUnitName(),
		perJob:   s.limits.PerJob,
		done:     make(chan struct{}),
		pollDone: make(chan struct{}),
	}
	s.leases[l] = struct{}{}
	return l, nil
}

// Close stops every live scope and refuses new leases. Process death
// already ends a scope; this is the backstop for a workload whose owner
// is gone at shutdown.
func (s *Supervisor) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	leases := make([]*Lease, 0, len(s.leases))
	for l := range s.leases {
		leases = append(leases, l)
	}
	s.mu.Unlock()
	for _, l := range leases {
		l.finish(true)
	}
}

// Lease is one workload's memory boundary. Obtain one from
// Supervisor.Lease; every method is nil-safe so call sites stay uniform
// whether or not a supervisor is installed.
type Lease struct {
	sup    *Supervisor
	unit   string
	perJob int64

	done     chan struct{}
	pollDone chan struct{}

	finishOnce sync.Once
	started    atomic.Bool

	// startMu serializes launch and finish — a Start in flight and a
	// Finish (or Close's finish(true)) cannot interleave.
	startMu    sync.Mutex
	finished   bool
	launched   bool
	nativeStop func()
	sliceReady bool

	mu      sync.Mutex
	oomSeen bool
}

// Start launches cmd inside the lease's boundary. A nil lease starts it
// directly on platforms without native workload isolation.
func (l *Lease) Start(cmd *exec.Cmd) error {
	if l == nil {
		return cmd.Start()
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
	switch b := l.sup.backend.(type) {
	case nativeBackend:
		var err error
		l.nativeStop, err = b.Start(cmd, l.perJob)
		return err
	case scopeBackend:
		if err := b.EnsureSlice(l.unit); err != nil {
			return fmt.Errorf("workload slice for %s: %w", l.unit, err)
		}
		l.sliceReady = true
		l.applyScope(cmd, b)
		if err := cmd.Start(); err != nil {
			return err
		}
		l.startScopeWatch(b)
		return nil
	default:
		return dservice.ErrWorkloadUnavailable
	}
}

// applyScope rewrites cmd to launch inside the scope — the systemd-run
// prefix, the memory properties, and the user-bus environment variable
// systemd-run --user needs. exec.Cmd runs Path, not Args[0], so both are
// set: Path resolves the launcher, Args carries the full wrapped argv.
func (l *Lease) applyScope(cmd *exec.Cmd, b scopeBackend) {
	argv := b.Argv(l.unit, l.perJob, cmd.Args)
	if path, err := exec.LookPath(argv[0]); err == nil {
		cmd.Path = path
	} else {
		cmd.Path = argv[0]
	}
	cmd.Args = argv
	cmd.Env = withRuntimeDir(cmd.Env, l.sup.runtimeDir)
}

// startScopeWatch begins watching the scope's memory.events. Call once,
// right after cmd.Start succeeds.
func (l *Lease) startScopeWatch(b scopeBackend) {
	if !l.started.CompareAndSwap(false, true) {
		return
	}
	go l.poll(b)
}

// Finish ends the watch, confirms or clears a memory-limit kill from
// the lease slice's oom counters, stops the slice, releases the workload
// slot and forgets the lease. It returns whether the kernel OOM killer
// is confirmed to have killed this workload — never inferred from a
// signal. Idempotent; nil lease returns false. Call after cmd.Wait, or
// after a failed Start.
func (l *Lease) Finish() bool { return l.finish(false) }

func (l *Lease) finish(stop bool) bool {
	if l == nil {
		return false
	}
	l.finishOnce.Do(func() {
		l.startMu.Lock()
		l.finished = true
		sliceReady := l.sliceReady
		if stop {
			if b, ok := l.sup.backend.(scopeBackend); ok {
				b.Stop(l.unit)
			}
		}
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
		// the kill record — read it, then stop the slice so no unit leaks.
		if b, ok := l.sup.backend.(scopeBackend); ok && sliceReady {
			l.confirmSliceEvents(b)
			if err := b.StopSlice(l.unit); err != nil {
				l.sup.log.Warn("workload slice stop failed — the slice may leak",
					"unit", l.unit, "error", err)
			}
		}
		l.sup.mu.Lock()
		delete(l.sup.leases, l)
		l.sup.mu.Unlock()
		l.sup.budget.Release()
	})
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.oomSeen
}

// OOMKilled reports the confirmed memory-limit kill — valid after
// Finish. Nil lease: false.
func (l *Lease) OOMKilled() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.oomSeen
}

// poll resolves the lease slice's cgroup, then re-reads its
// memory.events until the lease finishes. Unlike the scope's cgroup, the
// slice's persists after the scope dies, so the counters stay readable;
// a read that fails is "unknown", not "no kill".
func (l *Lease) poll(b scopeBackend) {
	defer close(l.pollDone)
	// The slice registers asynchronously after systemd start — a fast
	// command can finish before the first lookup lands, so retry until
	// the lease ends rather than giving up on the first miss.
	var cgroup string
	for cgroup == "" {
		var err error
		cgroup, err = b.SliceCgroup(l.unit)
		if err != nil {
			l.sup.log.Debug("workload scope cgroup lookup failed", "unit", l.unit, "error", err)
		}
		if cgroup != "" {
			break
		}
		select {
		case <-l.done:
			l.sup.log.Debug("workload scope ended before its cgroup resolved — OOM kills cannot be confirmed",
				"unit", l.unit)
			return
		case <-time.After(scopeResolveInterval):
		}
	}
	l.readEvents(b, cgroup)
	tick := time.NewTicker(eventsPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-l.done:
			l.readEvents(b, cgroup)
			return
		case <-tick.C:
			l.readEvents(b, cgroup)
		}
	}
}

// readEvents folds the latest oom counters into the lease and reports
// whether the read succeeded. Counter values are cumulative per slice,
// so the last successful read wins.
func (l *Lease) readEvents(b scopeBackend, cgroup string) bool {
	oomKill, oomGroup, err := b.Events(cgroup)
	if err != nil {
		return false
	}
	l.mu.Lock()
	l.oomSeen = oomKill > 0 || oomGroup > 0
	l.mu.Unlock()
	return true
}

// confirmSliceEvents is Finish's authoritative OOM read: the scope has
// exited and the slice's memory.events still counts its kill, so the
// read retries only until the cgroup resolves — never a fixed sleep.
func (l *Lease) confirmSliceEvents(b scopeBackend) {
	deadline := time.Now().Add(scopeEventsTimeout)
	for {
		cgroup, err := b.SliceCgroup(l.unit)
		if err == nil && cgroup != "" && l.readEvents(b, cgroup) {
			return
		}
		if !time.Now().Before(deadline) {
			l.sup.log.Debug("workload slice events unreadable — OOM kill unconfirmed",
				"unit", l.unit)
			return
		}
		time.Sleep(scopeResolveInterval)
	}
}

// withRuntimeDir returns env with XDG_RUNTIME_DIR set — the variable
// systemd-run --user resolves the user bus through, which scrubbed
// workload environments strip. Other entries pass through untouched.
func withRuntimeDir(env []string, dir string) []string {
	if dir == "" {
		return env
	}
	base := env
	if base == nil {
		base = os.Environ()
	}
	return setEnv(base, "XDG_RUNTIME_DIR", dir)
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
