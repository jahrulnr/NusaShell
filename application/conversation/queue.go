package appconversation

import (
	"cmp"
	"context"
	"maps"
	"sort"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// QueueDepth is how many jobs wait on the room's worker — a queued
// cross-thread message among them. A room with no worker waits for nothing.
func (app *ConversationApp) QueueDepth(convID string) int {
	app.mu.Lock()
	w := app.workers[convID]
	app.mu.Unlock()
	if w == nil {
		return 0
	}
	return w.Depth()
}

// OnQueueChanged hears that a room's queue moved: a message was accepted, or
// the queue drained. The number is read from the queue at emit time, so the
// listener sees the truth and not a counter kept beside it.
func (app *ConversationApp) OnQueueChanged(fn func(convID string)) {
	app.mu.Lock()
	app.onQueueChanged = fn
	app.mu.Unlock()
}

// Enqueue accepts a send for a room without waiting for its turn: the job
// joins the room's own FIFO behind whatever runs, so the room keeps one turn
// at a time and the message keeps its arrival order. It answers the position
// (the queue depth after the post) and never a promise about when the turn
// runs — a server that stops first loses the message, and its sender was told
// only that it was accepted.
func (app *ConversationApp) Enqueue(ctx context.Context, convID, providerID, modelID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) (int, error) {
	if opts.Origin.Kind != enum.TurnOriginCompletion && opts.Origin.Kind != enum.TurnOriginEvent && opts.Origin.Kind != enum.TurnOriginContinue && opts.Origin.Kind != enum.TurnOriginAgent {
		app.noteOwnerTurn(convID)
	}
	// Capacity is preflighted before provenance is written: an uncontended full
	// queue is a clean refusal with no row. The atomic submit still makes the
	// final decision; a race after the write is the degraded case the durable
	// record-first rule accepts rather than losing the prompt silently.
	if cap := app.cfg.MailboxCap; cap > 0 && app.QueueDepth(convID) >= cap {
		return 0, apperror.New(429, "conversation queue full", nil)
	}
	// The line is written before the sender is told the message waits: a queue
	// that lives only in memory must never be the only copy of a prompt another
	// room already handed over. The job uses this record instead of writing a
	// second one when it runs. A conversation, automation, or board prompt
	// with no sender record is refused here; a room the send itself opens
	// gets its first line from the job, with the room.
	recorded := opts.Relay != nil || opts.Event != nil || opts.Handoff != nil || opts.Dispatch != nil
	if opts.AcceptedRecord == nil && (valueobject.UserInput{
		Relay: opts.Relay, Event: opts.Event, Handoff: opts.Handoff, Dispatch: opts.Dispatch,
		SystemPayload: opts.SystemPayload, Origin: cmp.Or(opts.InputOrigin, opts.Origin.Kind),
	}).NeedsSenderRecord() {
		return 0, apperror.New(400, "a prompt from a thread, an automation, or the board needs its sender record", nil)
	}
	// The accepted message outlives the caller's turn: a sender that ends its
	// own turn must not cancel the message it just handed over.
	j := &appjob.Send{
		Deps:        app.depsSnapshot(),
		Ctx:         context.WithoutCancel(ctx),
		Receipt:     appjob.NewPersistenceReceipt(),
		ProviderID:  providerID,
		ModelID:     modelID,
		Message:     text,
		Attachments: attachments,
		Opts:        opts,
	}
	j.Result = make(chan error, 1)
	// ADR-0006: the acceptance record commits before the provenance line
	// and before the queued ack. A line that already carries an inputId —
	// a rescued steer reaching its next turn — claims that acceptance
	// instead of minting a second one.
	if opts.AcceptedRecord != nil && opts.AcceptedRecord.InputID() != "" {
		j.InputID = opts.AcceptedRecord.InputID()
	}
	settle := app.reserveDrain(convID)
	defer settle(false)
	if j.InputID == "" && durableInput(opts) {
		if err := app.acceptOwnerInput(ctx, convID, j); err != nil {
			return 0, err
		}
	}
	if recorded && opts.AcceptedRecord == nil {
		record, err := app.persistAcceptedLine(ctx, convID, valueobject.UserInput{
			Text:        text,
			Attachments: attachments,
			Relay:       opts.Relay,
			Event:       opts.Event,
			Handoff:     opts.Handoff,
			Dispatch:    opts.Dispatch,
			InputID:     j.InputID,
			Origin:      cmp.Or(opts.InputOrigin, opts.Origin.Kind),
		}, false, opts.Agent)
		if err != nil {
			app.recallQueuedInput(ctx, j)
			return 0, err
		}
		j.Opts.AcceptedRecord = record
		opts.AcceptedRecord = record
	}
	arrival := valueobject.UserInput{
		Text:        text,
		Attachments: attachments,
		Relay:       opts.Relay,
		Event:       opts.Event,
		Handoff:     opts.Handoff,
		Dispatch:    opts.Dispatch,
		Chat:        opts.Chat,
		Origin:      cmp.Or(opts.InputOrigin, opts.Origin.Kind),
	}
	if opts.AcceptedRecord != nil {
		arrival.InputID = opts.AcceptedRecord.ID()
	}
	// A new acceptance never overtakes an older record: while the room
	// generation has other open inputs this one waits as waiting and the
	// drain delivers it in sequence; alone in the queue it posts straight
	// to the worker (ADR-0006 §5 amended).
	if j.InputID != "" && !j.AcceptInput {
		waits, err := app.inputWaits(ctx, convID, j.InputID)
		if err != nil {
			app.recallQueuedInput(ctx, j)
			return 0, err
		}
		if waits {
			position, perr := app.inputPosition(ctx, convID, j.InputID)
			if perr != nil {
				app.recallQueuedInput(ctx, j)
				return 0, perr
			}
			app.noteArrival(convID, arrival, "queued")
			app.notifyQueue(convID)
			// A waiting acceptance offers the drain itself: the idle
			// moment it raced may already have passed (#71).
			settle(false)
			return position, nil
		}
	}
	position, err := app.admit(convID, j)
	if err != nil {
		app.recallQueuedInput(ctx, j)
		return 0, err
	}
	settle(true)
	app.noteArrival(convID, arrival, "queued")
	app.notifyQueue(convID)
	return position, nil
}

// notifyQueue announces that a room's queue moved, so its surface can name
// the count.
func (app *ConversationApp) notifyQueue(convID string) {
	app.mu.Lock()
	fn := app.onQueueChanged
	app.mu.Unlock()
	if fn != nil {
		fn(convID)
	}
}

// BusyThreads lists the rooms with work in flight right now — a turn
// executing or input waiting on the worker's queue — with the title the
// store holds for each. The backup's prepare phase records their ids so
// the manifest can say which threads were mid-work at snapshot time.
func (app *ConversationApp) BusyThreads(ctx context.Context) ([]valueobject.BusyThread, error) {
	app.mu.Lock()
	workers := make(map[string]*worker.Worker, len(app.workers))
	maps.Copy(workers, app.workers)
	app.mu.Unlock()

	ids := make([]string, 0, len(workers))
	for id, w := range workers {
		if w.Running() != nil || w.Depth() > 0 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	deps := app.depsSnapshot()
	out := make([]valueobject.BusyThread, 0, len(ids))
	for _, id := range ids {
		bt := valueobject.BusyThread{ConversationID: id}
		w := workers[id]
		bt.Running = w.Running() != nil
		bt.Queued = w.Depth() > 0
		if info, err := deps.Convs.Info(ctx, id); err == nil {
			bt.Title = info.Title
		}
		out = append(out, bt)
	}
	return out, nil
}
