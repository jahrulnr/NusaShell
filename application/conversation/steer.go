package appconversation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// Steer injects user input into the conversation's running turn. The
// text lands at the next inference safe point — after tool results
// persist, before the following provider call — as an ordinary user
// message in history. Input the turn accepted but never reached is handed
// to the room's next turn when the job seals its mailbox; input refused
// because no live turn takes steering stays the caller's to queue.
//
// 404 — no running turn, the running job does not take input, or its
// mailbox is already sealed.
func (app *ConversationApp) Steer(ctx context.Context, convID string, message string) error {
	if strings.TrimSpace(message) == "" {
		return apperror.New(400, "empty steer", fmt.Errorf("steer has no text"))
	}
	app.mu.Lock()
	w := app.workers[convID]
	app.mu.Unlock()
	if w == nil || !w.Steer(message) {
		return apperror.NewNotFoundError("in-flight turn "+convID, fmt.Errorf("no steerable turn running"))
	}
	return nil
}

// SteerInput carries a full input — text with its selections, uploads, marks,
// and the relay record when another thread sent it — into the room's running
// turn. found=false means no live turn takes input here, so the caller falls
// back to its queue. The returned record is the acceptance line this call
// wrote: when a race keeps the live turn from taking the input, the fallback
// queue carries the same line instead of writing another.
//
// A relayed prompt is recorded before it is handed over, whatever runtime the
// room runs. If the uncontended mailbox is already full the refusal happens
// before that write; a capacity race after the write is not a refusal — the
// caller falls back to the queue with the record.
func (app *ConversationApp) SteerInput(ctx context.Context, convID string, in valueobject.UserInput) (bool, *entity.Message, error) {
	taken, record, _, err := app.deliverSteer(ctx, convID, "", in)
	return taken, record, err
}

// bindSteering binds a send's mailbox to the transport turn it runs under, and
// returns the release. With no turn id there is nothing to bind: the job's own
// mailbox is the room's running one.
func (app *ConversationApp) bindSteering(convID, turnID string, box *appjob.SteeringInput) func() {
	if turnID == "" || box == nil {
		return func() {}
	}
	app.mu.Lock()
	rooms := app.steering[convID]
	if rooms == nil {
		rooms = map[string]*appjob.SteeringInput{}
		app.steering[convID] = rooms
	}
	rooms[turnID] = box
	app.mu.Unlock()
	return func() {
		app.mu.Lock()
		if rooms := app.steering[convID]; rooms != nil {
			if rooms[turnID] == box {
				delete(rooms, turnID)
			}
			if len(rooms) == 0 {
				delete(app.steering, convID)
			}
		}
		app.mu.Unlock()
	}
}

// steeringFor resolves the mailbox a steer names: the exact turn the transport
// opened when it bound one, else the job the room's worker is running. The
// second case is a turn the job opened for itself, where the running job is
// the only turn there is.
func (app *ConversationApp) steeringFor(convID, turnID string) (*appjob.SteeringInput, *worker.Worker) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.steering[convID][turnID], app.workers[convID]
}

// steerHeld reports whether a waiting acceptance is still the live turn's to
// fold: the turn it names is running in this process, so the input already has
// one visible state — the pending steer in that turn — and must not present as
// a queue entry beside it. The record's durable status stays waiting: it is
// accepted and nothing has delivered it, and the moment the turn is gone
// without folding it the record is a genuine queue entry again — the fallback
// ADR-0006 §3 promises. A steer accepted with no turn id (a channel or relay
// input joining the room's own job) is not covered: with no turn to name, its
// queue row is the only place the owner sees it waiting.
func (app *ConversationApp) steerHeld(convID string, rec entity.AcceptedInput) bool {
	if rec.TargetTurnID() == "" || rec.Status() != enum.InputStatusWaiting {
		return false
	}
	box, _ := app.steeringFor(convID, rec.TargetTurnID())
	return box != nil
}

