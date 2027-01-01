package config

// LlamaConfig is the local-models section: the one llama.cpp server this
// app runs for the models installed on this computer.
type LlamaConfig struct {
	// Enabled starts the server once a model is installed. Off keeps the
	// models and their roles, and answers their calls with an error.
	Enabled *bool `json:"enabled"`
	// IdleMinutes is how long an unused model stays in memory; 0 keeps it.
	IdleMinutes *int `json:"idle_minutes"`
	// MaxLoaded is how many models may be in memory at once; 0 leaves the
	// choice to the app, which goes by this computer's memory.
	MaxLoaded int `json:"max_loaded"`
}

// LlamaIdleMinutes is the idle time an untouched config runs with.
const LlamaIdleMinutes = 5

// Normalize fills the defaults and clamps the numbers to what the server
// accepts.
func (c *LlamaConfig) Normalize() {
	if c.Enabled == nil {
		on := true
		c.Enabled = &on
	}
	idle := LlamaIdleMinutes
	if c.IdleMinutes != nil {
		idle = min(max(*c.IdleMinutes, 0), 24*60)
	}
	c.IdleMinutes = &idle
	c.MaxLoaded = min(max(c.MaxLoaded, 0), 16)
}
