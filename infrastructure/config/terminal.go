package config

import "fmt"

// TerminalConfig bounds the local workloads the server launches —
// commands, sessions, shells, agent processes.
type TerminalConfig struct {
	Memory TerminalMemoryConfig `json:"memory"`
}

// TerminalMemoryConfig is the per-job memory budget and the aggregate
// budget across all live workloads, as a fraction of host memory.
type TerminalMemoryConfig struct {
	// PerJobMax is the hard memory cap of one workload — its cgroup
	// memory.max with swap disabled, so an over-budget workload is killed
	// by the kernel OOM killer instead of thrashing.
	PerJobMax Bytes `json:"per_job_max" default:"2GiB"`
	// AggregateFraction is the share of host MemTotal the summed per-job
	// caps of live workloads may reach — 0.5 means half the machine's
	// memory is reservable by workloads at once.
	AggregateFraction float64 `json:"aggregate_fraction" default:"0.5"`
}

func (c *TerminalConfig) Normalize() { ApplyDefaults(c) }

func (c TerminalConfig) validate() error {
	if c.Memory.PerJobMax <= 0 {
		return fmt.Errorf("terminal.memory.per_job_max must be positive, got %s", formatBytes(c.Memory.PerJobMax.Int64()))
	}
	if c.Memory.AggregateFraction <= 0 || c.Memory.AggregateFraction > 1 {
		return fmt.Errorf("terminal.memory.aggregate_fraction must be in (0, 1], got %v", c.Memory.AggregateFraction)
	}
	return nil
}
