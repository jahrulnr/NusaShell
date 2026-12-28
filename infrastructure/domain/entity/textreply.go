package entity

import (
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// TextReply is what one text-model attempt answered. It is meaningful beside
// an error: a refused reply was billed all the same, and a canceled stream
// may carry the partial message it kept.
type TextReply struct {
	// Message is the assistant message, nil when the attempt kept none.
	Message *Message
	// Usage is what the provider billed for this attempt.
	Usage valueobject.Usage
	// PromptCacheRejected reports that the provider refused our prompt-cache
	// option, so the rest of the turn sends without it.
	PromptCacheRejected bool
	// CacheTTL is the prompt-cache lifetime the request asked for, "" when it
	// named none. The adapter reads it off the body it sent; a retry that left
	// the option out reports "".
	CacheTTL enum.PromptCacheTTL
}
