package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
)

type TextModelService interface {
	// Send performs one attempt against prov and answers what came back. It
	// reads conv and never changes it: the caller applies the reply with
	// Conversation.ApplyReply, once per attempt, whether or not Send also
	// answers an error. Implementations are stateless translators — endpoint is
	// read from prov per call and key carries the resolved credential, so a
	// re-Loaded provider (rotated key, moved endpoint) takes effect immediately.
	// Model and provider selection — including fallback — belong to the
	// application layer.
	//
	// In stream mode onEvent receives domain events as they arrive (deltas,
	// completed tool calls, finished/error). In non-stream mode the
	// implementation emits a single delta carrying the full content followed
	// by finished, so callers consume both modes uniformly. onEvent may be
	// nil.
	//
	// Failures report a stable error identity. The application routes on
	// that identity: rate-limited tries another provider, a dead credential
	// marks a provider dead, context overflow compacts rather than falls
	// back. The message is safe to show; upstream detail stays internal.
	Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, key string, accountID string, model entity.Model, onEvent event.TurnEventHandler) (entity.TextReply, error)
}

// CachePinger is the optional ability to say whether a request may be sent
// again only to keep the provider's prompt cache warm: with a small output
// cap and nothing else changed, so it reads the same cached prefix. An
// adapter without it is never pinged.
type CachePinger interface {
	CanPingCache(prov *aggregate.Provider, model entity.Model) bool
}

// CompactionSanitizer is the optional provider capability that owns
// prefix-bound replay artifacts. When compaction replaces the conversation
// prefix, signatures recorded against the old prefix cannot be replayed;
// adapters that emit such artifacts implement this method to return a tail
// with those artifacts removed. The input and its messages are not mutated;
// order and length are preserved so the caller can persist the rewritten
// tail alongside the checkpoint. The summary request itself keeps the
// artifacts, because dropping them would miss the turns' prompt cache; it is
// sanitized only when it has to be refitted or the provider refuses it.
//
// Adapters whose replay artifacts remain valid across a prefix change do
// not implement this capability.
type CompactionSanitizer interface {
	SanitizeCompactedTail(tail []entity.Message) []entity.Message
}
