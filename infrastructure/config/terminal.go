package config

import "fmt"

// TerminalConfig bounds the local workloads the server launches —
// commands, sessions, shells, agent processes.
type TerminalConfig struct {
	Memory TerminalMemoryConfig `json:"memory"`
}

// TerminalMemoryConfig is the memory bounds local workloads run under: a
// hard cap per workload and a limit on how many run at once.
type TerminalMemoryConfig struct {
	// PerJobMax is the hard memory cap of one workload — its cgroup
	// memory.max with swap disabled, so an over-budget workload is killed
	// by the kernel OOM killer instead of thrashing. Zero means automatic:
	// 80% of host RAM.
	PerJobMax Bytes `json:"per_job_max"`
	// MaxWorkloads is how many local workloads may be live at once; a
	// launch past the limit is refused.
	MaxWorkloads int `json:"max_workloads" default:"10"`
}

func (c *TerminalConfig) Normalize() { ApplyDefaults(c) }

func (c TerminalConfig) validate() error {
	if c.Memory.PerJobMax < 0 {
		return fmt.Errorf("terminal.memory.per_job_max must be zero (automatic) or positive, got %s", formatBytes(c.Memory.PerJobMax.Int64()))
	}
	if c.Memory.MaxWorkloads <= 0 {
		return fmt.Errorf("terminal.memory.max_workloads must be positive, got %d", c.Memory.MaxWorkloads)
	}
	return nil
}
