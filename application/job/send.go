package job

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	repository "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// PersistenceReceipt records whether one Send appended its user message.
// The broker reads it even when cancellation wins the wait, while Send
// serializes the append and receipt update against that read.
type PersistenceReceipt struct {
	mu                   sync.Mutex
	userMessagePersisted bool
}

// NewPersistenceReceipt creates a receipt for one Send submission.
func NewPersistenceReceipt() *PersistenceReceipt { return &PersistenceReceipt{} }

// UserMessagePersisted reports whether this submission's user line committed.
func (r *PersistenceReceipt) UserMessagePersisted() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.userMessagePersisted
}

func (r *PersistenceReceipt) appendUserMessage(appendMessage func() (bool, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	persisted, err := appendMessage()
	r.userMessagePersisted = persisted
	return err
}

// useSelection applies the effort, upstream pin, and prompt-cache token a turn
// runs with to the model for that call. A room that runs a fusion side takes
// the side's effort (else the model's configured one) and nothing else from
// the room or the turn: the fusion owns how its sides run. Otherwise the
// turn's own choice applies, else the one stored on the room, so a turn
// started anywhere runs the way the owner set the room up. An explicit
// "default" effort asks for the model's configured one, which a stored effort
// must not override. The cache token is the owner's setting for the whole
// process; the model still decides whether it is sent, because support is the
// catalog declaration.
func useSelection(model *entity.Model, conv *aggregate.Conversation, opts SendOptions, side *valueobject.FusionSide, promptCacheTTL string) {
	if side != nil {
		if e := side.Effort(); !e.IsUnset() {
			model.SetEffort(e)
		}
		model.SetPromptCacheTTL(promptCacheTTL)
		return
	}
	effort := opts.Effort
	if effort == "" {
		effort = conv.Effort()
	}
	if !effort.IsUnset() {
		model.SetEffort(effort)
	}
	upstream := opts.Upstream
	if upstream == "" {
		upstream = conv.Upstream()
	}
	model.SetUpstream(upstream)
	model.SetPromptCacheTTL(promptCacheTTL)
}

// rememberSelection stores what the owner chose for a turn as the room's
// own, once the turn has run (or, for a new room, when it is bound): the
// next turn, wherever it starts, keeps the effort and the upstream pin.
func rememberSelection(conv *aggregate.Conversation, opts SendOptions) {
	if opts.Effort != "" {
		conv.SetEffort(opts.Effort)
	}
	if opts.Upstream != "" {
		conv.SetUpstream(opts.Upstream)
	}
}

// SendOptions carries the UI's per-turn selections — reasoning effort,
// an aggregator upstream pin, and the workspace the room's tools work
// in. Zero values keep the conversation's stored binding, effort and
// upstream included.
type SendOptions struct {
	Effort      enum.Effort      // unset/default = the model's configured effort
	Upstream    string           // aggregator backend name; "" = the provider decides
	Workspace   string           // absolute dir; "" = keep the room's binding
	Environment enum.Environment // "" = keep the room's binding (local for a new room)
	// EnvironmentTargetID names the stored execution target the binding
	// points at — an SSH target's id. "" keeps the room's target when the
	// environment stays, and unbinds it when the environment changes.
	EnvironmentTargetID string
	// Project opens a new room inside a project. Ignored for an existing
	// room, which moves between projects through its own metadata.
	Project string
	// AutomationWorkspace is the isolated folder a project-less automation
	// prepared for this run. Internal automation launches only; unlike
	// Workspace, it binds only an automation room with no workspace yet.
	AutomationWorkspace string
	// Agent binds a new room to a configured external agent instead of a
	// provider. "" keeps the room's runtime.
	Agent string
	// Studio opens a new room as a direct image, video, speech, or music
	// generation room. An existing room ignores it.
	Studio enum.ModelType
	// StudioOptions replaces the room's capability-checked generation options
	// for this send; nil keeps the room's current set.
	StudioOptions *valueobject.MediaOptions
	// StudioParams replaces the room's call-owned generation fields for this
	// send; nil keeps the room's current set.
	StudioParams *valueobject.StudioParams
	// Persona is the persona a new room starts on; "" = the default one. An
	// existing room switches through its own metadata.
	Persona string
	// Fusion is the fusion a new room leads; "" = none. A fresh room's
	// runtime resolves to the fusion's lead; the explicit runtime picks
	// apply only when the fusion no longer exists.
	Fusion string
	// FusionFirstBinding permits Fusion to resolve on a pre-created room
	// that still has no runtime binding — the resident/watch rooms Ensure
	// saves before their first event. Internal callers only; a public
	// fusionId remains a new-room pick.
	FusionFirstBinding bool
	// Marks are the marks a new room opens with; an existing room ignores
	// them, except that a confined send refuses a room that is not
	// confined. A sidekick mark is claimed with the room, before its
	// first turn renders.
	Marks valueobject.RoomMarks
	// Title names the room this send creates — a cross-thread spawn, for
	// one — instead of the first-message default. An existing room
	// ignores it.
	Title string
	// LabelBase is the label the room this send creates asks for — a role
	// label naming what opened it ("automation-daily") instead of an
	// animal, numbered when another room holds it. An existing room
	// ignores it. Internal launches only: no user input sets it.
	LabelBase string
	// AgentOptions are the agent's session options chosen before the room
	// existed — its mode, for one. They apply to the room this send opens;
	// an existing room sets its own through the conversation.
	AgentOptions valueobject.ConfigSelections
	// SystemPayload marks the message as a server record rather than the owner's
	// words — a wake turn's completion record, for one. It rides a user-role
	// message typed system: readable, never editable.
	SystemPayload bool
	// Relay names the thread this prompt came from, when another thread sent
	// it. The job records it on the user message; the head is rendered from it
	// at request time, never stored.
	Relay *valueobject.Relay
	// Event is the system event this input delivers to the resident
	// assistant. Like a relay, the accepting room writes its line first and
	// the job runs on that record.
	Event *valueobject.SystemEvent
	// Handoff is the fusion lead's brief this input carries to its sidekick.
	// Like a relay, the accepting room writes its line first — a fresh
	// sidekick room gets its first line from the job — and the frame is
	// rendered from it at request time.
	Handoff *valueobject.Handoff
	// Dispatch is the automation or board prompt this input carries. Like a
	// relay, the accepting room writes its line first.
	Dispatch *valueobject.Dispatch
	// Chat is the linked chat that delivered this input. The job records it
	// on the user message; the sender's head is rendered from it at request
	// time, never stored.
	Chat *valueobject.ChatSource
	// LiveTurn names the transport's live turn for this send — a websocket
	// turnId — when one exists. The app binds the turn's mailbox to it, so a
	// steer naming that exact turn reaches this job whether it is queued or
	// already running. "" means no transport turn: the running job decides.
	LiveTurn string
	// AcceptedRecord is the user line the accepting path already wrote for this
	// prompt. The job uses it — appends it to its own view if needed, marks the
	// receipt — instead of writing a second line for the same words. A record
	// that is not in the store is a failure, never a reason to write another.
	AcceptedRecord *entity.Message
	// References are the selections the owner made in the message text.
	References []valueobject.Reference
	// Annotations are the marks the owner made on the live page; their
	// screenshots ride among the attachments.
	Annotations []valueobject.Annotation
	// Steering binds an exact-turn input mailbox owned by the caller —
	// a transport can submit steering into a send that is still queued
	// on the room worker without touching whatever job is running.
	Steering *SteeringInput
	// Origin names where this turn started — the web UI, a chat channel,
	// an automation, or another thread. The turn records it as context,
	// never as part of the system prompt.
	Origin valueobject.TurnOrigin
	// InputOrigin is where this input's words came from when it differs
	// from the turn's own — a web steer folded into an automation turn, a
	// rescued input replayed as a send. "" means the words carry the
	// turn's origin.
	InputOrigin enum.TurnOriginKind
}

// Send is one user turn as a queued command: it validates routing,
// persists the user message, then runs the turn loop until the model
// stops asking for tools or the step cap is hit. Ctx is the caller's —
// a queued send abandons itself via it; Interrupt cancels the run.
type Send struct {
	// exec is the runtime this turn resolved. The rescue reads it after the
	// aggregate is out of scope, and after the active snapshot is cleared.
	exec turnExecutor
	// active is the binding this turn actually runs on, once it resolved one.
	// A projection reads it to answer "what is answering me now"; it is cleared
	// when the turn ends, at the same defer that releases the room.
	activeMu      sync.Mutex
	activeBinding ActiveBinding
	active        bool
	Base
	Deps    Deps
	Ctx     context.Context
	Receipt *PersistenceReceipt // per-submission append state shared with the broker

	ProviderID  string
	ModelID     string
	Message     string
	Attachments []valueobject.Attachment
	Opts        SendOptions
	OnEvent     event.TurnEventHandler

	// InputID is the durable acceptance this job runs (ADR-0006). Empty
	// means no record — internal turns and compositions without the queue.
	InputID string
	// AcceptInput defers the acceptance commit to the job: the send opens
	// the room, so no generation existed to record against at accept time.
	// The job commits once Save has minted it, then claims as usual.
	AcceptInput bool
	// Deferred marks a job whose acceptance stayed in the durable queue
	// instead of running: the record was held or recalled before the job
	// could claim it. The send ended without a turn and without a failure —
	// the input waits for the owner's decision (ADR-0006 §3 as amended).
	Deferred bool
	// ChannelReply is read by the caller only after Result is ready.
	ChannelReply *valueobject.ChannelTurnFact

	steers SteeringInput
}

// mailbox is the turn's input mailbox — the caller-supplied
// Opts.Steering when bound, else the job's internal one.
func (j *Send) mailbox() *SteeringInput {
	if j.Opts.Steering != nil {
		return j.Opts.Steering
	}
	return &j.steers
}

// Steer buffers user input for the running turn — the worker's
// out-of-band control path. The turn loop folds it at the next safe
// point; it never interrupts the in-flight provider call.
// Active answers the kind and identifiers this turn is using, false when
// the turn has not resolved one or has already ended.
func (j *Send) Active() (ActiveBinding, bool) {
	j.activeMu.Lock()
	defer j.activeMu.Unlock()
	return j.activeBinding, j.active
}

func (j *Send) setActive(b ActiveBinding) {
	j.activeMu.Lock()
	j.activeBinding, j.active = b, true
	j.activeMu.Unlock()
}

func (j *Send) clearActive() {
	j.activeMu.Lock()
	j.activeBinding, j.active = ActiveBinding{}, false
	j.activeMu.Unlock()
}

func (j *Send) Steer(text string) bool { return j.mailbox().push(text) }

// SteerInput buffers a full input — text with its selections, uploads, marks
// and relay record — so the fold can write one line carrying all of it. The
// error is the mailbox's refusal: full, sealed, or a recorded input missing
// its acceptance line.
func (j *Send) SteerInput(in valueobject.UserInput, record *entity.Message) (any, error) {
	return j.mailbox().SubmitBefore(in, j.Deps.Config.MailboxCap, record)
}

// RecallInput withdraws the pending input submitted under inputID.
func (j *Send) RecallInput(inputID string) bool { return j.mailbox().RecallID(inputID) }

// SteerInputAvailable reports whether the mailbox is open and has room right now.
func (j *Send) SteerInputAvailable() (open, available bool) {
	return j.mailbox().available(j.Deps.Config.MailboxCap)
}

// RecallSteer withdraws the newest un-fired steering input.
func (j *Send) RecallSteer() (string, bool) { return j.mailbox().popLast() }

// Execute runs the whole turn end-to-end on the worker's goroutine.
// IsTurn marks this job as a turn: a runtime pick must not be applied under it,
// because a turn fixes its runtime when it starts.
func (*Send) IsTurn() bool { return true }

func (j *Send) Execute(execCtx context.Context) (err error) {
	defer j.finish(&err)
	// A relayed prompt the turn never folded still has to reach the next one.
	// Sealing the mailbox is part of the rescue: everything accepted before it
	// is handed onward here, everything after it is refused back to the caller.
	defer func() {
		j.Deps.rescueSteers(j.ConvID(), j.mailbox(), j.Opts.Origin, j.exec != nil && j.exec.followUpRelay() && j.Opts.AcceptedRecord == nil)
	}()
	ctx := j.Cancellable(execCtx, j.Ctx)
	d := j.Deps
	convID := j.ConvID()
	// The room is claimed for exactly as long as this turn runs, and released by
	// the deferred call before the result reaches the caller — the worker's own
	// "what is running" carries a moment past that, which would park a pick
	// taken right after the turn for nothing. A composition without a gate (the
	// CLI's) simply has nothing to claim; ConversationApp always fills it.
	if d.Turns != nil {
		d.Turns.BeginTurn(convID)
		defer d.Turns.EndTurn(convID)
	}
	// The turn's completion spend is bounded by what was pending when the
	// job began — a finish landing during preflight waits for the wake or
	// an owner carrier, never for a call that can still fail.
	ctx = d.withCompletionStart(ctx, convID)
	// Every turn origin signals the room's previous page watcher before
	// anything else runs — a turn that will not watch still tells the
	// last one to stop at its next pass. Work the old watch already has
	// in flight is not interrupted.
	if d.AgentPages != nil {
		d.AgentPages.BeginAgentPageTurn(convID)
	}
	// A turn no socket admitted still has an audience — its room. The seal runs
	// on every exit, so a failed turn closes its journal too.
	onEvent, sealLive, liveID := liveTurn(d, convID, "send", j.Opts.Origin, j.OnEvent)
	// LiveActivity's fanout makes onEvent non-nil without an answer surface;
	// the context records the pre-fanout verdict for ask_owner.
	ctx = withAnswerSurface(ctx, j.OnEvent != nil || liveID != "")
	persisted := false
	defer func() { sealLive(persisted, err) }()
	// The finished-turn fact publishes before the seal above it in the defer
	// stack: the journal must hold it when the terminal frame goes out.
	factTurnID := j.Opts.LiveTurn
	if factTurnID == "" {
		factTurnID = liveID
	}
	fact := newTurnFact(d.TurnSurface, factTurnID, convID, "send", j.Opts.Origin, d.Log)
	// A channel acceptance carries its origin on the fact: the turn that
	// drains it (or its caller, through ChannelReply) delivers this turn's
	// exact reply when it finishes. External finish hooks return early on
	// the fact, so a socket-admitted turn never double-delivers.
	if j.Opts.Chat != nil && j.Opts.Chat.Actor != nil {
		fact.fact.Channel = &valueobject.ChannelTurnFact{Source: *j.Opts.Chat}
		ctx = withChatAnswer(ctx)
	}
	defer fact.publish()
	// Any failure before the claim holds this acceptance failed — a
	// deleted route, a refused bind, a storage error — so the queue
	// never redrains a permanent refusal on every idle; the owner's
	// resume or cancel decides (ADR-0006 §5 as amended). A cancel,
	// restart, or caller-gone stays waiting for the boot or idle drain
	// (ADR-0005). A sender no longer admitted is the one refusal no
	// decision can redeem: their message leaves the queue instead, so the
	// room's next one runs. Either runs before the Live seal like the fact
	// does.
	var claimID string
	var claimed bool
	defer func() {
		if err == nil || claimed || j.InputID == "" || d.Inputs == nil || j.Deferred {
			return
		}
		if interruptedTurn(err) || ctx.Err() != nil {
			return
		}
		var settle string
		var serr error
		if apperror.As(err).Code() == appcontact.CodeSenderRefused {
			settle, serr = "recall", d.Inputs.Recall(context.WithoutCancel(ctx), j.InputID, time.Now())
		} else {
			settle, serr = "hold", d.Inputs.HoldInput(context.WithoutCancel(ctx), j.InputID, claimID, time.Now())
		}
		if serr == nil {
			if d.InputQueueChanged != nil {
				d.InputQueueChanged(convID)
			}
			return
		}
		// The owner may have recalled the record, or a fresh room's first
		// acceptance was never stored — both are expected. Anything else
		// is logged; the turn's own error stands.
		if errors.Is(serr, entity.ErrInputTransition) || apperror.As(serr).StatusCode() == apperror.StatusNotFound {
			return
		}
		if d.Log != nil {
			d.Log.Warn("accepted input "+settle+" failed", "conversation", convID, "input", j.InputID, "error", serr)
		}
	}()
	err = func() (retErr error) {
		if err := ctx.Err(); err != nil {
			return apperror.New(408, "send canceled", err)
		}

		if err := d.recoverStreams(ctx, convID); err != nil {
			return err
		}
		conv, err := d.Convs.Load(ctx, convID)
		fresh := false
		if err != nil {
			if apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return err
			}
			conv, err = aggregate.NewConversation(convID) // FE-anchored or BE-minted id
			if err != nil {
				return apperror.New(400, "invalid conversation id", err)
			}
			fresh = true
		}
		if conv, err = d.catchUpFirst(ctx, conv, onEvent); err != nil {
			return err
		}
		fact.loaded(ctx, conv, d.Projects)
		// An accepted send on an existing room that dies before its turn
		// starts still owes the room the failure outcome — the completion
		// wake gate reads it, and an unrecorded 4xx/5xx would let a wake
		// spend a turn nobody asked for. An outcome the turn itself
		// settled disarms it; promptBlocked covers a message the owner's
		// hooks deliberately refused. A completion wake is an accepted
		// attempted turn without a user acceptance id: its preflight
		// refusal must hold the room the same way.
		accepted := j.InputID != "" || j.Opts.AcceptedRecord != nil || j.Opts.Origin.Kind == enum.TurnOriginCompletion
		promptBlocked := false
		if !fresh && accepted {
			before := outcomeOf(conv)
			defer func() {
				d.settlePreflightOutcome(ctx, conv, retErr, promptBlocked || !before.same(conv))
			}()
		}
		// The accepted handoff's identity is already on the job: mark the
		// fact now, before the environment, binding, and provider
		// resolution below can fail the turn, so a side that dies in
		// preflight still settles for the lead. The input line's own mark
		// repeats after it exists for a deferred accept, and the report
		// read defers from here across every exit.
		handoffPrompted := j.Opts.Handoff != nil && j.Opts.Handoff.Set()
		if j.Opts.AcceptedRecord != nil && j.Opts.AcceptedRecord.Handoff().Set() {
			handoffPrompted = true
		}
		fact.handoffTurn(factTurnID, handoffPrompted)
		defer func() { fact.handoffReport(context.WithoutCancel(ctx), d.Convs, convID) }()
		// A pick taken while this room was busy waits for exactly this moment:
		// it applies before anything reads the room's runtime, so the turn that
		// runs next — from any thread — is the one it changes. A brand-new room
		// has nothing parked.
		var consumedAt time.Time
		appliedPending := false
		if !fresh {
			consumedAt, appliedPending, err = applyPendingSelection(ctx, d, conv, onEvent)
			if err != nil {
				return err
			}
		}

		// A room that moves to another agent, or back to a provider, leaves
		// its old agent's session behind; remember it to remove afterwards.
		prevAgent, prevSession := conv.AgentID(), conv.AgentSession()
		prevParked := conv.ParkedSessions()
		prevEnv, prevTargetID := conv.Environment(), conv.EnvironmentTargetID()
		prevWorkspace := conv.Workspace()
		if j.Opts.Environment != "" || j.Opts.EnvironmentTargetID != "" {
			nextEnv := j.Opts.Environment
			if nextEnv == "" {
				nextEnv = conv.Environment()
			}
			nextTargetID := j.Opts.EnvironmentTargetID
			if nextTargetID == "" && nextEnv == conv.Environment() {
				nextTargetID = conv.EnvironmentTargetID()
			}
			if err := conv.SetEnvironment(nextEnv, nextTargetID); err != nil {
				return RoomMoveError(err, "invalid conversation environment binding")
			}
		}
		driver, err := d.environment(ctx, conv)
		if err != nil {
			return err
		}
		if fresh && j.Opts.Studio != "" {
			if err := conv.SetStudio(j.Opts.Studio); err != nil {
				return apperror.New(400, "invalid studio room", err)
			}
		}
		if j.Opts.StudioOptions != nil && conv.Studio() != "" {
			if err := conv.SetStudioOptions(*j.Opts.StudioOptions); err != nil {
				return apperror.New(400, "invalid studio options", err)
			}
		}
		if j.Opts.StudioParams != nil && conv.Studio() != "" {
			if err := conv.SetStudioParams(*j.Opts.StudioParams); err != nil {
				return apperror.New(400, "invalid studio params", err)
			}
		}
		// A room's first binding resolves its fusion here — the first send
		// of a fresh room, or the first binding of a pre-created room an
		// internal caller marked FusionFirstBinding — before the runtime
		// picker below and the executor pick after it: the fusion's lead is
		// the room's runtime, and the explicit picks are only the fallback
		// for a fusion that no longer exists. The loaded room's own binding
		// is re-checked, so a stale route cannot move a room that already
		// runs onto a fusion.
		firstBinding := fresh
		if !firstBinding && j.Opts.FusionFirstBinding {
			firstBinding = conv.Unbound()
		}
		// An automation's send must run on its configured fusion: a fresh
		// room leads it, and a kept room already leading another one is
		// refused rather than silently rebound — its history belongs to
		// that runtime. The context key fails the turn's later fusion
		// reads closed if the fusion is deleted before they run.
		requiredFusion := j.Opts.Origin.Kind == enum.TurnOriginAutomation && j.Opts.Fusion != ""
		if requiredFusion {
			ctx = context.WithValue(ctx, requiredFusionKey{}, j.Opts.Fusion)
			if !firstBinding && conv.FusionID() != j.Opts.Fusion {
				return apperror.New(409, "the room does not lead fusion "+j.Opts.Fusion, nil)
			}
		}
		if firstBinding && j.Opts.Fusion != "" {
			if d.Fusions == nil {
				return apperror.New(503, "fusions unavailable", nil)
			}
			f, err := d.Fusions.Get(ctx, j.Opts.Fusion)
			switch {
			case err == nil:
				// The room leads the fusion before its runtime resolves, so
				// the first turn already runs the lead side's settings. An
				// agent on either side is local-only, whichever end leads.
				if err := f.CheckEnvironment(conv.Environment()); err != nil {
					return RoomMoveError(err, "invalid fusion")
				}
				if err := conv.SetFusion(j.Opts.Fusion); err != nil {
					return RoomMoveError(err, "invalid fusion")
				}
				if err := BindRuntime(ctx, d, conv, f.Lead().Binding()); err != nil {
					return err
				}
				// The fusion owns the room's runtime; explicit runtime fields are only
				// fallback for a fusion that no longer exists.
				j.Opts.Agent = ""
				j.ProviderID = ""
				j.ModelID = ""
			case apperror.As(err).StatusCode() == apperror.StatusNotFound:
				// A deleted fusion is no fusion — except for a send that
				// must run on it: the automation's run fails naming the
				// id rather than silently falling back.
				if requiredFusion {
					return err
				}
				// Keep the explicit runtime pick as the room's fallback
				// and do not persist a dangling fusion id.
				j.Opts.Fusion = ""
			default:
				return err
			}
		}
		if !fresh {
			if err := d.bindSide(ctx, conv, &j.ProviderID, &j.ModelID, &j.Opts); err != nil {
				return err
			}
		}
		if err := d.pickCombo(conv, &j.ProviderID, &j.ModelID, &j.Opts); err != nil {
			return err
		}
		// The picker names either an agent or a provider; naming one
		// moves the room onto that runtime, naming neither keeps it.
		switch {
		case j.Opts.Agent != "":
			if err := conv.BindAgent(j.Opts.Agent); err != nil {
				return RoomMoveError(err, "invalid agent")
			}
		case j.ProviderID != "":
			conv.UnbindAgent()
		}
		// Session-option picks are stored per model. A first send names the
		// model before the later fresh-room write, so those picks land on
		// that model's bucket rather than the empty-string key.
		if conv.Runtime().QueriesAgentSessionOptions() {
			if model := strings.TrimSpace(j.ModelID); model != "" {
				conv.SetModelID(model)
			}
		}
		// Options the picker staged before the room existed apply to it
		// now, ahead of the first turn: a mode chosen here is what the
		// agent should start in, not something to correct afterwards.
		if len(j.Opts.AgentOptions) > 0 {
			if !conv.Runtime().QueriesAgentSessionOptions() {
				return apperror.New(400, "agent options need a room bound to an agent", nil)
			}
			for _, pick := range j.Opts.AgentOptions {
				if err := conv.SetAgentOption(pick.ID, pick.Value); err != nil {
					return apperror.New(400, err.Error(), err)
				}
			}
		}
		// A room on a combo is bound to the member this turn starts with. The
		// member may change before and while the turn runs; what follows reads
		// ex and rt, which always belong to the one serving.
		var ex turnExecutor
		marks := conv.Marks()
		if fresh {
			marks = j.Opts.Marks
		}
		ct, err := d.startCombo(ctx, conv, d.ComboPlace(ctx, conv.Environment(), marks, cmp.Or(j.Opts.Project, conv.ProjectID())), j.newAttachments(), func(next turnExecutor) {
			ex, j.exec = next, next
			j.setActive(next.snapshot(conv, "", ""))
		})
		if err != nil {
			return err
		}
		ctx = ct.bound(ctx)
		fact.combo(ct)
		fact.bound(conv, j.ProviderID, j.ModelID)
		if ex, err = executorFor(conv.Runtime()); err != nil {
			return err
		}
		j.exec = ex
		// The kind this turn runs, from the moment it resolved one until it
		// ends. A projection reads the snapshot, never the stored binding a
		// later turn will use.
		j.setActive(ex.snapshot(conv, j.ProviderID, j.ModelID))
		defer j.clearActive()
		if err := ex.refuse(&j.Opts.Effort, &j.Opts.Upstream); err != nil {
			return err
		}
		if err := ex.rejectEnvironment(conv); err != nil {
			return err
		}
		if conv.Environment() != enum.EnvironmentLocal {
			f, err := d.roomFusion(ctx, conv.FusionID(), conv.Marks())
			if err != nil {
				return err
			}
			if f != nil {
				if err := f.CheckEnvironment(conv.Environment()); err != nil {
					return RoomMoveError(err, "")
				}
			}
		}
		if j.Opts.Workspace != "" {
			if driver.Workspace() == nil {
				return apperror.New(500, "environment workspace unavailable", nil)
			}
			root, err := driver.Workspace().CheckRoot(j.Opts.Workspace)
			if err != nil {
				return apperror.New(400, "invalid conversation workspace", err)
			}
			conv.SetWorkspace(root)
		}
		// A new room may open inside a project; a room in a project works
		// in the project's folders, whatever workspace it held before.
		if fresh && j.Opts.Project != "" {
			if d.Projects == nil {
				return apperror.New(503, "projects unavailable", nil)
			}
			if _, err := d.Projects.Get(ctx, j.Opts.Project); err != nil {
				if apperror.As(err).StatusCode() == apperror.StatusNotFound {
					return apperror.New(400, "unknown project", err)
				}
				return err
			}
			if err := conv.SetProject(j.Opts.Project); err != nil {
				return RoomMoveError(err, "invalid project")
			}
		}
		automationChanged := false
		if j.Opts.Origin.Kind == enum.TurnOriginAutomation && j.Opts.Dispatch != nil && j.Opts.Dispatch.Source == valueobject.DispatchSourceAutomation && j.Opts.Project == "" && conv.ProjectID() == "" {
			if conv.AutomationID() != j.Opts.Dispatch.ID {
				if err := conv.SetAutomationID(j.Opts.Dispatch.ID); err != nil {
					return apperror.New(400, "invalid automation room", err)
				}
				automationChanged = true
			}
			if conv.Workspace() == "" {
				if j.Opts.AutomationWorkspace == "" || conv.Environment() != enum.EnvironmentLocal {
					return apperror.New(400, "automation workspace is unavailable", nil)
				}
				if driver.Workspace() == nil {
					return apperror.New(500, "environment workspace unavailable", nil)
				}
				root, err := driver.Workspace().CheckRoot(j.Opts.AutomationWorkspace)
				if err != nil {
					return apperror.New(400, "invalid conversation workspace", err)
				}
				conv.SetWorkspace(root)
				automationChanged = true
			}
		}
		switch {
		case fresh:
			// The room's marks are claimed once, here: a confined mark
			// keeps every later turn inside the project's folders and
			// never comes off (#395); a sidekick mark binds the room to
			// its lead before the first turn.
			if err := conv.ClaimMarks(j.Opts.Marks); err != nil {
				if j.Opts.Marks.Confined() {
					return apperror.New(400, "invalid sandboxed room", err)
				}
				return apperror.New(400, "invalid sidekick", err)
			}
		case j.Opts.Marks.Confined() && !conv.Marks().Confined():
			// A sandboxed send may only continue a marked room: an
			// existing room without the mark — restored, raced, or
			// imported before it carried one — would run the turn
			// unconfined, so the send refuses instead (#395).
			return apperror.NewCoded(409, "room_sandboxed", "a sandboxed run needs a sandboxed room", nil)
		}
		// A fresh side room's marks exist only now: the same accepted
		// handoff marks its fact too, still ahead of dispatch. Earlier
		// exits left no stored room for the settlement to find anyway.
		fact.handoffTurn(factTurnID, handoffPrompted)
		extra, err := d.applyProject(ctx, conv)
		if err != nil {
			return err
		}
		// File tools reach the project's other folders by absolute path.
		ctx = dservice.WithExtraFolders(ctx, extra)

		// A channel-carried turn re-resolves its asserted sender now, before
		// anything is written: the runtime, project, and reachable folders
		// must sit inside the contact's grant. The quota claim waits for the
		// durable input claim below — one spend per started job.
		source := valueobject.ChatSource{}
		if j.Opts.Chat != nil {
			source = *j.Opts.Chat
		}
		channelTurn := source.Set() || j.Opts.Origin.Kind == enum.TurnOriginChannel
		var adm aggregate.Admission
		if channelTurn {
			var bound context.Context
			bound, adm, err = d.bindContactAccess(ctx, conv, driver, source, extra)
			if err != nil {
				// Any bind failure — policy or storage — would redrain
				// forever; the pre-claim defer holds it once, or recalls
				// it when the sender is no longer admitted.
				return err
			}
			ctx = bound
			if scope := guardScopeFrom(ctx); scope != nil {
				scope.setRequest(source.Asked(j.Message))
			}
			if f := fact.fact.Channel; f != nil {
				f.Access = adm.Access
				f.Routing = valueobject.DefaultRouting()
				if routing := conv.Routing(); routing != nil {
					f.Routing = *routing
				}
			}
			onEvent = d.reportChannelProgress(ctx, convID, fact.fact.Channel, holdQuietReply(onEvent))
		}

		// The fold gate (ADR-0015 §7): a channel message may join this turn
		// only when the turn's own access is no broader than the sender's.
		// A turn no channel contact started runs with the owner's rights, so
		// only an unrestricted sender folds into it — and a turn that runs
		// under no scope names no guard, so its gate is the access test alone.
		gateAccess, gateScope := ownerTurnAccess(), (*guardScope)(nil)
		if channelTurn {
			gateAccess, gateScope = adm.Access, guardScopeFrom(ctx)
		}
		j.mailbox().bindGate(func(in valueobject.UserInput) bool {
			return d.steerAdmits(ctx, convID, gateAccess, gateScope, in)
		})

		// Route resolution runs only after the contact's grant is bound:
		// a scoped turn must not pay resolve's side effects (workspace
		// folders opened, anchors resolved) before authorization refuses.
		var rt resolvedRoute
		if ct != nil {
			if ex, rt, err = ct.open(ctx, conv, driver); err != nil {
				return err
			}
			fact.bound(conv, "", "")
		} else if rt, err = ex.resolve(ctx, d, convID, conv, driver, j.ProviderID, j.ModelID, &j.Opts); err != nil {
			return err
		}

		// The durable acceptance this turn runs — ADR-0006. The app set it
		// when it committed the record; a deferred accept (fresh room) set
		// it too, and the commit happens once Save has minted the
		// generation below.
		inputID := j.InputID

		// A deferred accept stamped its references against the workspace
		// pick before the room existed; now that the room is bound, stamp
		// them against the workspace the turn will actually use.
		j.Opts.References = d.ResolveTicketSkills(ctx, convID, conv, "", j.Opts.References)

		var user entity.Message
		if j.Opts.AcceptedRecord != nil {
			// The accepting path wrote this line before it answered the sender.
			// Using it is what makes a queued acceptance a promise the store
			// already keeps — and it must be there: a record that is not stored
			// is a broken acceptance, not a reason to write a second line.
			record := *j.Opts.AcceptedRecord
			if !storedMessage(ctx, d.Convs, convID, record) {
				return apperror.New(500, "accepted relay record is not in the store",
					fmt.Errorf("message %s", record.ID()))
			}
			user = record
			j.Opts.Relay = nil
		} else {
			var err error
			user, err = entity.NewUserMessage(valueobject.UserInput{
				Text:          j.Message,
				References:    j.Opts.References,
				Attachments:   j.Attachments,
				Annotations:   j.Opts.Annotations,
				Relay:         j.Opts.Relay,
				Event:         j.Opts.Event,
				Handoff:       j.Opts.Handoff,
				Dispatch:      j.Opts.Dispatch,
				Chat:          j.Opts.Chat,
				SystemPayload: j.Opts.SystemPayload,
				Origin:        cmp.Or(j.Opts.InputOrigin, j.Opts.Origin.Kind),
			})
			if err != nil {
				return apperror.New(400, err.Error(), err)
			}
		}
		// A relayed send into a room that already exists must carry the line
		// the accepting path wrote. A fresh room writes its first line here.
		if j.Opts.AcceptedRecord == nil {
			if origin, ok := j.Opts.Origin.Normalized(); ok && origin.Kind == enum.TurnOriginConversation && !fresh && !j.Opts.SystemPayload {
				return apperror.NewInternalError("relayed send has no acceptance record", nil)
			}
		}
		if inputID != "" {
			user.SetInputID(inputID)
		}
		if !hasMessage(conv, user.ID()) {
			conv.Append(user)
		}
		fact.eventLine(user)
		if fresh {
			if err := conv.SetPersona(j.Opts.Persona); err != nil {
				return apperror.New(400, "invalid persona", err)
			}
			if err := conv.SetFusion(j.Opts.Fusion); err != nil {
				return RoomMoveError(err, "invalid fusion")
			}
			// Bind before the first write: a failed send still leaves a room
			// that can retry without naming a provider or model.
			ex.rememberFresh(conv, rt, j.Opts)
			// An explicit creation title names the room from its first
			// save; otherwise the first message's head does — SetTitle
			// normalizes either to one bounded line.
			title := j.Opts.Title
			if title == "" {
				title = user.Content()
			}
			conv.SetTitle(title)
			// The label the launch asked for rides the fresh room; the
			// store gives it that handle, numbered if taken.
			if j.Opts.LabelBase != "" {
				if err := conv.SetLabelBase(j.Opts.LabelBase); err != nil {
					return apperror.New(400, "invalid label", err)
				}
			}
			// The room's handle is the store's to give: Save allocates one for
			// a new room under the lock it writes with, so two rooms created at
			// the same moment cannot pick the same animal.
			if err := d.Convs.Save(ctx, conv); err != nil {
				return err
			}
		} else if automationChanged {
			if err := d.Convs.Save(ctx, conv); err != nil {
				return err
			}
			// The adopted binding is committed now, so a model failure below
			// must not roll it back with the per-send workspace override rule.
			prevWorkspace = conv.Workspace()
		}
		if j.Receipt == nil {
			return apperror.NewInternalError("send persistence receipt missing", nil)
		}
		// ADR-0006: the durable acceptance is claimed before the turn runs
		// it. A room this send opens commits its record here — the app had
		// no generation to record against before Save minted one.
		if inputID != "" && d.Inputs != nil {
			if j.AcceptInput {
				j.Opts.References = d.ResolveBrowserTabReferences(convID, j.Opts.References)
				in := valueobject.UserInput{
					Text:        j.Message,
					Attachments: j.Attachments,
					References:  j.Opts.References,
					Annotations: j.Opts.Annotations,
					Chat:        j.Opts.Chat,
					InputID:     inputID,
					Origin:      cmp.Or(j.Opts.InputOrigin, j.Opts.Origin.Kind),
				}
				if _, _, err := d.AcceptOwnerInput(ctx, convID, j.Opts.Origin, "", in, OwnerInputPayload(j)); err != nil {
					return err
				}
				if d.InputQueueChanged != nil {
					d.InputQueueChanged(convID)
				}
			}
			id, err := valueobject.NewID("cl", "")
			if err != nil {
				return err
			}
			claimID = id.String()
			if _, err := d.Inputs.Claim(ctx, inputID, claimID, time.Now()); err != nil {
				// A record that is no longer claimable — held by a failed
				// turn, recalled by the owner, or already resolved — ends
				// the job quietly: no turn runs, nothing fails visibly,
				// and the record stays where it is for the owner's next
				// move (ADR-0006 §3 as amended).
				if inputWithdrawn(err) {
					j.Deferred = true
					// The acceptance left before the turn ran: nothing
					// settles for the lead — not a completion, not a
					// report read.
					fact.unmarkHandoff()
					if d.Log != nil {
						d.Log.Debug("accepted input not claimable; job defers", "conversation", convID, "input", inputID, "error", err)
					}
					return nil
				}
				return apperror.New(409, "accepted input is no longer pending", err)
			}
			claimed = true
		}
		// A room whose stored agent is gone cannot run this prompt. Refuse it
		// before the user line commits; runAgentTurn checks again because the
		// agent can disappear after this pre-flight.
		if conv.Runtime() == enum.RuntimeAgent && d.Agents != nil {
			if _, err := d.Agents.Load(ctx, conv.AgentID()); err != nil {
				if apperror.As(err).StatusCode() == apperror.StatusNotFound {
					return apperror.NewCoded(400, "agent_unavailable", "conversation agent unavailable", err)
				}
				return err
			}
		}
		// The turn is authorized and its input claimed — spend the contact's
		// daily quota once, before the user line commits and the model is
		// dispatched. A refusal ends the job with the record already claimed,
		// so the durable queue never refills an unauthorized input.
		if channelTurn {
			if err := d.Contacts.ClaimTurn(ctx, source, adm); err != nil {
				return err
			}
			// The guard's input checkpoint (ADR-0015 §4) judges the
			// message before its line commits. A decline does not refuse
			// the turn: the message is still committed as the contact's
			// input and the agent is told to refuse it, so the answer is
			// the assistant's own refusal — never a held queue item and
			// never a transport line.
			if scope := guardScopeFrom(ctx); scope != nil && scope.on(enum.GuardInput) {
				subject := source.Asked(j.Message)
				if len(j.Attachments) > 0 {
					names := make([]string, 0, len(j.Attachments))
					for _, att := range j.Attachments {
						names = append(names, att.Name())
					}
					subject += "\n\nattachments: " + strings.Join(names, ", ")
				}
				if fb := d.guardDecide(ctx, scope, scope.query(enum.GuardInput, subject, "")); fb != nil {
					scope.denyInput(*fb)
				}
			}
		}
		// The owner's lifecycle hooks run for an API turn and an agent turn
		// alike (ADR-0023 §6, §8): the file is read once here, before the
		// prompt is judged, so one snapshot serves this message and the turn
		// it starts. A message someone wrote is judged; a system payload, a
		// system event, and a harness line are not.
		hookModel := rt.modelID
		if hookModel == "" {
			hookModel = cmp.Or(j.ModelID, conv.ModelID())
		}
		ctx = d.bindHooks(ctx, convID, hookModel, TurnWorkspace(conv, driver), driver.Machine())
		if hookPromptJudged(user.UserType()) {
			if ht := hookTurnFrom(ctx); ht != nil {
				if herr := ht.userPrompt(ctx, user.Content(), onEvent); herr != nil {
					// A block refuses the message: it is not stored and
					// never reaches the model. The durable input leaves
					// the queue as recalled so it does not hold up the
					// next one, and a room that never got its first line
					// is deleted, as a failed append deletes it. A line
					// another room already recorded stays in the room.
					promptBlocked = true
					if inputID != "" && d.Inputs != nil {
						if j.Opts.AcceptedRecord != nil {
							_ = d.Inputs.MarkPersisted(context.WithoutCancel(ctx), inputID, time.Now())
						} else if rerr := d.Inputs.RecallClaimed(context.WithoutCancel(ctx), inputID, time.Now()); rerr != nil && d.Log != nil {
							d.Log.Warn("a blocked message could not leave the queue", "conversation", convID, "input", inputID, "error", rerr)
						}
						if d.InputQueueChanged != nil {
							d.InputQueueChanged(convID)
						}
					}
					if fresh && j.Opts.AcceptedRecord == nil {
						_ = d.Convs.Delete(context.WithoutCancel(ctx), convID)
					}
					return herr
				}
			}
		}
		appendErr := j.Receipt.appendUserMessage(func() (bool, error) {
			if j.Opts.AcceptedRecord != nil {
				return true, nil
			}
			if err := ctx.Err(); err != nil {
				return false, apperror.New(408, "send canceled", err)
			}
			return d.Convs.AppendMessage(ctx, convID, user)
		})
		persisted = j.Receipt.UserMessagePersisted()
		if persisted && inputID != "" && d.Inputs != nil {
			// The canonical line carrying this inputId is committed; a
			// lost mark is reconciled by claimed-record recovery, which
			// never re-runs a line that exists.
			if err := d.Inputs.MarkPersisted(ctx, inputID, time.Now()); err == nil && d.InputQueueChanged != nil {
				d.InputQueueChanged(convID)
			}
		}
		if appendErr != nil {
			if fresh && !persisted {
				// The caller's ctx may already be canceled. A store that
				// honors it would leave the partial room behind.
				_ = d.Convs.Delete(context.WithoutCancel(ctx), convID)
			}
			return appendErr
		}

		// The input checkpoint's denial lands beside the line it judged, once
		// that line's id exists: the model reads the feedback as history, the
		// web draws it from the record, and the contact never sees it.
		if scope := guardScopeFrom(ctx); scope != nil {
			if fb := scope.inputDenial(); fb != nil {
				fb.MessageID = user.ID()
				scope.denyInput(*fb)
				if _, err := d.appendGuardFeedback(ctx, convID, conv, *fb); err != nil {
					return err
				}
			}
		}

		if rt.fallback != nil {
			if err := d.appendBindingFallbackNotice(ctx, convID, conv, *rt.fallback); err != nil {
				return err
			}
		}
		if err := ct.announce(ctx, conv, onEvent, false, false); err != nil {
			return err
		}
		// The route's billing service is captured now, at dispatch: an
		// endpoint edit before the terminal cannot reclassify what answered.
		// rt.prov is the provider that actually resolved — the fallback's
		// own when a cover ran — and an agent route has none, so it reads
		// unknown.
		dispatchedService := enum.ServiceUnknown
		if rt.prov != nil {
			dispatchedService = rt.prov.ServiceKind()
		}
		fact.dispatched(rt.providerID, rt.modelID, rt.fallback != nil, dispatchedService)
		// The durable acceptance this turn runs rides the fact from
		// dispatch on: the room-activity terminal names it so the tab
		// that queued the send matches the drained turn back to its own
		// input — never the words, only the id.
		fact.fact.InputID = inputID
		// The input line's own handoff marks the fact again — a deferred
		// accept's identity only exists once the line does. The report
		// read deferred above still lands on every exit — success,
		// failure, stop, panic — from the store the wait reads.
		fact.handoffTurn(factTurnID, user.Handoff().Set())
		// The turn's initiation is the submission's provenance: the owner's
		// own words are the owner's act, while a channel contact, a relay, an
		// event, or a system line is not. The ctx continues into the guard
		// replacement round below, which answers the same input.
		ctx = withOwnerCarrier(ctx, user.OwnerChat())
		// An agent's finished reports name the model that actually served —
		// the fact's dispatched binding reads it, so the pick the room asked
		// for and the model that answered stay separate. The sink rides the
		// context to the attempt's report drain; harness and studio turns
		// never set it.
		if ct != nil || conv.Runtime() == enum.RuntimeAgent {
			ctx = withServedModelSink(ctx, fact.servedModel)
		}
		run := func(line entity.Message, box *SteeringInput) error {
			err := ex.run(ctx, d, convID, conv, driver, line, rt, onEvent, box, j.Opts.Origin, j.ModelID)
			ex, rt, err = ct.carryOn(ctx, comboRun{conv: conv, driver: driver, user: line, onEvent: onEvent, box: box, origin: j.Opts.Origin, fact: fact}, ex, rt, err)
			return err
		}
		err = run(user, j.mailbox())
		d.retireSessions(conv, prevParked)
		if ex.retireUnconditionally() {
			ex.retire(d, convID, prevAgent, prevSession, conv)
		}
		if err != nil {
			// Route and model rebind only after success. Workspace and
			// environment must follow that rule for an existing room: a
			// per-step Save during the failed turn would otherwise keep
			// the override.
			if !fresh && (conv.Environment() != prevEnv || conv.EnvironmentTargetID() != prevTargetID || conv.Workspace() != prevWorkspace) {
				if setErr := conv.SetEnvironment(prevEnv, prevTargetID); setErr == nil {
					conv.SetWorkspace(prevWorkspace)
					_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
				}
			}
			return err
		}
		ex.commit(conv, rt, j.Opts)
		if err := d.Convs.Save(ctx, conv); err != nil {
			return err
		}
		// The pick rode this turn's own save; the claim release runs after this
		// clear, so a failed save leaves both the file and the projection honest.
		clearConsumedPending(ctx, d, convID, consumedAt, appliedPending)
		if !ex.retireUnconditionally() {
			ex.retire(d, convID, prevAgent, prevSession, conv)
		}
		if f := fact.fact.Channel; f != nil {
			if err := d.captureChannelReply(ctx, convID, conv, f, func(line entity.Message) error {
				return run(line, nil)
			}); err != nil {
				return err
			}
		}
		j.ChannelReply = fact.fact.Channel
		return nil
	}()
	return err
}

