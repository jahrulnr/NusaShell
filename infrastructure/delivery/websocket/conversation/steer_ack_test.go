package wsconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// statusGetQueue is the status-read seam: it can fail Get for one input
// id — the store error behind an unanswerable status consult — or park
// inside Get. prePark holds before the read, so whatever commits during
// the park is what the read returns; postPark holds after it, so the
// read answers the snapshot it took before the park.
type statusGetQueue struct {
	drepo.InputQueue
	inputID     string
	fail        error
	failTimes   *atomic.Int32 // when set, fail this many Gets for inputID, then recover
	prePark     *getGate
	preParkCall int64 // which Get parks — 0 means the first
	postPark    *getGate
	gets        atomic.Int64
}

type getGate struct {
	entered chan struct{}
	release chan struct{}
	done    atomic.Bool
}

func (q *statusGetQueue) Get(ctx context.Context, inputID string) (entity.AcceptedInput, error) {
	if inputID == q.inputID && q.prePark != nil {
		call := q.gets.Add(1)
		want := q.preParkCall
		if want <= 0 {
			want = 1
		}
		if call == want && q.prePark.done.CompareAndSwap(false, true) {
			close(q.prePark.entered)
			<-q.prePark.release
		}
	}
	rec, err := q.InputQueue.Get(ctx, inputID)
	if inputID == q.inputID && q.postPark != nil && q.postPark.done.CompareAndSwap(false, true) {
		close(q.postPark.entered)
		<-q.postPark.release
	}
	if inputID == q.inputID && q.fail != nil {
		if q.failTimes == nil || q.failTimes.Add(-1) >= 0 {
			return entity.AcceptedInput{}, q.fail
		}
	}
	return rec, err
}

// recallPostQueue parks just after the durable Recall commits — the
// window where the record is withdrawn but the command's reply has not
// been built, so a turn that ends inside the park answers the recall
// post-terminal.
type recallPostQueue struct {
	drepo.InputQueue
	inputID string
	post    *getGate
}

func (q *recallPostQueue) Recall(ctx context.Context, inputID string, at time.Time) error {
	err := q.InputQueue.Recall(ctx, inputID, at)
	if inputID == q.inputID && q.post != nil && q.post.done.CompareAndSwap(false, true) {
		close(q.post.entered)
		<-q.post.release
	}
	return err
}

// commitErrQueue commits the real acceptance and then reports failure —
// the shape a lost rollback answer takes: the record stands while the
// forward heard an error.
type commitErrQueue struct {
	drepo.InputQueue
	err error
}

func (q commitErrQueue) Accept(ctx context.Context, in entity.AcceptedInput) (entity.AcceptedInput, bool, error) {
	rec, created, aerr := q.InputQueue.Accept(ctx, in)
	if in.TargetTurnID() == "" {
		return rec, created, aerr
	}
	if aerr != nil {
		return rec, created, aerr
	}
	return rec, created, q.err
}

// readSteerAck reads frames until the turn.steer_ack for requestID —
// the direct reply a post-terminal verdict sends, or the journaled copy
// a live one emits.
func readSteerAck(t *testing.T, ws *websocket.Conn, requestID string) frame {
	t.Helper()
	for i := 0; i < 200; i++ {
		f := readFrame(t, ws)
		if f.Type == "turn.steer_ack" && f.RequestID == requestID {
			return f
		}
	}
	t.Fatalf("no turn.steer_ack for %s", requestID)
	return frame{}
}

