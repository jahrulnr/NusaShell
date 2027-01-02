package job

import (
	"context"
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Edit rewrites one user message and regenerates the turn from it —
// everything recorded after the target is dropped. It preempts: the
// running job is interrupted and the edit cuts ahead of queued sends.
// 400 for a non-user target, 404 when the id exists nowhere in history —
// a sealed target is repromoted by the repository.
type Edit struct {
	Base
	Deps  Deps
	Ctx   context.Context
	MsgID string
	// Input is the replacement body the transport resolved: text,
	// references, and the payload's uploads as attachments. Execute
	// merges in the file attachments the owner kept and the message's
	// annotation screenshots before the rewrite is stored, leaving
	// Input itself as the resolved input every executor persists.
	Input valueobject.UserInput
	// KeepAttachments selects which of the target's file attachments
	// survive the rewrite: nil keeps them all, a non-nil slice keeps
	// exactly the listed zero-based indexes in stored order.
	KeepAttachments *[]int
	// ProviderID/ModelID/Opts are the caller's per-turn selections — the same
	// override contract as Send: "" keeps the room's stored binding, a
	// successful regenerated turn re-binds the overrides to the room.
	// Opts.Environment is send-only: the room's bound environment always
	// applies. Opts.Steering binds the mailbox the transport names, exactly as
	// it does for a send.
	ProviderID string
	ModelID    string
	Opts       SendOptions
	OnEvent    event.TurnEventHandler

	exec   turnExecutor
	steers SteeringInput
	fact   *turnFact
	// room is the room whose history holds the rewrite; nil until it is
	// stored.
	room *aggregate.Conversation
}

// mailbox is the turn's input mailbox — the caller-supplied
// Opts.Steering when bound, else the job's internal one.
func (j *Edit) mailbox() *SteeringInput {
	if j.Opts.Steering != nil {
		return j.Opts.Steering
	}
	return &j.steers
}

// Steer buffers user input for the regenerated turn — same contract as
// Send.Steer.
func (j *Edit) Steer(text string) bool { return j.mailbox().push(text) }

func (j *Edit) SteerInput(in valueobject.UserInput, record *entity.Message) (any, error) {
	return j.mailbox().SubmitBefore(in, j.Deps.Config.MailboxCap, record)
}

// RecallInput withdraws the pending input submitted under inputID.
func (j *Edit) RecallInput(inputID string) bool { return j.mailbox().RecallID(inputID) }

// SteerInputAvailable reports whether the mailbox is open and has room right now.
func (j *Edit) SteerInputAvailable() (open, available bool) {
	return j.mailbox().available(j.Deps.Config.MailboxCap)
}

// RecallSteer withdraws the newest un-fired steering input.
func (j *Edit) RecallSteer() (string, bool) { return j.mailbox().popLast() }

// IsPreempt marks edit as a control job — it cuts the queue and
// interrupts whatever is running.
func (j *Edit) IsPreempt() bool { return true }

// Execute applies the rewrite on the worker's goroutine, then resends.
// IsTurn marks this job as a turn: a runtime pick must not be applied under it,
// because a turn fixes its runtime when it starts.
func (*Edit) IsTurn() bool { return true }

func (j *Edit) Execute(execCtx context.Context) (err error) {
	defer j.finish(&err)
	defer func() {
		j.Deps.rescueSteers(j.ConvID(), j.mailbox(), j.Opts.Origin, j.exec != nil && j.exec.followUpRelay())
	}()
	ctx := j.Cancellable(execCtx, j.Ctx)
	// An edit is the owner taking their own message back: the rewrite and its
	// regenerated turn are the owner's act unless a machine origin says not.
	ctx = withOwnerCarrier(ctx, !j.Opts.Origin.Kind.Machine())
	d := j.Deps
	convID := j.ConvID()
	applied := false
	var consumedAt time.Time
	// The room is claimed for the whole turn, like every other turn job: a pick
	// taken now waits for the next one, and a surface reads the room as working.
	if d.Turns != nil {
		d.Turns.BeginTurn(convID)
		defer d.Turns.EndTurn(convID)
	}
	ctx = d.withCompletionStart(ctx, convID)
	// A turn no socket admitted still has an audience — its room.
	onEvent, sealLive, liveID := liveTurn(d, convID, "edit", j.Opts.Origin, j.OnEvent)
	// LiveActivity's fanout makes onEvent non-nil without an answer surface;
	// the context records the pre-fanout verdict for ask_owner.
	ctx = withAnswerSurface(ctx, j.OnEvent != nil || liveID != "")
	defer func() { sealLive(false, err) }()
	factTurnID := j.Opts.LiveTurn
	if factTurnID == "" {
		factTurnID = liveID
	}
	j.fact = newTurnFact(d.TurnSurface, factTurnID, convID, "edit", j.Opts.Origin, d.Log)
	defer j.fact.publish()
	// Released after the closure returned nil only — after the turn's save — so
	// a failed save leaves both the file and the projection honest.
	defer func() {
		if err == nil {
			clearConsumedPending(ctx, d, convID, consumedAt, applied)
		}
	}()
	err = func() error {
		if err := ctx.Err(); err != nil {
			return apperror.New(408, "edit canceled", err)
		}
		if err := d.recoverStreams(ctx, convID); err != nil {
			return err
		}
		conv, err := d.Convs.Load(ctx, convID)
		if err != nil {
			return err // 404 — a room that isn't there has nothing to edit
		}
		j.fact.loaded(ctx, conv, d.Projects)
		// The session the agent holds for the room goes with the rewrite;
		// remember it to remove once the agent has a new one.
		prevAgent, prevSession := conv.AgentID(), conv.AgentSession()
		prevHeld := heldSessions(conv)
		sealed := false
		if err := j.resolveRewrite(ctx, d, conv); err != nil {
			return err
		}
		// A harness note that goes with the rewrite no longer tells the model
		// anything, and the kept head would go on counting it as told. The turn
		// builds the head again, which comes out the same unless something
		// changed since.
		if dropsNotes(conv.Messages(), j.MsgID) {
			d.Heads.Forget(convID)
		}
		switch err := conv.RewriteFrom(j.MsgID, j.Input); {
		case errors.Is(err, aggregate.ErrNotUserMessage):
			return apperror.New(400, "only user messages are editable", err)
		case errors.Is(err, aggregate.ErrMessageNotFound):
			// Not in the live tail — maybe sealed. Validate routing
			// before repromotion so a dead provider never truncates history.
			sealed = true
		case err != nil:
			return err
		}

		driver, err := d.environment(ctx, conv)
		if err != nil {
			return err
		}
		// An edit/regeneration is a turn: the pick parked for the next turn is
		// applied here, before anything reads the room's runtime.
		consumedAt, applied, err = applyPendingSelection(ctx, d, conv, onEvent)
		if err != nil {
			return err
		}
		if err := d.bindSide(ctx, conv, &j.ProviderID, &j.ModelID, &j.Opts); err != nil {
			return err
		}
		if err := d.pickCombo(conv, &j.ProviderID, &j.ModelID, &j.Opts); err != nil {
			return err
		}
		ct, err := d.startCombo(ctx, conv, d.ComboPlace(ctx, conv.Environment(), conv.Marks(), conv.ProjectID()), j.Input.Attachments, func(next turnExecutor) { j.exec = next })
		if err != nil {
			return err
		}
		if ct != nil {
			ctx = ct.bound(ctx)
			j.fact.combo(ct)
			if _, _, err := ct.open(ctx, conv, driver); err != nil {
				return err
			}
			defer func() {
				if j.room != nil {
					d.retireSessions(j.room, prevHeld)
				}
			}()
		}
		j.fact.bound(conv, j.ProviderID, j.ModelID)
		// Refused before the rewrite below is stored, the same rule Send applies.
		ex, err := executorFor(conv.Runtime())
		if err != nil {
			return err
		}
		j.exec = ex
		if err := ex.refuse(&j.Opts.Effort, &j.Opts.Upstream); err != nil {
			return err
		}
		return ex.edit(ctx, d, j, conv, driver, sealed, prevAgent, prevSession, onEvent)
	}()
	return err
}

// resolveRewrite merges the payload's body with what the stored message
// keeps: the file attachments the owner selected — all of them when the
// payload does not say — then the new uploads, then the message's
// annotation screenshots, which always ride last and are never
// selectable. A sealed target resolves through LoadAt, the same history
// the repository's RewriteFrom will repromote. A target that is missing
// or not the owner's own words is left for RewriteFrom to refuse.
func (j *Edit) resolveRewrite(ctx context.Context, d Deps, conv *aggregate.Conversation) error {
	msgs := conv.Messages()
	var target *entity.Message
	for i := range msgs {
		if msgs[i].ID() == j.MsgID {
			target = &msgs[i]
			break
		}
	}
	if target == nil {
		history, err := d.Convs.LoadAt(ctx, j.ConvID(), 0, 0)
		if err != nil {
			return err
		}
		for i := range history {
			if history[i].ID() == j.MsgID {
				target = &history[i]
				break
			}
		}
	}
	if target == nil || !target.Editable() {
		return nil
	}
	files := target.FileAttachments()
	var kept []valueobject.Attachment
	if j.KeepAttachments == nil {
		kept = files
	} else {
		want := make(map[int]struct{}, len(*j.KeepAttachments))
		for _, idx := range *j.KeepAttachments {
			if idx < 0 || idx >= len(files) {
				return apperror.New(400, "payload.keepAttachments names a file the message does not hold", nil)
			}
			want[idx] = struct{}{}
		}
		for i, f := range files {
			if _, ok := want[i]; ok {
				kept = append(kept, f)
			}
		}
	}
	atts := make([]valueobject.Attachment, 0, len(kept)+len(j.Input.Attachments)+len(target.Attachments())-len(files))
	atts = append(atts, kept...)
	atts = append(atts, j.Input.Attachments...)
	atts = append(atts, target.Attachments()[len(files):]...)
	j.Input.Attachments = atts
	return nil
}
