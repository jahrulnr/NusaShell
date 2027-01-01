package appconversation

import (
	"cmp"
	"context"
	"encoding/json"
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
)

// ownerLiveSend reports whether the submission is the owner typing into
// the room — a socket turn.send or a channel inbound send. Those release
// the room's failure holds before accepting (ADR-0006 §5 amended); the
// explicit queue endpoint, relay, event, automation, and machine turns do
// not — a parked input must not wake a held backlog.
func ownerLiveSend(opts appjob.SendOptions) bool {
	switch opts.Origin.Kind {
	case enum.TurnOriginWeb:
		return true
	case enum.TurnOriginChannel:
		// Only the owner's own private-chat message releases the room's
		// failure holds: a verified owner actor on a non-group chat. A
		// contact's channel send waits behind the hold like any queued
		// input — it must not wake a backlog it does not own.
		return opts.Chat != nil && opts.Chat.OwnerPrivate()
	}
	return false
}

// releaseFailedInputs returns the room generation's failure-held records
// to waiting in sequence order. Aged holds are untouched — the owner
// decides those explicitly. The records then drain ahead of the send
// being accepted, which is what "queues behind them" means.
func (app *ConversationApp) releaseFailedInputs(ctx context.Context, convID string) {
	deps := app.depsSnapshot()
	if deps.Inputs == nil || deps.Convs == nil {
		return
	}
	generation, err := deps.Convs.RoomGeneration(ctx, convID)
	if err != nil {
		if deps.Log != nil {
			deps.Log.Warn("failed-hold release skipped: no room generation", "conversation", convID, "error", err)
		}
		return
	}
	resumed, err := deps.Inputs.ResumeReason(ctx, convID, generation, enum.InputHoldReasonFailed)
	if err != nil {
		if deps.Log != nil {
			deps.Log.Warn("failed-hold release failed", "conversation", convID, "error", err)
		}
		return
	}
	if resumed > 0 {
		app.notifyQueue(convID)
		// The resumed records and this send's own acceptance both wait
		// on the drain — offer it now rather than at the next natural
		// idle, which may be never in a quiet room.
		app.drainIfPending(convID)
	}
}

// inputWaits reports whether the just-accepted input must wait for the
// drain rather than post to the worker: true while the room generation
// has other open records, or this record itself is not plainly waiting.
// A record that already resolved — dedupe hit a persisted acceptance —
// is not waiting on anything; its job's claim answers for it.
func (app *ConversationApp) inputWaits(ctx context.Context, convID, inputID string) (bool, error) {
	open, err := app.AcceptedInputs(ctx, convID)
	if err != nil {
		return false, err
	}
	for _, rec := range open {
		if rec.InputID() != inputID {
			return true, nil
		}
		if len(open) != 1 || rec.Status() != enum.InputStatusWaiting {
			return true, nil
		}
		return false, nil
	}
	return false, nil
}

// InputQueueState is the room's durable-queue projection — the waiting
// count and the held record blocking the FIFO head — shared by the room
// DTO and the conversation.queued frame so both tell one truth.
type InputQueueState struct {
	Waiting int
	Held    *entity.AcceptedInput
}

// InputQueueProjection reads the room generation's open records into the
// queue state both delivery surfaces render.
func (app *ConversationApp) InputQueueProjection(ctx context.Context, convID string) (InputQueueState, error) {
	open, err := app.AcceptedInputs(ctx, convID)
	if err != nil {
		return InputQueueState{}, err
	}
	var out InputQueueState
	for i := range open {
		rec := open[i]
		switch rec.Status() {
		case enum.InputStatusWaiting:
			out.Waiting++
		case enum.InputStatusHeld:
			if out.Held == nil {
				held := rec
				out.Held = &held
			}
		}
	}
	return out, nil
}

