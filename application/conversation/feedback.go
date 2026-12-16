package appconversation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ErrMessageNotRateable refuses a rating on a line that is not an
// assistant reply with text.
var ErrMessageNotRateable = errors.New("only an assistant reply with text can be rated")

// WithMessageFeedbacks sets where the owner's ratings of replies are kept.
func WithMessageFeedbacks(f drepo.MessageFeedbacks) Option {
	return func(app *ConversationApp) { app.feedbacks = f }
}

// MessageFeedbacks answers the thread's ratings keyed by message id — the
// read half of the message DTO's feedback field.
func (app *ConversationApp) MessageFeedbacks(ctx context.Context, convID string) (map[string]valueobject.MessageFeedback, error) {
	f, err := app.feedbackStore()
	if err != nil {
		return nil, err
	}
	return f.ForConversation(ctx, convID)
}

// RateMessage stores the owner's verdict — and optional reason — on one
// reply, replacing any rating it already had. Only an assistant reply
// with text is rateable; the rules live on the domain objects, this
// sequences the load, the check, and the store.
func (app *ConversationApp) RateMessage(ctx context.Context, convID, msgID, verdict, reason string) (valueobject.MessageFeedback, error) {
	f, err := app.feedbackStore()
	if err != nil {
		return valueobject.MessageFeedback{}, err
	}
	msg, err := app.ratedMessage(ctx, convID, msgID)
	if err != nil {
		return valueobject.MessageFeedback{}, err
	}
	if !msg.Rateable() {
		return valueobject.MessageFeedback{}, apperror.New(409, ErrMessageNotRateable.Error(), ErrMessageNotRateable)
	}
	fb, err := valueobject.NewMessageFeedback(verdict, reason, time.Now())
	if err != nil {
		return valueobject.MessageFeedback{}, apperror.New(400, err.Error(), err)
	}
	if err := f.Set(ctx, drepo.MessageFeedbackKey{ConversationID: convID, MessageID: msgID}, fb); err != nil {
		return valueobject.MessageFeedback{}, err
	}
	app.notifyChanged(convID)
	return fb, nil
}

// ClearMessageFeedback removes the reply's rating. A reply that had none
// clears the same way; a line that cannot carry a rating refuses.
func (app *ConversationApp) ClearMessageFeedback(ctx context.Context, convID, msgID string) error {
	f, err := app.feedbackStore()
	if err != nil {
		return err
	}
	msg, err := app.ratedMessage(ctx, convID, msgID)
	if err != nil {
		return err
	}
	if !msg.Rateable() {
		return apperror.New(409, ErrMessageNotRateable.Error(), ErrMessageNotRateable)
	}
	if err := f.Delete(ctx, drepo.MessageFeedbackKey{ConversationID: convID, MessageID: msgID}); err != nil {
		return err
	}
	app.notifyChanged(convID)
	return nil
}

func (app *ConversationApp) feedbackStore() (drepo.MessageFeedbacks, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.feedbacks == nil {
		return nil, apperror.New(503, "message feedback is unavailable", nil)
	}
	return app.feedbacks, nil
}

// ratedMessage finds msgID in the room's whole history — the same slice
// History serves, sealed segments included — or answers the not-found a
// missing message gets everywhere else.
func (app *ConversationApp) ratedMessage(ctx context.Context, convID, msgID string) (entity.Message, error) {
	msgs, err := app.depsSnapshot().Convs.LoadAt(ctx, convID, 0, 0)
	if err != nil {
		return entity.Message{}, err
	}
	for _, m := range msgs {
		if m.ID() == msgID {
			return m, nil
		}
	}
	return entity.Message{}, apperror.NewNotFoundError("message "+msgID, fmt.Errorf("no message %s in %s", msgID, convID))
}
