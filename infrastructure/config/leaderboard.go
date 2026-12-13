package config

import (
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// LeaderboardConfig tunes the benchmark leaderboard pipeline: the
// per-source tier thresholds and the owner's per-model tier overrides.
// Both are opt-in — an unset threshold leaves the source's scores visible
// but its tier unknown; an absent override leaves the fetch result in
// charge. This section carries values only; the bucket rule lives in the
// domain.
type LeaderboardConfig struct {
	Thresholds LeaderboardThresholds `json:"thresholds"`
	// Overrides maps "<providerId>:<modelId>" to a tier — frontier, mid,
	// or small — and wins over every fetched score.
	Overrides map[string]string `json:"overrides,omitempty"`
	// Aliases maps "<providerId>:<modelId>:<effort>" to the exact
	// upstream Arena display name — a pin that replaces the key+effort
	// match for that one provider row. effort is "default" for the
	// effort-unset row or an enum effort level.
	Aliases map[string]string `json:"aliases,omitempty"`
}

// LeaderboardThresholds holds the source's cutoffs. The set of sources
// is closed, so unknown keys are rejected by the strict decoder.
type LeaderboardThresholds struct {
	Arena LeaderboardThreshold `json:"arena"`
}

// LeaderboardThreshold is the source's cutoffs in its own score units —
// rating for arena. A nil bound is unset; both must be set for the
// source to classify at all.
type LeaderboardThreshold struct {
	FrontierMin *float64 `json:"frontier_min,omitempty"`
	MidMin      *float64 `json:"mid_min,omitempty"`
}

func (c *LeaderboardConfig) Normalize() {
	for key, raw := range c.Aliases {
		c.Aliases[key] = strings.TrimSpace(raw)
	}
}

func (c LeaderboardConfig) validate() error {
	th := c.Thresholds.Arena
	if th.FrontierMin != nil && *th.FrontierMin < 0 {
		return fmt.Errorf("leaderboard.thresholds.arena.frontier_min must be non-negative")
	}
	if th.MidMin != nil && *th.MidMin < 0 {
		return fmt.Errorf("leaderboard.thresholds.arena.mid_min must be non-negative")
	}
	if th.FrontierMin != nil && th.MidMin != nil && *th.MidMin > *th.FrontierMin {
		return fmt.Errorf("leaderboard.thresholds.arena.mid_min must not exceed frontier_min")
	}
	for key, raw := range c.Overrides {
		provider, model, ok := strings.Cut(key, ":")
		if !ok || provider == "" || model == "" {
			return fmt.Errorf("leaderboard.overrides key %q must be <providerId>:<modelId>", key)
		}
		tier, ok := valueobject.ParseTier(raw)
		if !ok || tier == valueobject.TierUnknown {
			return fmt.Errorf("leaderboard.overrides[%q] %q is not a tier an owner may set", key, raw)
		}
	}
	for key, raw := range c.Aliases {
		// provider = before the first ":", effort = after the last ":",
		// model = everything between — model ids may contain ":".
		first := strings.Index(key, ":")
		last := strings.LastIndex(key, ":")
		if first < 0 || last <= first {
			return fmt.Errorf("leaderboard.aliases key %q must be <providerId>:<modelId>:<effort>", key)
		}
		provider, model, effort := key[:first], key[first+1:last], key[last+1:]
		if provider == "" || model == "" || effort == "" {
			return fmt.Errorf("leaderboard.aliases key %q must be <providerId>:<modelId>:<effort>", key)
		}
		if _, ok := enum.ParseEffort(effort); !ok {
			return fmt.Errorf("leaderboard.aliases[%q] effort %q is not an effort level", key, effort)
		}
		if strings.TrimSpace(raw) == "" {
			return fmt.Errorf("leaderboard.aliases[%q] must name an upstream display", key)
		}
	}
	return nil
}
