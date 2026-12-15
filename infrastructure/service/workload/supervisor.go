// Package workload supervises local child processes inside per-job
// memory boundaries. One Supervisor serves every launch path — exec,
// exec sessions, owner shells, agent terminals and agent processes —
// so an over-budget workload is killed by the kernel OOM killer while
// the NusaShell server keeps serving.
//
// The domain rule (mode, limits, aggregate admission) lives in
// infrastructure/domain/service; the host mechanics (systemd-run scopes,
// cgroup memory.events) live in infrastructure/system. This package is
// the lease lifecycle between them: admit, wrap the exec.Cmd, watch the
// scope's OOM counters while it runs, confirm or clear the kill, release.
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

// scopeBackend is the platform mechanism the supervisor drives — probed
// once at construction, then one call per launch lifecycle step. The
// linux implementation wraps infrastructure/system's scope verbs; tests
// substitute a fake.
type scopeBackend interface {
	// Probe verifies the host can create memory-bounded scopes.
	Probe() error
	// Argv wraps a workload argv in its scope launch.
	Argv(unit string, memoryMax int64, argv []string) []string
	// Cgroup resolves a running scope's cgroup path; "" once it is gone.
	Cgroup(unit string) (string, error)
	// Events reads the scope cgroup's oom_kill and oom_group_kill
	// counters — the only authoritative OOM-kill record.
	Events(cgroup string) (oomKill, oomGroupKill uint64, err error)
	// Stop asks the manager to stop a scope unit; best-effort.
	Stop(unit string)
	// HostMemory is the aggregate budget's base — MemTotal in bytes.
	HostMemory() int64
	// RuntimeDir is the user runtime dir systemd-run --user resolves
	// the bus through; injected into scrubbed workload environments.
	RuntimeDir() string
}

// Supervisor owns the workload memory policy for one process. New
// returns nil on platforms without workload isolation — callers then
// launch unwrapped, exactly the pre-boundary behavior. On linux it
// always returns a supervisor: mode hard, or unavailable with launches
// refused.
type Supervisor struct {
	log        *slog.Logger
	backend    scopeBackend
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
// supervisor. perJobBytes caps one workload; aggregateFraction of host
// memory caps their sum. A nil return means this platform has no
// workload boundary and callers must not consult one.
func New(perJobBytes int64, aggregateFraction float64, log *slog.Logger) *Supervisor {
	if log == nil {
		log = slog.Default()
	}
	backend := newScopeBackend()
	if backend == nil {
		return nil
	}
	aggregate := int64(float64(backend.HostMemory()) * aggregateFraction)
	if aggregate < perJobBytes {
		// An aggregate smaller than one job would refuse everything;
		// one job always fits — the per-job cap is the real bound.
		aggregate = perJobBytes
	}
	limits := dservice.WorkloadLimits{PerJob: perJobBytes, Aggregate: aggregate}
	s := &Supervisor{
		log:        log,
		backend:    backend,
		limits:     limits,
		budget:     dservice.NewWorkloadBudget(limits),
		mode:       dservice.WorkloadHard,
		runtimeDir: backend.RuntimeDir(),
		leases:     map[*Lease]struct{}{},
	}
	if err := backend.Probe(); err != nil {
		s.mode = dservice.WorkloadUnavailable
		s.probeErr = err
		log.Warn("workload memory isolation unavailable — local workloads will be refused",
			"per_job", perJobBytes, "error", err)
	} else {
		log.Info("workload memory isolation", "mode", string(dservice.WorkloadHard),
			"per_job", perJobBytes, "aggregate", aggregate)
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
// unwrapped legacy path. Mode unavailable and a spent aggregate budget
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
		return nil, fmt.Errorf("%w: per-job limit %d bytes, aggregate %d bytes",
			dservice.ErrWorkloadBudgetExhausted, s.limits.PerJob, s.limits.Aggregate)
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
		s.backend.Stop(l.unit)
		l.Finish()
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

	mu      sync.Mutex
	oomSeen bool
}

// Apply rewrites cmd to launch inside the scope — the systemd-run
// prefix, the memory properties, and the user-bus environment variable
// systemd-run --user needs. exec.Cmd runs Path, not Args[0], so both are
// set: Path resolves the launcher, Args carries the full wrapped argv.
// Call before cmd.Start. Nil lease: no-op.
func (l *Lease) Apply(cmd *exec.Cmd) {
	if l == nil || cmd == nil {
		return
	}
	argv := l.sup.backend.Argv(l.unit, l.perJob, cmd.Args)
	if path, err := exec.LookPath(argv[0]); err == nil {
		cmd.Path = path
	} else {
		cmd.Path = argv[0]
	}
	cmd.Args = argv
	cmd.Env = withRuntimeDir(cmd.Env, l.sup.runtimeDir)
}

// Started begins watching the scope's memory.events. Call once, right
// after cmd.Start succeeds. Nil lease or a second call: no-op.
func (l *Lease) Started() {
	if l == nil {
		return
	}
	if !l.started.CompareAndSwap(false, true) {
		return
	}
	go l.poll()
}

// Finish ends the watch, confirms or clears a memory-limit kill from
// the scope's oom counters, releases the aggregate slot and forgets the
// lease. It returns whether the kernel OOM killer is confirmed to have
// killed this workload — never inferred from a signal. Idempotent; nil
// lease returns false. Call after cmd.Wait, or after a failed Start.
func (l *Lease) Finish() bool {
	if l == nil {
		return false
	}
	l.finishOnce.Do(func() {
		if l.started.Load() {
			close(l.done)
			<-l.pollDone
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

// poll resolves the scope's cgroup, then re-reads memory.events until
// the lease finishes. The cgroup vanishes when the scope dies, so the
// last good read is the evidence; a read that fails is "unknown", not
// "no kill".
func (l *Lease) poll() {
	defer close(l.pollDone)
	// The scope registers asynchronously after systemd-run starts — a
	// fast command can finish before the first lookup lands, so retry
	// until the lease ends rather than giving up on the first miss.
	var cgroup string
	for cgroup == "" {
		var err error
		cgroup, err = l.sup.backend.Cgroup(l.unit)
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
	l.readEvents(cgroup)
	tick := time.NewTicker(eventsPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-l.done:
			l.readEvents(cgroup)
			return
		case <-tick.C:
			l.readEvents(cgroup)
		}
	}
}

// readEvents folds the latest oom counters into the lease. Counter
// values are cumulative per scope, so the last successful read wins.
func (l *Lease) readEvents(cgroup string) {
	oomKill, oomGroup, err := l.sup.backend.Events(cgroup)
	if err != nil {
		return
	}
	l.mu.Lock()
	l.oomSeen = oomKill > 0 || oomGroup > 0
	l.mu.Unlock()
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