// inputPosition is the input's 1-based place in the room's open FIFO —
// what the explicit queue endpoint reports as position.
func (app *ConversationApp) inputPosition(ctx context.Context, convID, inputID string) (int, error) {
	open, err := app.AcceptedInputs(ctx, convID)
	if err != nil {
		return 0, err
	}
	for i, rec := range open {
		if rec.InputID() == inputID {
			return i + 1, nil
		}
	}
	return len(open), nil
}

// QueueInput accepts a client-queued send through the durable queue —
// the POST /inputs use case. It runs the same acceptance as Enqueue with
// owner origin, but the client mints the inputId so a retried POST
// dedupes: same id + same payload answers the same position again
// (created=false → the caller's 200); same id + different payload is the
// repository's 409. It never releases failure holds — the explicit queue
// is not an owner send (ADR-0006 §5 amended).
func (app *ConversationApp) QueueInput(ctx context.Context, convID, providerID, modelID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions, inputID string) (int, bool, error) {
	if inputID == "" {
		return 0, false, apperror.New(400, "inputId is required", nil)
	}
	if err := valueobject.ValidID(inputID); err != nil {
		return 0, false, apperror.New(400, "invalid inputId", err)
	}
	if _, err := app.depsSnapshot().Convs.Info(ctx, convID); err != nil {
		return 0, false, err
	}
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
	settle := app.reserveDrain(convID)
	defer settle(false)
	created, err := app.acceptOwnerInputAs(ctx, convID, j, inputID)
	if err != nil {
		return 0, false, err
	}
	if !created {
		// Dedupe hit: the acceptance already exists — never a second job.
		// Offer the drain so a record still waiting without a job (a
		// restart left it) is delivered.
		settle(false)
		position, perr := app.inputPosition(ctx, convID, j.InputID)
		return position, false, perr
	}
	if !opts.Origin.Kind.Machine() {
		// Counted once, when the input is new: a retried POST is not a
		// second message.
		app.noteOwnerTurn(convID)
	}
	arrival := valueobject.UserInput{
		Text:        text,
		Attachments: attachments,
		Relay:       opts.Relay,
		Event:       opts.Event,
		Handoff:     opts.Handoff,
		Dispatch:    opts.Dispatch,
		Chat:        opts.Chat,
		InputID:     j.InputID,
		Origin:      cmp.Or(opts.InputOrigin, opts.Origin.Kind),
	}
	app.noteArrival(convID, arrival, "queued")
	// The same no-overtake rule as every acceptance: alone in the open
	// queue it may post; behind older records it waits for the drain.
	waits, err := app.inputWaits(ctx, convID, j.InputID)
	if err != nil {
		app.recallQueuedInput(ctx, j)
		return 0, false, err
	}
	if waits {
		position, perr := app.inputPosition(ctx, convID, j.InputID)
		if perr != nil {
			app.recallQueuedInput(ctx, j)
			return 0, false, perr
		}
		app.notifyQueue(convID)
		// A waiting acceptance offers the drain itself: the idle moment
		// it raced may already have passed (#71).
		settle(false)
		return position, true, nil
	}
	if _, err := app.admit(convID, j); err != nil {
		app.recallQueuedInput(ctx, j)
		return 0, false, err
	}
	settle(true)
	position, err := app.inputPosition(ctx, convID, j.InputID)
	if err != nil {
		return 0, false, err
	}
	app.notifyQueue(convID)
	return position, true, nil
}

// durableInput reports whether the submission is an owner input the
// durable queue must record before its ack (ADR-0006 §1). Server
// payloads, system events, agent handoffs, and machine turns keep their
// own paths — they are not the owner's words waiting in a queue.
func durableInput(opts appjob.SendOptions) bool {
	return !opts.SystemPayload && opts.Event == nil && opts.Handoff == nil && !opts.Origin.Kind.Machine()
}

// acceptOwnerInput commits the durable acceptance record before the
// caller's ack — ADR-0006 §1: storage failure is a visible refusal and
// the draft stays with the sender. A send that opens the room defers the
// commit to the job: no generation exists to record against until Save
// mints one, and the job accepts under the same inputId.
func (app *ConversationApp) acceptOwnerInput(ctx context.Context, convID string, j *appjob.Send) error {
	_, err := app.acceptOwnerInputAs(ctx, convID, j, "")
	return err
}

