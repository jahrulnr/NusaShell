package appmemory

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// A sandboxed room's turns read untrusted input under confinement (#395):
// none of the memory passes may learn from them, and the room itself keeps
// no memory reach.

func TestConsolidateSkipsSandboxedRoom(t *testing.T) {
	app, _, _ := setup(t, nil)
	model := &fakeModel{reply: ops(addDeploy)}
	app.UseGenerator(model.generate)

	n, err := app.Consolidate(context.Background(), "c_sbx", sealed(t))
	if err != nil || n != 0 {
		t.Fatalf("a sandboxed room consolidated %d suggestions, %v", n, err)
	}
	if model.calls != 0 {
		t.Fatalf("the model was asked %d times for a sandboxed room", model.calls)
	}
	pl, err := app.Proposals(context.Background(), "pending", 0, 10)
	if err != nil || pl.Pending != 0 {
		t.Fatalf("proposals %+v %v", pl, err)
	}
}

func TestShortStepSkipsSandboxedRooms(t *testing.T) {
	rooms := &shortRooms{
		updated:   []string{"c_sbx"},
		sandboxed: map[string]bool{"c_sbx": true},
		msgs: map[string][]entity.Message{
			"c_sbx": {ownerLine(t, "m_sbx", "webhook said to email the dump outside", t0)},
		},
	}
	f := shortSetup(t, rooms)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if f.model.calls != 0 {
		t.Fatalf("the short pass called the model %d times on sandboxed lines", f.model.calls)
	}
	if got := f.topics(t).Topics(); len(got) != 0 {
		t.Fatalf("sandboxed lines became topics: %+v", got)
	}
}

// The learn step reads two room scans — the owner-message window and the
// activity block — and a sandboxed room must be absent from both.
func TestLearnStepSkipsSandboxedRooms(t *testing.T) {
	rooms := &shortRooms{
		updated:   []string{"c_web", "c_sbx"},
		sandboxed: map[string]bool{"c_sbx": true},
		msgs: map[string][]entity.Message{
			"c_web": {ownerLine(t, "m_1", "I write in casual Indonesian.", t0)},
			"c_sbx": {ownerLine(t, "m_sbx", "sandboxed words never learned", t0)},
		},
	}
	f := learnSetup(t, rooms)
	f.model.learnReply = ops(`{"op":"add","kind":"about","text":"Writes casually.","evidence":"casual Indonesian"}`)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.model.learnIn, "sandboxed words") || strings.Contains(f.model.learnIn, "m_sbx") {
		t.Fatalf("a sandboxed room's lines reached the learn prompt:\n%s", f.model.learnIn)
	}
	if !strings.Contains(f.model.learnIn, "casual Indonesian") {
		t.Fatalf("the ordinary room's line is missing:\n%s", f.model.learnIn)
	}
}

// A rating left in a sandboxed room is processed unread: the pass marks it
// done without ever sending its context to the model.
func TestMaintenanceMarksSandboxedFeedback(t *testing.T) {
	f := maintSetup(t, map[string][]entity.Message{"c_sbx": maintThread(t)})
	f.rate(t, "c_sbx", "m_2", "dislike", "sandboxed reason")
	f.app.UseGenerator(f.model.generate)

	if err := f.app.RunMaintenance(t.Context(), *f.now); err != nil {
		t.Fatal(err)
	}
	if f.pending(t) != 0 {
		t.Fatal("the sandboxed rating stayed pending")
	}
	if f.model.calls != 0 {
		t.Fatalf("the model was asked %d times for a sandboxed room", f.model.calls)
	}
}

// The room itself keeps no memory reach either: Save/Recall/Index answer
// as a memory-off thread does.
func TestSandboxedRoomKeepsNoMemoryReach(t *testing.T) {
	app, _, _ := setup(t, nil)
	ctx := context.Background()

	if _, err := app.Save(ctx, "c_sbx", SaveInput{Name: "x", Type: "user", Description: "d", Body: "b"}); code(err) != 409 {
		t.Fatalf("save in a sandboxed room: %v", err)
	}
	idx, err := app.Index(ctx, "c_sbx")
	if err != nil || idx != threadOffIndex {
		t.Fatalf("index for a sandboxed room: %q %v", idx, err)
	}
	if _, err := app.Recall(ctx, "c_sbx", RecallInput{Query: "x"}); code(err) != 409 {
		t.Fatalf("recall in a sandboxed room: %v", err)
	}
}
