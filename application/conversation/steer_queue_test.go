package appconversation

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoinputqueue "github.com/jahrulnr/nusashell/infrastructure/repository/inputqueue"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// wireDurableQueue gives a gatedStack app the durable acceptance queue
// (ADR-0006) the stack does not wire: a store beside the room tree plus
// the inputqueue repository, the same pattern durableFixtureAt uses.
func wireDurableQueue(t *testing.T, app *ConversationApp) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	WithInputs(repoinputqueue.New(db))(app)
	if app.deps.Inputs == nil {
		t.Fatal("the durable queue wiring did not take effect")
	}
}

// startGatedSteer runs one send whose turn parks inside the gated tool,
// then steers into its live turn — the window in which a steer is both a
// pending mailbox entry and a waiting durable acceptance.
func startGatedSteer(t *testing.T, app *ConversationApp, tool *gatedTool, inputID, text string) (chan error, *appjob.SteeringReceipt) {
	t.Helper()
	box := appjob.NewSteeringInput()
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "run it", nil, appjob.SendOptions{Steering: box, LiveTurn: "turn-live"}, nil)
		sent <- err
	}()
	select {
	case <-tool.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never reached the gated tool")
	}
	receipt, ok := app.AcceptSteer(t.Context(), "room", "turn-live", valueobject.UserInput{Text: text, InputID: inputID})
	if !ok || receipt == nil {
		t.Fatalf("the steer into the live turn was refused: ok=%v receipt=%v", ok, receipt)
	}
	return sent, receipt
}

func waitSendDone(t *testing.T, sent chan error) {
	t.Helper()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("send: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never finished")
	}
}