// acceptOwnerInputAs is acceptOwnerInput with a caller-minted input id —
// "" mints one. It answers whether the acceptance is new; a dedupe hit
// reports false so the explicit queue endpoint can answer 200, not 201.
func (app *ConversationApp) acceptOwnerInputAs(ctx context.Context, convID string, j *appjob.Send, inputID string) (bool, error) {
	// The acceptance commits durable state before the job queues, so it
	// holds an admission permit for the whole operation: an import
	// reservation refuses to overlap it.
	release, err := app.beginRoomAdmission(convID)
	if err != nil {
		return false, err
	}
	defer release()
	deps := app.depsSnapshot()
	j.Opts.References = deps.ResolveBrowserTabReferences(convID, j.Opts.References)
	j.Opts.References = deps.ResolveTicketSkills(ctx, convID, nil, j.Opts.Workspace, j.Opts.References)
	in := valueobject.UserInput{
		Text:        j.Message,
		Attachments: j.Attachments,
		References:  j.Opts.References,
		Annotations: j.Opts.Annotations,
		Relay:       j.Opts.Relay,
		Event:       j.Opts.Event,
		Handoff:     j.Opts.Handoff,
		Dispatch:    j.Opts.Dispatch,
		Chat:        j.Opts.Chat,
		InputID:     inputID,
		Origin:      cmp.Or(j.Opts.InputOrigin, j.Opts.Origin.Kind),
	}
	if in.InputID == "" {
		id, err := valueobject.NewID("in", "")
		if err != nil {
			return false, err
		}
		in.InputID = id.String()
	}
	accepted, created, err := deps.AcceptOwnerInput(ctx, convID, j.Opts.Origin, "", in, appjob.OwnerInputPayload(j))
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			j.AcceptInput = true
			j.InputID = in.InputID
			return true, nil
		}
		return false, err
	}
	j.InputID = accepted
	app.notifyQueue(convID)
	return created, nil
}

// acceptSteerInput commits the durable acceptance for one steer before
// the mailbox takes it (ADR-0006 §1/§4). The record targets the turn it
// steers into; in.InputID — the transport's request id when it issued
// one — is the dedupe identity the ack already names, and it is minted
// here when the caller brought none. The input itself is the replay
// document: a drain rebuilds the submission from it.
func (app *ConversationApp) acceptSteerInput(ctx context.Context, convID, turnID string, in *valueobject.UserInput) error {
	deps := app.depsSnapshot()
	in.References = deps.ResolveBrowserTabReferences(convID, in.References)
	in.References = deps.ResolveTicketSkills(ctx, convID, nil, "", in.References)
	accepted, _, err := deps.AcceptOwnerInput(ctx, convID, valueobject.TurnOrigin{}, turnID, *in, appjob.SteerInputPayload(in))
	if err != nil {
		return err
	}
	// "" means this composition wires no queue: the input keeps whatever
	// id the caller brought and runs unrecorded, exactly as before.
	if accepted != "" {
		in.InputID = accepted
	}
	return nil
}

// recallQueuedInput withdraws a committed acceptance whose delivery was
// refused after the commit — a provenance line that failed, a queue that
// would not take the job. A deferred accept (fresh room) committed
// nothing yet, so there is nothing to withdraw.
func (app *ConversationApp) recallQueuedInput(ctx context.Context, j *appjob.Send) {
	if j.InputID == "" || j.AcceptInput {
		return
	}
	if inputs := app.depsSnapshot().Inputs; inputs != nil {
		_ = inputs.Recall(context.WithoutCancel(ctx), j.InputID, time.Now())
	}
}

