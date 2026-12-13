package appconversation

import (
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestConversationQueries(t *testing.T) {
	app, _ := fixture(t, okHandler)
	result, err := app.Send(t.Context(), "query-room", "gw1", "m1", "hello", nil, appjob.SendOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	info, err := app.Info(t.Context(), result.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "query-room" || info.MessageCount != 2 || info.BindingStatus != enum.BindingOK {
		t.Fatalf("Info = %+v", info)
	}

	list, err := app.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "query-room" || list[0].BindingStatus != enum.BindingOK {
		t.Fatalf("List = %+v", list)
	}

	history, err := app.History(t.Context(), result.ConversationID, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].Role() != enum.RoleUser || history[0].Content() != "hello" {
		t.Fatalf("History range = %+v", history)
	}
	last, err := app.History(t.Context(), result.ConversationID, -1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(last) != 1 || last[0].Role() != enum.RoleAssistant || last[0].Content() != "pong" {
		t.Fatalf("History latest = %+v", last)
	}

	if _, err := app.Info(t.Context(), "missing"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing Info → %v, want 404", err)
	}
	if _, err := app.History(t.Context(), "missing", 0, 1); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing History → %v, want 404", err)
	}
}

// A skill review room is machinery, not an owner thread: the list leaves it
// out entirely — it has no lead to be reached through, so the room's own
// mark is the whole rule.
func TestListHidesReviewRooms(t *testing.T) {
	app, _ := fixture(t, okHandler)
	review, err := aggregate.NewConversation("review-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := review.SetReviewOf("conv:src"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), review); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "plain", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}

	list, err := app.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range list {
		if row.ID == "review-room" {
			t.Fatalf("review room listed among threads: %+v", row)
		}
	}
	if len(list) != 1 || list[0].ID != "plain" {
		t.Fatalf("List = %+v, want only the ordinary room", list)
	}
}
