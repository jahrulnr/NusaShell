package appcontrol

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A busy room takes every board event through its running turn: five wakes
// are five steers, and the queue stays untouched.
func TestSendEventSteersIntoABusyRoom(t *testing.T) {
	steers := &fakeSteers{taken: true}
	q := &fakeQueue{}
	app, _, turns := setupSteer(t, q, nil, steers)
	turns.setBusy("c_other")
	for i := 0; i < 5; i++ {
		out, err := app.SendEvent(t.Context(), EventInput{Thread: "c_other", Text: "Board: tickets you watch changed.", Title: "Tickets you watch changed"})
		if err != nil {
			t.Fatal(err)
		}
		if out["delivery"] != "steer" {
			t.Fatalf("delivery = %v, want steer", out["delivery"])
		}
	}
	if len(steers.inputs) != 5 {
		t.Fatalf("steers = %d, want 5", len(steers.inputs))
	}
	if len(q.enqueued) != 0 {
		t.Fatalf("enqueued = %v, want none", q.enqueued)
	}
	for _, in := range steers.inputs {
		if in.Event == nil || in.Event.Source != valueobject.EventSourceBoard || in.Event.Title != "Tickets you watch changed" {
			t.Fatalf("steer input event = %+v, want the board event", in.Event)
		}
	}
}

// An idle room starts a turn for the event at once: position zero is a turn,
// not a queue entry, and no steer is attempted.
func TestSendEventOnAnIdleRoomStartsATurn(t *testing.T) {
	steers := &fakeSteers{taken: true}
	q := &fakeQueue{}
	app, _, _ := setupSteer(t, q, nil, steers)
	out, err := app.SendEvent(t.Context(), EventInput{Thread: "c_other", Text: "wake", Title: "Tickets you watch changed"})
	if err != nil {
		t.Fatal(err)
	}
	if out["delivery"] != "turn" {
		t.Fatalf("delivery = %v, want turn", out["delivery"])
	}
	if len(steers.inputs) != 0 {
		t.Fatalf("steers = %d, want none on an idle room", len(steers.inputs))
	}
	if len(q.enqueued) != 1 || q.events[0] == nil || q.events[0].Source != valueobject.EventSourceBoard {
		t.Fatalf("enqueued = %v events = %+v, want one board event", q.enqueued, q.events)
	}
}

// A room already waiting takes the event behind what is there: one enqueue,
// provenance board, origin board.
func TestSendEventQueuesBehindAWaitingRoom(t *testing.T) {
	steers := &fakeSteers{taken: true}
	q := &fakeQueue{depth: 1}
	app, _, _ := setupSteer(t, q, nil, steers)
	out, err := app.SendEvent(t.Context(), EventInput{Thread: "c_other", Text: "wake", Title: "Tickets you watch changed"})
	if err != nil {
		t.Fatal(err)
	}
	if out["delivery"] != "queued" {
		t.Fatalf("delivery = %v, want queued", out["delivery"])
	}
	if len(q.enqueued) != 1 {
		t.Fatalf("enqueued = %v, want one", q.enqueued)
	}
	if q.events[0] == nil || q.events[0].Source != valueobject.EventSourceBoard {
		t.Fatalf("event = %+v, want the board event", q.events[0])
	}
	if q.origins[0].Kind != enum.TurnOriginBoard {
		t.Fatalf("origin = %+v, want board", q.origins[0])
	}
}

// A room waiting on the owner's permission answer refuses the event with the
// ladder's own 409; Wake reports that as a skip, not a failure — nothing was
// written and the board keeps its watch.
func TestWakeSkipsARoomWaitingOnPermission(t *testing.T) {
	q := &fakeQueue{}
	app, rooms, _ := setupSteer(t, q, nil, &fakeSteers{})
	rooms.approvals = map[string][]valueobject.ApprovalRequest{"c_other": {{}}}
	if _, err := app.SendEvent(t.Context(), EventInput{Thread: "c_other", Text: "wake", Title: "Tickets you watch changed"}); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("SendEvent = %v, want 409", err)
	}
	out, err := app.Wake(t.Context(), "c_other", "wake")
	if err != nil {
		t.Fatalf("Wake = %v, want nil — a permission wait is a skip, not a failure", err)
	}
	if out.Delivery != "skipped" || out.Reason != "permission" {
		t.Fatalf("outcome = %+v, want skipped/permission", out)
	}
	if len(q.enqueued) != 0 {
		t.Fatalf("enqueued = %v, want none", q.enqueued)
	}
}

// A full queue refuses the event with the ladder's own 429; Wake reports a
// skip so the board does not retry or drop the watch.
func TestWakeSkipsAFullQueue(t *testing.T) {
	q := &fakeQueue{full: true}
	app, _, _ := setupSteer(t, q, nil, &fakeSteers{})
	if _, err := app.SendEvent(t.Context(), EventInput{Thread: "c_other", Text: "wake", Title: "Tickets you watch changed"}); apperror.As(err).StatusCode() != 429 {
		t.Fatalf("SendEvent = %v, want 429", err)
	}
	out, err := app.Wake(t.Context(), "c_other", "wake")
	if err != nil {
		t.Fatalf("Wake = %v, want nil — a full queue is a skip, not a failure", err)
	}
	if out.Delivery != "skipped" || out.Reason != "full" {
		t.Fatalf("outcome = %+v, want skipped/full", out)
	}
	if len(q.enqueued) != 0 {
		t.Fatalf("enqueued = %v, want none", q.enqueued)
	}
}

// A turn that took no input leaves the event to the queue, and the queue
// reuses the acceptance row the steer attempt already wrote: the text exists
// once, with the board event riding it.
func TestSendEventFallsBackWithTheSteersRecord(t *testing.T) {
	rec, err := entity.NewUserMessage(valueobject.UserInput{Text: "wake"})
	if err != nil {
		t.Fatal(err)
	}
	steers := &fakeSteers{record: &rec}
	q := &fakeQueue{}
	app, _, turns := setupSteer(t, q, nil, steers)
	turns.setBusy("c_other")
	out, err := app.SendEvent(t.Context(), EventInput{Thread: "c_other", Text: "wake", Title: "Tickets you watch changed"})
	if err != nil {
		t.Fatal(err)
	}
	if out["delivery"] != "queued" {
		t.Fatalf("delivery = %v, want queued", out["delivery"])
	}
	if len(q.accepted) != 1 || q.accepted[0] == nil || q.accepted[0].ID() != rec.ID() {
		t.Fatalf("accepted = %+v, want the steer's row", q.accepted)
	}
	if q.events[0] == nil || q.events[0].Source != valueobject.EventSourceBoard {
		t.Fatalf("event = %+v, want the board event", q.events[0])
	}
}

// A room that is gone is the board's problem to forget: Wake passes the 404
// through untouched.
func TestWakePassesAnUnknownRoomThrough(t *testing.T) {
	app, _, _ := setupSteer(t, &fakeQueue{}, nil, &fakeSteers{})
	if _, err := app.Wake(t.Context(), "c_gone", "wake"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("Wake = %v, want 404", err)
	}
}