// reserveDrain keeps the drain off a room while a submission commits its
// acceptance and posts its own job. Between the two the record is already the
// queue's waiting head, and a worker going idle there would post a second job
// for it. The caller settles once: posted true when its job reached the
// worker, whose own idle offers the queue next; false otherwise, which makes
// the offer the reservation may have turned away. Later calls do nothing.
func (app *ConversationApp) reserveDrain(convID string) (settle func(posted bool)) {
	app.mu.Lock()
	app.drainReserved[convID]++
	app.mu.Unlock()
	var once sync.Once
	return func(posted bool) {
		once.Do(func() {
			app.mu.Lock()
			if app.drainReserved[convID]--; app.drainReserved[convID] == 0 {
				delete(app.drainReserved, convID)
			}
			app.mu.Unlock()
			if !posted {
				app.drainIfPending(convID)
			}
		})
	}
}

// drainIfPending offers the room's head acceptance to the worker when the
// room is idle and no ADR-0005 continuation owns it — the same one-claim
// discipline the wake and continue paths keep (ADR-0006 §3). The drain
// itself claims nothing durable: it reads the queue head and posts the
// replay as an ordinary send carrying the record's inputId, so the job's
// own claim decides at run time. A recall or hold landing in between
// fails that claim and the input simply waits for the next idle.
func (app *ConversationApp) drainIfPending(convID string) {
	deps := app.depsSnapshot()
	if deps.Inputs == nil {
		return
	}
	app.mu.Lock()
	if app.drainActive[convID] || app.continuePending[convID] || app.continueActive[convID] {
		app.mu.Unlock()
		return
	}
	app.drainActive[convID] = true
	app.mu.Unlock()
	defer func() {
		app.mu.Lock()
		delete(app.drainActive, convID)
		app.mu.Unlock()
	}()

	ctx := context.Background()
	generation, err := deps.Convs.RoomGeneration(ctx, convID)
	if err != nil {
		return
	}
	open, err := deps.Inputs.Queue(ctx, convID, generation, time.Now())
	if err != nil || len(open) == 0 {
		return
	}
	head := open[0]
	if head.Status() != enum.InputStatusWaiting {
		// A held head blocks the room until the owner resumes or cancels
		// it; strict FIFO means nothing behind it may pass.
		return
	}
	// A replay already posted for this head is still running: the record
	// stays waiting until that job's claim or hold lands, so offering it
	// again would admit a duplicate whose resolve pays twice before its
	// own claim refuses it. A submission still posting its own job settles
	// the offer itself. Both are read after the head: a record seen above
	// was committed under its reservation.
	app.mu.Lock()
	offered, reserved := app.drainOffered[convID], app.drainReserved[convID] > 0
	app.mu.Unlock()
	if reserved || offered != nil && offered.InputID == head.InputID() {
		return
	}
	j, err := replayAcceptedInput(deps, convID, head)
	if err != nil {
		return
	}
	// postIdle's guarded submit is the atomic check: a turn, wake, or
	// continuation that claimed the room since the read above refuses
	// this post, and the next idle offers the head again.
	if _, err := app.postIdle(convID, j); err != nil {
		return
	}
	app.mu.Lock()
	app.drainOffered[convID] = j
	app.mu.Unlock()
	// The offer stands until the job's result lands — its claim, hold,
	// or quiet defer is what moves the record off waiting.
	go func() {
		<-j.Result
		app.mu.Lock()
		if app.drainOffered[convID] == j {
			delete(app.drainOffered, convID)
		}
		app.mu.Unlock()
	}()
}

