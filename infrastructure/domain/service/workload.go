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
	// ErrWorkloadBudgetExhausted refuses a launch because every workload
	// slot is in use — the error text names the limit.
	ErrWorkloadBudgetExhausted = errors.New("workload budget exhausted")
)

// WorkloadLimits are the bounds one supervisor enforces: PerJob is the
// hard memory cap of a single workload, MaxWorkloads how many local
// workloads may be live at once. The kernel enforces PerJob; admission
// enforces MaxWorkloads.
type WorkloadLimits struct {
	PerJob       int64
	MaxWorkloads int
}

// WorkloadBudget admits workload launches while a slot is free. It is
// the only place the admission arithmetic lives; callers take a slot on
// launch and release it on exit.
type WorkloadBudget struct {
	mu           sync.Mutex
	maxWorkloads int
	live         int
}

func NewWorkloadBudget(maxWorkloads int) *WorkloadBudget {
	return &WorkloadBudget{maxWorkloads: maxWorkloads}
}

// Admit takes one workload slot or fails with
// ErrWorkloadBudgetExhausted. Every successful Admit must be paired with
// exactly one Release.
func (b *WorkloadBudget) Admit() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.live >= b.maxWorkloads {
		return ErrWorkloadBudgetExhausted
	}
	b.live++
	return nil
}

// Release returns one workload slot. It is safe to call for a lease that
// was never admitted only through the supervisor, which pairs them.
func (b *WorkloadBudget) Release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.live > 0 {
		b.live--
	}
}

// Used reports the live workload count — for status surfaces.
func (b *WorkloadBudget) Used() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.live
}
