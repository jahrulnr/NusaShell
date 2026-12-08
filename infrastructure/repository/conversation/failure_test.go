package repoconversation

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A failed turn's outcome is room metadata: it survives the same reload the
// client makes before offering Retry, without becoming a history message.
func TestTurnFailureRoundTrip(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	conv := unsavedRoom(t)
	at := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	conv.Fail(valueobject.TurnFailure{Status: 503, Code: "offline", Message: "no internet connection", At: at})
	if err := repo.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	failure, ok := loaded.Failure()
	if !ok || failure.Status != 503 || failure.Code != "offline" || failure.Message != "no internet connection" || !failure.At.Equal(at) {
		t.Fatalf("loaded failure = %+v, %v", failure, ok)
	}
	info, err := repo.Info(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.Failure == nil || info.Failure.Code != "offline" || info.Failure.Message != "no internet connection" {
		t.Fatalf("info failure = %+v", info.Failure)
	}

	loaded.SetTerminal("completed")
	if _, ok := loaded.Failure(); ok {
		t.Fatal("a non-failed terminal must clear the stored failure")
	}
}

// afterText is part of the stored outcome: a failure that landed after the
// turn wrote text survives the reload the client makes before it draws the
// incomplete-answer card.
func TestTurnFailureAfterTextRoundTrip(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	conv := unsavedRoom(t)
	conv.Fail(valueobject.TurnFailure{Status: 502, Message: "upstream gone", At: time.Now(), AfterText: true})
	if err := repo.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	failure, ok := loaded.Failure()
	if !ok || !failure.AfterText {
		t.Fatalf("loaded failure = %+v, %v; want AfterText", failure, ok)
	}
	info, err := repo.Info(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.Failure == nil || !info.Failure.AfterText {
		t.Fatalf("info failure = %+v, want AfterText", info.Failure)
	}
}
