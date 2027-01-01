package appconversation

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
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
	receipt, ok, err := app.AcceptSteer(t.Context(), "room", "turn-live", valueobject.UserInput{Text: text, InputID: inputID})
	if err != nil || !ok || receipt == nil {
		t.Fatalf("the steer into the live turn was refused: ok=%v receipt=%v err=%v", ok, receipt, err)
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
	if len(conv.Messages()) != 3 {
		t.Fatalf("history = %d msgs, want the 3 of a turn with no fold", len(conv.Messages()))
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
// stops the turn inside the tool) keeps its own durable acceptance —
// the owner stop's room hold takes it, the owner's resume returns it to
// waiting, and the drain delivers it exactly once under the original
// input id — never lost, never duplicated, never re-accepted.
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

	// The rescue left the record alone; the owner stop's own hold
	// (ADR-0006 §5) is what moved it — waiting to held, text intact.
	orig, err := app.deps.Inputs.Get(ctx, "in_steer_fallback")
	if err != nil {
		t.Fatal(err)
	}
	if orig.Status() != enum.InputStatusHeld {
		t.Fatalf("rescued steer record = %s, want held behind the owner stop", orig.Status())
	}
	if orig.Text() != "also check X" {
		t.Fatalf("rescued record lost its text: %q", orig.Text())
	}

	if err := app.ResumeAcceptedInput(ctx, "room", "in_steer_fallback"); err != nil {
		t.Fatalf("resume the held steer: %v", err)
	}

	waitForWithin(t, 20*time.Second, "the steer the turn never folded becoming the next turn", func() bool {
		rows := userRowsWithText(t, app, "room", "also check X")
		if len(rows) != 1 || rows[0].InputID() != "in_steer_fallback" {
			return false
		}
		rec, err := app.deps.Inputs.Get(ctx, "in_steer_fallback")
		return err == nil && rec.Status() == enum.InputStatusPersisted
	})

	rows := userRowsWithText(t, app, "room", "also check X")
	if len(rows) != 1 {
		t.Fatalf("fallback deliveries = %d, want exactly one", len(rows))
	}
	if rows[0].InputID() != "in_steer_fallback" {
		t.Fatalf("delivered line inputId = %q, want the original in_steer_fallback", rows[0].InputID())
	}
	rec, err := app.deps.Inputs.Get(ctx, "in_steer_fallback")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusPersisted {
		t.Fatalf("delivered record = %s, want persisted", rec.Status())
	}
	proj, err := app.InputQueueProjection(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 0 {
		t.Fatalf("queue after the fallback = %d waiting, want 0", proj.Waiting)
	}
}

// turnOriginCapture is a TurnSurface that records the origin each turn
// opens with — the runtime's own answer to where a turn came from, which
// a replayed acceptance must reproduce rather than the stored payload's
// say-so.
type turnOriginCapture struct {
	mu    sync.Mutex
	opens []valueobject.TurnOrigin
}

func (c *turnOriginCapture) Open(_ string, _ string, origin valueobject.TurnOrigin) (event.TurnEventHandler, func(bool, error), string) {
	c.mu.Lock()
	c.opens = append(c.opens, origin)
	c.mu.Unlock()
	return nil, nil, ""
}

func (c *turnOriginCapture) PublishTurnFact(string, valueobject.TurnFact) bool { return false }

func (c *turnOriginCapture) origins() []valueobject.TurnOrigin {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]valueobject.TurnOrigin(nil), c.opens...)
}

