package config

import (
	"fmt"
	"strings"
)

type ConversationConfig struct {
	MailboxCap  int `json:"mailbox_cap" default:"128"`
	MaxTurnStep int `json:"max_turn_steps" default:"512"` // heavy coding or debugging may need more steps
	// CompactBudgetPct is the share of the model's context window that
	// triggers compaction — headroom above it stays reserved for the reply,
	// and for what the estimate misses: it is a count of characters and a
	// flat figure per attachment, and a fold started late has less room to
	// work in than one started early.
	CompactBudgetPct int `json:"compact_budget_pct" default:"80"`
	// CompactKeepTail is how many recent messages survive a compaction
	// alongside the checkpoint.
	CompactKeepTail int `json:"compact_keep_tail" default:"4"`
	// PromptCacheTTL asks chat-completions providers for a prompt-cache TTL.
	// "" is off; the only other legal values are 5m and 1h — the vocabulary the
	// contract admits. The option is still absent unless the model's catalog
	// declares that token under capabilities.prompt_cache.ttl.
	PromptCacheTTL string `json:"prompt_cache_ttl"`
	// AutoContinue is the server default for resuming a turn the harness
	// cut: a room on inherit follows it, on/off override it per room.
	AutoContinue bool `json:"auto_continue"`
	// WorkersMaxConcurrent caps how many of one room's ephemeral workers
	// may be live — running or queued — at once.
	WorkersMaxConcurrent int `json:"workers_max_concurrent" default:"3"`
	// WorkersMaxPerTurn caps how many workers one of a room's turns may
	// spawn before it must wait for settlements.
	WorkersMaxPerTurn int `json:"workers_max_per_turn" default:"4"`
}

// Normalize clamps invalid values back to unconfigured, then fills zeros
// from the `default` tags — one pass yields a struct every consumer may
// read raw. A negative cap is not "unlimited", it is a typo.
func (c *ConversationConfig) Normalize() {
	if c.MailboxCap < 0 {
		c.MailboxCap = 0
	}
	if c.MaxTurnStep < 0 {
		c.MaxTurnStep = 0
	}
	if c.CompactBudgetPct < 0 || c.CompactBudgetPct > 100 {
		c.CompactBudgetPct = 0
	}
	if c.CompactKeepTail < 1 {
		c.CompactKeepTail = 0
	}
	if c.WorkersMaxConcurrent < 0 {
		c.WorkersMaxConcurrent = 0
	}
	if c.WorkersMaxPerTurn < 0 {
		c.WorkersMaxPerTurn = 0
	}
	c.PromptCacheTTL = strings.TrimSpace(c.PromptCacheTTL)
	ApplyDefaults(c)
}

// validate rejects a prompt-cache token outside the contract's vocabulary.
// The zero value is off and always legal.
func (c ConversationConfig) validate() error {
	switch c.PromptCacheTTL {
	case "", "5m", "1h":
		return nil
	}
	return fmt.Errorf(`conversation.prompt_cache_ttl %q is not a value — the admitted tokens are "", "5m", "1h"`,
		c.PromptCacheTTL)
}