// AcceptSteer is the journal's view of SteerInput: the receipt is the one the
// running job will claim and persist, so a hub record that keeps it sees the
// same state the fold does. turnID names the exact live turn when the transport
// has one. ok is false when nothing was buffered; err carries the refusal's
// cause — an input conflict, a full queue, a store failure — so the boundary
// can answer what actually happened instead of one blanket "not steerable".
func (app *ConversationApp) AcceptSteer(ctx context.Context, convID, turnID string, in valueobject.UserInput) (*appjob.SteeringReceipt, bool, error) {
	_, _, receipt, err := app.deliverSteer(ctx, convID, turnID, in)
	if err != nil {
		return nil, false, err
	}
	if receipt == nil {
		return nil, false, nil
	}
	return receipt, true, nil
}

// inputLock is one input id's serialization slot: the durable acceptance
// and the mailbox registration are a single critical section against the
// recall that withdraws both halves. refs counts holders and waiters so
// the keyed entry can be dropped the moment the last one leaves.
type inputLock struct {
	mu   sync.Mutex
	refs int
}

// lockInput returns the release for inputID's slot. LoadOrStore and the
// refcount move under inputLocksMu together, so an entry can never be
// deleted from under a goroutine that already claimed it.
func (app *ConversationApp) lockInput(inputID string) func() {
	app.inputLocksMu.Lock()
	v, _ := app.inputLocks.LoadOrStore(inputID, &inputLock{})
	l := v.(*inputLock)
	l.refs++
	app.inputLocksMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		app.inputLocksMu.Lock()
		l.refs--
		if l.refs == 0 {
			app.inputLocks.Delete(inputID)
		}
		app.inputLocksMu.Unlock()
	}
}

// RecallInput withdraws one input by the id it was submitted under: the
// durable acceptance, and the turn mailbox that still holds a copy of it.
//
// The record is the authoritative half — the one that can still run the
// words, and the one a fold, a drain and the tray all read — so it is
// withdrawn first and its refusal is this call's answer: a claimed or
// persisted record answers ErrInputTransition, a store failure stays a
// store failure, and neither is ever reported as a successful recall
// (ADR-0006 §1). The mailbox entry is a cache of that record: dropped
// once the record is settled, best effort, and never able to turn a moved
// record into a success. A mailbox copy that survives a committed recall
// is harmless — the fold's claim refuses a recalled record and marks its
// receipt recalled (inputWithdrawn), so the words are not delivered.
//
// The whole withdrawal runs under the input's lock — the same one
// deliverSteer holds across its durable commit and mailbox registration —
// so a recall can never land between those two halves of an acceptance
// still in flight.
func (app *ConversationApp) RecallInput(convID, turnID, inputID string) error {
	if strings.TrimSpace(inputID) == "" {
		return apperror.New(400, "inputId is required", nil)
	}
	unlock := app.lockInput(inputID)
	defer unlock()
	durable := false
	if inputs := app.depsSnapshot().Inputs; inputs != nil {
		// An input id names a record globally, so before any mutation prove
		// the record is this room's — and this turn's when the caller named
		// one. A recall that lost the race to a conflicting or foreign
		// acceptance must not reach that record: same not-found as an id
		// this room never held.
		rec, err := inputs.Get(context.Background(), inputID)
		switch {
		case err != nil:
			if apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return err
			}
		case rec.RoomID() != convID || (turnID != "" && rec.TargetTurnID() != turnID):
			return apperror.NewNotFoundError("steering input "+inputID, nil)
		default:
			err := inputs.Recall(context.Background(), inputID, time.Now())
			// A record already consumed carries the domain's transition
			// refusal, which has no status of its own — give it the
			// already-consumed answer the surfaces route on, not a store
			// failure.
			if errors.Is(err, entity.ErrInputTransition) {
				return apperror.New(409, "steering input already consumed", err)
			}
			// A composition with a queue may still hold an input it never
			// accepted — an event or handoff steer keeps the ephemeral path —
			// so "no record" leaves the mailbox below as the only half.
			if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return err
			}
			durable = err == nil
		}
	}
	box, w := app.steeringFor(convID, turnID)
	held := false
	switch {
	case box != nil:
		held = box.RecallID(inputID)
	case w != nil:
		held = w.RecallInput(inputID)
	}
	if durable || held {
		return nil
	}
	return apperror.NewNotFoundError("steering input "+inputID, nil)
}