// steerAckDisposition decodes the ack's payload for the assertions.
func steerAckDisposition(t *testing.T, f frame) string {
	t.Helper()
	var p struct {
		InputID     string `json:"inputId"`
		Disposition string `json:"disposition"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatalf("steer ack payload not JSON: %v", err)
	}
	return p.Disposition
}

// A verdict that lands after the turn ended is a direct reply carrying
// the durable record's disposition — queued while the input still waits
// on the room (waiting, held, or claimed), persisted once its line
// committed — and it never enters the sealed journal.
func TestSteerLateAckReportsQueuedDisposition(t *testing.T) {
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

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-q","conversationId":%q,"turnId":%q,"payload":{"content":"late words"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("live steer verdict %+v", f)
	}

	// The owner stops the turn: the steer never folds, the rescue leaves
	// the durable record, and the outcome hold parks it with the room.
	if err := app.Cancel(context.Background(), convID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	for {
		f = readFrame(t, ws)
		if f.TurnID == turnID && (f.Type == "turn.completed" || f.Type == "turn.failed") {
			break
		}
	}
	rec, err := q.Get(context.Background(), "st-q")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusHeld {
		t.Fatalf("record = %s, want held after the owner stop", rec.Status())
	}

	// Every retry of the settled submission re-reads the record: held,
	// then waiting, then claimed all answer the same queued disposition —
	// a direct unsequenced reply, never a journaled frame.
	for _, phase := range []struct {
		name   string
		settle func()
	}{
		{"held", func() {}},
		{"waiting", func() {
			if err := q.Resume(context.Background(), "st-q"); err != nil {
				t.Fatalf("resume: %v", err)
			}
		}},
		{"claimed", func() {
			if _, err := q.Claim(context.Background(), "st-q", "claim-test", time.Now()); err != nil {
				t.Fatalf("claim: %v", err)
			}
		}},
	} {
		phase.settle()
		sendCommand(t, ws, steer)
		f = readSteerAck(t, ws, "st-q")
		if f.Seq != nil {
			t.Fatalf("%s ack carried seq %v — a post-terminal ack is never journaled", phase.name, *f.Seq)
		}
		if d := steerAckDisposition(t, f); d != "queued" {
			t.Fatalf("%s ack disposition %q — want queued", phase.name, d)
		}
	}
}

// Once the fold commits the steer's line the record is persisted; a retry
// after the turn ended answers the same acceptance with disposition
// persisted — still a direct reply, still nothing journaled.
func TestSteerLateAckReportsPersistedDisposition(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := durableGatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-p","conversationId":%q,"turnId":%q,"payload":{"content":"folded words"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("live steer verdict %+v", f)
	}
	close(gate.release)
	// The fold journals the steer chunk before the terminal lands.
	_ = readUntilTurn(t, ws, "turn.steer", turnID)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)

	sendCommand(t, ws, steer)
	f = readSteerAck(t, ws, "st-p")
	if f.Seq != nil {
		t.Fatalf("persisted ack carried seq %v — a post-terminal ack is never journaled", *f.Seq)
	}
	if d := steerAckDisposition(t, f); d != "persisted" {
		t.Fatalf("persisted ack disposition %q — want persisted", d)
	}
}

// The retained journal still dedupes after the turn ends: the same id
// under a different payload conflicts, and an id the turn never accepted
// answers not_found — the journal's own proof, not a guess.
func TestSteerTerminalRetryConflictAndUnknownID(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := durableGatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-c","conversationId":%q,"turnId":%q,"payload":{"content":"kept words"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("live steer verdict %+v", f)
	}
	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)

	// Same id, different input: the fingerprint the reservation kept
	// decides — a conflict, answered even though the turn is gone.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-c","conversationId":%q,"turnId":%q,"payload":{"content":"different words"}}`, convID, turnID))
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "invalid_argument" {
		t.Fatalf("terminal conflict %+v — want invalid_argument", f)
	}

	// An id this turn never accepted: the retained journal proves it —
	// not_found, not outcome_unknown.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-never","conversationId":%q,"turnId":%q,"payload":{"content":"x"}}`, convID, turnID))
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "not_found" {
		t.Fatalf("terminal unknown id %+v — want not_found", f)
	}
}

// A status read that cannot answer turns a committed acceptance into
// outcome_unknown — never an ack it cannot prove, never a refusal that
// would invite a resend. The reservation stays: the retry hears the same
// unproven verdict, and the record itself is untouched.
func TestSteerStatusReadFailureAnswersOutcomeUnknown(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	q := &statusGetQueue{
		InputQueue: inputQueueRepo(t),
		inputID:    "st-u",
		fail:       errors.New("the status store is gone"),
	}
	appconversation.WithInputs(q)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-u","conversationId":%q,"turnId":%q,"payload":{"content":"maybe words"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "outcome_unknown" || f.Message != "Could not confirm whether the steering input was accepted." {
		t.Fatalf("status-failure verdict %+v — want error/outcome_unknown", f)
	}
	if f.RequestID != "st-u" {
		t.Fatalf("verdict requestId %q, want st-u", f.RequestID)
	}

	// The reservation was not dropped for the failed read: the retry
	// answers the same settled verdict — a dropped reservation would
	// re-forward and could ack or double the input.
	sendCommand(t, ws, steer)
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "outcome_unknown" {
		t.Fatalf("retry verdict %+v — want the same outcome_unknown", f)
	}

	// The durable record was never touched: still waiting on its turn.
	rec, err := q.InputQueue.Get(context.Background(), "st-u")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusWaiting {
		t.Fatalf("record = %s — the failed status read must not disturb it", rec.Status())
	}

	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)
}

