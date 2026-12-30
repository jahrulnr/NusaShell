package config

import "fmt"

// SkillsConfig is the skills surface's only knob: whether the server prepares
// the skills' Python and document converter in the background when it starts.
// "off" leaves that to the first skill script that runs. A token, because
// ApplyDefaults refills a false bool.
type SkillsConfig struct {
	RuntimePrefetch string `json:"runtime_prefetch" default:"on"`
}

func (c *SkillsConfig) Normalize() {
	ApplyDefaults(c)
}

func (c SkillsConfig) validate() error {
	if c.RuntimePrefetch != "on" && c.RuntimePrefetch != "off" {
		return fmt.Errorf("skills.runtime_prefetch must be on or off, got %q", c.RuntimePrefetch)
	}
	return nil
}
