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

// A worker whose parent still exists is reached from the parent's Workers
// tab, never the thread list; one whose parent is gone is an orphan and
// surfaces as an ordinary row, like a sidekick's.
func TestListHidesWorkersOfLivingParents(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	save := func(id string, setWorker func(*aggregate.Conversation) error) {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if setWorker != nil {
			if err := setWorker(conv); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.deps.Convs.Save(ctx, conv); err != nil {
			t.Fatal(err)
		}
	}
	save("c_parent", nil)
	save("c_worker", func(c *aggregate.Conversation) error {
		return c.SetWorker("c_parent", "", enum.WorkerEnvelopeRead, false)
	})
	save("c_orphan", func(c *aggregate.Conversation) error {
		return c.SetWorker("c_gone", "", enum.WorkerEnvelopeRead, false)
	})
	save("c_plain", nil)

	ids := func() map[string]bool {
		list, err := app.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, row := range list {
			out[row.ID] = true
		}
		return out
	}
	got := ids()
	if got["c_worker"] {
		t.Fatal("a living parent's worker listed as a thread")
	}
	for _, want := range []string{"c_parent", "c_orphan", "c_plain"} {
		if !got[want] {
			t.Fatalf("List lacks %s: %v", want, got)
		}
	}

	// The parent deleted, its worker is an orphan and lists like any room.
	if err := app.deps.Convs.Delete(ctx, "c_parent"); err != nil {
		t.Fatal(err)
	}
	if !ids()["c_worker"] {
		t.Fatal("an orphaned worker stayed hidden after its parent was deleted")
	}
}

// Workers answers exactly the parent's worker set — never another parent's
// workers or ordinary rooms — and an unknown parent answers an empty set.
func TestWorkersAnswersTheParentsSet(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	save := func(id, parent string) {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if parent != "" {
			if err := conv.SetWorker(parent, "", enum.WorkerEnvelopeRead, false); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.deps.Convs.Save(ctx, conv); err != nil {
			t.Fatal(err)
		}
	}
	save("c_parent", "")
	save("w_one", "c_parent")
	save("w_two", "c_parent")
	save("w_other", "c_other")
	save("c_plain", "")

	rows, err := app.Workers(ctx, "c_parent")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, row := range rows {
		got[row.ID] = true
	}
	if len(rows) != 2 || !got["w_one"] || !got["w_two"] {
		t.Fatalf("Workers(c_parent) = %+v, want exactly w_one and w_two", rows)
	}
	for _, row := range rows {
		if row.WorkerOf != "c_parent" {
			t.Fatalf("worker row %+v names parent %q", row, row.WorkerOf)
		}
	}

	rows, err = app.Workers(ctx, "c_missing")
	if err != nil || len(rows) != 0 {
		t.Fatalf("Workers(c_missing) = %+v, %v — want an empty set, no error", rows, err)
	}
	rows, err = app.Workers(ctx, "")
	if err != nil || len(rows) != 0 {
		t.Fatalf("Workers(\"\") = %+v, %v — want an empty set, no error", rows, err)
	}
}
