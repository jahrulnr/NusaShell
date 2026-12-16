package repository

import (
	"context"
	"time"
)

// ThreadVector is one indexed thread message: the embedding of the text a
// user or assistant message carried, keyed by the message's position in the
// room's logical history. CreatedAt is the message's own timestamp, not the
// vector's write time — a stored vector is valid only while it still names
// the message sitting at that position.
type ThreadVector struct {
	ConversationID string
	Seq            int
	Model          string
	Vector         []float32
	CreatedAt      time.Time
}

// ThreadVectorStore persists message embeddings for meaning search. The
// sentinel row (ConversationID "", Seq -1) records when the embedding role
// was first seen; scans never return it — ThreadVectorFloor reads it.
type ThreadVectorStore interface {
	// PutThreadVectors upserts rows by (conversation_id, seq).
	PutThreadVectors(ctx context.Context, rows []ThreadVector) error
	// ThreadVectors returns the window most recent rows (created_at desc)
	// for model within conversationIDs; an empty list means all
	// conversations. The sentinel row is never returned.
	ThreadVectors(ctx context.Context, model string, conversationIDs []string, window int) ([]ThreadVector, error)
	// ThreadVectorFloor returns the created-at floor recorded for model, the
	// time the indexer first ran under it, and whether one is recorded.
	ThreadVectorFloor(ctx context.Context, model string) (floor time.Time, ok bool, err error)
	// DeleteThreadVectors drops every vector of one conversation.
	DeleteThreadVectors(ctx context.Context, conversationID string) error
	// DeleteStaleThreadVectors drops rows whose model differs from the
	// current one, leaving the sentinel row alone.
	DeleteStaleThreadVectors(ctx context.Context, model string) error
}
