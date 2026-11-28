package config

import "fmt"

// SkillsConfig selects the finished-turn skill improvement loop. "off"
// registers neither hook. "observe" logs one line per eligible finished turn
// that shows a signal, and writes nothing else. "suggest" runs the proposal
// pass. The mode is read once at boot, so changing it takes a restart.
// Skills admin routes are independent of it and stay mounted in every mode.
//
// CatalogMaxBytes is the catalog's byte budget. The owner sets it. An
// accept re-checks it in every mode, because pending proposals stay
// decidable after the loop is switched off.
type SkillsConfig struct {
	Improvement     string `json:"improvement" default:"suggest"`
	CatalogMaxBytes int    `json:"catalog_max_bytes" default:"32768"`
}

func (c *SkillsConfig) Normalize() { ApplyDefaults(c) }

func (c SkillsConfig) validate() error {
	switch c.Improvement {
	case "off", "observe", "suggest":
	default:
		return fmt.Errorf("skills.improvement must be off, observe, or suggest, got %q", c.Improvement)
	}
	if c.CatalogMaxBytes <= 0 {
		return fmt.Errorf("skills.catalog_max_bytes must be positive, got %d", c.CatalogMaxBytes)
	}
	return nil
}
