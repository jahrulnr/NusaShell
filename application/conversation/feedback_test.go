package appconversation

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/messagefeedback"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// feedbackRepo opens the real store adapter on a scratch database — the
// app tests exercise the port's contract, not a fake's.
func feedbackRepo(t *testing.T) *repomessagefeedback.Repository {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return repomessagefeedback.New(db)
}

// roomMessages sends one turn and answers the stored lines — the user's
// and the assistant's "pong".
func roomMessages(t *testing.T, app *ConversationApp, convID string) (userID, assistantID string) {
	t.Helper()
	if _, err := app.Send(t.Context(), convID, "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	msgs, err := app.History(t.Context(), convID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		switch m.Role() {
		case enum.RoleUser:
			userID = m.ID()
		case enum.RoleAssistant:
			assistantID = m.ID()
		}
	}
	if userID == "" || assistantID == "" {
		t.Fatalf("room %s must hold a user line and an assistant reply: %+v", convID, msgs)
	}
	return userID, assistantID
}

func TestRateMessage(t *testing.T) {
	app, _ := fixture(t, okHandler)
	repo := feedbackRepo(t)
	app.feedbacks = repo
	ctx := t.Context()
	userID, assistantID := roomMessages(t, app, "r1")

	// A user line cannot be rated.
	_, err := app.RateMessage(ctx, "r1", userID, "like", "")
	if !errors.Is(err, ErrMessageNotRateable) {
		t.Fatalf("user message rating: %v", err)
	}
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("user message rating status = %d", apperror.As(err).StatusCode())
	}

	// An assistant reply stores the verdict and trimmed reason.
	fb, err := app.RateMessage(ctx, "r1", assistantID, "dislike", "  too terse  ")
	if err != nil {
		t.Fatal(err)
	}
	if fb.Verdict().String() != "dislike" || fb.Reason() != "too terse" {
		t.Fatalf("rating = %q/%q", fb.Verdict(), fb.Reason())
	}
	stored, err := repo.Get(ctx, drepo.MessageFeedbackKey{ConversationID: "r1", MessageID: assistantID})
	if err != nil {
		t.Fatal(err)
	}
	if stored.Verdict() != fb.Verdict() || stored.Reason() != fb.Reason() {
		t.Fatalf("stored = %q/%q", stored.Verdict(), stored.Reason())
	}

	// The read map the DTO consumes carries it under the message id.
	all, err := app.MessageFeedbacks(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if got := all[assistantID]; got.Verdict().String() != "dislike" {
		t.Fatalf("read map = %+v", all)
	}
	if _, ok := all[userID]; ok {
		t.Fatal("a user line must never carry a rating")
	}

	// A bad verdict and an over-long reason are refused before storage.
	if _, err := app.RateMessage(ctx, "r1", assistantID, "meh", ""); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("bad verdict status = %v", err)
	}
	long := make([]rune, 501)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := app.RateMessage(ctx, "r1", assistantID, "like", string(long)); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("long reason status = %v", err)
	}

	// Missing thread and missing message are the package's 404s.
	if _, err := app.RateMessage(ctx, "nope", assistantID, "like", ""); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing thread status = %v", err)
	}
	if _, err := app.RateMessage(ctx, "r1", "m_missing", "like", ""); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing message status = %v", err)
	}
}

func TestClearMessageFeedback(t *testing.T) {
	app, _ := fixture(t, okHandler)
	repo := feedbackRepo(t)
	app.feedbacks = repo
	ctx := t.Context()
	userID, assistantID := roomMessages(t, app, "r1")

	// Clearing a reply that was never rated is a no-op.
	if err := app.ClearMessageFeedback(ctx, "r1", assistantID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.RateMessage(ctx, "r1", assistantID, "like", "nice"); err != nil {
		t.Fatal(err)
	}
	if err := app.ClearMessageFeedback(ctx, "r1", assistantID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, drepo.MessageFeedbackKey{ConversationID: "r1", MessageID: assistantID}); !errors.Is(err, drepo.ErrMessageFeedbackNotFound) {
		t.Fatalf("cleared rating still stored: %v", err)
	}
	// A user line refuses the same way a rating would.
	if err := app.ClearMessageFeedback(ctx, "r1", userID); !errors.Is(err, ErrMessageNotRateable) {
		t.Fatalf("user message clear: %v", err)
	}
}

// Deleting the room takes its ratings with it; another room's stay.
func TestDeleteRemovesFeedback(t *testing.T) {
	app, _ := fixture(t, okHandler)
	repo := feedbackRepo(t)
	app.feedbacks = repo
	ctx := t.Context()
	_, a1 := roomMessages(t, app, "r1")
	_, a2 := roomMessages(t, app, "r2")
	for _, key := range []drepo.MessageFeedbackKey{
		{ConversationID: "r1", MessageID: a1},
		{ConversationID: "r2", MessageID: a2},
	} {
		if err := repo.Set(ctx, key, mustFeedback(t, "like", "")); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.Delete(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	waitWorkers(t, app, 0)
	left, err := repo.ForConversation(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("r1 ratings left: %+v", left)
	}
	if _, err := repo.Get(ctx, drepo.MessageFeedbackKey{ConversationID: "r2", MessageID: a2}); err != nil {
		t.Fatalf("r2's rating must stay: %v", err)
	}
}

func mustFeedback(t *testing.T, verdict, reason string) valueobject.MessageFeedback {
	t.Helper()
	fb, err := valueobject.NewMessageFeedback(verdict, reason, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return fb
}