// The ack linearizes at the status read: a recall that commits while the
// read is parked is a separate event — this verdict still answers from
// the snapshot it took — and the next retry reports the recall.
func TestSteerAckLinearizesAtStatusRead(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	getGate := &getGate{entered: make(chan struct{}), release: make(chan struct{})}
	q := &statusGetQueue{
		InputQueue: inputQueueRepo(t),
		inputID:    "st-l",
		postPark:   getGate,
	}
	appconversation.WithInputs(q)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-l","conversationId":%q,"turnId":%q,"payload":{"content":"snapshot words"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	<-getGate.entered // the status read took its snapshot and parked

	// The recall commits behind the parked read — a later event, never
	// part of this verdict.
	if err := app.RecallAcceptedInput(context.Background(), convID, "st-l"); err != nil {
		t.Fatalf("recall behind the status read: %v", err)
	}
	close(getGate.release)

	// The snapshot said waiting: the ack is honest at its linearization
	// point — the turn is still live, so the journaled ack answers.
	f = readFrame(t, ws)
	if f.Type != "turn.steer_ack" {
		t.Fatalf("linearized verdict %+v — want turn.steer_ack", f)
	}

	// The next retry re-reads: the recall is the answer now.
	sendCommand(t, ws, steer)
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "gone" {
		t.Fatalf("post-recall retry %+v — want error/gone", f)
	}

	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)
}

// A forward that errored while its durable record provably stands is an
// acceptance, not a failure: the record is the authority the error could
// not retract, so the ack — and the drain that will deliver it — is the
// honest answer.
func TestSteerErrorWithStandingRecordAcks(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	q := commitErrQueue{
		InputQueue: inputQueueRepo(t),
		err:        errors.New("the mailbox answer was lost"),
	}
	appconversation.WithInputs(q)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-e","conversationId":%q,"turnId":%q,"payload":{"content":"standing words"}}`, convID, turnID))
	f = readFrame(t, ws)
	if f.Type != "turn.steer_ack" {
		t.Fatalf("verdict %+v — the standing record proves acceptance, want turn.steer_ack", f)
	}

	rec, err := q.InputQueue.Get(context.Background(), "st-e")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusWaiting {
		t.Fatalf("record = %s — the acked input must still wait on the room", rec.Status())
	}

	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)
}

// A write failure whose status read also cannot answer is outcome_unknown
// — the one answer that claims neither acceptance nor refusal.
func TestSteerUnprovenWriteFailureAnswersOutcomeUnknown(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	q := &statusGetQueue{
		InputQueue: acceptErrQueue{InputQueue: inputQueueRepo(t), err: errors.New("the accept store is gone")},
		inputID:    "st-xu",
		fail:       errors.New("the status store is gone"),
	}
	appconversation.WithInputs(q)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-xu","conversationId":%q,"turnId":%q,"payload":{"content":"unproven words"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "outcome_unknown" {
		t.Fatalf("unproven failure %+v — want error/outcome_unknown, never internal or an ack", f)
	}

	// The kept reservation answers the retry the same way.
	sendCommand(t, ws, steer)
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "outcome_unknown" {
		t.Fatalf("retry verdict %+v — want the same outcome_unknown", f)
	}

	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)
}

// A composition without the durable queue keeps the receipt path: the
// status consult answers none and the mailbox receipt alone decides.
func TestSteerEphemeralAppKeepsReceiptPath(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-np","conversationId":%q,"turnId":%q,"payload":{"content":"ephemeral words"}}`, convID, turnID))
	f = readFrame(t, ws)
	if f.Type != "turn.steer_ack" {
		t.Fatalf("ephemeral steer verdict %+v — want turn.steer_ack", f)
	}

	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)
}

