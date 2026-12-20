package config

import "strings"

// ComputerConfig is the computer-use section: whether the built-in
// computer MCP server may run, and the pace/overlay it launches with.
// Overlay is a pointer so an explicit false survives normalization —
// the default is on, and a bool's zero value cannot tell "unset" from
// "off".
type ComputerConfig struct {
	Enabled bool   `json:"enabled"`
	Pace    string `json:"pace" default:"natural"`
	Overlay *bool  `json:"overlay"`
}

// Normalize fills the defaults, then clamps pace to the two values
// Optimus understands — anything else is "natural".
func (c *ComputerConfig) Normalize() {
	ApplyDefaults(c)
	c.Pace = strings.TrimSpace(c.Pace)
	if c.Pace != "fast" {
		c.Pace = "natural"
	}
	if c.Overlay == nil {
		on := true
		c.Overlay = &on
	}
}