// replayAcceptedInput rebuilds the submission a durable record describes
// — the send path for a send document, and for a steer whose target turn
// no longer exists, a send carrying the same words and selections.
func replayAcceptedInput(deps appjob.Deps, convID string, rec entity.AcceptedInput) (*appjob.Send, error) {
	var doc appjob.InputDoc
	if err := json.Unmarshal([]byte(rec.Payload()), &doc); err != nil {
		return nil, apperror.New(500, "decode accepted input", err)
	}
	attachments := make([]valueobject.Attachment, 0, len(doc.Attachments))
	for _, ref := range doc.Attachments {
		a, err := valueobject.NewAttachment(ref.URI, ref.MediaType)
		if err != nil {
			continue
		}
		a.SetName(ref.Name)
		a.SetSHA256(ref.SHA256)
		attachments = append(attachments, a)
	}
	refs, err := doc.Refs()
	if err != nil {
		return nil, apperror.New(500, "decode accepted input references", err)
	}
	// A recorded line — relay, event, handoff, or a rescued steer — was
	// written before its job ran and carries this input's id. Reusing it
	// keeps the replay on the recorded path: without it a relayed send
	// fails its provenance check and the drain would retry forever.
	var recorded *entity.Message
	if conv, lerr := deps.Convs.Load(context.Background(), convID); lerr == nil {
		for _, m := range conv.Messages() {
			if m.InputID() == rec.InputID() {
				line := m
				recorded = &line
				break
			}
		}
	}
	// A steer's document records the input's provenance, not the dead
	// turn's origin — SteerInputPayload leaves Origin zero. A stored chat
	// source on a channel-origin input is the channel's own assertion of
	// where the words came from, so the replayed turn opens with the same
	// channel origin the original turn carried; an owner input has no
	// chat and keeps its stored origin untouched.
	origin := doc.Origin
	if _, ok := origin.Normalized(); !ok && doc.InputOrigin == enum.TurnOriginChannel && doc.Chat != nil && doc.Chat.Set() {
		origin = valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: doc.Chat.Channel}
	}
	j := &appjob.Send{
		Deps:        deps,
		Ctx:         context.Background(),
		Receipt:     appjob.NewPersistenceReceipt(),
		ProviderID:  doc.ProviderID,
		ModelID:     doc.ModelID,
		Message:     rec.Text(),
		Attachments: attachments,
		Opts: appjob.SendOptions{
			Effort:              doc.Effort,
			Upstream:            doc.Upstream,
			Workspace:           doc.Workspace,
			Environment:         doc.Environment,
			EnvironmentTargetID: doc.EnvironmentTargetID,
			Project:             doc.Project,
			Agent:               doc.Agent,
			Studio:              doc.Studio,
			StudioOptions:       doc.StudioOptions,
			StudioParams:        doc.StudioParams,
			Persona:             doc.Persona,
			Fusion:              doc.Fusion,
			Marks:               valueobject.RoomMarks{SidekickOf: doc.SidekickOf, CriticOf: doc.CriticOf},
			Title:               doc.Title,
			LabelBase:           doc.LabelBase,
			AgentOptions:        doc.AgentOptions,
			SystemPayload:       doc.SystemPayload,
			Origin:              origin,
			InputOrigin:         doc.InputOrigin,
			References:          refs,
			Annotations:         doc.Annotations,
			Relay:               doc.Relay,
			Event:               doc.Event,
			Handoff:             doc.Handoff,
			Dispatch:            doc.Dispatch,
			Chat:                doc.Chat,
			AcceptedRecord:      recorded,
		},
		InputID: rec.InputID(),
	}
	j.Result = make(chan error, 1)
	return j, nil
}

// InputSweep is the boot pass for ADR-0006: prune expired tombstones,
// recover claims a restart orphaned, then offer every room's waiting
// head to the drain — each under the same idle discipline a live room's
// OnIdle keeps, so a room still owed a continuation waits for it.
func (app *ConversationApp) InputSweep(ctx context.Context) {
	deps := app.depsSnapshot()
	if deps.Inputs == nil {
		return
	}
	_ = deps.Inputs.Prune(ctx, time.Now())
	app.recoverInputs(ctx)
	infos, err := deps.Convs.List(ctx)
	if err != nil {
		return
	}
	for _, info := range infos {
		app.drainIfPending(info.ID)
	}
}

