package appconversation

import (
	"cmp"
	"context"
	"fmt"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// SendResult identifies the conversation that received the submission and
// reports whether this submission's user message was persisted, even when
// Send returns an error.
type SendResult struct {
	ConversationID       string
	UserMessagePersisted bool
	// Queued reports the acceptance stayed in the durable queue instead of
	// running: older records waited ahead of it, or the record was held or
	// recalled before its job could claim it. No turn ran and nothing
	// failed — the input delivers through the drain or the owner's resume.
	Queued bool
	// InputID is the durable acceptance's id when one was committed.
	InputID string
	// ChannelReply is the channel turn's exact assistant reply — set only
	// when the job's result is ready; internal, never a wire frame.
	ChannelReply *valueobject.ChannelTurnFact `json:"-"`
}

// Send delivers one user turn and returns the conversation id it landed
// in. The room is upserted: an existing convID appends, a new FE-minted
// convID creates it, and "" mints a fresh c_<base32> — the returned id
// always tells the caller which room received the message, so streamed
// events can be attributed. providerID/modelID "" reuse the stored binding;
// on a brand-new conversation both must be given.
//
// Concurrency contract: sends on one conversation queue FIFO on its
// worker, and the queue wait is cancellable through ctx — a send canceled
// while queued returns 408 having touched nothing. Once running, the send
// is reachable through Cancel: the user turn may already be persisted by
// then (it survives a canceled send — history stays honest), but the
// provider call aborts and returns 408, never an upstream error. The
// per-send persistence receipt keeps that distinction accurate if
// cancellation races with AppendMessage. A failure after the user append
// leaves that line in history without an assistant turn; earlier routing
// or validation failures do not persist it. The room keeps its binding
// after a persisted failed turn so a retry can reuse providerID/modelID "".
//
// An empty submission — no text, attachments or annotations — is a 400: it would
// mint an empty room and burn a turn on nothing.
func (app *ConversationApp) Send(
	ctx context.Context,
	convID string,
	providerID string,
	modelID string,
	message string,
	attachments []valueobject.Attachment,
	opts appjob.SendOptions,
	onEvent event.TurnEventHandler,
) (SendResult, error) {
	if opts.Origin.Kind != enum.TurnOriginCompletion && opts.Origin.Kind != enum.TurnOriginContinue && opts.Origin.Kind != enum.TurnOriginAgent {
		// An owner, relay, channel, or automation turn intervenes: the wake
		// budget fills again.
		app.noteOwnerTurn(convID)
	}
	in := valueobject.UserInput{
		Text:        message,
		Attachments: attachments,
		References:  opts.References,
		Annotations: opts.Annotations,
		Origin:      cmp.Or(opts.InputOrigin, opts.Origin.Kind),
	}
	if in.Empty() {
		return SendResult{}, apperror.New(400, "empty message", fmt.Errorf("send has no text, attachments, or annotations"))
	}
	if (valueobject.UserInput{
		Relay: opts.Relay, Event: opts.Event, Handoff: opts.Handoff, Dispatch: opts.Dispatch,
		SystemPayload: opts.SystemPayload, Origin: cmp.Or(opts.InputOrigin, opts.Origin.Kind),
	}).NeedsSenderRecord() {
		return SendResult{}, apperror.New(400, "a prompt from a thread, an automation, or the board needs its sender record", nil)
	}
	if err := valueobject.CheckReferences(message, opts.References); err != nil {
		return SendResult{}, apperror.New(400, "invalid references", err)
	}
	if convID == "" {
		c, err := aggregate.NewConversation("") // mints c_<base32>
		if err != nil {
			return SendResult{}, err
		}
		convID = c.ID()
	}
	res := make(chan error, 1)
	receipt := appjob.NewPersistenceReceipt()
	// The app owns the turn's mailbox. It exists before the job is posted, so a
	// steer naming this turn lands on it while the job is still queued, and the
	// job reads the same mailbox once it runs. The transport only names the
	// turn — it keeps no mailbox of its own.
	if opts.Steering == nil {
		opts.Steering = appjob.NewSteeringInput()
	}
	defer app.bindSteering(convID, opts.LiveTurn, opts.Steering)()
	j := &appjob.Send{
		Ctx:     ctx,
		Receipt: receipt,

		ProviderID:  providerID,
		ModelID:     modelID,
		Message:     message,
		Attachments: attachments,
		Opts:        opts,
		OnEvent:     onEvent,
	}
	j.Result = res
	// ADR-0006: the acceptance record commits before the job is posted —
	// and long before the response that acks it. A storage failure is a
	// refusal here, with the draft still in the caller's hands. An owner
	// send first releases the room's failure holds — they drain in
	// sequence and this input queues behind them (ADR-0006 §5 amended).
	settle := app.reserveDrain(convID)
	defer settle(false)
	if durableInput(opts) {
		if ownerLiveSend(opts) {
			app.releaseFailedInputs(ctx, convID)
		}
		if err := app.acceptOwnerInput(ctx, convID, j); err != nil {
			return SendResult{}, err
		}
	}
	// A new acceptance never overtakes an older record: while the room
	// generation has other open inputs, this one waits as waiting and the
	// drain delivers it in sequence. Only an input alone in the queue may
	// post straight to the worker.
	// A deferred accept has no generation yet — the job commits it after
	// Save mints the room, so there is no queue to wait behind.
	if j.InputID != "" && !j.AcceptInput {
		waits, err := app.inputWaits(ctx, convID, j.InputID)
		if err != nil {
			app.recallQueuedInput(ctx, j)
			return SendResult{}, err
		}
		if waits {
			app.notifyQueue(convID)
			// The decision to wait is the last thing this acceptance does, so
			// it is the input — not the room — that must offer the drain: the
			// idle moment that would have delivered this room's head may
			// already have passed between the commit above and this read, and
			// nothing else will offer it again. postIdle's guarded submit
			// keeps the offer honest — a room that is busy refuses it and its
			// own end offers the head.
			settle(false)
			return SendResult{ConversationID: convID, Queued: true, InputID: j.InputID}, nil
		}
	}
	_, postErr := app.post(convID, j)
	settle(postErr == nil)
	result := SendResult{ConversationID: convID, InputID: j.InputID}
	select {
	case err := <-res:
		result.UserMessagePersisted = receipt.UserMessagePersisted()
		result.Queued = j.Deferred
		result.ChannelReply = j.ChannelReply
		return result, err
	case <-ctx.Done():
		// A queued send has not appended its user line — return now so
		// the caller is not stuck behind the turn in front of it. A
		// send that already committed the user line is inside the turn;
		// wait for the job so a partial assistant reply is on disk
		// before the terminal frame is emitted.
		result.UserMessagePersisted = receipt.UserMessagePersisted()
		result.Queued = j.Deferred
		if !result.UserMessagePersisted {
			return result, apperror.New(408, "send canceled", ctx.Err())
		}
		err := <-res
		result.UserMessagePersisted = receipt.UserMessagePersisted()
		result.Queued = j.Deferred
		if err != nil {
			return result, err
		}
		return result, apperror.New(408, "send canceled", ctx.Err())
	}
}