// A recall that commits while its turn is still live but answers after
// the journal sealed is still a withdrawal: the issuer gets the direct
// turn.steer_recalled — never a journaled append, never a not_found that
// would deny a recall that provably happened — and the record stays
// recalled for every later reader.
func TestSteerRecallCommittedBeforeTerminalAnswersDirectRecalled(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	q := inputQueueRepo(t)
	park := &getGate{entered: make(chan struct{}), release: make(chan struct{})}
	appconversation.WithInputs(&recallPostQueue{InputQueue: q, inputID: "st-r", post: park})(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-r","conversationId":%q,"turnId":%q,"payload":{"content":"doomed words"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("live steer verdict %+v", f)
	}

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc-1","conversationId":%q,"turnId":%q,"payload":{"inputId":"st-r"}}`, convID, turnID))
	<-park.entered // the durable recall committed; the reply is still parked

	// The turn ends inside the park — the journal seals before the
	// recall's answer is built.
	if err := app.Cancel(context.Background(), convID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	for {
		f = readFrame(t, ws)
		if f.TurnID == turnID && (f.Type == "turn.completed" || f.Type == "turn.failed") {
			break
		}
	}
	close(park.release)

	// The direct frame is the whole answer: unsequenced, and the retry
	// hears gone from the durable record — never a second send.
	for {
		f = readFrame(t, ws)
		if f.Type == "turn.steer_recalled" && f.RequestID == "rc-1" {
			break
		}
		if f.Type == "turn.steer_recalled" {
			t.Fatalf("journaled steer_recalled %+v — a sealed journal takes nothing", f)
		}
	}
	if f.Seq != nil {
		t.Fatalf("post-terminal recall carried seq %v — it must be the direct reply alone", *f.Seq)
	}
	var p struct {
		InputID string `json:"inputId"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil || p.InputID != "st-r" {
		t.Fatalf("recall payload %+v — want inputId st-r", f.Payload)
	}

	sendCommand(t, ws, steer)
	for {
		f = readFrame(t, ws)
		if f.Type == "turn.steer_recalled" {
			t.Fatalf("a second recalled frame — the withdrawal answers once")
		}
		if f.Type == "error" {
			break
		}
	}
	if f.Code != "gone" {
		t.Fatalf("retry verdict %+v — want error/gone from the recalled record", f)
	}

	rec, err := q.Get(context.Background(), "st-r")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusRecalled {
		t.Fatalf("record = %s — the committed recall must stand", rec.Status())
	}
}

// An outcome_unknown reservation is deduplicated, not decided: when the
// status read recovers, the identical retry re-reads the record and
// resolves to the ack it proves — and a recall on the same reservation
// re-reads too, permitting the withdrawal the waiting record allows.
func TestSteerUnknownReservationResolvesOnRetryAndRecall(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	var fails atomic.Int32
	fails.Store(1)
	q := &statusGetQueue{
		InputQueue: inputQueueRepo(t),
		inputID:    "st-ur",
		fail:       errors.New("the status store blinked"),
		failTimes:  &fails,
	}
	appconversation.WithInputs(q)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-ur","conversationId":%q,"turnId":%q,"payload":{"content":"unproven then proven"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	f = readFrame(t, ws)
	if f.Type != "error" || f.Code != "outcome_unknown" {
		t.Fatalf("first verdict %+v — want error/outcome_unknown", f)
	}

	// The store recovered and the record still waits: the retry is a
	// duplicate, never a resubmit — it re-reads and resolves to ack.
	sendCommand(t, ws, steer)
	f = readSteerAck(t, ws, "st-ur")
	if f.Type != "turn.steer_ack" {
		t.Fatalf("resolved retry %+v — want turn.steer_ack", f)
	}

	// The recall on the once-unproven reservation re-reads the same
	// record: waiting permits the withdrawal, and the journaled
	// turn.steer_recalled is the live turn's answer.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc-ur","conversationId":%q,"turnId":%q,"payload":{"inputId":"st-ur"}}`, convID, turnID))
	for {
		f = readFrame(t, ws)
		if f.Type == "turn.steer_recalled" {
			break
		}
		if f.Type == "error" {
			t.Fatalf("recall verdict %+v — the waiting record permits withdrawal", f)
		}
	}

	rec, err := q.InputQueue.Get(context.Background(), "st-ur")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusRecalled {
		t.Fatalf("record = %s — the permitted recall must land", rec.Status())
	}

	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)
}