// AcceptedInputs lists the room generation's open acceptances — waiting
// and held, in FIFO order after hold evaluation — for the owner surface
// (ADR-0006). The list is the queue's truth: a held head appears in
// place, never skipped. A record a live turn still holds is not a queue
// entry — the owner sees it once, as that turn's pending steer — and it
// returns to this list the moment that turn is gone without folding it
// (steerHeld).
func (app *ConversationApp) AcceptedInputs(ctx context.Context, convID string) ([]entity.AcceptedInput, error) {
	deps := app.depsSnapshot()
	if deps.Inputs == nil {
		return nil, apperror.New(503, "accepted inputs are not available", nil)
	}
	generation, err := deps.Convs.RoomGeneration(ctx, convID)
	if err != nil {
		return nil, err
	}
	open, err := deps.Inputs.Queue(ctx, convID, generation, time.Now())
	if err != nil {
		return nil, err
	}
	queued := open[:0]
	for _, rec := range open {
		if !app.steerHeld(convID, rec) {
			queued = append(queued, rec)
		}
	}
	return queued, nil
}

// inputForRoom resolves one acceptance and proves it belongs to this
// room — an inputId names a record globally, but a recall or resume must
// never reach across rooms.
func (app *ConversationApp) inputForRoom(ctx context.Context, convID, inputID string) (entity.AcceptedInput, error) {
	deps := app.depsSnapshot()
	if deps.Inputs == nil {
		return entity.AcceptedInput{}, apperror.New(503, "accepted inputs are not available", nil)
	}
	rec, err := deps.Inputs.Get(ctx, inputID)
	if err != nil {
		return entity.AcceptedInput{}, err
	}
	if rec.RoomID() != convID {
		return entity.AcceptedInput{}, apperror.NewNotFoundError("accepted input "+inputID, nil)
	}
	return rec, nil
}

// SteerInputState is the durable acceptance's authoritative status for
// one steering submission — the word an acknowledgement linearizes on
// (ADR-0006 §1), read from the record itself rather than the mailbox
// receipt that can lag it.
type SteerInputState string

const (
	// SteerInputNone means this composition keeps no durable queue, so no
	// record can stand — the ephemeral receipt path decides alone.
	SteerInputNone      SteerInputState = "none"
	SteerInputWaiting   SteerInputState = "waiting"
	SteerInputHeld      SteerInputState = "held"
	SteerInputClaimed   SteerInputState = "claimed"
	SteerInputPersisted SteerInputState = "persisted"
	SteerInputRecalled  SteerInputState = "recalled"
	// SteerInputAbsent means the store answered and no record stands for
	// this conversation and turn — a proven negative, distinct from a
	// read that could not answer.
	SteerInputAbsent SteerInputState = "absent"
	// SteerInputUnknown covers every read that cannot answer: a store
	// error, or a record that exists but belongs to another room or turn.
	SteerInputUnknown SteerInputState = "unknown"
)

// SteerInputState reports the durable record's current status for one
// input id, scoped to the conversation and target turn the caller names.
// It is a snapshot: the acknowledgement that reads it linearizes at this
// call, and a recall committing afterwards is a separate event. The
// method never fails — every uncertainty collapses to unknown, because a
// caller that cannot confirm must not guess.
func (app *ConversationApp) SteerInputState(convID, turnID, inputID string) SteerInputState {
	deps := app.depsSnapshot()
	if deps.Inputs == nil || deps.Convs == nil {
		return SteerInputNone
	}
	rec, err := deps.Inputs.Get(context.Background(), inputID)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return SteerInputAbsent
		}
		return SteerInputUnknown
	}
	if rec.RoomID() != convID || (turnID != "" && rec.TargetTurnID() != turnID) {
		return SteerInputUnknown
	}
	switch rec.Status() {
	case enum.InputStatusWaiting:
		return SteerInputWaiting
	case enum.InputStatusHeld:
		return SteerInputHeld
	case enum.InputStatusClaimed:
		return SteerInputClaimed
	case enum.InputStatusPersisted:
		return SteerInputPersisted
	case enum.InputStatusRecalled:
		return SteerInputRecalled
	default:
		return SteerInputUnknown
	}
}

