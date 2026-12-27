package enum

import (
	"strconv"
	"strings"
	"time"
)

// PromptCacheTTL is one token of the prompt-cache lifetime vocabulary. A
// model may declare any of them as how long its provider keeps a cached
// prefix; only the Requestable ones may be asked for on a wire.
type PromptCacheTTL string

const (
	PromptCacheTTL5m  PromptCacheTTL = "5m"
	PromptCacheTTL30m PromptCacheTTL = "30m"
	PromptCacheTTL1h  PromptCacheTTL = "1h"
	PromptCacheTTL12h PromptCacheTTL = "12h"
	PromptCacheTTL24h PromptCacheTTL = "24h"
)

func (t PromptCacheTTL) String() string { return string(t) }

// ParsePromptCacheTTL validates a declared token. The empty string is not a
// token: it means nothing is declared.
func ParsePromptCacheTTL(v string) (PromptCacheTTL, bool) {
	switch t := PromptCacheTTL(v); t {
	case PromptCacheTTL5m, PromptCacheTTL30m, PromptCacheTTL1h, PromptCacheTTL12h, PromptCacheTTL24h:
		return t, true
	}
	return "", false
}

// Requestable reports whether a request may ask for this lifetime: the
// tokens both the chat-completions prompt_cache_options and the messages
// cache_control accept.
func (t PromptCacheTTL) Requestable() bool {
	return t == PromptCacheTTL5m || t == PromptCacheTTL1h
}

// Lifetime is the token as a duration, zero for a value outside the
// vocabulary.
func (t PromptCacheTTL) Lifetime() time.Duration {
	switch t {
	case PromptCacheTTL5m:
		return 5 * time.Minute
	case PromptCacheTTL30m:
		return 30 * time.Minute
	case PromptCacheTTL1h:
		return time.Hour
	case PromptCacheTTL12h:
		return 12 * time.Hour
	case PromptCacheTTL24h:
		return 24 * time.Hour
	}
	return 0
}

// PublishedPromptCacheTTL is the cache lifetime a provider publishes for a
// model it serves, as the longest token that documentation supports. ok is
// false for a host that publishes none, promises none, or publishes the
// 5 minutes every caller already assumes (Anthropic, Kimi). Checked against
// the providers' documentation on 2026-12-27:
//   - OpenAI: at least 30 minutes on GPT-5.6 and later, about 30 minutes on
//     GPT-5.5. OpenRouter documents the same for the OpenAI models it
//     serves. ChatGPT serves the same models and documents nothing itself.
//   - DeepSeek: "a few hours to a few days" after the last use.
func PublishedPromptCacheTTL(endpoint, modelID string) (PromptCacheTTL, bool) {
	if Deepseek.MatchesEndpoint(endpoint) {
		return PromptCacheTTL1h, true
	}
	if !OpenAI.MatchesEndpoint(endpoint) && !OpenRouter.MatchesEndpoint(endpoint) && !ChatGPT.MatchesEndpoint(endpoint) {
		return "", false
	}
	if ModelLineageOf(modelID) != LineageGPT {
		return "", false
	}
	name := strings.ToLower(modelID[strings.LastIndexByte(modelID, '/')+1:])
	version, _, _ := strings.Cut(strings.TrimPrefix(name, "gpt-"), "-")
	version, _, _ = strings.Cut(version, ":")
	majorText, minorText, _ := strings.Cut(version, ".")
	major, err := strconv.Atoi(majorText)
	if err != nil {
		return "", false // "gpt-4o", "gpt-reserve": no version to read
	}
	minor, _ := strconv.Atoi(minorText)
	if major > 5 || (major == 5 && minor >= 5) {
		return PromptCacheTTL30m, true
	}
	return "", false
}