// A steer into a running turn is not also a queue entry: while the tool
// still blocks, the durable record waits targeting the live turn, but the
// queue projection and the accepted-inputs list do not carry it — the
// owner sees it once, as the turn's pending steer. Once folded it is one
// user line in history, persisted, and the queue stays empty.
func TestSteerIntoLiveTurnIsNotAlsoAQueueEntry(t *testing.T) {
	app, _, tool, svc := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent, _ := startGatedSteer(t, app, tool, "in_steer_live", "also check X")

	rec, err := app.deps.Inputs.Get(ctx, "in_steer_live")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusWaiting || rec.TargetTurnID() != "turn-live" {
		t.Fatalf("held record = %s target %q, want waiting targeting turn-live", rec.Status(), rec.TargetTurnID())
	}
	proj, err := app.InputQueueProjection(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 0 {
		t.Fatalf("queue counted the held steer: waiting=%d, want 0", proj.Waiting)
	}
	open, err := app.AcceptedInputs(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 {
		t.Fatalf("accepted inputs listed the held steer: %+v", open)
	}

	close(tool.release)
	waitSendDone(t, sent)

	rows := userRowsWithText(t, app, "room", "also check X")
	if len(rows) != 1 {
		t.Fatalf("folded steer lines = %d, want exactly one", len(rows))
	}
	if rows[0].InputID() != "in_steer_live" {
		t.Fatalf("folded line inputId = %q, want in_steer_live", rows[0].InputID())
	}
	rec, err = app.deps.Inputs.Get(ctx, "in_steer_live")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusPersisted {
		t.Fatalf("folded record = %s, want persisted", rec.Status())
	}
	proj, err = app.InputQueueProjection(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 0 {
		t.Fatalf("queue kept counting the folded steer: waiting=%d, want 0", proj.Waiting)
	}
	if svc.lastSeen != "also check X" {
		t.Fatalf("second provider call saw %q, want the folded steer", svc.lastSeen)
	}
}

// Cancelling a steer from the queue tray withdraws both halves: the
// durable record and the live turn's mailbox entry. The words never reach
// history, the turn never sees them, and the receipt reports recalled —
// never the phantom claimed-with-nothing state.
func TestQueueCancelOfLiveSteerWithdrawsBothHalves(t *testing.T) {
	app, convs, tool, svc := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent, receipt := startGatedSteer(t, app, tool, "in_steer_cancel", "also check X")

	if err := app.RecallAcceptedInput(ctx, "room", "in_steer_cancel"); err != nil {
		t.Fatalf("queue cancel of the live steer: %v", err)
	}
	rec, err := app.deps.Inputs.Get(ctx, "in_steer_cancel")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusRecalled {
		t.Fatalf("record after queue cancel = %s, want recalled", rec.Status())
	}
	if rows := userRowsWithText(t, app, "room", "also check X"); len(rows) != 0 {
		t.Fatalf("cancelled words reached history before the fold: %+v", rows)
	}
	if err := app.RecallAcceptedInput(ctx, "room", "in_steer_cancel"); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("second queue cancel = %v, want 409 already-consumed", err)
	}

	close(tool.release)
	waitSendDone(t, sent)

	if rows := userRowsWithText(t, app, "room", "also check X"); len(rows) != 0 {
		t.Fatalf("cancelled words folded into history: %+v", rows)
	}
	if svc.lastSeen != "need a tool" {
		t.Fatalf("provider saw %q, want the tool turn alone — the fold must not deliver cancelled words", svc.lastSeen)
	}
	conv, err := convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(conv.Messages()) != 4 {
		t.Fatalf("history = %d msgs, want the 4 of a turn with no fold", len(conv.Messages()))
	}
	if receipt.State() != appjob.SteeringRecalled {
		t.Fatalf("receipt = %v, want recalled", receipt.State())
	}
}

// A steer-targeted record is a queue entry exactly while its turn is not
// live in this process: with no binding it counts and lists (the ADR-0006
// §3 fallback); the moment its turn binds, it leaves the queue; when the
// turn goes, it is a queue entry again.
func TestSteerTargetIsAQueueEntryOnlyWhileItsTurnLives(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_steerq", "gw1", "m1", "seed", nil, webSend(), nil); err != nil {
		t.Fatal(err)
	}
	// Wedge the room: an idle one drains the record below — correct behaviour,
	// but it would race the projection assertions this test is about. The
	// release runs at cleanup, after the last read.
	holdRoom(t, app, "c_steerq")
	gen, err := app.deps.Convs.RoomGeneration(ctx, "c_steerq")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(appjob.SteerInputPayload(&valueobject.UserInput{Text: "words for a gone turn", InputID: "in_steer_gone"}))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := entity.NewAcceptedInput("in_steer_gone", "c_steerq", gen, "app", "turn-gone", "words for a gone turn", string(payload), nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.deps.Inputs.Accept(ctx, rec); err != nil {
		t.Fatal(err)
	}

	proj, err := app.InputQueueProjection(ctx, "c_steerq")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 1 {
		t.Fatalf("gone turn's steer waiting = %d, want 1 — it is a genuine queue entry", proj.Waiting)
	}
	open, err := app.AcceptedInputs(ctx, "c_steerq")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].TargetTurnID() != "turn-gone" {
		t.Fatalf("accepted inputs = %+v, want the one steer targeting turn-gone", open)
	}

	release := app.bindSteering("c_steerq", "turn-gone", appjob.NewSteeringInput())
	proj, err = app.InputQueueProjection(ctx, "c_steerq")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 0 {
		t.Fatalf("live turn's steer waiting = %d, want 0", proj.Waiting)
	}
	open, err = app.AcceptedInputs(ctx, "c_steerq")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 {
		t.Fatalf("accepted inputs listed the live turn's steer: %+v", open)
	}

	release()
	proj, err = app.InputQueueProjection(ctx, "c_steerq")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 1 {
		t.Fatalf("released turn's steer waiting = %d, want 1 again", proj.Waiting)
	}
	open, err = app.AcceptedInputs(ctx, "c_steerq")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 {
		t.Fatalf("accepted inputs after release = %+v, want the steer back", open)
	}
}

// The fallback, whole-chain: a steer its turn never folds (the owner
// stops the turn inside the tool) is recalled as the steer acceptance and
// delivered exactly once by the next turn — never lost, never duplicated,
// and nothing is left waiting behind it.
func TestSteerTheTurnNeverFoldsBecomesOneNextTurn(t *testing.T) {
	app, _, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent, _ := startGatedSteer(t, app, tool, "in_steer_fallback", "also check X")

	if err := app.Cancel(ctx, "room"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("the cancelled send reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled send never returned")
	}

	waitForWithin(t, 20*time.Second, "the steer the turn never folded becoming the next turn", func() bool {
		rows := userRowsWithText(t, app, "room", "also check X")
		if len(rows) != 1 || rows[0].InputID() == "" {
			return false
		}
		rec, err := app.deps.Inputs.Get(ctx, rows[0].InputID())
		if err != nil || rec.Status() != enum.InputStatusPersisted {
			return false
		}
		orig, err := app.deps.Inputs.Get(ctx, "in_steer_fallback")
		if err != nil || orig.Status() != enum.InputStatusRecalled {
			return false
		}
		proj, err := app.InputQueueProjection(ctx, "room")
		return err == nil && proj.Waiting == 0
	})

	rows := userRowsWithText(t, app, "room", "also check X")
	if len(rows) != 1 {
		t.Fatalf("fallback deliveries = %d, want exactly one", len(rows))
	}
	rec, err := app.deps.Inputs.Get(ctx, rows[0].InputID())
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusPersisted {
		t.Fatalf("delivered record = %s, want persisted", rec.Status())
	}
	orig, err := app.deps.Inputs.Get(ctx, "in_steer_fallback")
	if err != nil {
		t.Fatal(err)
	}
	if orig.Status() != enum.InputStatusRecalled {
		t.Fatalf("original steer record = %s, want recalled", orig.Status())
	}
	proj, err := app.InputQueueProjection(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 0 {
		t.Fatalf("queue after the fallback = %d waiting, want 0", proj.Waiting)
	}
}

// The reviewer's regression: a steer that named no turn (channel intake,
// cross-thread relay) joins the room's running job, so its record is a
// genuine queue entry — and cancelling it there must withdraw the mailbox
// entry too. Otherwise the turn ends (here: owner stop) before its fold
// point and the rescue re-accepts the cancelled words as the next turn.
func TestQueueCancelOfUnnamedSteerIsNeverResurrected(t *testing.T) {
	app, convs, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "run it", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-tool.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never reached the gated tool")
	}

	taken, _, err := app.SteerInput(ctx, "room", valueobject.UserInput{Text: "cancelled words", InputID: "in_steer_unnamed"})
	if err != nil || !taken {
		t.Fatalf("steer into the running turn = taken %v, %v", taken, err)
	}
	rec, err := app.deps.Inputs.Get(ctx, "in_steer_unnamed")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusWaiting || rec.TargetTurnID() != "" {
		t.Fatalf("unnamed steer record = %s target %q, want waiting with no turn named", rec.Status(), rec.TargetTurnID())
	}
	open, err := app.AcceptedInputs(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].InputID() != "in_steer_unnamed" {
		t.Fatalf("accepted inputs = %+v, want the unnamed steer listed — it is a genuine queue entry", open)
	}

	if err := app.RecallAcceptedInput(ctx, "room", "in_steer_unnamed"); err != nil {
		t.Fatalf("queue cancel of the unnamed steer: %v", err)
	}
	rec, err = app.deps.Inputs.Get(ctx, "in_steer_unnamed")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusRecalled {
		t.Fatalf("record after queue cancel = %s, want recalled", rec.Status())
	}

	if err := app.Cancel(ctx, "room"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("the cancelled send reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled send never returned")
	}

	// Settle: the room goes idle. A resurrection would have run the words
	// as the next turn's line before that point — the assertions after the
	// wait are what prove the negative, at the moment it can no longer change.
	waitForWithin(t, 20*time.Second, "the room going idle after the cancel", func() bool {
		if app.running("room") || app.QueueDepth("room") > 0 {
			return false
		}
		app.mu.Lock()
		w := app.workers["room"]
		app.mu.Unlock()
		return w == nil || w.Running() == nil
	})

	if rows := userRowsWithText(t, app, "room", "cancelled words"); len(rows) != 0 {
		t.Fatalf("cancelled words were resurrected into history as a next turn: %+v", rows)
	}
	conv, err := convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if m.InputID() == "in_steer_unnamed" {
			t.Fatalf("the cancelled input produced a line: %q", m.Content())
		}
	}
	proj, err := app.InputQueueProjection(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 0 {
		t.Fatalf("queue after the cancel = %d waiting, want 0", proj.Waiting)
	}
}

// recallErrQueue answers the durable recall with one scripted failure —
// the recall seam, isolated from any store.
type recallErrQueue struct {
	drepo.InputQueue
	err error
}

func (q recallErrQueue) Recall(context.Context, string, time.Time) error { return q.err }

// A recall that could not withdraw the record is not a recall: the words
// are still the record's to run, so the tray must not draw a successful
// cancel and the fold must still deliver them (ADR-0006 §1). It stays
// distinguishable from the already-consumed 409.
func TestRecallThatCannotWithdrawTheRecordIsNotASuccess(t *testing.T) {
	app, _, tool, svc := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent, receipt := startGatedSteer(t, app, tool, "in_steer_storage", "words that stay")
	WithInputs(recallErrQueue{InputQueue: app.deps.Inputs, err: errors.New("the store is gone")})(app)

	err := app.RecallAcceptedInput(ctx, "room", "in_steer_storage")
	if err == nil {
		t.Fatal("the recall answered success although the record survived")
	}
	if got := apperror.As(err).StatusCode(); got != 500 {
		t.Fatalf("recall of an undelivered record = %d, want a storage failure; the 409 case stays distinguishable", got)
	}
	if got := recordStatus(t, app, "in_steer_storage"); got != enum.InputStatusWaiting {
		t.Fatalf("record after the failed recall = %s, want waiting", got)
	}

	close(tool.release)
	waitSendDone(t, sent)

	if rows := userRowsWithText(t, app, "room", "words that stay"); len(rows) != 1 {
		t.Fatalf("the words reached history %d times, want once — the cancel never happened", len(rows))
	}
	if receipt.State() == appjob.SteeringRecalled {
		t.Fatal("the receipt says recalled although the record was never withdrawn")
	}
	if svc.lastSeen != "words that stay" {
		t.Fatalf("the fold saw %q, want the words the recall could not withdraw", svc.lastSeen)
	}
}
