package service

import "errors"

// WorkloadMode is the effective memory-isolation mode local workloads run
// under. "hard" means every launch was enrolled in a memory boundary the
// kernel enforces; "unavailable" means the host cannot provide one and
// launches must be refused rather than run unprotected.
type WorkloadMode string

const (
	WorkloadHard        WorkloadMode = "hard"
	WorkloadUnavailable WorkloadMode = "unavailable"
)

var (
	// ErrWorkloadUnavailable refuses a launch because the host cannot
	// enforce a memory boundary — the error text names the cause.
	ErrWorkloadUnavailable = errors.New("workload memory isolation unavailable")
)

// WorkloadOOM says how much of a workload ends when the kernel runs out of
// memory and picks a process inside it.
type WorkloadOOM string

const (
	// WorkloadEndsWhole ends every process of the workload: one command is
	// one unit of work, and half of it left running is worth nothing.
	WorkloadEndsWhole WorkloadOOM = "whole"
	// WorkloadSurvives ends only the process the kernel picked. It is for a
	// workload that hosts other work: an agent process serving several
	// rooms, or the owner's shell.
	WorkloadSurvives WorkloadOOM = "survives"
)
