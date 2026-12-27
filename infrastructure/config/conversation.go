package config

import (
	"fmt"
	"strings"
	"time"
)

type ConversationConfig struct {
	MailboxCap  int `json:"mailbox_cap" default:"128"`
	MaxTurnStep int `json:"max_turn_steps" default:"512"` // heavy coding or debugging may need more steps
	// SlowDown is how long a turn waits before each model call, so a
	// tightly rate-limited provider is not answered with 429. Zero is off;
	// more than a minute is lowered to a minute.
	SlowDown Duration `json:"slow_down"`
	// CompactBudgetPct is the share of the model's context window that
	// triggers compaction — headroom above it stays reserved for the reply,
	// and for what the estimate misses: it is a count of characters and a
	// flat figure per attachment, and a fold started late has less room to
	// work in than one started early.
	CompactBudgetPct int `json:"compact_budget_pct" default:"80"`
	// CompactKeepTail is how many recent messages survive a compaction
	// alongside the checkpoint.
	CompactKeepTail int `json:"compact_keep_tail" default:"4"`
	// PromptCacheTTL asks chat-completions and messages providers for a
	// prompt-cache TTL. "" asks for none (messages still caches, for the ttl
	// the model declares or the wire's 5m); the only other legal values are 5m and 1h — the vocabulary the
	// contract admits. The option is still absent unless the model's catalog
	// declares that token under capabilities.prompt_cache.ttl.
	PromptCacheTTL string `json:"prompt_cache_ttl"`
	// IdleCompact folds a harness room shortly before the prompt cache its
	// last turn left warm expires, so the next turn caches a checkpoint
	// instead of the whole history again. "on" or "off" — a token, because
	// ApplyDefaults refills a false bool.
	IdleCompact string `json:"idle_compact" default:"on"`
	// IdleCompactLead is how long before that cache expires the fold
	// starts. A lead under 30s is raised to 30s.
	IdleCompactLead Duration `json:"idle_compact_lead" default:"60s"`
	// IdleCompactMinTokens is the smallest estimated context an idle fold
	// is worth: below it, caching the history again costs less than the
	// summary does.
	IdleCompactMinTokens int `json:"idle_compact_min_tokens" default:"32000"`
	// CacheKeepAlive keeps a harness room's prompt cache warm while the room
	// waits for its own background work, by sending its last request again
	// with a small output cap shortly before the cache expires. "on" or
	// "off" — a token, because ApplyDefaults refills a false bool. It uses
	// IdleCompactLead and IdleCompactMinTokens, but not IdleCompact.
	CacheKeepAlive string `json:"cache_keep_alive" default:"on"`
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
	c.SlowDown = min(max(c.SlowDown, 0), Duration(time.Minute))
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
	c.IdleCompact = strings.TrimSpace(c.IdleCompact)
	c.CacheKeepAlive = strings.TrimSpace(c.CacheKeepAlive)
	if c.IdleCompactMinTokens < 0 {
		c.IdleCompactMinTokens = 0
	}
	ApplyDefaults(c)
	if c.IdleCompactLead < Duration(30*time.Second) {
		c.IdleCompactLead = Duration(30 * time.Second)
	}
}

// validate rejects a prompt-cache token outside the contract's vocabulary
// and an idle-compaction switch that is neither on nor off. The zero values
// are always legal.
func (c ConversationConfig) validate() error {
	switch c.PromptCacheTTL {
	case "", "5m", "1h":
	default:
		return fmt.Errorf(`conversation.prompt_cache_ttl %q is not a value — the admitted tokens are "", "5m", "1h"`,
			c.PromptCacheTTL)
	}
	switch c.IdleCompact {
	case "", "on", "off":
	default:
		return fmt.Errorf(`conversation.idle_compact %q is not a value — the admitted tokens are "on", "off"`, c.IdleCompact)
	}
	switch c.CacheKeepAlive {
	case "", "on", "off":
		return nil
	}
	return fmt.Errorf(`conversation.cache_keep_alive %q is not a value — the admitted tokens are "on", "off"`, c.CacheKeepAlive)
}
