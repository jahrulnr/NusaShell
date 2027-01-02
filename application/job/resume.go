package job

import (
	"context"
	"slices"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Resume continues a conversation's turn from its current history —
// unanswered tool calls finish first, then the model is called again.
// Unlike Edit it never rewrites or truncates: prior tool results and
// partial replies stay so a retry does not erase work the failed turn
// already paid for. It preempts: the running job is interrupted and the
// resume cuts ahead of queued sends.
//
// ProviderID/ModelID/Opts are the same per-turn overrides Send takes — ""
// keeps the room's stored binding, and a successful resume re-binds
// them. Opts.Environment is send-only; Opts.Steering binds the mailbox the
// transport names, exactly as it does for a send.
type Resume struct {
	Base
	Deps       Deps
	Ctx        context.Context
	ProviderID string
	ModelID    string
	Opts       SendOptions
	OnEvent    event.TurnEventHandler

	exec   turnExecutor
	steers SteeringInput
	fact   *turnFact
}

// mailbox is the turn's input mailbox — the caller-supplied
// Opts.Steering when bound, else the job's internal one.
func (j *Resume) mailbox() *SteeringInput {
	if j.Opts.Steering != nil {
		return j.Opts.Steering
	}
	return &j.steers
}

// Steer buffers user input for the resumed turn — same contract as
// Send.Steer.
func (j *Resume) Steer(text string) bool { return j.mailbox().push(text) }

func (j *Resume) SteerInput(in valueobject.UserInput, record *entity.Message) (any, error) {
	return j.mailbox().SubmitBefore(in, j.Deps.Config.MailboxCap, record)
}

// RecallInput withdraws the pending input submitted under inputID.
func (j *Resume) RecallInput(inputID string) bool { return j.mailbox().RecallID(inputID) }

// SteerInputAvailable reports whether the mailbox is open and has room right now.
func (j *Resume) SteerInputAvailable() (open, available bool) {
	return j.mailbox().available(j.Deps.Config.MailboxCap)
}

// RecallSteer withdraws the newest un-fired steering input.
func (j *Resume) RecallSteer() (string, bool) { return j.mailbox().popLast() }

// IsPreempt marks resume as a control job — it cuts the queue and
// interrupts whatever is running.
func (j *Resume) IsPreempt() bool { return true }

// Execute continues the turn on the worker's goroutine.
// IsTurn marks this job as a turn: a runtime pick must not be applied under it,
// because a turn fixes its runtime when it starts.
func (*Resume) IsTurn() bool { return true }

func (j *Resume) Execute(execCtx context.Context) (err error) {
	defer j.finish(&err)
	defer func() {
		j.Deps.rescueSteers(j.ConvID(), j.mailbox(), j.Opts.Origin, j.exec != nil && j.exec.followUpRelay())
	}()
	ctx := j.Cancellable(execCtx, j.Ctx)
	// An explicit resume is the owner taking the turn back; the automatic
	// continuation carries TurnOriginContinue and is a machine start.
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
	onEvent, sealLive, liveID := liveTurn(d, convID, "resume", j.Opts.Origin, j.OnEvent)
	// LiveActivity's fanout makes onEvent non-nil without an answer surface;
	// the context records the pre-fanout verdict for ask_owner.
	ctx = withAnswerSurface(ctx, j.OnEvent != nil || liveID != "")
	defer func() { sealLive(false, err) }()
	factTurnID := j.Opts.LiveTurn
	if factTurnID == "" {
		factTurnID = liveID
	}
	j.fact = newTurnFact(d.TurnSurface, factTurnID, convID, "resume", j.Opts.Origin, d.Log)
	defer j.fact.publish()
	// Released after the closure returned nil only — i.e. after the turn's save —
	// so a failed save leaves both the file and the projection honest.
	defer func() {
		if err == nil {
			clearConsumedPending(ctx, d, convID, consumedAt, applied)
		}
	}()
	err = func() (retErr error) {
		if err := ctx.Err(); err != nil {
			return apperror.New(408, "resume canceled", err)
		}
		if err := d.recoverStreams(ctx, convID); err != nil {
			return err
		}
		conv, err := d.Convs.Load(ctx, convID)
		if err != nil {
			return err // 404 — nothing to resume
		}
		if conv, err = d.catchUpFirst(ctx, conv, onEvent); err != nil {
			return err
		}
		// A turn whose last attempt completed already has its answer — a
		// repeated resume would run a new turn and deliver a second reply.
		// The recorded outcome decides, never the presence of assistant
		// text: a failed attempt's partial reply stays resumable, and a
		// completed turn only refuses when its input was actually answered
		// — input accepted after it (a queued send, a line whose turn never
		// ran) still has no reply and resume is how it gets one. The
		// refusal precedes the fact's load so the finished-turn hooks see
		// a turn that never started, not a runtime failure.
		if conv.Terminal() == "completed" && conv.AnsweredSinceInput() {
			return apperror.New(409, "this turn already has an answer; only a failed turn can be retried", nil)
		}
		j.fact.loaded(ctx, conv, d.Projects)
		if len(conv.Messages()) == 0 {
			return apperror.New(400, "nothing to resume", nil)
		}
		// A resume that dies before its turn starts owes the room the
		// same failure outcome an accepted send does — the completion
		// wake gate reads it. An outcome the retried turn itself settled
		// disarms it.
		before := outcomeOf(conv)
		defer func() {
			d.settlePreflightOutcome(ctx, conv, retErr, !before.same(conv))
		}()
		// A resumed turn settles for the lead only when the work it carries
		// on is a handoff's: the last real input line decides, and harness
		// nudges and the room's own wakes never count. Marked before the run
		// so a turn that fails or is stopped still settles.
		handed := false
		for _, m := range slices.Backward(conv.Messages()) {

			if m.Role() != enum.RoleUser || m.Steer() || !m.UserType().AnswersPrompt() {
				continue
			}
			handed = m.Handoff().Set()
			break
		}
		j.fact.handoffTurn(factTurnID, handed)
		// The report pointer lands on every exit — success, failure, stop,
		// panic — from the store the wait reads, detached from the turn's ctx.
		defer func() { j.fact.handoffReport(context.WithoutCancel(ctx), d.Convs, convID) }()
		// A retry is a turn: the pick parked for the next turn belongs to it,
		// applied before anything reads the room's runtime.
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
		ct, err := d.startCombo(ctx, conv, d.ComboPlace(ctx, conv.Environment(), conv.Marks(), conv.ProjectID()), nil, func(next turnExecutor) { j.exec = next })
		if err != nil {
			return err
		}
		ctx = ct.bound(ctx)
		j.fact.combo(ct)
		j.fact.bound(conv, j.ProviderID, j.ModelID)
		driver, err := d.environment(ctx, conv)
		if err != nil {
			return err
		}
		if conv.Runtime() == enum.RuntimeHarness && j.Opts.Workspace != "" {
			if driver.Workspace() == nil {
				return apperror.New(500, "environment workspace unavailable", nil)
			}
			root, err := driver.Workspace().CheckRoot(j.Opts.Workspace)
			if err != nil {
				return apperror.New(400, "invalid conversation workspace", err)
			}
			conv.SetWorkspace(root)
		}
		extra, err := d.applyProject(ctx, conv)
		if err != nil {
			return err
		}
		ctx = dservice.WithExtraFolders(ctx, extra)
		// A resume re-runs the authority of the last real user line: a
		// channel-carried one re-resolves its asserted sender and spends
		// quota again before dispatch, so a contact restricted since never
		// regains the owner's reach through pending tool calls. System,
		// relay, and event lines are skipped — they carry no sender.
		// A steer joins an existing turn, so its author must not replace the
		// actor that started the turn. Automatic and explicit retries both
		// recheck the original sender, even after a fold sealed that input.
		retrySource := func(messages []entity.Message) (valueobject.ChatSource, bool) {
			for _, m := range slices.Backward(messages) {
				if m.Role() == enum.RoleUser && !m.Steer() && (m.UserType().OwnerSide() || m.Chat().Set()) {
					return m.Chat(), true
				}
			}
			return valueobject.ChatSource{}, false
		}
		source, found := retrySource(conv.Messages())
		if !found {
			history, err := d.Convs.LoadAt(ctx, convID, 0, 0)
			if err != nil {
				return err
			}
			source, _ = retrySource(history)
		}
		if source.Set() {
			bound, adm, berr := d.bindContactAccess(ctx, conv, driver, source, extra)
			if berr != nil {
				return berr
			}
			ctx = bound
			if err := d.Contacts.ClaimTurn(ctx, source, adm); err != nil {
				return err
			}
			// The resumed turn's guard scope quotes the request that
			// started it — the room's last owner-input line. The input
			// checkpoint itself does not run again: it already passed
			// when the message first ran.
			if scope := guardScopeFrom(ctx); scope != nil {
				msgs := conv.Messages()
				for i, m := range slices.Backward(msgs) {

					if m.Role() != enum.RoleUser || !m.UserType().OwnerSide() {
						continue
					}
					scope.setRequest(m.Chat().Asked(m.Content()))
					// An input-denied turn stays denied when it resumes: its
					// guard line sits after the input it judged, so the hard
					// tool block holds without another guard call.
					for _, after := range msgs[i+1:] {
						if fb, ok := after.GuardFeedback(); ok && fb.Checkpoint == enum.GuardInput && fb.MessageID == m.ID() {
							scope.denyInput(fb)
							break
						}
					}
					break
				}
			}
			// The retried line's chat is this turn's reply destination —
			// the same source authorization just re-resolved. The live
			// turn's origin stays the surface that asked; only the fact
			// carries where the answer goes.
			if source.Actor != nil {
				j.fact.fact.Channel = &valueobject.ChannelTurnFact{
					Source:  source,
					Access:  adm.Access,
					Routing: valueobject.DefaultRouting(),
				}
				if routing := conv.Routing(); routing != nil {
					j.fact.fact.Channel.Routing = *routing
				}
				ctx = withChatAnswer(ctx)
				onEvent = d.reportChannelProgress(ctx, convID, j.fact.fact.Channel, holdQuietReply(onEvent))
			}
		}
		if ct != nil {
			if _, _, err := ct.open(ctx, conv, driver); err != nil {
				return err
			}
			j.fact.bound(conv, "", "")
		}
		ex, err := executorFor(conv.Runtime())
		if err != nil {
			return err
		}
		j.exec = ex
		if err := ex.refuse(&j.Opts.Effort, &j.Opts.Upstream); err != nil {
			return err
		}
		if err := ex.resume(ctx, d, j, conv, driver, onEvent); err != nil {
			return err
		}
		// A retried channel turn answers its chat too: the fact carries
		// the destination the retry re-authorized, and the shared reply
		// capture picks this turn's answer the way Send's does.
		if f := j.fact.fact.Channel; f != nil {
			return d.captureChannelReply(ctx, convID, conv, f, func(line entity.Message) error {
				// The member that answered is asked again, whichever it was.
				err := j.exec.replace(ctx, d, convID, conv, driver, line, &j.Opts, onEvent, j.Opts.Origin, j.ModelID)
				_, _, err = ct.carryOn(ctx, comboRun{conv: conv, driver: driver, user: line, onEvent: onEvent, origin: j.Opts.Origin, fact: j.fact}, j.exec, resolvedRoute{}, err)
				return err
			})
		}
		return nil
	}()
	return err
}
