package repository

import (
	"context"
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

var ErrMessageFeedbackNotFound = errors.New("message feedback not found")

// MessageFeedbackKey names one reply's rating: the thread it lives in
// and the message id.
type MessageFeedbackKey struct {
	ConversationID string
	MessageID      string
}

// MessageFeedbackRow is one stored rating with the key it was read
// under.
type MessageFeedbackRow struct {
	Key      MessageFeedbackKey
	Feedback valueobject.MessageFeedback
}

// MessageFeedbacks keeps the owner's ratings of assistant replies.
type MessageFeedbacks interface {
	// Set stores the rating, replacing any rating the reply already has.
	Set(ctx context.Context, key MessageFeedbackKey, fb valueobject.MessageFeedback) error
	// Get answers the rating; a reply with none is ErrMessageFeedbackNotFound.
	Get(ctx context.Context, key MessageFeedbackKey) (valueobject.MessageFeedback, error)
	// Delete removes the rating. Deleting a reply with none is not an error.
	Delete(ctx context.Context, key MessageFeedbackKey) error
	// ForConversation answers every rating of the thread, keyed by message id.
	ForConversation(ctx context.Context, conversationID string) (map[string]valueobject.MessageFeedback, error)
	// DeleteConversation removes every rating of the thread and answers how many.
	DeleteConversation(ctx context.Context, conversationID string) (int64, error)
	// Pending answers up to limit ratings that have a reason and are not processed, oldest first.
	Pending(ctx context.Context, limit int) ([]MessageFeedbackRow, error)
	// MarkProcessed stamps the ratings at keys as processed at the time.
	MarkProcessed(ctx context.Context, keys []MessageFeedbackKey, at time.Time) error
}
