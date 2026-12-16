package config

import (
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// MemoryConfig turns memory on or off, and says whether a thread's sealed
// history is read for memory suggestions. Enabled is "on" or "off" — a
// string, since an explicit false would read as unset and fall back to
// the default. Off: threads get no memory index and the memory tools
// refuse; what is stored stays.
type MemoryConfig struct {
	Enabled string `json:"enabled" default:"on"`
	// Consolidation is "suggest" (after a compaction the utility model
	// reads what the owner said and suggests memories for the owner to
	// review) or "off".
	Consolidation string `json:"consolidation" default:"suggest"`
	// Rerank orders the memories a recall's query matched by how well each
	// answers it, on the models.rerank role. Off by default: nothing is sent
	// to a rerank model until the owner turns this on and assigns one.
	Rerank bool `json:"rerank"`
	// Learn is "on" or "off": the nightly pass's learned-about-the-owner
	// step. Off skips the step; stored lines stay and nothing learned is
	// delivered, matching how Enabled off behaves.
	Learn string `json:"learn" default:"on"`
	// Maintain schedules the nightly memory pass.
	Maintain MaintainConfig `json:"maintain"`
}

// MaintainConfig schedules the nightly memory pass.
type MaintainConfig struct {
	// At is the local time (HH:MM, 24-hour) the pass runs at, or "off".
	At string `json:"at" default:"03:00"`
}

func (c *MemoryConfig) Normalize() { ApplyDefaults(c) }

func (c MemoryConfig) validate() error {
	switch c.Enabled {
	case "on", "off":
	default:
		return fmt.Errorf("memory.enabled must be on or off, got %q", c.Enabled)
	}
	switch c.Consolidation {
	case "suggest", "off":
	default:
		return fmt.Errorf("memory.consolidation must be suggest or off, got %q", c.Consolidation)
	}
	switch c.Learn {
	case "on", "off":
	default:
		return fmt.Errorf("memory.learn must be on or off, got %q", c.Learn)
	}
	if c.Maintain.At != "off" {
		if _, err := valueobject.ParseDailyTime(c.Maintain.At); err != nil {
			return fmt.Errorf("memory.maintain.at must be off or a time as HH:MM, got %q", c.Maintain.At)
		}
	}
	return nil
}

// On reports whether memory is in use.
func (c MemoryConfig) On() bool { return c.Enabled != "off" }

// LearnOn reports whether the nightly pass may learn about the owner.
func (c MemoryConfig) LearnOn() bool { return c.Learn != "off" }