// #554: the rescue's durable handoff is the record itself. A pending
// steer whose turn dies keeps its waiting acceptance untouched — the
// next-turn hook is never consulted — and the room's own drain delivers
// it once, under the original id, ahead of later acceptances.
func TestRescuedDurableSteerSurvivesNextTurnFailureAndDrainsFIFO(t *testing.T) {
	app, convs, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	var nextTurnCalls atomic.Int32
	app.deps.NextTurn = func(string, valueobject.UserInput, valueobject.TurnOrigin) error {
		nextTurnCalls.Add(1)
		return errors.New("injected next-turn failure")
	}

	box := appjob.NewSteeringInput()
	sendCtx, cancelSend := context.WithCancel(ctx)
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(sendCtx, "room", "gw1", "m1", "run it", nil, appjob.SendOptions{Steering: box, LiveTurn: "turn-live"}, nil)
		sent <- err
	}()
	select {
	case <-tool.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never reached the gated tool")
	}

	// The wedge queues behind the running turn: once it holds the room
	// the drain cannot reach the rescued record, so the assertions below
	// read the state the rescue left — not a state the drain already moved.
	wedge := newWedgeJob()
	app.post("room", wedge)

	if _, ok, err := app.AcceptSteer(ctx, "room", "turn-live", valueobject.UserInput{Text: "rescue words", InputID: "in_rescue"}); err != nil || !ok {
		t.Fatalf("the steer into the live turn was refused: ok=%v err=%v", ok, err)
	}
	// A later acceptance that genuinely waits: written straight to the
	// queue so nothing posts it ahead of the drain — the FIFO the rescue
	// must keep is the queue's own.
	gen, err := app.deps.Convs.RoomGeneration(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	laterPayload, err := json.Marshal(appjob.InputDoc{Kind: "send"})
	if err != nil {
		t.Fatal(err)
	}
	laterRec, err := entity.NewAcceptedInput("in_later", "room", gen, "app", "", "later words", string(laterPayload), nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.deps.Inputs.Accept(ctx, laterRec); err != nil {
		t.Fatal(err)
	}

	// The caller leaving interrupts the turn as caller-gone — no owner
	// hold — so the rescued record must stay waiting for the drain.
	cancelSend()
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("the interrupted send reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the interrupted send never returned")
	}
	select {
	case <-wedge.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the wedge never took the room")
	}

	rec, err := app.deps.Inputs.Get(ctx, "in_rescue")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusWaiting || rec.TargetTurnID() != "turn-live" {
		t.Fatalf("rescued record = %s target %q, want waiting on turn-live", rec.Status(), rec.TargetTurnID())
	}
	if rec.Text() != "rescue words" {
		t.Fatalf("rescued record text = %q", rec.Text())
	}
	var doc appjob.InputDoc
	if err := json.Unmarshal([]byte(rec.Payload()), &doc); err != nil || doc.Kind != "steer" {
		t.Fatalf("rescued record payload = %v %q, want the steer document", err, rec.Payload())
	}
	if got := nextTurnCalls.Load(); got != 0 {
		t.Fatalf("next-turn hook calls = %d, want 0 — the durable record is the handoff", got)
	}

	close(wedge.release)

	waitForWithin(t, 20*time.Second, "the rescued steer and the later acceptance persisting", func() bool {
		a, err := app.deps.Inputs.Get(ctx, "in_rescue")
		if err != nil || a.Status() != enum.InputStatusPersisted {
			return false
		}
		b, err := app.deps.Inputs.Get(ctx, "in_later")
		return err == nil && b.Status() == enum.InputStatusPersisted
	})

	rows := userRowsWithText(t, app, "room", "rescue words")
	if len(rows) != 1 || rows[0].InputID() != "in_rescue" {
		t.Fatalf("rescued steer lines = %+v, want exactly one carrying in_rescue", rows)
	}
	later := userRowsWithText(t, app, "room", "later words")
	if len(later) != 1 || later[0].InputID() != "in_later" {
		t.Fatalf("later acceptance lines = %+v, want exactly one carrying in_later", later)
	}
	conv, err := convs.Load(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	pos := map[string]int{}
	for i, m := range conv.Messages() {
		pos[m.Content()] = i
	}
	if !(pos["rescue words"] < pos["later words"]) {
		t.Fatalf("line order rescue=%d later=%d, want the steer's FIFO place kept", pos["rescue words"], pos["later words"])
	}
	if got := nextTurnCalls.Load(); got != 0 {
		t.Fatalf("next-turn hook calls after the drain = %d, want 0", got)
	}
}

// #554: a channel steer's durable document records the input's
// provenance, not the dead turn's origin. When the drain replays it, the
// stored chat source rebuilds the same channel origin the original turn
// opened with, and the history line keeps the sender's identity.
func TestChannelSteerReplayRestoresChannelOrigin(t *testing.T) {
	app, _, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	contacts := &tightenedContacts{}
	contacts.allow.Store(true)
	WithContacts(contacts)(app)
	ctx := t.Context()

	chat := &valueobject.ChatSource{
		Channel: "telegram",
		Actor: &valueobject.ChannelActor{
			ChatID:     "-100123",
			Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "u1"}},
		},
		Sender: "U One",
	}
	box := appjob.NewSteeringInput()
	sendCtx, cancelSend := context.WithCancel(ctx)
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(sendCtx, "room", "gw1", "m1", "run it", nil, appjob.SendOptions{Steering: box, LiveTurn: "turn-live"}, nil)
		sent <- err
	}()
	select {
	case <-tool.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never reached the gated tool")
	}

	capture := &turnOriginCapture{}
	app.deps.TurnSurface = capture

	if _, ok, err := app.AcceptSteer(ctx, "room", "turn-live", valueobject.UserInput{
		Text: "channel steer words", InputID: "in_chan", Chat: chat, Origin: enum.TurnOriginChannel,
	}); err != nil || !ok {
		t.Fatalf("the channel steer into the live turn was refused: ok=%v err=%v", ok, err)
	}

	cancelSend()
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("the interrupted send reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the interrupted send never returned")
	}

	waitForWithin(t, 20*time.Second, "the channel steer replaying as a channel turn", func() bool {
		rec, err := app.deps.Inputs.Get(ctx, "in_chan")
		return err == nil && rec.Status() == enum.InputStatusPersisted
	})

	// The replayed turn opened with the channel origin the original
	// channel turn carried — channel kind, channel name.
	var opened []valueobject.TurnOrigin
	for _, o := range capture.origins() {
		if o.Kind == enum.TurnOriginChannel {
			opened = append(opened, o)
		}
	}
	want := valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}
	if len(opened) != 1 || opened[0] != want {
		t.Fatalf("channel turn origins = %+v, want exactly one %v", opened, want)
	}

	rows := userRowsWithText(t, app, "room", "channel steer words")
	if len(rows) != 1 {
		t.Fatalf("channel steer lines = %d, want exactly one", len(rows))
	}
	line := rows[0]
	if line.InputID() != "in_chan" {
		t.Fatalf("line inputId = %q, want in_chan", line.InputID())
	}
	if line.Origin() != enum.TurnOriginChannel {
		t.Fatalf("line origin = %q, want channel", line.Origin())
	}
	got := line.Chat()
	if !got.Set() || got.Channel != "telegram" || got.Actor == nil ||
		len(got.Actor.Identities) != 1 || got.Actor.Identities[0].ExternalID != "u1" || got.Sender != "U One" {
		t.Fatalf("line chat = %+v, want the original telegram sender", got)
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

// #554: a requestId the durable queue already consumed under another
// turn is a conflict, not an unsteerable turn. The retry must carry the
// real refusal — never the "does not take steering" answer that makes a
// client re-queue the words — and nothing new may be accepted.
func TestSteerReusedRequestIDOnAnotherTurnConflicts(t *testing.T) {
	app, _, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent, _ := startGatedSteer(t, app, tool, "in_reuse", "first words")
	close(tool.release)
	waitSendDone(t, sent)

	release := app.bindSteering("room", "turn-two", appjob.NewSteeringInput())
	defer release()
	_, ok, err := app.AcceptSteer(ctx, "room", "turn-two", valueobject.UserInput{Text: "other words", InputID: "in_reuse"})
	if err == nil || ok {
		t.Fatalf("cross-turn reuse accepted: ok=%v err=%v", ok, err)
	}
	if !errors.Is(err, entity.ErrInputConflict) {
		t.Fatalf("cross-turn reuse error = %v, want ErrInputConflict", err)
	}
	rec, err := app.deps.Inputs.Get(ctx, "in_reuse")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusPersisted || rec.TargetTurnID() != "turn-live" {
		t.Fatalf("original record = %s target %q, want persisted targeting turn-live", rec.Status(), rec.TargetTurnID())
	}
	proj, err := app.InputQueueProjection(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Waiting != 0 {
		t.Fatalf("the refused retry queued an input: waiting=%d", proj.Waiting)
	}
	if rows := userRowsWithText(t, app, "room", "other words"); len(rows) != 0 {
		t.Fatalf("the conflicting words reached history: %+v", rows)
	}
}

// #554: a same-payload retry of a recalled acceptance is gone, not
// accepted — the recalled status refuses the dedupe, so nothing is
// acknowledged and the withdrawn words never run. A different payload
// under the same id still answers the conflict: the hash check keeps its
// priority over the status refusal.
func TestSteerRecalledRequestIDRetryIsGone(t *testing.T) {
	app, _, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent, _ := startGatedSteer(t, app, tool, "in_rc", "withdrawn words")
	if err := app.RecallAcceptedInput(ctx, "room", "in_rc"); err != nil {
		t.Fatalf("recall: %v", err)
	}
	_, ok, err := app.AcceptSteer(ctx, "room", "turn-live", valueobject.UserInput{Text: "withdrawn words", InputID: "in_rc"})
	if err == nil || ok {
		t.Fatalf("recalled retry accepted: ok=%v err=%v", ok, err)
	}
	if !errors.Is(err, entity.ErrInputRecalled) {
		t.Fatalf("recalled retry error = %v, want ErrInputRecalled", err)
	}
	_, _, err = app.AcceptSteer(ctx, "room", "turn-live", valueobject.UserInput{Text: "changed words", InputID: "in_rc"})
	if !errors.Is(err, entity.ErrInputConflict) {
		t.Fatalf("different payload on a recalled id = %v, want ErrInputConflict", err)
	}
	rec, err := app.deps.Inputs.Get(ctx, "in_rc")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusRecalled {
		t.Fatalf("record after the refused retries = %s, want recalled — history is not rewritten", rec.Status())
	}

	close(tool.release)
	waitSendDone(t, sent)
	if rows := userRowsWithText(t, app, "room", "withdrawn words"); len(rows) != 0 {
		t.Fatalf("recalled words reached history through the retry: %+v", rows)
	}
	if rows := userRowsWithText(t, app, "room", "changed words"); len(rows) != 0 {
		t.Fatalf("conflicting words reached history: %+v", rows)
	}
}

// The idempotent retry: same id, same turn, same words while the first
// acceptance still waits — the queue answers the standing record, the
// mailbox takes a second entry, and the fold delivers the words exactly
// once: the second claim finds the record already persisted.
func TestSteerIdenticalRetryWhileWaitingStaysIdempotent(t *testing.T) {
	app, _, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent, _ := startGatedSteer(t, app, tool, "in_dup", "same words")
	receipt2, ok, err := app.AcceptSteer(ctx, "room", "turn-live", valueobject.UserInput{Text: "same words", InputID: "in_dup"})
	if err != nil || !ok || receipt2 == nil {
		t.Fatalf("idempotent retry refused: ok=%v receipt=%v err=%v", ok, receipt2, err)
	}
	close(tool.release)
	waitSendDone(t, sent)
	if rows := userRowsWithText(t, app, "room", "same words"); len(rows) != 1 {
		t.Fatalf("duplicate deliveries = %d, want exactly one", len(rows))
	}
	rec, err := app.deps.Inputs.Get(ctx, "in_dup")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusPersisted {
		t.Fatalf("record = %s, want persisted", rec.Status())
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

// gatedAcceptQueue parks the first steer acceptance inside the store call —
// after the real Accept committed when commit is set — so a test can act in
// the window between the durable commit and the mailbox registration. The
// send path's own accepts (no target turn) pass straight through.
type gatedAcceptQueue struct {
	drepo.InputQueue
	commit  bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (q *gatedAcceptQueue) Accept(ctx context.Context, in entity.AcceptedInput) (entity.AcceptedInput, bool, error) {
	if in.TargetTurnID() == "" {
		return q.InputQueue.Accept(ctx, in)
	}
	if q.commit {
		rec, created, err := q.InputQueue.Accept(ctx, in)
		q.once.Do(func() { close(q.entered) })
		<-q.release
		return rec, created, err
	}
	q.once.Do(func() { close(q.entered) })
	<-q.release
	return q.InputQueue.Accept(ctx, in)
}

// The durable commit and the mailbox registration are one critical section
// against recall: a recall issued while the accept is still inside the
// store waits for the whole submission, then withdraws both halves — it can
// never land between them and leave a pending receipt for a recalled input.
func TestRecallSerializesBehindInFlightSteerAccept(t *testing.T) {
	app, _, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	gate := &gatedAcceptQueue{
		InputQueue: app.deps.Inputs,
		commit:     true,
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	WithInputs(gate)(app)

	box := appjob.NewSteeringInput()
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "room", "gw1", "m1", "run it", nil, appjob.SendOptions{Steering: box, LiveTurn: "turn-live"}, nil)
		sent <- err
	}()
	<-tool.entered

	steerDone := make(chan error, 1)
	go func() {
		receipt, ok, err := app.AcceptSteer(ctx, "room", "turn-live", valueobject.UserInput{Text: "raced words", InputID: "in_race"})
		if err == nil && (!ok || receipt == nil) {
			err = errors.New("the steer was refused")
		}
		steerDone <- err
	}()
	<-gate.entered // durable committed; the mailbox registration is still parked

	recallDone := make(chan error, 1)
	go func() { recallDone <- app.RecallAcceptedInput(ctx, "room", "in_race") }()

	// The recall must not complete while the accept holds the input's lock.
	select {
	case err := <-recallDone:
		t.Fatalf("the recall finished inside the accept window: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	close(gate.release)
	select {
	case err := <-steerDone:
		if err != nil {
			t.Fatalf("the accept after release: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the accept never finished")
	}
	select {
	case err := <-recallDone:
		if err != nil {
			t.Fatalf("the recall after the accept: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the recall never finished")
	}

	if got := recordStatus(t, app, "in_race"); got != enum.InputStatusRecalled {
		t.Fatalf("record = %s, want recalled — the recall withdrew both halves", got)
	}

	// A completed recall cannot be followed by a fresh pending receipt:
	// the same id dedupes onto the recalled record and is refused.
	_, _, err := app.AcceptSteer(ctx, "room", "turn-live", valueobject.UserInput{Text: "raced words", InputID: "in_race"})
	if !errors.Is(err, entity.ErrInputRecalled) {
		t.Fatalf("retry after recall err = %v, want ErrInputRecalled", err)
	}

	close(tool.release)
	waitSendDone(t, sent)
	if rows := userRowsWithText(t, app, "room", "raced words"); len(rows) != 0 {
		t.Fatalf("the recalled words reached history %d times", len(rows))
	}
}

// A fallback the durable layer cannot withdraw is a storage answer, never
// the clean refusal a queue fallback would trust: the acceptance the
// mailbox refused survives, visible, and the caller hears internal.
func TestSteerFallbackWithFailedRollbackIsStorageError(t *testing.T) {
	app, _, _, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	// A bound mailbox with no fold gate refuses a channel actor's input —
	// the taken=false fallback a live-looking turn can still hand back.
	release := app.bindSteering("room", "turn-x", appjob.NewSteeringInput())
	defer release()
	WithInputs(recallErrQueue{InputQueue: app.deps.Inputs, err: errors.New("the store is gone")})(app)

	_, ok, err := app.AcceptSteer(ctx, "room", "turn-x", valueobject.UserInput{
		Text:    "fallback words",
		Chat:    &valueobject.ChatSource{Channel: "test", Actor: &valueobject.ChannelActor{ChatID: "c1"}},
		InputID: "in_fb",
	})
	if ok {
		t.Fatal("the refused fallback claimed delivery")
	}
	if err == nil {
		t.Fatal("a surviving acceptance answered as a clean refusal")
	}
	if got := apperror.As(err).StatusCode(); got != 500 {
		t.Fatalf("status = %d, want 500 — the fallback-safe refusal must never answer a stranded record", got)
	}
	if got := recordStatus(t, app, "in_fb"); got != enum.InputStatusWaiting {
		t.Fatalf("record after the failed rollback = %s, want waiting — the stranded acceptance stays visible", got)
	}
}

// An input id names a record globally — a recall naming another room, or
// another turn of the same room, must not reach it. Only the caller that
// owns the record's room (and its named turn) may withdraw it; the tray's
// turn-less recall keeps working for queue records.
func TestRecallInputVerifiesRoomAndTurn(t *testing.T) {
	app, _, tool, _ := gatedStack(t)
	wireDurableQueue(t, app)
	ctx := t.Context()

	sent, _ := startGatedSteer(t, app, tool, "in_owner", "owned words")

	for _, tc := range []struct {
		name   string
		convID string
		turnID string
	}{
		{"another room", "other-room", "turn-live"},
		{"another turn", "room", "turn-other"},
	} {
		err := app.RecallInput(tc.convID, tc.turnID, "in_owner")
		if apperror.As(err).StatusCode() != 404 {
			t.Fatalf("%s recall = %v, want not-found", tc.name, err)
		}
	}
	if got := recordStatus(t, app, "in_owner"); got != enum.InputStatusWaiting {
		t.Fatalf("record after the refused recalls = %s, want waiting", got)
	}

	// The owning turn's recall withdraws record and mailbox together.
	if err := app.RecallInput("room", "turn-live", "in_owner"); err != nil {
		t.Fatalf("owning-turn recall: %v", err)
	}
	if got := recordStatus(t, app, "in_owner"); got != enum.InputStatusRecalled {
		t.Fatalf("record after the owning recall = %s, want recalled", got)
	}

	close(tool.release)
	waitSendDone(t, sent)

	// A queue record recalled with no turn named — the tray's shape —
	// still withdraws: the empty turn checks the room only.
	gen, err := app.deps.Convs.RoomGeneration(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(appjob.SteerInputPayload(&valueobject.UserInput{Text: "queued words", InputID: "in_queue"}))
	if err != nil {
		t.Fatal(err)
	}
	qrec, err := entity.NewAcceptedInput("in_queue", "room", gen, "app", "", "queued words", string(payload), nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.deps.Inputs.Accept(ctx, qrec); err != nil {
		t.Fatal(err)
	}
	if err := app.RecallInput("room", "", "in_queue"); err != nil {
		t.Fatalf("tray recall of the queue record: %v", err)
	}
	if got := recordStatus(t, app, "in_queue"); got != enum.InputStatusRecalled {
		t.Fatalf("queue record after the tray recall = %s, want recalled", got)
	}
}
