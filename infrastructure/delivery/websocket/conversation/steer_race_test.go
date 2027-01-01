package wsconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// gatedAcceptQueue parks the first steer acceptance inside the store call —
// after the real Accept committed when commit is set — so a test can act in
// the window between the durable commit and the mailbox registration. fail
// replaces the store's answer once released; the send path's own accepts
// (no target turn) pass straight through.
type gatedAcceptQueue struct {
	drepo.InputQueue
	commit  bool
	entered chan struct{}
	release chan struct{}
	fail    error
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
	return entity.AcceptedInput{}, false, q.fail
}

// A duplicate that arrives while its original submission is still inside
// the durable accept must wait for the original's verdict — never ack on
// the reservation alone. When the store fails, every waiter hears the same
// internal answer under its own requestId; a different payload under the
// id still conflicts immediately, even mid-flight.
func TestSteerDuplicateWaitsForInFlightVerdict(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := durableGatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	acceptGate := &gatedAcceptQueue{
		InputQueue: inputQueueRepo(t),
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
		fail:       errors.New("the store is gone"),
	}
	appconversation.WithInputs(acceptGate)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws1 := dial(t, h)
	ws2 := dial(t, h)
	ws3 := dial(t, h)

	sendCommand(t, ws1, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws1, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-dup","conversationId":%q,"turnId":%q,"payload":{"content":"same words"}}`, convID, turnID)
	sendCommand(t, ws1, steer)
	<-acceptGate.entered // the original accept is parked inside the store call

	// The identical retry on a second socket waits on the reservation's
	// verdict; it cannot answer before the original's does.
	sendCommand(t, ws2, steer)
	// A different payload under the same id conflicts immediately — a
	// third socket, since a conn's read loop is serial and ws2's first
	// command is still parked.
	sendCommand(t, ws3, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-dup","conversationId":%q,"turnId":%q,"payload":{"content":"other words"}}`, convID, turnID))
	f = readFrame(t, ws3)
	if f.Type != "error" || f.Code != "invalid_argument" || !strings.Contains(f.Message, "reused with different input") {
		t.Fatalf("in-flight reuse %+v — want immediate invalid_argument conflict", f)
	}

	close(acceptGate.release)
	// Both sockets hear the same verdict — internal, never an ack.
	for i, ws := range []*websocket.Conn{ws1, ws2} {
		f = readFrame(t, ws)
		if f.Type != "error" || f.Code != "internal" {
			t.Fatalf("conn%d verdict %+v — want error/internal, never an ack", i, f)
		}
		if f.RequestID != "st-dup" {
			t.Fatalf("conn%d verdict requestId %q, want its own st-dup", i, f.RequestID)
		}
	}

	close(gate.release)
	_ = readUntil(t, ws1, "turn.completed")
}

// A recall that commits while the acknowledgement's status read is still
// parked is the verdict's answer: the submission completes, the recall
// then withdraws record and mailbox together, and the ack never happens —
// the issuer and any retry hear gone, and the words reach neither the
// mailbox nor history.
func TestSteerRecallInsideAcceptWindowAnswersGone(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	getGate := &getGate{entered: make(chan struct{}), release: make(chan struct{})}
	q := &statusGetQueue{
		InputQueue: inputQueueRepo(t),
		inputID:    "st-x",
		prePark:    getGate,
	}
	appconversation.WithInputs(q)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-x","conversationId":%q,"turnId":%q,"payload":{"content":"window words"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	<-getGate.entered // the status consult is parked before its read

	// The recall commits behind the parked read — its own Gets pass the
	// once-only gate — so the read that resumes answers recalled.
	recallDone := make(chan error, 1)
	go func() { recallDone <- app.RecallAcceptedInput(context.Background(), convID, "st-x") }()
	select {
	case err := <-recallDone:
		if err != nil {
			t.Fatalf("recall inside the accept window: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the recall never completed")
	}
	close(getGate.release)

	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "gone" || f.Message != "steering input was recalled" {
		t.Fatalf("steer verdict %+v — want error/gone steering input was recalled, never an ack", f)
	}

	// The settled verdict answers the retry too — gone, not a fresh attempt.
	sendCommand(t, ws, steer)
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "gone" {
		t.Fatalf("retry verdict %+v — want error/gone", f)
	}

	close(gate.release)
	_ = readUntil(t, ws, "turn.completed")
	history, err := app.History(context.Background(), convID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range history {
		if m.Content() == "window words" {
			t.Fatalf("the recalled words reached history: %+v", m)
		}
	}
}

// A turn that ends while its steer is still inside the accept must not
// turn the accept's own verdict into not_found: the conflict, the recalled
// input, and the store failure each keep their mapped answer.
func TestSteerEndedTurnPreservesAcceptError(t *testing.T) {
	cases := []struct {
		name string
		fail error
		code string
		msg  string
	}{
		{"conflict", entity.ErrInputConflict, "invalid_argument", "steering requestId reused with different input"},
		{"recalled", entity.ErrInputRecalled, "gone", "steering input was recalled"},
		{"storage", errors.New("the store is gone"), "internal", "could not accept the steering input"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gate := newGatedTool("gate")
			svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
			app := durableGatedApp(t, svc, map[string]*gatedTool{"gate": gate})
			acceptGate := &gatedAcceptQueue{
				InputQueue: inputQueueRepo(t),
				entered:    make(chan struct{}),
				release:    make(chan struct{}),
				fail:       tc.fail,
			}
			appconversation.WithInputs(acceptGate)(app)
			h := newHub(t, app)
			appSteer(h, app)
			ws := dial(t, h)

			sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
			f := readUntil(t, ws, "turn.opened")
			convID, turnID := f.ConversationID, f.TurnID
			<-gate.entered

			sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-end","conversationId":%q,"turnId":%q,"payload":{"content":"late words"}}`, convID, turnID))
			<-acceptGate.entered

			// The turn finishes while the accept is still parked; the
			// store's verdict must survive the turn's death.
			close(gate.release)
			_ = readUntilTurn(t, ws, "turn.completed", turnID)
			close(acceptGate.release)

			f = readFrame(t, ws)
			if f.Type != "error" || f.Code != tc.code || !strings.Contains(f.Message, tc.msg) {
				t.Fatalf("ended-turn verdict %+v — want error/%s %q, never not_found", f, tc.code, tc.msg)
			}
			if f.RequestID != "st-end" {
				t.Fatalf("verdict requestId %q, want st-end", f.RequestID)
			}
		})
	}
}

// The pre-forward refusals — an unknown turn and a turn kind that never
// takes steering — answer with the command's own requestId, so the client
// can match the refusal to the request that earned it.
func TestSteerRefusalsCarryRequestID(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.steer","requestId":"req-ghost","conversationId":"room","turnId":"t_ghost","payload":{"content":"x"}}`)
	f := readFrame(t, ws)
	// The journal is gone and no durable record can be consulted: the id
	// proves nothing, so the answer is outcome_unknown — never a guess.
	if f.Type != "error" || f.Code != "outcome_unknown" || f.RequestID != "req-ghost" {
		t.Fatalf("ghost steer %+v — want error/outcome_unknown requestId=req-ghost", f)
	}

	_, seal, followID := h.Open("room", "follow", valueobject.TurnOrigin{Kind: enum.TurnOriginConversation})
	defer seal(true, nil)
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"req-follow","conversationId":"room","turnId":%q,"payload":{"content":"x"}}`, followID))
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "invalid_argument" || f.RequestID != "req-follow" {
		t.Fatalf("follow steer %+v — want error/invalid_argument requestId=req-follow", f)
	}
}

// A reservation whose forward has not settled has no verdict — a terminal
// or resync snapshot must not name it pending. The client that trusts the
// snapshot drops the tray row it needs to restore the draft from when the
// acceptance then fails; the snapshot's silence keeps the row alive for
// the error's restore.
func TestSteerInFlightStaysOutOfTerminalSnapshot(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := durableGatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	acceptGate := &gatedAcceptQueue{
		InputQueue: inputQueueRepo(t),
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
		fail:       errors.New("the store is gone"),
	}
	appconversation.WithInputs(acceptGate)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-x","conversationId":%q,"turnId":%q,"payload":{"content":"held words"}}`, convID, turnID))
	<-acceptGate.entered // the accept is parked inside the store call

	// The turn finishes while the verdict is still out: the terminal's
	// receipt snapshot must not name the unsettled reservation.
	close(gate.release)
	f = readUntilTurn(t, ws, "turn.completed", turnID)
	var term terminalPayload
	if err := json.Unmarshal(f.Payload, &term); err != nil {
		t.Fatal(err)
	}
	for _, s := range term.Steering {
		if s.InputID == "st-x" {
			t.Fatalf("terminal snapshot named the in-flight reservation: %+v", term.Steering)
		}
	}

	// The store then fails: the command answers internal and the hub's
	// reservation is released — nothing was ever accepted.
	close(acceptGate.release)
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "internal" {
		t.Fatalf("steer verdict %+v — want error/internal", f)
	}
}

