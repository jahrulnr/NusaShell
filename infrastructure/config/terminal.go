package config

import "fmt"

// TerminalConfig bounds the local workloads the server launches —
// commands, sessions, shells, agent processes.
type TerminalConfig struct {
	Memory TerminalMemoryConfig `json:"memory"`
}

// TerminalMemoryConfig is the memory bound all local workloads share.
type TerminalMemoryConfig struct {
	// Max is the memory all local workloads may use together. Zero means
	// automatic: 80% of host RAM. Past it the kernel ends the workload
	// process using the most (Linux) or refuses the allocation (Windows).
	Max Bytes `json:"max"`
}

func (c *TerminalConfig) Normalize() { ApplyDefaults(c) }

func (c TerminalConfig) validate() error {
	if c.Memory.Max < 0 {
		return fmt.Errorf("terminal.memory.max must be zero (automatic) or positive, got %s", formatBytes(c.Memory.Max.Int64()))
	}
	return nil
}