// newAttachments are the files the turn's own message brings.
func (j *Send) newAttachments() []valueobject.Attachment {
	if j.Opts.AcceptedRecord != nil {
		return j.Opts.AcceptedRecord.Attachments()
	}
	return j.Attachments
}

// storedMessage reports whether the line an acceptance wrote is in the room's
// history — read from the store, never assumed.
func storedMessage(ctx context.Context, convs repository.Conversation, convID string, rec entity.Message) bool {
	conv, err := convs.Load(ctx, convID)
	if err != nil {
		return false
	}
	for _, m := range conv.Messages() {
		if m.ID() == rec.ID() {
			return true
		}
	}
	return false
}

// RoomMoveError maps a refused room move: a sandboxed room's attempt to
// leave its runtime, fusion, or project answers 409 room_sandboxed —
// the mark is why, and it never comes off (#395). A project, an
// agent-carrying fusion, or a plain agent pick is local-only and answers
// its own 400 code. Every other invalid pick stays a 400.
func RoomMoveError(err error, fallback string) error {
	switch {
	case errors.Is(err, aggregate.ErrRoomSandboxed):
		return apperror.NewCoded(409, "room_sandboxed", err.Error(), err)
	case errors.Is(err, aggregate.ErrProjectNeedsLocal):
		return apperror.NewCoded(400, "project_local_only", err.Error(), err)
	case errors.Is(err, aggregate.ErrFusionNeedsLocal):
		return apperror.NewCoded(400, "fusion_local_only", err.Error(), err)
	case errors.Is(err, aggregate.ErrAgentNeedsLocal):
		return apperror.NewCoded(400, "agent_local_only", err.Error(), err)
	}
	return apperror.New(400, fallback, err)
}