func (app *ConversationApp) deliverSteer(ctx context.Context, convID, turnID string, in valueobject.UserInput) (taken bool, line *entity.Message, ack *appjob.SteeringReceipt, err error) {
	if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
		return false, nil, nil, apperror.New(400, "empty steer", fmt.Errorf("steer has no text or uploads"))
	}
	box, w := app.steeringFor(convID, turnID)
	if box == nil && w == nil {
		return false, nil, nil, nil
	}
	if in.Recorded() {
		found, available := false, false
		if box != nil {
			open, room := box.Available(app.cfg.MailboxCap)
			found, available = open, room
		} else {
			found, available = w.SteerInputAvailable()
		}
		if !found {
			return false, nil, nil, nil
		}
		if !available {
			return true, nil, nil, apperror.New(429, "that thread's steering mailbox is full — nothing was written; try again once its turn folds the input it holds", nil)
		}
	}
	// ADR-0006: an owner steer commits its durable acceptance before the
	// mailbox takes it — and long before the ack. The record's id rides
	// in.InputID, which is also the request id the ack names. System
	// events and agent handoffs are not the owner's words; they keep the
	// ephemeral path.
	durable := in.Event == nil && in.Handoff == nil
	durableID := ""
	inputs := app.depsSnapshot().Inputs
	// The durable commit and the mailbox registration are one critical
	// section against recall: without the lock a recall landing between
	// them withdraws a record whose mailbox entry is still being made —
	// the fold then drops words an ack already promised. RecallInput
	// takes the same per-id lock, so the two halves can never interleave.
	// An input whose id is not yet known cannot be recalled mid-flight —
	// the acceptance mints it — so it needs no key; minting here only
	// gives the lock something to name and changes nothing the acceptance
	// would not have minted itself.
	if durable && inputs != nil {
		if in.InputID == "" {
			id, idErr := valueobject.NewID("in", "")
			if idErr != nil {
				return false, nil, nil, apperror.New(500, "could not name the accepted input", idErr)
			}
			in.InputID = id.String()
		}
		defer app.lockInput(in.InputID)()
	}
	delivered := false
	defer func() {
		// Whatever kept the input out of the turn — a full or sealed
		// mailbox, a lost race — withdraws the acceptance it never used,
		// so the durable queue cannot deliver words the caller was told
		// fell back. A withdrawal that itself fails leaves the record
		// standing: the caller's answer — a refusal, a fallback — can no
		// longer be trusted, so the store's failure is the answer, with
		// the original verdict kept in the cause chain.
		if !delivered && durableID != "" && inputs != nil {
			if rerr := inputs.Recall(context.WithoutCancel(ctx), durableID, time.Now()); rerr != nil {
				werr := apperror.New(500, "could not withdraw the accepted input", rerr)
				if err != nil {
					err = errors.Join(werr, err)
				} else {
					err = werr
				}
			}
		}
	}()
	if durable {
		if err := app.acceptSteerInput(ctx, convID, turnID, &in); err != nil {
			return false, nil, nil, err
		}
		durableID = in.InputID
	}
	var record *entity.Message
	if in.Recorded() {
		var err error
		record, err = app.persistAcceptedLine(ctx, convID, in, true, "")
		if err != nil {
			return false, nil, nil, err
		}
	}
	if box != nil {
		// The turn's own mailbox: the job reads it whether it is queued or
		// already running, so the input lands on the turn that was named.
		receipt, err := box.SubmitBefore(in, app.cfg.MailboxCap, record)
		if errors.Is(err, appjob.ErrMailboxClosed) || errors.Is(err, appjob.ErrSteerNotAdmitted) {
			// A sealed mailbox is a dead turn, not a full one: the caller falls
			// back to the room queue, with its acceptance record when it has one.
			// A turn that refused the fold (ADR-0015 §7) is the same answer: the
			// acceptance is withdrawn and the queue writes the one input that runs.
			return false, record, nil, nil
		}
		if errors.Is(err, appjob.ErrMailboxFull) {
			if in.Recorded() {
				return false, record, nil, nil
			}
			return true, nil, nil, apperror.New(429, "that thread's steering mailbox is full — nothing was written; try again once its turn folds the input it holds", nil)
		}
		if err != nil {
			return false, nil, nil, apperror.New(500, "could not buffer the steer", err)
		}
		arrival := in
		if arrival.InputID == "" && record != nil {
			arrival.InputID = record.ID()
		}
		app.noteArrival(convID, arrival, "steer")
		delivered = true
		return true, record, receipt, nil
	}
	found, raw, err := w.SteerInput(in, record)
	receipt, _ := raw.(*appjob.SteeringReceipt)
	if !found {
		return false, record, nil, nil
	}
	if errors.Is(err, appjob.ErrMailboxClosed) || errors.Is(err, appjob.ErrSteerNotAdmitted) {
		return false, record, nil, nil
	}
	if errors.Is(err, appjob.ErrMailboxFull) {
		if in.Recorded() {
			// The preflight lost a race. The line already exists, so this is no
			// longer a clean 429: the queue can accept the same record instead.
			return false, record, nil, nil
		}
		return true, nil, nil, apperror.New(429, "that thread's steering mailbox is full — nothing was written; try again once its turn folds the input it holds", nil)
	}
	if err != nil {
		return false, nil, nil, apperror.New(500, "could not buffer the steer", err)
	}
	arrival := in
	if arrival.InputID == "" && record != nil {
		arrival.InputID = record.ID()
	}
	app.noteArrival(convID, arrival, "steer")
	delivered = true
	return true, record, receipt, nil
}

