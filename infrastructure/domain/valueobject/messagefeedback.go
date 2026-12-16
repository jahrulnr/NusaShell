package valueobject

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// MessageFeedbackReasonMax bounds the optional reason, in runes after
// trimming.
const MessageFeedbackReasonMax = 500

var (
	ErrFeedbackVerdict       = errors.New("feedback verdict must be like or dislike")
	ErrFeedbackReasonTooLong = errors.New("feedback reason is longer than 500 characters")
)

// MessageFeedback is the owner's rating of one assistant reply: the
// verdict, the optional reason they gave, and when the rating last
// changed. A rating is replaced as a whole — there is no partial update
// of a reason. processedAt stays zero until the nightly memory pass has
// read the reason.
type MessageFeedback struct {
	verdict     enum.FeedbackVerdict
	reason      string
	updatedAt   time.Time
	processedAt time.Time
}

// NewMessageFeedback builds a rating. The reason is trimmed; an empty
// reason is valid.
func NewMessageFeedback(verdict string, reason string, now time.Time) (MessageFeedback, error) {
	v, ok := enum.ParseFeedbackVerdict(verdict)
	if !ok {
		return MessageFeedback{}, ErrFeedbackVerdict
	}
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > MessageFeedbackReasonMax {
		return MessageFeedback{}, ErrFeedbackReasonTooLong
	}
	return MessageFeedback{verdict: v, reason: reason, updatedAt: now}, nil
}

func (f MessageFeedback) Verdict() enum.FeedbackVerdict { return f.verdict }
func (f MessageFeedback) Reason() string                { return f.reason }
func (f MessageFeedback) UpdatedAt() time.Time          { return f.updatedAt }
func (f MessageFeedback) ProcessedAt() time.Time        { return f.processedAt }

// Pending reports whether the rating carries a reason the memory pass
// has not read yet.
func (f MessageFeedback) Pending() bool {
	return f.reason != "" && f.processedAt.IsZero()
}

// WithProcessed returns a copy stamped as read by the memory pass at at.
func (f MessageFeedback) WithProcessed(at time.Time) MessageFeedback {
	f.processedAt = at
	return f
}

// SetUpdatedAt restores the persisted timestamp. Repository hydration only.
func (f *MessageFeedback) SetUpdatedAt(t time.Time) { f.updatedAt = t }

// SetProcessedAt restores the persisted read stamp. Repository hydration
// only.
func (f *MessageFeedback) SetProcessedAt(t time.Time) { f.processedAt = t }