// RecallAcceptedInput withdraws a waiting or held acceptance before its
// claim — the owner-facing recall, which is also the cancel of a held
// input (ADR-0006 §3/§5). A claimed or persisted record answers
// already-consumed.
//
// A steer has two halves: the turn mailbox that holds the input and this
// durable acceptance. One withdrawal settles both — the record first,
// the authoritative half that can still run the words, then the mailbox
// copy behind it — for a steer that named its turn and for one that
// joined the room's running job alike. A recall that could not move the
// record is the caller's error, never a successful cancel: a storage
// failure is answered, not swallowed.
func (app *ConversationApp) RecallAcceptedInput(ctx context.Context, convID, inputID string) error {
	rec, err := app.inputForRoom(ctx, convID, inputID)
	if err != nil {
		return err
	}
	// The record leads: its refusal — already consumed, or the store's own
	// failure — is this cancel's answer.
	if err := app.RecallInput(convID, rec.TargetTurnID(), inputID); err != nil {
		if errors.Is(err, entity.ErrInputTransition) {
			return apperror.New(409, "accepted input already consumed", err)
		}
		return err
	}
	app.notifyQueue(convID)
	// A cancelled head unblocks the following sequence, so the drain is
	// offered now — the same as a resume (ADR-0006 §5).
	app.drainIfPending(convID)
	return nil
}

// ResumeAcceptedInput returns a held acceptance to waiting at its FIFO
// position, then offers the room's head to the drain — a resumed record
// otherwise waits for the next natural idle (ADR-0006 §5).
func (app *ConversationApp) ResumeAcceptedInput(ctx context.Context, convID, inputID string) error {
	if _, err := app.inputForRoom(ctx, convID, inputID); err != nil {
		return err
	}
	if err := app.depsSnapshot().Inputs.Resume(ctx, inputID); err != nil {
		if errors.Is(err, entity.ErrInputTransition) {
			return apperror.New(409, "accepted input is not held", err)
		}
		return err
	}
	app.notifyQueue(convID)
	app.drainIfPending(convID)
	return nil
}

// recoverInputs resolves claimed records a restart left behind (ADR-0006
// §3): a claim whose canonical line — carrying the same inputId — is in
// the room's history becomes persisted, never re-run; one without a line
// returns to waiting for the drain, unless nothing can own it. At boot
// no execution is live, so every claimed record is orphaned; the sweep
// runs before any continuation is armed.
func (app *ConversationApp) recoverInputs(ctx context.Context) {
	deps := app.depsSnapshot()
	infos, err := deps.Convs.List(ctx)
	if err != nil {
		return
	}
	for _, info := range infos {
		convID := info.ID
		generation, err := deps.Convs.RoomGeneration(ctx, convID)
		if err != nil {
			continue
		}
		claimed, err := deps.Inputs.Claimed(ctx, convID, generation)
		if err != nil || len(claimed) == 0 {
			continue
		}
		conv, err := deps.Convs.Load(ctx, convID)
		if err != nil {
			continue
		}
		lines := map[string]bool{}
		for _, m := range conv.Messages() {
			if id := m.InputID(); id != "" {
				lines[id] = true
			}
		}
		now := time.Now()
		for _, rec := range claimed {
			if lines[rec.InputID()] {
				_ = deps.Inputs.MarkPersisted(ctx, rec.InputID(), now)
			} else {
				_ = deps.Inputs.ReleaseClaim(ctx, rec.InputID(), rec.ClaimID())
			}
		}
	}
}

// ---------- draft restore (GET /inputs' input field) ----------

// StoredInput is the draft-restorable form of a stored input document:
// live upload refs for what still exists, one readable note per
// annotation — the pick id is gone at resolve time, so a mark returns
// as text and its screenshot as a file chip, never as a live annotation —
// and Missing naming everything that could not come back.
type StoredInput struct {
	References  []appjob.InputReference `json:"references,omitempty"`
	Attachments []Upload                `json:"attachments,omitempty"`
	Notes       []InputNote             `json:"notes,omitempty"`
	Missing     []string                `json:"missing,omitempty"`
}

