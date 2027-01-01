package wsconversation

import (
	"context"
	"reflect"
	"runtime"
	"strconv"
	"sync/atomic"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// runResult is how an externally opened turn reports back to its caller.
type runResult struct {
	receipt appconversation.SendResult
	err     error
}

var externalSeq atomic.Int64

// Run opens a send turn that no socket asked for — a message from a chat
// channel — and blocks until it ends. The turn is an ordinary hub turn: it
// is journaled, announced to every socket, watchable, steerable, and
// cancellable from the web. observe sees each event after the web does;
// it runs outside the hub lock. An empty convID mints a new room.
func (h *Hub) Run(ctx context.Context, convID, providerID, modelID, content string, attachments []valueobject.Attachment, opts appjob.SendOptions, observe event.TurnEventHandler) (string, appconversation.SendResult, error) {
	h.mu.Lock()
	h.evictJournalsLocked(time.Now())
	if h.shutting {
		h.mu.Unlock()
		return "", appconversation.SendResult{}, apperror.New(503, "server is shutting down", nil)
	}
	active := 0
	for _, t := range h.turns {
		if !t.terminal {
			active++
		}
	}
	if active >= maxActiveTurns {
		h.mu.Unlock()
		return "", appconversation.SendResult{}, apperror.New(429, "too many active turns", nil)
	}
	if convID == "" {
		conv, err := aggregate.NewConversation("")
		if err != nil {
			h.mu.Unlock()
			return "", appconversation.SendResult{}, err
		}
		convID = conv.ID()
	}
	tid, err := valueobject.NewID("t", "")
	if err != nil {
		h.mu.Unlock()
		return "", appconversation.SendResult{}, err
	}
	t := &turn{
		id: tid.String(), kind: turnSend, origin: opts.Origin, conversationID: convID,
		requestID:  "ext-" + strconv.FormatInt(externalSeq.Add(1), 10),
		providerID: providerID, modelID: modelID, content: content, attachments: attachments, opts: opts,
		subscribed: map[*conn]struct{}{}, observe: observe, done: make(chan runResult, 1),
	}
	// The worker owns the turn's mailbox; naming the turn is all the hub does,
	// so a steer that names it reaches this job queued or running.
	t.opts.LiveTurn = t.id
	h.admitSeq++
	t.admitted = h.admitSeq
	t.turnCtx, t.turnCancel = context.WithCancelCause(h.ctx)
	t.startedAt = time.Now()
	t.live = newLiveDoc()
	// The caller's cause travels with its cancellation: an automation stopping
	// on a restart says "nusashell restarted", a tab that just closed says
	// nothing — the neutral canceled, never a name nobody earned.
	stop := context.AfterFunc(ctx, func() { t.turnCancel(context.Cause(ctx)) })
	defer stop()
	h.turns[t.id] = t
	h.wg.Add(1)
	h.noteAgentLocked(t)
	h.emitLocked(t, "turn.opened", h.openedBody(t), true)
	h.broadcastLocked(activityFrame(t, "opened"))
	h.mu.Unlock()

	go h.runTurn(t)
	res := <-t.done
	return convID, res.receipt, res.err
}

// Steer hands an input to the room's running turn, folded at its next safe
// point. (false, nil) means no such turn runs or the turn refused the
// input, so the caller may queue it; an error means the attempt itself
// failed — the durable acceptance may already stand, so the caller must
// not queue the same words again. The input goes to the worker that owns
// the turn — the hub keeps no mailbox — and a server caller does not
// choose between steering and queueing: the running turn's position
// decides, and text it never reaches becomes the next turn.
func (h *Hub) Steer(convID string, in valueobject.UserInput) (bool, error) {
	h.mu.Lock()
	live := false
	for _, t := range h.turns {
		if !t.terminal && t.conversationID == convID && t.kind.takesSteering() {
			live = true
			break
		}
	}
	steerJob := h.jobControlSteer
	h.mu.Unlock()
	if !live || steerJob == nil {
		return false, nil
	}
	// Forward outside the lock: the callback reaches into the application, and
	// the fold it feeds re-enters the hub through the turn's event stream.
	receipt, ok, err := steerJob(convID, "", in)
	return ok && receipt != nil, err
}

// Cancel stops every running turn of the room; false when none runs. The
// answer is honest rather than optimistic: true means a cancellation
// actually reached the turn's owner — an admitted turn through its ctx, a
// journal-only turn through the worker that runs its job. A journal-only
// turn whose job is already gone does not count.
func (h *Hub) Cancel(convID string) bool {
	h.mu.Lock()
	stopped := false
	jobOwned := false
	for _, t := range h.turns {
		if t.terminal || t.conversationID != convID {
			continue
		}
		if t.jobOwned {
			// turnCtx has no consumer for this turn — canceling it would
			// report a stop that reaches nothing. One forward per room: the
			// worker runs one job at a time.
			jobOwned = true
			continue
		}
		// The room's /cancel comes from the owner.
		t.turnCancel(dservice.ErrInterruptedByUser)
		stopped = true
	}
	cancelJob := h.jobControlCancel
	h.mu.Unlock()
	if jobOwned && cancelJob != nil && cancelJob(convID) {
		stopped = true
	}
	return stopped
}

// Busy reports whether a turn of the room is running.
func (h *Hub) Busy(convID string) bool {
	_, _, ok := h.ActiveTurn(convID)
	return ok
}

// OnFinished adds fn to run after every turn ends; kind is the command
// that opened it — "send", "edit", or "resume" — origin is where the turn
// started (web, channel, automation, conversation, completion),
// external says the turn came through Run, and fact is what the turn's job
// reported about the binding it ran. Each call runs on its own
// goroutine, so calls may run in any order. Register listeners before turns
// start.
func (h *Hub) OnFinished(fn func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact)) {
	h.mu.Lock()
	h.finished = append(h.finished, &finishHook{fn: fn})
	h.mu.Unlock()
}

// OnFinishedInOrder adds fn like OnFinished, for a listener that reads
// outcomes in a row: its calls run one at a time, off the turn's goroutine,
// in the order turns sealed. A slow fn holds back only its own later calls;
// one still running past the hub's watchdog threshold warns once while it
// runs (see finishHook.call).
func (h *Hub) OnFinishedInOrder(fn func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact)) {
	h.mu.Lock()
	h.finished = append(h.finished, &finishHook{fn: fn, ordered: true, name: finishListenerName(fn), warnAfter: h.finishWarnAfter, warn: h.onSlowFinish})
	h.mu.Unlock()
}

// finishListenerName gives the watchdog's warn something to name: the
// listener's function, so a slow call says who it was.
func finishListenerName(fn func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact)) string {
	name := runtime.FuncForPC(reflect.ValueOf(fn).Pointer()).Name()
	if name == "" {
		return "unknown"
	}
	return name
}

// OnEvent adds fn to see every turn event of every room, after the web
// does. It runs on the turn's goroutine outside the hub lock, so it must
// return quickly. Register listeners before turns start.
func (h *Hub) OnEvent(fn func(convID string, ev event.TurnEvent)) {
	h.mu.Lock()
	h.events = append(h.events, fn)
	h.mu.Unlock()
}

// observeEvent forwards one event to an external caller outside the lock.
func (t *turn) observeEvent(ev event.TurnEvent) {
	if t.observe != nil {
		t.observe(ev)
	}
}