// gatedSteerAccept parks steer acceptances while armed — installed at
// wiring time, before any turn runs, so the deps swap never races a live
// send — and lets the test arm it for exactly the submission it holds.
// The real Accept runs first, so the parked call returns the store's own
// verdict once released.
type gatedSteerAccept struct {
	drepo.InputQueue
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (q *gatedSteerAccept) Accept(ctx context.Context, in entity.AcceptedInput) (entity.AcceptedInput, bool, error) {
	if in.TargetTurnID() == "" || !q.armed.Load() {
		return q.InputQueue.Accept(ctx, in)
	}
	rec, created, err := q.InputQueue.Accept(ctx, in)
	q.once.Do(func() { close(q.entered) })
	<-q.release
	return rec, created, err
}

// A recall that lands while a colliding submission is still inside its
// accept waits for the verdict — and then refuses: the forward failed, so
// this turn owns no input to withdraw, and reaching for the id anyway
// could pull the same id's record out from under the turn that holds it.
// Turn A's durable record must survive untouched.
func TestSteerRecallWaitsForInFlightVerdict(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	q := inputQueueRepo(t)
	acceptGate := &gatedSteerAccept{
		InputQueue: q,
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	appconversation.WithInputs(acceptGate)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)
	ws2 := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnA := f.ConversationID, f.TurnID
	<-gate.entered

	// Turn A's steer commits and acks — its record waits targeting A. The
	// accept gate stays disarmed: only the colliding retry below parks.
	steerA := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-x","conversationId":%q,"turnId":%q,"payload":{"content":"first words"}}`, convID, turnA)
	sendCommand(t, ws, steerA)
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("turn A steer %+v", f)
	}

	// Turn B queues behind A; the same request id under it is a conflict.
	sendCommand(t, ws, `{"type":"turn.send","requestId":"s2","conversationId":"room","payload":{"content":"second turn"}}`)
	f = readUntil(t, ws, "turn.opened")
	turnB := f.TurnID
	acceptGate.armed.Store(true)

	steerB := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-x","conversationId":%q,"turnId":%q,"payload":{"content":"different words"}}`, convID, turnB)
	sendCommand(t, ws, steerB)
	<-acceptGate.entered // B's accept is parked after the real conflict

	// The recall names B's turn and the colliding id — it must wait on
	// B's reservation verdict on a second socket (a conn's commands run
	// serially, and ws's first command is still parked).
	sendCommand(t, ws2, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc-1","conversationId":%q,"turnId":%q,"payload":{"inputId":"st-x"}}`, convID, turnB))
	close(acceptGate.release)

	f = readFrame(t, ws) // B's steer verdict: the conflict itself
	if f.Type != "error" || f.Code != "invalid_argument" {
		t.Fatalf("colliding steer verdict %+v — want invalid_argument conflict", f)
	}
	f = readFrame(t, ws2) // the recall's answer
	if f.Type != "error" || f.Code != "not_found" {
		t.Fatalf("recall verdict %+v — want not_found: the failed forward owns no input", f)
	}

	// Turn A's record is untouched — real SQLite says it still waits on A.
	rec, err := q.Get(context.Background(), "st-x")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusWaiting || rec.TargetTurnID() != turnA {
		t.Fatalf("turn A's record = %s target %q — the failed forward's recall reached it", rec.Status(), rec.TargetTurnID())
	}

	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.completed", turnA)
	history, err := app.History(context.Background(), convID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var sawFirst bool
	for _, m := range history {
		if m.Content() == "first words" {
			sawFirst = true
		}
		if m.Content() == "different words" {
			t.Fatalf("the conflicting words reached history: %+v", m)
		}
	}
	if !sawFirst {
		t.Fatal("turn A's steer never folded — the record did not survive")
	}
}

// The turn's end leaves a durable steer waiting on the room — the rescue
// no longer recalls and recreates it — and an owner stop holds it with
// the room's other inputs. A tray recall then withdraws the held record,
// and the settled hub record answers every retry gone through the
// durable status read — never a stale ack for pulled-back words, and the
// held head never drains the recalled input back.
func TestSteerRetryAfterTrayRecallOnEndedTurnAnswersGone(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	q := inputQueueRepo(t)
	appconversation.WithInputs(q)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-x","conversationId":%q,"turnId":%q,"payload":{"content":"window words"}}`, convID, turnID))
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("steer ack %+v", f)
	}

	// The owner stops the turn inside the tool: the steer never folds, so
	// it is still pending when the turn ends — the rescue leaves the
	// durable record alone and the outcome hold parks it with the room.
	if err := app.Cancel(context.Background(), convID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	for {
		f = readFrame(t, ws)
		if f.TurnID == turnID && (f.Type == "turn.completed" || f.Type == "turn.failed") {
			break
		}
	}
	rec, err := q.Get(context.Background(), "st-x")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusHeld {
		t.Fatalf("record = %s, want held — the ended turn's steer waits on the room", rec.Status())
	}

	// The tray recall withdraws the held record; the hub's settled
	// reservation then answers the retry gone — the durable status read,
	// not the lagging receipt, is the word the ack linearizes on.
	if err := app.RecallAcceptedInput(context.Background(), convID, "st-x"); err != nil {
		t.Fatalf("tray recall: %v", err)
	}
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-x","conversationId":%q,"turnId":%q,"payload":{"content":"window words"}}`, convID, turnID))
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "gone" {
		t.Fatalf("retry verdict %+v — want error/gone, never a stale ack", f)
	}

	history, err := app.History(context.Background(), convID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range history {
		if m.Content() == "window words" {
			t.Fatalf("the recalled words reached history: %+v", m)
		}
	}
	rec, err = q.Get(context.Background(), "st-x")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusRecalled {
		t.Fatalf("record = %s, want recalled", rec.Status())
	}
}
