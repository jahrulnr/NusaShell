package service

import (
	"errors"
	"sync"
)

// WorkloadMode is the effective memory-isolation mode local workloads run
// under. "hard" means every launch was enrolled in a per-job memory
// boundary; "unavailable" means the host cannot provide one and launches
// must be refused rather than run unprotected.
type WorkloadMode string

const (
	WorkloadHard        WorkloadMode = "hard"
	WorkloadUnavailable WorkloadMode = "unavailable"
)

var (
	// ErrWorkloadUnavailable refuses a launch because the host cannot
	// enforce a memory boundary — the error text names the cause.
	ErrWorkloadUnavailable = errors.New("workload memory isolation unavailable")
	// ErrWorkloadBudgetExhausted refuses a launch because the aggregate
	// memory budget across live workloads is spent.
	ErrWorkloadBudgetExhausted = errors.New("workload memory budget exhausted")
)

// WorkloadLimits are the memory budgets one supervisor enforces: PerJob is
// the hard cap of a single workload, Aggregate the summed cap across all
// live workloads.
type WorkloadLimits struct {
	PerJob    int64
	Aggregate int64
}

// WorkloadBudget admits workload launches while their committed per-job
// limits fit the aggregate. It is the only place the admission arithmetic
// lives; callers reserve on launch and release on exit.
type WorkloadBudget struct {
	mu        sync.Mutex
	perJob    int64
	aggregate int64
	used      int64
}

func NewWorkloadBudget(l WorkloadLimits) *WorkloadBudget {
	return &WorkloadBudget{perJob: l.PerJob, aggregate: l.Aggregate}
}

// Admit reserves one per-job slot or fails with
// ErrWorkloadBudgetExhausted. Every successful Admit must be paired with
// exactly one Release.
func (b *WorkloadBudget) Admit() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used+b.perJob > b.aggregate {
		return ErrWorkloadBudgetExhausted
	}
	b.used += b.perJob
	return nil
}

// Release returns one per-job slot. It is safe to call for a lease that
// was never admitted only through the supervisor, which pairs them.
func (b *WorkloadBudget) Release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used >= b.perJob {
		b.used -= b.perJob
	}
}

// Used reports the committed budget in bytes — for status surfaces.
func (b *WorkloadBudget) Used() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}