// InputNote is one annotation's draft line; Screenshot is the mark's
// image as a file chip when its upload still exists.
type InputNote struct {
	Text       string  `json:"text"`
	Screenshot *Upload `json:"screenshot,omitempty"`
}

// InputRestore resolves a stored input document's client-meaningful
// fields for the queue list (ADR-0006). Stored attachments are file://
// URIs; each resolves back to its live upload, and what no longer exists
// is named in Missing rather than silently dropped.
func (app *ConversationApp) InputRestore(ctx context.Context, convID string, doc appjob.InputDoc) (*StoredInput, error) {
	out := &StoredInput{References: doc.References}
	var missing []string

	// Resolve appends an annotation's screenshot after the message's own
	// uploads, in annotation order — the tail of Attachments is the
	// screenshots, paired with Screenshot marks in order. A document too
	// short to hold them loses the pairing: every mark reports its
	// screenshot missing and every stored attachment stays a file.
	shotCount := 0
	for _, an := range doc.Annotations {
		if an.Screenshot {
			shotCount++
		}
	}
	shotAt := len(doc.Attachments) - shotCount
	if shotCount > len(doc.Attachments) {
		shotAt = len(doc.Attachments)
	}
	regularEnd := shotAt

	for _, att := range doc.Attachments[:regularEnd] {
		ref, ok, err := app.storedUpload(ctx, att.URI, att.Name)
		if err != nil {
			return nil, err
		}
		if ok {
			out.Attachments = append(out.Attachments, ref)
		} else {
			missing = append(missing, attachmentName(att.Name, att.URI))
		}
	}
	for _, an := range doc.Annotations {
		note := InputNote{Text: annotationNote(an)}
		if an.Screenshot {
			if shotAt < len(doc.Attachments) {
				att := doc.Attachments[shotAt]
				shotAt++
				ref, ok, err := app.storedUpload(ctx, att.URI, att.Name)
				if err != nil {
					return nil, err
				}
				if ok {
					note.Screenshot = &ref
				} else {
					missing = append(missing, attachmentName(att.Name, att.URI))
				}
			} else {
				missing = append(missing, note.Text)
			}
		}
		out.Notes = append(out.Notes, note)
	}
	out.Missing = missing
	return out, nil
}

// storedUpload resolves one stored attachment URI to the live upload
// ref a draft chip carries; the stored name stands in when the live
// record has none.
func (app *ConversationApp) storedUpload(ctx context.Context, uri, storedName string) (Upload, bool, error) {
	if app.uploads == nil {
		return Upload{}, false, nil
	}
	ref, ok, err := app.uploads.StoredRef(ctx, uri)
	if err != nil || !ok {
		return Upload{}, ok, err
	}
	name := ref.Name
	if name == "" {
		name = storedName
	}
	return Upload{ID: ref.ID, Name: name, MediaType: ref.MediaType, Size: int(ref.Size)}, true, nil
}

// attachmentName is what missing calls a gone attachment: its stored
// name, or the URI's tail when the document kept none.
func attachmentName(stored, uri string) string {
	if stored = strings.TrimSpace(stored); stored != "" {
		return stored
	}
	if i := strings.LastIndex(uri, "/"); i >= 0 && i+1 < len(uri) {
		return uri[i+1:]
	}
	return "attachment"
}

// annotationNote is the draft line a stored annotation becomes: the
// badge number and the owner's comment, with what the mark named when
// the descriptor still says it.
func annotationNote(an valueobject.Annotation) string {
	var b strings.Builder
	if an.Marker > 0 {
		fmt.Fprintf(&b, "[%d]", an.Marker)
	}
	if comment := strings.TrimSpace(an.Comment); comment != "" {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(comment)
	}
	if label := an.Descriptor.Label(); label != "" && label != "page" {
		if b.Len() > 0 {
			b.WriteString(" — ")
		}
		b.WriteString(label)
	}
	return b.String()
}