// LastArrival is the newest input a room accepted while this process runs —
// a steer its turn took, or a message its queue took — so a caller parked on
// the room's behalf can tell input that arrived after it parked from input
// that was already there. Seq only grows; a deleted room's record goes.
func (app *ConversationApp) LastArrival(convID string) valueobject.InputArrival {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.arrivals[convID]
}

// LastQueuedArrival is the newest input the room's queue took while this
// process runs — never a steer, so a steer into a turn cannot overwrite it.
// A parked wait compares it against the baseline it captured at entry.
func (app *ConversationApp) LastQueuedArrival(convID string) valueobject.InputArrival {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.queued[convID]
}

func (app *ConversationApp) noteArrival(convID string, in valueobject.UserInput, via string) {
	app.mu.Lock()
	arrival := valueobject.NewInputArrival(in, via)
	arrival.Seq = app.arrivals[convID].Seq + 1
	app.arrivals[convID] = arrival
	if via == "queued" {
		// The queue keeps its own sequence: steers accepted between queued
		// inputs must not inflate the count a wait reports for them.
		arrival.Seq = app.queued[convID].Seq + 1
		app.queued[convID] = arrival
	}
	app.mu.Unlock()
}

// persistAcceptedLine is the room's one writer of a recorded input's
// provenance: one relay-typed user message carrying relay{id,label,title} — or
// the lead's handoff, or neither for another thread's words that carry no
// head — or one event-typed message carrying the system event. Delivery paths
// decide when the input runs; they never decide whether this line exists.
//
// steer says the line is written for a running turn to fold: it then carries
// its own id as inputId, the identity the live steer frame names, so a
// frontend pairs the two and draws one bubble — and draws it as steered. A
// line accepted into the queue is a turn's prompt, never a steer, and carries
// none.
//
// agentOverride names the agent the delivering turn will run, "" for the
// room's stored one. A room whose effective agent is gone refuses the line
// before it is written — accepted input must never sit persisted for a turn
// that cannot run. A room that does not exist yet keeps the write: the send
// that opens it preflights the agent itself.
func (app *ConversationApp) persistAcceptedLine(ctx context.Context, convID string, in valueobject.UserInput, steer bool, agentOverride string) (*entity.Message, error) {
	msg, err := entity.NewUserMessage(in)
	if err != nil {
		return nil, apperror.New(400, "invalid recorded message", err)
	}
	// NewUserMessage already set the type and every record from the input.
	if steer && msg.InputID() == "" {
		msg.SetInputID(msg.ID())
	}
	// The line arrived as mid-turn steering input. The record says so, so a
	// client never infers it from the input id — which every durable
	// acceptance carries, steer or not.
	msg.SetSteer(steer)
	// The acceptance outlives the caller's turn, so its reads do too: a
	// canceled sender must not sneak a line past the agent check.
	deps := app.depsSnapshot()
	if info, err := deps.Convs.Info(context.WithoutCancel(ctx), convID); err == nil {
		if _, _, err := deps.ProjectSide(context.WithoutCancel(ctx), &info); err != nil {
			return nil, err
		}
		agent := agentOverride
		if agent == "" {
			agent = info.AgentID
		}
		if agent != "" && (info.Kind() == enum.RuntimeAgent || agentOverride != "") && deps.Agents != nil {
			if _, err := deps.Agents.Load(context.WithoutCancel(ctx), agent); err != nil {
				if apperror.As(err).StatusCode() == apperror.StatusNotFound {
					return nil, apperror.NewCoded(400, "agent_unavailable", "conversation agent unavailable", err)
				}
				return nil, err
			}
		}
	}
	if _, err := deps.Convs.AppendMessage(context.WithoutCancel(ctx), convID, msg); err != nil {
		return nil, apperror.New(500, "could not record the accepted message", err)
	}
	return &msg, nil
}

