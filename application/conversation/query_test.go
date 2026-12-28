package appconversation

import (
	"context"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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

// A skill builder room is machinery like a review room: the list leaves it
// out — owner-started and review-nominated alike — while SkillBuilds
// answers exactly the build rooms, never a review room or an ordinary
// thread.
func TestListHidesSkillBuildRooms(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	save := func(id string, mark func(*aggregate.Conversation) error) {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if mark != nil {
			if err := mark(conv); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.deps.Convs.Save(ctx, conv); err != nil {
			t.Fatal(err)
		}
	}
	save("c_build_owner", func(c *aggregate.Conversation) error {
		b, err := valueobject.NewSkillBuild(valueobject.SkillBuildOwner, "")
		if err != nil {
			return err
		}
		return c.SetBuild(b)
	})
	save("c_build_named", func(c *aggregate.Conversation) error {
		b, err := valueobject.NewSkillBuild("c_review_src", "")
		if err != nil {
			return err
		}
		return c.SetBuild(b)
	})
	save("c_review", func(c *aggregate.Conversation) error { return c.SetReviewOf("conv:src") })
	save("c_auto", func(c *aggregate.Conversation) error { return c.SetAutomationID("au_1") })
	save("c_plain", nil)

	list, err := app.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, info := range list {
		seen[info.ID] = true
	}
	for _, id := range []string{"c_build_owner", "c_build_named"} {
		if seen[id] {
			t.Fatalf("a skill builder room surfaced in the list: %s", id)
		}
	}
	for _, id := range []string{"c_review", "c_auto", "c_plain"} {
		want := id != "c_review" // review rooms are machinery too: hidden
		if seen[id] != want {
			t.Fatalf("room %s list presence = %v, want %v", id, seen[id], want)
		}
	}

	builds, err := app.SkillBuilds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, row := range builds {
		got[row.ID] = true
	}
	if len(builds) != 2 || !got["c_build_owner"] || !got["c_build_named"] {
		t.Fatalf("SkillBuilds = %+v, want exactly the two build rooms", builds)
	}
}

// queryBuildOutcomes is the outcome store double the builds list decorates
// from: a fixed map by room id.
type queryBuildOutcomes struct {
	byRoom map[string]drepo.SkillBuildOutcome
}

func (f queryBuildOutcomes) Record(context.Context, drepo.SkillBuildOutcome) error { return nil }
func (f queryBuildOutcomes) All(context.Context) (map[string]drepo.SkillBuildOutcome, error) {
	return f.byRoom, nil
}
func (f queryBuildOutcomes) Prune(context.Context, []string, time.Time) error { return nil }

// SkillBuilds decorates each builder row with its recorded outcome; a room
// with none stays bare, and the ordinary list never carries the field —
// builder rooms are not in it at all.
func TestSkillBuildsDecoratesOutcome(t *testing.T) {
	app, _ := fixture(t, okHandler)
	WithSkillBuildOutcomes(queryBuildOutcomes{byRoom: map[string]drepo.SkillBuildOutcome{
		"c_build": {RoomID: "c_build", Result: enum.SkillBuildInstalled, Skill: "md-to-csv", ChangeID: "sprop_1"},
	}})(app)
	ctx := t.Context()

	conv, err := aggregate.NewConversation("c_build")
	if err != nil {
		t.Fatal(err)
	}
	b, err := valueobject.NewSkillBuild(valueobject.SkillBuildOwner, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetBuild(b); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}

	builds, err := app.SkillBuilds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(builds) != 1 {
		t.Fatalf("SkillBuilds = %+v, want the one build room", builds)
	}
	o := builds[0].BuildOutcome
	if o == nil || o.Result != enum.SkillBuildInstalled || o.Skill != "md-to-csv" || o.ChangeID != "sprop_1" {
		t.Fatalf("BuildOutcome = %+v, want the stored installed outcome", o)
	}
}
