package config

import "fmt"

// SkillsConfig selects the finished-turn skill improvement loop. "off"
// leaves the finished-turn gates closed. "observe" logs one line per eligible
// finished turn that shows a signal, and writes nothing else. "suggest" runs
// the proposal pass. The mode is read live by the already-registered hooks,
// so a setting change applies to the next finished turn. Skills admin routes
// are independent of it and stay mounted in every mode.
//
// CatalogMaxBytes is the catalog's byte budget. The owner sets it, and an
// explicit 0 is a real choice — "no budget", so the loop cannot learn a
// skill — while an absent leaf takes defaultCatalogMaxBytes. A pointer is
// what tells those two apart: the defaults pass fills every zero int leaf,
// which is why this one is not an int (same reason as Review.Cadence). An
// accept re-checks it in every mode, because pending proposals stay
// decidable after the loop is switched off.
type SkillsConfig struct {
	Improvement     string `json:"improvement" default:"suggest"`
	CatalogMaxBytes *int   `json:"catalog_max_bytes"`
	// Review is the skill review pass's surface: its model, cadence, and
	// per-pass budgets. The finished-turn hook reads it in suggest mode.
	Review SkillReviewConfig `json:"review"`
}

// defaultCatalogMaxBytes is the catalog's byte budget when the owner never set
// one: an absent leaf takes it, an explicit 0 does not.
const defaultCatalogMaxBytes = 32768

// CatalogBudget answers the budget as a number: the owner's value, or the
// default while the leaf is absent (Normalize fills it, so a zero here is the
// owner's own "no budget").
func (c SkillsConfig) CatalogBudget() int {
	if c.CatalogMaxBytes == nil {
		return defaultCatalogMaxBytes
	}
	return *c.CatalogMaxBytes
}

// SkillReviewConfig is what the review pass runs on and how often. Model
// names an agent, or a provider with a model; empty falls back to the
// utility role when the pass resolves it. Cadence is how many tool
// iterations pass between reviews; 0 disables the pass entirely.
// MaxIterations bounds one pass's turn steps. BudgetPercent is the share
// of the model's context window one pass may spend before it compacts.
type SkillReviewConfig struct {
	Model ModelRole `json:"model"`
	// Cadence is a pointer because the owner can set it to 0 — the pass
	// fully off — and an int leaf cannot tell explicit 0 from absent: the
	// defaults pass would rewrite it to 15. Nil takes the default.
	Cadence       *int `json:"cadence"`
	MaxIterations int  `json:"max_iterations" default:"12"`
	BudgetPercent int  `json:"budget_percent" default:"60"`
}

func (c *SkillsConfig) Normalize() {
	ApplyDefaults(c)
	if c.CatalogMaxBytes == nil {
		n := defaultCatalogMaxBytes
		c.CatalogMaxBytes = &n
	}
	if c.Review.Cadence == nil {
		n := 15
		c.Review.Cadence = &n
	}
	c.Review.Model.normalize()
}

func (c SkillsConfig) validate() error {
	switch c.Improvement {
	case "off", "observe", "suggest":
	default:
		return fmt.Errorf("skills.improvement must be off, observe, or suggest, got %q", c.Improvement)
	}
	if c.CatalogMaxBytes != nil && *c.CatalogMaxBytes < 0 {
		return fmt.Errorf("skills.catalog_max_bytes must not be negative, got %d", *c.CatalogMaxBytes)
	}
	return c.Review.validate()
}

func (c SkillReviewConfig) validate() error {
	r := c.Model
	switch {
	case r.Fusion != "":
		return fmt.Errorf("skills.review.model.fusion is only valid for models.threads")
	case r.Agent != "" && (r.Provider != "" || r.Model != ""):
		return fmt.Errorf("skills.review.model names both an agent and a provider/model; keep one")
	case (r.Provider == "") != (r.Model == ""):
		return fmt.Errorf("skills.review.model names a provider without a model or a model without a provider")
	}
	if c.Cadence == nil || *c.Cadence < 0 {
		return fmt.Errorf("skills.review.cadence must not be negative, got %v", c.Cadence)
	}
	if c.MaxIterations <= 0 {
		return fmt.Errorf("skills.review.max_iterations must be positive, got %d", c.MaxIterations)
	}
	if c.BudgetPercent <= 0 || c.BudgetPercent > 100 {
		return fmt.Errorf("skills.review.budget_percent must be between 1 and 100, got %d", c.BudgetPercent)
	}
	return nil
}