// NextTurn queues text a turn accepted but never reached. The room queue is the
// only waiting room, so the input becomes an ordinary send behind whatever runs
// — never a draft, and never a second mailbox.
func (app *ConversationApp) NextTurn(convID string, in valueobject.UserInput, origin valueobject.TurnOrigin) error {
	_, err := app.Enqueue(context.Background(), convID, "", "", in.Text, in.Attachments, appjob.SendOptions{
		References:  in.References,
		Annotations: in.Annotations,
		Chat:        in.Chat,
		Origin:      origin,
		InputOrigin: in.Origin,
	})
	return err
}

// RecallSteer withdraws the newest unconsumed steering input so the
// caller can hand the text back — the composer restore path on Esc.
// ok=false — nothing pending, already folded into history, or no
// running turn.
func (app *ConversationApp) RecallSteer(convID string) (string, bool) {
	app.mu.Lock()
	w := app.workers[convID]
	app.mu.Unlock()
	if w == nil {
		return "", false
	}
	return w.RecallSteer()
}

// AcceptEvent writes the line of a system event the harness delivers to an
// idle room — one event-typed user message carrying the event's record — and
// answers it, so the turn it opens carries that one line. A steered event goes
// through SteerInput instead. agentOverride names the agent the event's turn
// will run when it differs from the room's stored one.
func (app *ConversationApp) AcceptEvent(ctx context.Context, convID, body string, ev valueobject.SystemEvent, agentOverride string) (*entity.Message, error) {
	return app.persistAcceptedLine(ctx, convID, valueobject.UserInput{Text: body, Event: &ev, Origin: enum.TurnOriginEvent}, false, agentOverride)
}
