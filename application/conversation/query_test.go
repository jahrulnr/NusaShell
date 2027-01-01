package appconversation

import (
	"testing"
	"time"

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

// Exists answers from the stored record, not the app's room projection: a
// detached side room is hidden from Info (404) yet still on disk, so it
// exists; only a truly missing record answers false. Board actor status
// reads this — a detached room must never render "room removed".
func TestExistsReadsStoredRoomNotProjection(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()

	if exists, err := app.Exists(ctx, "never-stored"); err != nil || exists {
		t.Fatalf("missing room exists=%v err=%v, want false, nil", exists, err)
	}

	plain, err := aggregate.NewConversation("plain")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, plain); err != nil {
		t.Fatal(err)
	}
	if exists, err := app.Exists(ctx, "plain"); err != nil || !exists {
		t.Fatalf("stored room exists=%v err=%v, want true, nil", exists, err)
	}

	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation("side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, side); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.DetachSide(ctx, "side", "lead", enum.RoomSidekick, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Info(ctx, "side"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("detached Info → %v, want 404", err)
	}
	if exists, err := app.Exists(ctx, "side"); err != nil || !exists {
		t.Fatalf("detached room exists=%v err=%v, want true, nil — stored is not removed", exists, err)
	}

	if err := app.deps.Convs.Delete(ctx, "plain"); err != nil {
		t.Fatal(err)
	}
	if exists, err := app.Exists(ctx, "plain"); err != nil || exists {
		t.Fatalf("deleted room exists=%v err=%v, want false, nil", exists, err)
	}

	if _, err := app.Exists(ctx, "bad/id"); err == nil {
		t.Fatal("invalid id answered a nil error")
	}
}