// The same unproven reservation resolves differently per status: a
// record recalled elsewhere answers gone, one still unreadable answers
// outcome_unknown again — and a recall follows the same rule, refusing
// without pretending a withdrawal it cannot prove.
func TestSteerUnknownReservationStatusVariants(t *testing.T) {
	for _, tc := range []struct {
		name       string
		settle     func(t *testing.T, q *statusGetQueue)
		wantRetry  string // "gone" | "outcome_unknown" | "ack"
		wantRecall string // "recalled" | "internal" | "not_found"
	}{
		{
			name: "recalled record",
			settle: func(t *testing.T, q *statusGetQueue) {
				if err := q.InputQueue.Recall(context.Background(), "st-uv", time.Now()); err != nil {
					t.Fatalf("settle recall: %v", err)
				}
			},
			wantRetry:  "gone",
			wantRecall: "recalled", // idempotent — already withdrawn
		},
		{
			name: "still unreadable",
			settle: func(t *testing.T, q *statusGetQueue) {
				// Every later status read fails again — the store never
				// recovers inside this variant.
				q.failTimes.Store(1 << 30)
			},
			wantRetry:  "outcome_unknown",
			wantRecall: "internal",
		},
		{
			name: "persisted record",
			settle: func(t *testing.T, q *statusGetQueue) {
				if _, err := q.InputQueue.Claim(context.Background(), "st-uv", "claim-uv", time.Now()); err != nil {
					t.Fatalf("claim: %v", err)
				}
				if err := q.InputQueue.MarkPersisted(context.Background(), "st-uv", time.Now()); err != nil {
					t.Fatalf("persist: %v", err)
				}
			},
			wantRetry:  "ack",
			wantRecall: "not_found",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := newGatedTool("gate")
			svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
			app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
			var fails atomic.Int32
			fails.Store(1)
			q := &statusGetQueue{
				InputQueue: inputQueueRepo(t),
				inputID:    "st-uv",
				fail:       errors.New("the status store blinked"),
				failTimes:  &fails,
			}
			appconversation.WithInputs(q)(app)
			h := newHub(t, app)
			appSteer(h, app)
			ws := dial(t, h)

			sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
			f := readUntil(t, ws, "turn.opened")
			convID, turnID := f.ConversationID, f.TurnID
			<-gate.entered

			steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-uv","conversationId":%q,"turnId":%q,"payload":{"content":"variant words"}}`, convID, turnID)
			sendCommand(t, ws, steer)
			f = readFrame(t, ws)
			if f.Type != "error" || f.Code != "outcome_unknown" {
				t.Fatalf("first verdict %+v — want error/outcome_unknown", f)
			}

			tc.settle(t, q)

			sendCommand(t, ws, steer)
			f = readFrame(t, ws)
			switch tc.wantRetry {
			case "gone":
				if f.Type != "error" || f.Code != "gone" {
					t.Fatalf("retry %+v — want error/gone", f)
				}
			case "outcome_unknown":
				if f.Type != "error" || f.Code != "outcome_unknown" {
					t.Fatalf("retry %+v — want error/outcome_unknown", f)
				}
			case "ack":
				if f.Type != "turn.steer_ack" {
					t.Fatalf("retry %+v — want turn.steer_ack", f)
				}
			}

			sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc-uv","conversationId":%q,"turnId":%q,"payload":{"inputId":"st-uv"}}`, convID, turnID))
			for {
				f = readFrame(t, ws)
				if f.Type == "turn.steer_recalled" || f.Type == "error" {
					break
				}
			}
			if tc.wantRecall == "recalled" {
				if f.Type != "turn.steer_recalled" {
					t.Fatalf("recall %+v — want turn.steer_recalled", f)
				}
			} else {
				wantCode := map[string]string{"internal": "internal", "not_found": "not_found"}[tc.wantRecall]
				if f.Type != "error" || f.Code != wantCode {
					t.Fatalf("recall %+v — want error/%s", f, wantCode)
				}
			}

			close(gate.release)
			_ = readUntilTurn(t, ws, "turn.completed", turnID)
		})
	}
}

// A duplicate's status read is a snapshot, but the response is built
// after it: a turn that ends — and whose steer folds to persisted —
// while the read is parked still gets the correct disposition on its
// direct, unjournaled ack.
func TestSteerDuplicateAckCarriesPersistedDisposition(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	getGate := &getGate{entered: make(chan struct{}), release: make(chan struct{})}
	q := &statusGetQueue{
		InputQueue:  inputQueueRepo(t),
		inputID:     "st-dp",
		prePark:     getGate,
		preParkCall: 2, // the first consult is the original ack's; park the duplicate's
	}
	appconversation.WithInputs(q)(app)
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate.entered

	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-dp","conversationId":%q,"turnId":%q,"payload":{"content":"fold me"}}`, convID, turnID)
	sendCommand(t, ws, steer)
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("live steer verdict %+v", f)
	}

	// The duplicate's consult parks before its read: inside the park the
	// turn finishes — the steer folds, its record persists, the journal
	// seals — so the read that resumes answers persisted and the
	// liveness recheck answers terminal.
	sendCommand(t, ws, steer)
	<-getGate.entered
	close(gate.release)
	_ = readUntilTurn(t, ws, "turn.steer", turnID)
	_ = readUntilTurn(t, ws, "turn.completed", turnID)
	close(getGate.release)

	f = readSteerAck(t, ws, "st-dp")
	if f.Seq != nil {
		t.Fatalf("duplicate ack carried seq %v — a post-terminal ack is never journaled", *f.Seq)
	}
	if d := steerAckDisposition(t, f); d != "persisted" {
		t.Fatalf("duplicate ack disposition %q — want persisted", d)
	}
}
