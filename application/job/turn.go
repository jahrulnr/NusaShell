package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// Transient upstream failures earn one provider call plus this many
// retries; the wait stays short — a provider that stays down is a
// definitive failure, not a stall to sit out.
var sendRetryBackoff = []time.Duration{750 * time.Millisecond, 1500 * time.Millisecond}

// toolCallDeadline caps one blocking tool call at every Execute seam in
// this package — a variable so a test can prove the seam without sleeping
// four minutes. Production keeps the domain ceiling; nothing else may set
// it. A deadline that fires is the call's own outcome (a timed-out tool
// result, the turn continues); only the parent ctx dying cancels the turn.
var toolCallDeadline = dservice.ToolCallDeadline

// The longest Retry-After the turn itself will sit out. Provider-asked
// quiet is honored inside this window — beyond it the ask describes a
// dead provider, not a pause (free-tier quotas can name weeks): the 429
// surfaces to the user, whose own retry or provider change decides.
const maxRateLimitWait = 60 * time.Second

// Offline waits poll lightly but cap the total silence one turn will sit
// out. They are variables so tests can prove the wait without minutes.
var offlinePoll = 5 * time.Second
var offlineCap = 10 * time.Minute

// runTurn is the agent loop shared by send, edit, and resume: provider
// call → persist → execute pending tool calls → provider call — until
// the model stops requesting tools or the step cap is hit. A resume
// may enter already sitting on unanswered calls; those finish before
// any new model call. steers carries mid-turn user input buffered by
// the worker's out-of-band path; the loop folds it at the top of each
// step — after the last tool result persisted, before the next
// provider call — so injected text never bisects a tool-call/result
// pair or interleaves with a streaming reply.
func (d Deps) runTurn(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, prov *aggregate.Provider, model entity.Model, svc dservice.TextModelService, onEvent event.TurnEventHandler, steers *SteeringInput, origin valueobject.TurnOrigin) (err error) {
	// Hand-built Deps may carry a zero or invalid config — normalize
	// clamps and tag defaults fill it.
	ccfg := d.Config
	// Directory-aware tools work under the turn's resolved workspace —
	// the room's binding, else the driver's default root.
	dir := TurnWorkspace(conv, driver)
	accessRules, accessScoped := dservice.ContactAccessFrom(ctx)
	confined := accessScoped && !accessRules.Unrestricted()
	// A confined contact never inherits the driver's home fallback: when
	// the resolved root is outside its grant the turn works with no
	// directory at all, and file tools refuse rather than reach it.
	if confined && !accessRules.AllowsFolder(dir) {
		dir = ""
	}
	ctx = dservice.WithWorkspaceDir(ctx, dir)
	// The model's declared input modalities ride the context: a file tool
	// attaches what this model can read and reads it for the model when it
	// cannot — the model never has to know its own capability, and a turn
	// that declares none keeps the old attach-and-let-the-encoder-degrade
	// behaviour.
	ctx = dservice.WithModelModalities(ctx, model.InputModalities())
	ctx = dservice.WithConversationID(ctx, convID)
	// The turn's scratch pad and the room's tool allowlist bind here, once,
	// before the offered list is cut: every choke point — the wire list,
	// pending-call admission, hydration, the executor recheck — reads the
	// same ctx, and the tools a call runs under carry it too. A room with
	// no allowlist runs unrestricted, bar the tools that exist only inside
	// one.
	ctx = dservice.WithTurnState(ctx)
	if d.ToolAllowlist != nil {
		if names, ok := d.ToolAllowlist(conv); ok {
			ctx = dservice.WithToolAllowlist(ctx, names)
		}
	}
	// A worker room's envelope binds the same way: every choke point —
	// the wire list, pending-call admission, hydration, the executor
	// recheck — reads the flag and keeps only read-only schemas.
	if conv.WorkerEnvelope() == enum.WorkerEnvelopeRead {
		ctx = dservice.WithReadEnvelope(ctx)
	}
	// Provider-capable tools resolve their backend per turn from the bound
	// provider — the provider id is the provider identity users name. A nil
	// provider (hand-built deps) binds nothing and tools run provider-free.
	if prov != nil {
		ctx = dservice.WithWebProvider(ctx, dservice.WebProviderOf(prov, model.ID()))
	}
	ccfg.Normalize()
	// A room-bound limit set — the review room's step and compaction
	// budgets — overrides the shared config for this turn only.
	if d.TurnLimits != nil {
		if limits, ok := d.TurnLimits(conv); ok {
			if limits.MaxSteps > 0 {
				ccfg.MaxTurnStep = limits.MaxSteps
			}
			if limits.CompactBudgetPct > 0 {
				ccfg.CompactBudgetPct = limits.CompactBudgetPct
			}
		}
	}
	wireModel := model.ApplyUnknownContextDefaults()
	// The call surface is live config: a stored conversation can predate
	// the catalog, so apply the current set every turn — never trust what
	// the record hydrated. Without this the wire carries no tools and the
	// model invents names it was never offered. The catalog already
	// carries the harness's ToolPermissionSystem tools (e.g. workspace)
	// so the pin's call name resolves — they stay off the wire's list —
	// and the compaction contract's schema, which only the fold executes:
	// a turn's summary call is refused in dispatch. A scoped contact sees
	// only the slice its rules allow; the driver's own slice is never
	// mutated.
	toolSet := roomToolSchemas(ctx, conv, driver, d.SummaryTool)
	conv.SetTools(toolSet.wire)
	// The deferred catalog binds once per turn beside the wire list, so
	// the inventory record, mcp_search/mcp_call dispatch, and the replay
	// filter all read the same policy-filtered view the catalog was cut
	// under. External MCP reloads land on the next turn, like tools[].
	ctx = withDeferredTools(ctx, toolSet.deferred)
	// Owner memory stays out of a confined turn's replay when the grant
	// does not carry it — the live history keeps every record. The view is
	// per-turn state: refresh it every run so a scoped turn's filter never
	// leaks into the owner's next turn.
	conv.SetToolReplayFilter(contactReplayFilter(ctx, driver))
	// A group turn's replay carries each briefed member's brief beside
	// their first line in the window: refresh it every run, like the
	// replay filter above, so one turn's notes never leak into the next.
	conv.SetSpeakerBriefs(nil)
	if brief, ok := dservice.ContactBriefFrom(ctx); ok && brief.Group && d.Contacts != nil {
		var ids []valueobject.ContactIdentity
		seenIDs := map[string]bool{}
		for _, m := range conv.Messages() {
			chat := m.Chat()
			if chat.Actor == nil {
				continue
			}
			for _, id := range chat.Actor.Identities {
				if key := id.Channel + "|" + id.ExternalID; !seenIDs[key] {
					seenIDs[key] = true
					ids = append(ids, id)
				}
			}
		}
		if len(ids) > 0 {
			notes, err := d.Contacts.SpeakerBriefs(ctx, ids)
			if err != nil {
				return err
			}
			conv.SetSpeakerBriefs(notes)
		}
	}
	// The system prompt is code plus the room's persona, never persisted: it
	// is applied to the live aggregate every turn, after any parked pick, so
	// a template upgrade or a persona switch reaches the room on its next
	// turn. A prompt the caller already set is kept. A channel contact's
	// register brief (ADR-0015 §3) joins it for this turn only — rendered
	// at request time, never stored with the room.
	if conv.SystemPrompt() == "" {
		persona, err := d.RoomPersona(ctx, conv)
		if err != nil {
			return err
		}
		instructions, err := d.ProjectInstructions(ctx, conv)
		if err != nil {
			return err
		}
		sp := prompt.ConversationPrompt(conv.Resident() || conv.WatchOf() != "", persona, instructions)
		if brief, ok := dservice.ContactBriefFrom(ctx); ok {
			if standing := brief.Standing(); standing != "" {
				sp += "\n\n" + standing
			}
		}
		conv.SetSystemPrompt(sp)
	}
	// A long turn can fill the window more than once, so it may fold
	// again — but only over history it added since the last fold: a fat
	// tail that still overflows right after folding is the provider's
	// call, and refolding it would summarize the previous checkpoint at
	// full cost for nothing. foldedAt is the history length the last fold
	// left; maxFolds bounds the summaries one turn pays for.
	const maxFolds = 8
	folds, foldedAt := 0, 0
	canFold := func() bool {
		return folds < maxFolds && conv.CanManualCompact(ccfg.CompactKeepTail) &&
			(folds == 0 || len(conv.Messages()) >= foldedAt+max(ccfg.CompactKeepTail, 1))
	}
	fold := func(m entity.Model) error {
		if err := d.compact(ctx, convID, conv, driver, prov, m, svc, ccfg.CompactKeepTail, onEvent); err != nil {
			return err
		}
		folds++
		foldedAt = len(conv.Messages())
		return nil
	}
	// Set by the media gate below when a tool's image output had to be
	// withheld for the serving's per-request cap — the fold that frees
	// the count happens at the next step or turn end. A history that
	// arrives already over the cap — user attachments are not withheld
	// like tool output — asks for the same fold.
	hitMediaLimit := false
	if limit := model.MaxImages(); limit > 0 && conv.MediaCount(enum.ModalityImage) > limit {
		hitMediaLimit = true
	}
	// pinnedID is the record the last pin attempt left the tail on — a
	// kept tail ending on it must not take a second pin after a fold.
	// The dedup inside appendWorkspaceContext makes this a fast path:
	// an unchanged pin also skips the append there.
	pinnedID := ""
	if err := d.startOutcome(ctx, conv); err != nil {
		return err
	}
	defer func() { d.settleOutcome(ctx, convID, conv, err) }()
	// Non-blocking questions still waiting on the owner die with the
	// turn: withdraw them before the outcome seals so their cards record
	// unanswered — never injected, never a leaked waiter. Registered
	// after settleOutcome's defer so LIFO runs it first.
	if d.Elicitations != nil {
		defer d.Elicitations.endTurn(convID)
	}
	for step := 0; step < ccfg.MaxTurnStep; step++ {
		if err := ctx.Err(); err != nil {
			return apperror.New(408, "turn canceled", err)
		}
		// A resumed turn can already be sitting on unanswered calls —
		// the provider asked, the previous attempt died before the
		// results were stored. Run those before any new model call or
		// a steer fold, so the history the model sees still contains
		// the work it already paid for.
		if last := conv.Last(); last != nil && len(pendingCalls(*last)) > 0 {
			if step == ccfg.MaxTurnStep-1 {
				return apperror.New(500, "tool loop limit reached", fmt.Errorf("%d steps without a final answer", ccfg.MaxTurnStep))
			}
			var perr error
			hitMediaLimit, perr = d.finishPending(ctx, convID, conv, driver, model, last, onEvent, origin, hitMediaLimit)
			if perr != nil {
				return perr
			}
			continue
		}
		// Settled non-blocking questions inject here — after pending
		// calls finished, before ordinary steers and the next provider
		// call — so a resolution never bisects a tool-call/result pair.
		// Each becomes a harness user line: machine provenance the model
		// reads as input, never owner text. A resolution that lands after
		// the turn's last boundary waits in the inbox for the next turn.
		if d.Elicitations != nil {
			for _, res := range d.Elicitations.takeResolved(convID) {
				text, err := resolutionLine(res)
				if err != nil {
					return err
				}
				user, err := entity.NewUserMessage(valueobject.UserInput{Text: text})
				if err != nil {
					return err
				}
				user.SetUserType(enum.LLMUserTypeHarness)
				conv.Append(user)
				if _, err := d.Convs.AppendMessage(ctx, convID, user); err != nil {
					return err
				}
				if onEvent != nil {
					onEvent(event.NewSteerRecordEvent(user))
				}
			}
		}
		// Steering becomes an ordinary user message in history — the
		// model answers it on this call. Input arriving while the turn
		// ends without another step (no pending tools) never folds; the
		// owning job seals the mailbox and hands what is still waiting to
		// the room's next turn. The claim is one atomic drain; persistence
		// marks each receipt by the committed bool — even when the append
		// also returned an error — while claimed-but-uncommitted entries
		// stay claimed so a terminal snapshot reports them unconsumed.
		if steers != nil {
			var steerClaim string
			if d.Inputs != nil {
				id, err := valueobject.NewID("cl", "")
				if err != nil {
					return err
				}
				steerClaim = id.String()
			}
			for _, input := range steers.claim() {
				// ADR-0006: the durable acceptance is claimed with the
				// mailbox entry. A record the owner withdrew (or another
				// path consumed) between the mailbox claim and this one
				// leaves the turn withdrawn — never claimed with nothing
				// in history. A storage failure withdraws nothing: the
				// record still waits, and a later attempt may claim it.
				if input.input.InputID != "" && d.Inputs != nil {
					if _, err := d.Inputs.Claim(ctx, input.input.InputID, steerClaim, time.Now()); err != nil {
						if inputWithdrawn(err) && input.receipt != nil {
							input.receipt.markRecalled()
						}
						continue
					}
				}
				if input.record != nil {
					// The room wrote this line when it accepted the prompt. The
					// turn appends it to its own view — so the model reads it on
					// this call — and persists nothing: one accepted message is
					// one line, and a restart can only postpone this call.
					if !hasMessage(conv, input.record.ID()) {
						conv.Append(*input.record)
					}
					if input.receipt != nil {
						input.receipt.markPersisted()
					}
					if input.input.InputID != "" && d.Inputs != nil {
						// The acceptance's line was committed when the room
						// accepted it — the claim completes here.
						_ = d.Inputs.MarkPersisted(ctx, input.input.InputID, time.Now())
					}
					if onEvent != nil {
						onEvent(event.NewSteerRecordEvent(*input.record))
					}
					continue
				}
				if input.input.Recorded() {
					// Relay acceptance writes provenance before delivery. Meeting
					// one without its record means the accepting room broke that
					// contract; folding it as a new line would hide the defect.
					return apperror.NewInternalError("relayed steer has no acceptance record", nil)
				}
				user, err := entity.NewUserMessage(input.input)
				if err != nil {
					return err
				}
				// The line arrived as mid-turn steering input: the record says
				// so, and a client never has to infer it from the input id.
				user.SetSteer(true)
				conv.Append(user)
				committed, err := d.Convs.AppendMessage(ctx, convID, user)
				if input.receipt != nil && committed {
					input.receipt.markPersisted()
				}
				if committed && input.input.InputID != "" && d.Inputs != nil {
					_ = d.Inputs.MarkPersisted(ctx, input.input.InputID, time.Now())
				}
				if err != nil {
					return err
				}
				if onEvent != nil {
					onEvent(steerEvent(input))
				}
			}
		}
		compacted := false
		// The budget is a share of the model's window so headroom stays
		// reserved for the reply; a checkpoint that would drop zero
		// messages is noise in history, not headroom (canFold). The media
		// gate reuses this fold: a withheld image means the history is at
		// the serving's cap, so sealing it frees room for the next call
		// rather than failing on the replayed images.
		if (hitMediaLimit || conv.NeedCompaction(model.CompactionBudgetTokens(ccfg.CompactBudgetPct))) && canFold() {
			if err := fold(model); err != nil {
				return err
			}
			compacted = true
		}
		if last := conv.Last(); last != nil && (last.Editable() || last.Chat().Set() || compacted) {
			// The pin follows an editable line — the submitted message
			// or a folded steer — or a just-run fold: after compaction
			// the tail can end on a non-editable message and any
			// earlier workspace record may be sealed inside the
			// checkpoint, so re-pin the current path for the rest of
			// the turn. The record the provider reads cites the current
			// path, while the system prompt stays untouched. A confined
			// turn with no usable root pins nothing — there is no
			// directory to cite.
			if !confined || (dir != "" && accessRules.AllowsTool(valueobject.AccessReadWorkspace)) {
				if err := d.appendWorkspaceContext(ctx, convID, conv, dir); err != nil {
					return err
				}
			}
			pinnedID = conv.Last().ID()
		}
		// Where the turn came from is per-turn context, recorded next to
		// the workspace pin rather than in the system prompt: a prompt
		// edited per request loses its cache prefix. The same origin in
		// the live tail is not repeated; a fold that sealed it restores it.
		if err := d.appendOriginContext(ctx, convID, conv, origin); err != nil {
			return err
		}
		// The deferred MCP catalog's accessible refs ride as a message
		// record — a snapshot lands only when the name set changes, so
		// add/disable/remove moves history once instead of rewriting
		// tools[] and burning the provider's prefix cache.
		if err := d.appendMCPInventoryContext(ctx, convID, conv); err != nil {
			return err
		}
		// The environment renders its system tool snapshots each step;
		// unchanged ones dedup away so only semantic change costs a
		// record, and a one-shot record the tail already carries for this
		// binding is skipped before its tool runs at all.
		if err := d.appendToolContexts(ctx, convID, conv, driver, dir); err != nil {
			return err
		}
		author := valueobject.Author{ModelID: model.ID()}
		if prov != nil {
			author.ProviderID = prov.ID()
		}
		before := len(conv.Messages())
		var parts []entity.MessagePart
		captureEvent := func(ev event.TurnEvent) {
			switch ev.Kind() {
			case enum.TurnEventDelta, enum.TurnEventReasoning, enum.TurnEventReasoningSummary:
				kind := entity.MessagePartText
				if ev.Kind() == enum.TurnEventReasoning || ev.Kind() == enum.TurnEventReasoningSummary {
					kind = entity.MessagePartReasoning
				}
				if text := ev.Delta(); text != "" {
					if len(parts) > 0 && parts[len(parts)-1].Kind == kind {
						parts[len(parts)-1].Text += text
					} else {
						parts = append(parts, entity.MessagePart{Kind: kind, Text: text})
					}
				}
			case enum.TurnEventToolCall:
				parts = append(parts, entity.MessagePart{
					Kind: entity.MessagePartToolCall, ToolCallID: ev.ToolCall().ID(),
				})
			}
			if onEvent != nil {
				onEvent(ev)
			}
		}
		// Provider call — one attempt plus bounded retries for
		// transient upstream failures (rate limit, 5xx, transport).
		// A retry is judged by what the attempt *persisted*, not by what
		// the client already watched: streamed deltas are rebuilt per
		// attempt from that attempt's own stream, and a failed attempt
		// commits nothing, so retrying it adds no second copy to history.
		// Anti-duplication therefore has two owners — this loop persists
		// only the attempt that succeeds, and the client drops the failed
		// attempt's rendered segment when it sees the retry_wait status.
		// A client cancel, a non-transient status, or a call that already
		// appended a message still ends the retries.
		var added []entity.Message
		var err error
		var canceled bool
		// The cap holds on every wire leg, user attachments included —
		// they enter history uncounted by the tool gate, so a history
		// still over the limit after its fold chance must not send at
		// all rather than leak the excess upstream.
		if limit := model.MaxImages(); limit > 0 && conv.MediaCount(enum.ModalityImage) > limit {
			return apperror.New(400, "image limit", fmt.Errorf(
				"conversation carries %d images but model %q accepts at most %d per request — compact the conversation to seal earlier images",
				conv.MediaCount(enum.ModalityImage), model.ID(), limit))
		}
		offlineBudget := offlineCap
		for attempt := 0; ; {
			// Output capture resets per attempt: a retried call rebuilds
			// parts from its own stream, so nothing the failed attempt
			// showed can splice into the answer this one commits.
			parts = nil
			err = svc.Send(valueobject.WithCallPurpose(ctx, enum.CallPurposeTurn), conv, prov, wireModel, captureEvent)
			added = conv.Messages()[before:]
			callError := apperror.As(err)
			canceled = err != nil && (ctx.Err() != nil || (callError.StatusCode() == 408 && !callError.IsUpstream()))
			if err == nil || canceled {
				break
			}
			status := callError.StatusCode()
			transient := status == 429 || status >= 500 || (status == 408 && callError.IsUpstream())
			if callError.Code() == "dns_not_found" {
				transient = false
			}
			// Only a message the call already appended blocks the retry:
			// streamed output alone is not persistence, and the client
			// discards its segment on the retry_wait this loop announces.
			if !transient || len(added) > 0 {
				break
			}
			// A provider that cannot be reached while the host itself is
			// offline is a wait, not a provider failure to burn retries on.
			// Streamed output excludes the probe: once upstream answered,
			// the failure is the provider's even when the network then drops.
			networkFailure := !callError.IsUpstream() && status >= 502 && status <= 504
			dnsFailure := callError.Code() == "dns_timeout" || callError.Code() == "dns_failure"
			if (networkFailure || dnsFailure) && len(parts) == 0 && d.Network != nil {
				endpoint := ""
				if prov != nil {
					endpoint = prov.Endpoint()
				}
				online := d.Network.Online(ctx, endpoint)
				if dnsFailure {
					online = d.Network.EndpointResolves(ctx, endpoint)
				}
				if !online {
					if onEvent != nil {
						onEvent(event.NewStatusEvent(enum.TurnStatusOffline, 0))
					}
					started := time.Now()
					for {
						spent := time.Since(started)
						if ctx.Err() != nil {
							return apperror.New(408, "turn canceled", ctx.Err())
						}
						remaining := offlineBudget - spent
						if remaining <= 0 {
							err = apperror.NewCoded(503, "offline", "no internet connection", nil)
							break
						}
						wait := min(offlinePoll, remaining)
						timer := time.NewTimer(wait)
						select {
						case <-ctx.Done():
							timer.Stop()
							return apperror.New(408, "turn canceled", ctx.Err())
						case <-timer.C:
						}
						if d.Network.Online(ctx, endpoint) {
							offlineBudget -= time.Since(started)
							break
						}
					}
					if apperror.As(err).Code() == "offline" {
						break
					}
					// The wait is outside the retry budget: the next provider
					// call is still the same attempt, taken the moment the
					// network answers.
					continue
				}
			}
			if attempt == len(sendRetryBackoff) {
				break
			}
			// A provider-asked wait (Retry-After) wins over our own
			// backoff — but only inside maxRateLimitWait. Past that the
			// provider is dead for a duration no turn should sit out; the
			// error surfaces so the user's retry or provider change decides.
			wait := sendRetryBackoff[attempt]
			var delayed interface{ RetryAfter() time.Duration }
			if errors.As(err, &delayed) && delayed.RetryAfter() > wait {
				if delayed.RetryAfter() > maxRateLimitWait {
					break
				}
				wait = delayed.RetryAfter()
			}
			// The owner sees the pause for what it is — a provider asking
			// for quiet, not a stalled stream.
			if onEvent != nil {
				onEvent(event.NewStatusEvent(enum.TurnStatusRetryWait, wait))
			}
			select {
			case <-ctx.Done():
				return apperror.New(408, "turn canceled", ctx.Err())
			case <-time.After(wait):
			}
			attempt++
		}
		// A canceled stream may already have appended the text and
		// reasoning that arrived, plus tool calls whose argument deltas
		// finished. Persist that partial message and mark those calls
		// interrupted instead of dropping the turn from history.
		if err != nil && !canceled && apperror.As(err).StatusCode() == 413 && len(added) == 0 && len(parts) == 0 && canFold() {
			// The provider says overflow even though our estimate
			// disagreed — believe the provider once: compact and retry.
			// The fold-and-retry needs a call that left nothing behind:
			// an appended message or streamed segments mean this attempt
			// is the turn's outcome, and the failure surfaces instead
			// (or becomes the interrupted reply the resume path builds on).
			if err := fold(wireModel); err != nil {
				return err
			}
			// Same blind spot as the proactive fold: the kept tail can
			// end on a non-editable message the pin check skips —
			// re-pin the workspace for the retry unless the tail
			// already carries this turn's record.
			if last := conv.Last(); last != nil && !(last.Editable() || last.Chat().Set()) && last.ID() != pinnedID {
				if !confined || (dir != "" && accessRules.AllowsTool(valueobject.AccessReadWorkspace)) {
					if err := d.appendWorkspaceContext(ctx, convID, conv, dir); err != nil {
						return err
					}
				}
				pinnedID = conv.Last().ID()
			}
			continue
		}
		if err != nil && !canceled {
			// A cancel landing mid-body-read can surface as an upstream
			// error from the adapter — normalize before it misroutes.
			if ctx.Err() != nil {
				return apperror.New(408, "turn canceled", ctx.Err())
			}
			// The failed call committed nothing, but the owner already
			// watched its text stream in. Keep that output as an
			// interrupted reply so the failure does not erase it, and so
			// a Retry (turn.resume) continues from it instead of
			// regenerating the answer from scratch.
			if len(added) == 0 {
				partial, ok, perr := interruptedReply(parts)
				if perr != nil {
					return perr
				}
				if ok {
					cause := interruptCause(ctx, err)
					partial.SetAuthor(author)
					partial.SetInterruptCause(cause)
					conv.Append(partial)
					conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
					if _, perr := d.Convs.AppendMessage(ctx, convID, partial); perr != nil {
						return perr
					}
					if perr := d.Convs.Save(ctx, conv); perr != nil {
						return perr
					}
				}
			}
			if conv.Terminal() != "interrupted" {
				failConversation(conv, err)
				_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
			}
			return err
		}
		if canceled && len(added) == 0 {
			if ctx.Err() != nil {
				// The reply the owner watched stream is still history: keep it
				// as an interrupted message before the turn reports the cancel,
				// sealed with the cause that cut it. A restart that erased the
				// partial would make the owner's last screen a lie.
				cause := interruptCause(ctx, err)
				if partial, ok, perr := interruptedReply(parts); perr != nil {
					return perr
				} else if ok {
					partial.SetAuthor(author)
					partial.SetInterruptCause(cause)
					if perr := stampInterrupted(ctx, &partial); perr != nil {
						return perr
					}
					conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
					if _, perr := d.Convs.AppendMessage(context.WithoutCancel(ctx), convID, partial); perr != nil {
						return perr
					}
					if perr := d.Convs.Save(context.WithoutCancel(ctx), conv); perr != nil {
						return perr
					}
				} else {
					conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
					_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
				}
				return apperror.New(408, "turn canceled", ctx.Err())
			}
			return err
		}
		// The port contract is one assistant append per call — verify it
		// instead of trusting conv.Last(), so a misbehaving adapter can't
		// duplicate the user line or silently drop output.
		if len(added) == 0 {
			return apperror.New(500, "adapter produced no message", fmt.Errorf("service appended 0 messages"))
		}
		if len(parts) > 0 {
			conv.Last().SetParts(parts)
		}
		for i := range added {
			if added[i].Role() == enum.RoleAssistant {
				added[i].SetAuthor(author)
			}
		}
		persistCtx := ctx
		if canceled || ctx.Err() != nil {
			cause := interruptCause(ctx, err)
			if err := stampInterrupted(ctx, conv.Last()); err != nil {
				return err
			}
			conv.Last().SetInterruptCause(cause)
			conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
			// The partial reply and interrupted markers are history, not
			// speculative work — they must commit even though the turn
			// ctx just died; a ctx-honoring store would drop them.
			persistCtx = context.WithoutCancel(ctx)
		} else if conv.Last().FinishReason() == enum.FinishReasonToolCalls {
			// The model asked for tools, so the turn goes on: it has no
			// outcome yet, and a process that dies running them must not
			// leave this step reading as a finished turn.
			conv.SetTerminal("running")
		} else {
			conv.SetTerminal("completed")
		}
		for _, m := range added {
			if _, err := d.Convs.AppendMessage(persistCtx, convID, m); err != nil {
				return err
			}
		}
		// Meta (usage counters) travels with each step — a crash mid-loop
		// leaves messages and accounting consistent.
		if err := d.Convs.Save(persistCtx, conv); err != nil {
			return err
		}
		if canceled || ctx.Err() != nil {
			// The partial reply is already persisted. A canceled caller
			// must not read success or continue into tool execution.
			if ctx.Err() != nil {
				return apperror.New(408, "turn canceled", ctx.Err())
			}
			return err
		}

		msgs := conv.Messages()
		last := &msgs[len(msgs)-1]
		pending := pendingCalls(*last)
		if len(pending) == 0 {
			// finish_reason=tool_calls with zero executable calls is not
			// "the model is done" — the provider asked for tools but
			// every call it streamed was malformed or truncated and the
			// adapter dropped it. Fail the turn loudly instead of
			// letting an empty assistant reply settle the room.
			if last.FinishReason() == enum.FinishReasonToolCalls {
				err := apperror.New(502, "provider requested tool calls but sent none", fmt.Errorf("finish_reason=tool_calls with zero calls"))
				failConversation(conv, err)
				_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
				return err
			}
			// The turn ends with images withheld and the history still
			// at the cap — fold now so the next user turn replays under
			// the limit. This only fires when the step-top fold above
			// couldn't (the tail just grew past keepTail on this step).
			if hitMediaLimit && canFold() {
				if err := fold(model); err != nil {
					return err
				}
			}
			return nil // the model is done
		}
		if step == ccfg.MaxTurnStep-1 {
			// The unanswered pending calls stay in history — a retry
			// replays them, which is honest: the model did ask.
			err := apperror.New(500, "tool loop limit reached", fmt.Errorf("%d steps without a final answer", ccfg.MaxTurnStep))
			failConversation(conv, err)
			_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
			return err
		}
		var perr error
		hitMediaLimit, perr = d.finishPending(ctx, convID, conv, driver, model, last, onEvent, origin, hitMediaLimit)
		if perr != nil {
			return perr
		}
	}
	return nil
}

// startOutcome stores running before a turn's first step. Until the turn
// records its outcome, the previous turn's word would describe this one —
// a completed there makes a turn the process died under read idle.
// running read with no live turn is interrupted (appconversation.Lifecycle).
// Only the outcome is written: the binding or selection the turn is trying
// commits when the turn does.
func (d Deps) startOutcome(ctx context.Context, conv *aggregate.Conversation) error {
	conv.SetTerminal("running")
	return d.Convs.SaveOutcome(ctx, conv)
}

// settleOutcome gives a turn that returned an error without recording an
// outcome one: interrupted for a stop, a restart, or a caller that left,
// failed for anything else. A turn that recorded its own keeps it. Either
// way the room's durable inputs hear the verdict before the job returns to
// its worker — a failed or owner-stopped turn holds them (ADR-0006 §5 as
// amended), so the next queued send never fires into a room the owner is
// still watching.
func (d Deps) settleOutcome(ctx context.Context, convID string, conv *aggregate.Conversation, err error) {
	if err != nil && conv.Terminal() == "running" {
		if interruptedTurn(err) || ctx.Err() != nil {
			conv.Interrupt(valueobject.TurnInterruption{Cause: interruptCause(ctx, err), At: time.Now()})
		} else {
			failConversation(conv, err)
		}
		_ = d.Convs.SaveOutcome(context.WithoutCancel(ctx), conv)
	}
	d.holdInputsForOutcome(ctx, convID, conv)
}

// holdInputsForOutcome holds the room generation's waiting inputs when the
// turn's settled outcome is failed or interrupted by the owner — never on
// restart, transient, or caller-gone interruptions, which ADR-0005's
// continuation owns. A storage failure only logs: the turn's own outcome
// is already honest, and the next idle's hold evaluation still applies.
func (d Deps) holdInputsForOutcome(ctx context.Context, convID string, conv *aggregate.Conversation) {
	if d.Inputs == nil || d.Convs == nil {
		return
	}
	hold := false
	if _, ok := conv.Failure(); ok {
		hold = true
	}
	if i, ok := conv.Interruption(); ok && i.Cause == enum.InterruptCauseUser {
		hold = true
	}
	if !hold {
		return
	}
	// The turn's ctx may already be dead — an owner stop canceled it —
	// and the hold is housekeeping that must still land.
	ctx = context.WithoutCancel(ctx)
	generation, err := d.Convs.RoomGeneration(ctx, convID)
	if err != nil {
		if d.Log != nil {
			d.Log.Warn("input hold skipped: no room generation", "conversation", convID, "error", err)
		}
		return
	}
	held, err := d.Inputs.HoldRoom(ctx, convID, generation, enum.InputHoldReasonFailed, time.Now())
	if err != nil {
		if d.Log != nil {
			d.Log.Warn("input hold failed", "conversation", convID, "error", err)
		}
		return
	}
	if held > 0 && d.InputQueueChanged != nil {
		d.InputQueueChanged(convID)
	}
}

// failConversation stores a failed turn outcome beside its terminal word.
// The failure is not an assistant message: history ends on the input the
// turn could not answer, so a resume replays the honest boundary.
func failConversation(conv *aggregate.Conversation, err error) {
	ae := apperror.As(err)
	conv.Fail(valueobject.TurnFailure{Status: ae.StatusCode(), Code: ae.Code(), Message: ae.Error(), At: time.Now(), AfterText: conv.AnsweredSinceInput()})
}

// finishPending runs origin calls that still have no output and patches
// each result onto the message. hitMediaLimit comes back set when an
// image result was withheld for the serving's cap.
func (d Deps) finishPending(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, model entity.Model, last *entity.Message, onEvent event.TurnEventHandler, origin valueobject.TurnOrigin, hitMediaLimit bool) (bool, error) {
	// The compaction contract's schema rides every room's catalog now, but
	// only the fold may run it: a turn that calls it anyway gets a clear
	// refusal — resolved once here, nil-safe for compositions without one.
	summaryName := ""
	if d.SummaryTool != nil {
		summaryName = d.SummaryTool.Schema().Name()
	}
	for _, call := range pendingCalls(*last) {
		if err := ctx.Err(); err != nil {
			cause := interruptCause(ctx, err)
			last.SetInterruptCause(cause)
			conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
			_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
			if err := d.persistInterrupted(ctx, convID, last); err != nil {
				return hitMediaLimit, err
			}
			return hitMediaLimit, apperror.New(408, "turn canceled", err)
		}
		// Resolve and run one call, then record the result twice: on
		// the in-memory message (so the next provider call sees it)
		// and as a patch record in the repository (so a reload
		// restores it). Executor failures become tool output — the
		// model deserves honest results — while context
		// cancellation aborts the whole turn.
		err := func() error {
			var out string
			failed := false
			spilled := false
			var outAtts []valueobject.Attachment
			permitted := false
			for _, s := range conv.Tools() {
				if s.Name() == call.Name() && s.CallableByAgent() && restrictedToolAllowed(ctx, s) {
					permitted = true
					break
				}
			}
			// Live chunks flow to the frontend scoped by call id —
			// they are a preview, never history; only the Execute
			// result lands in output. What the client already saw is
			// kept as a bounded head, so the settled tail can be sent
			// as the rest instead of a second copy — and a command that
			// streams a hundred megabytes does not sit in this turn's
			// memory twice.
			emitted := false
			streamedOver := false
			var streamed strings.Builder
			emit := func(chunk string) {
				emitted = true
				if !streamedOver {
					if streamed.Len()+len(chunk) > streamedHeadBytes {
						// Past the head the prefix check can no longer be
						// made; drop what we held rather than grow.
						streamedOver = true
						streamed.Reset()
					} else {
						streamed.WriteString(chunk)
					}
				}
				if onEvent != nil {
					onEvent(event.NewToolOutputEvent(call, chunk))
				}
			}
			tool, registered := driver.Tool(call.Name())
			// The registered executor's own schema is the last word: an
			// extra MCP tool hot-swapped after the turn's catalog was
			// filtered still answers to its server's grant.
			execDenied := registered && !restrictedToolAllowed(ctx, tool.Schema())
			// The guard's tool checkpoint (ADR-0015 §4) runs only after
			// the policy gate passes — a call the policy refuses never
			// reaches it. A sensitive call marks the turn touched even
			// when the checkpoint is off: the reply checkpoint reads it.
			// A denial is the call's own result: the executor never runs
			// and the loop continues with the guard's feedback.
			//
			// A turn whose input the guard denied serves a request that
			// was already refused, so every call the policy would allow is
			// refused here without another guard call — the model cannot
			// reach the denied request by another route. Those calls never
			// ran, so they never mark the turn touched.
			var inputDenial, guardFeedback *valueobject.GuardFeedback
			if permitted && !execDenied {
				if scope := guardScopeFrom(ctx); scope != nil {
					inputDenial = scope.inputDenial()
					if inputDenial == nil && registered && call.Name() != dservice.ToolAskOwner {
						if category, sensitive := guardSensitive(ctx, tool.Schema(), scope.guardRules); sensitive {
							scope.markTouched()
							subject := "tool: " + call.Name() + " (" + category + ")\narguments: " + call.Input() + "\nrequest: " + scope.requestText()
							guardFeedback = d.guardDecide(ctx, scope, scope.query(enum.GuardTool, subject, ""))
						}
					}
				}
			}
			switch {
			case !permitted || execDenied:
				out, failed = "error: tool not permitted", true
			case inputDenial != nil:
				denied := inputDenial.ForTool()
				out, failed = denied.Text(), true
			case guardFeedback != nil:
				out, failed = guardFeedback.Text(), true
			case call.Name() == dservice.ToolAskOwner:
				// Harness-owned: the question parks on the elicitation
				// broker under the owner's answer deadline — never an
				// executor, never the tool-call ceiling.
				var aerr error
				out, failed, aerr = d.askOwner(ctx, convID, last, call, onEvent, origin)
				if aerr != nil {
					return aerr
				}
			case call.Name() == dservice.ToolMCPSearch:
				// Harness-owned discovery over the turn's deferred
				// catalog — never an executor.
				var aerr error
				out, failed, aerr = d.mcpSearch(ctx, call)
				if aerr != nil {
					return aerr
				}
			case call.Name() == dservice.ToolMCPCall:
				// The single execution route for deferred external MCP
				// tools: ref resolution, argument validation, the same
				// guard/deadline/result path a declared call gets.
				var aerr error
				out, outAtts, failed, aerr = d.mcpCall(ctx, driver, call, emit)
				if aerr != nil {
					return aerr
				}
			case summaryName != "" && call.Name() == summaryName:
				// Offered on the wire so the fold's request is
				// byte-identical to the turn's, but only the fold
				// executes it — the refusal is the call's result.
				out, failed = "error: the summary tool is only available during compaction", true
			case !registered:
				out, failed = "error: unknown tool "+call.Name(), true
			default:
				// The seam deadline caps any tool this turn runs but the
				// one wait the domain exempts — a call that hits it is
				// recorded as its own timed-out outcome and the turn
				// continues; only the parent ctx dying takes the cancel
				// path below.
				deadlineCtx, deadlineStop := ctx, context.CancelFunc(func() {})
				if !dservice.Unbounded(call.Name()) {
					deadlineCtx, deadlineStop = context.WithTimeout(ctx, toolCallDeadline)
				}
				// The recover boundary for a tool's own bug: a panic becomes
				// the call's failed result — the model reads an honest error
				// and the turn continues — while the stack goes to the log,
				// never into the output the owner and model see.
				res, err := func() (res dservice.ToolResult, err error) {
					defer func() {
						if r := recover(); r != nil {
							log := d.Log
							if log == nil {
								log = slog.Default()
							}
							log.Error("tool panicked", "conversation", convID, "tool", call.Name(), "panic", r, "stack", string(debug.Stack()))
							err = apperror.New(500, "the tool hit an internal bug (panic); the stack trace is in the server log", fmt.Errorf("panic: %v", r))
						}
					}()
					return tool.Execute(deadlineCtx, call, emit)
				}()
				deadlineStop()
				spilled = res.Spilled
				switch {
				case err == nil:
					out, outAtts = res.Text, res.Attachments
				case ctx.Err() != nil && res.Text != "":
					// The tool kept what ran before the stop — its own words
					// say who stopped it. That text is the call's outcome, so
					// it is recorded here rather than replaced by the blind
					// marker; the turn ends canceled once it is persisted.
					out, outAtts = res.Text, res.Attachments
				case ctx.Err() != nil:
					return apperror.New(408, "turn canceled", ctx.Err())
				case deadlineCtx.Err() == context.DeadlineExceeded:
					out, failed = dservice.ToolCallTimeoutText, true
				default:
					out, failed = ToolFailureText(err), true
					if d.Log != nil {
						d.Log.Warn("tool call failed", "tool", call.Name(), "error", err)
					}
				}
			}
			// The serving's per-request image cap counts every image
			// in the replayed history, so a tool result that would
			// push the live count over it is withheld — the recorded
			// history stays intact (prompt cache survives) and the
			// note tells the model why, while hitMediaLimit folds the
			// history so a later step can see new images again. A 0
			// cap means the serving declared none — fail open.
			if limit := model.MaxImages(); limit > 0 {
				room := limit - conv.MediaCount(enum.ModalityImage)
				var kept []valueobject.Attachment
				dropped := 0
				for _, a := range outAtts {
					if a.Modality() == enum.ModalityImage {
						if room <= 0 {
							dropped++
							continue
						}
						room--
					}
					kept = append(kept, a)
				}
				if dropped > 0 {
					outAtts = kept
					hitMediaLimit = true
					out += fmt.Sprintf(" (%d image output(s) withheld: this serving accepts at most %d images per request and that limit is now reached — new images cannot be shown until this conversation is compacted)", dropped, limit)
				}
			}
			// One-shot tools never stream — without a chunk the live
			// card settles blank, so the settled output crosses as a
			// single late chunk carrying the same text the record
			// persists (error results included; the owner reads what
			// the model reads).
			if !emitted && out != "" {
				emit(out)
			}
			// A tool that streamed its own output still settles with text
			// the stream never carried — the exit status, the line naming
			// who stopped it, a withheld-media note. Send exactly that
			// extension, so the live row ends with the record's text and a
			// stopped run does not read as a clean success until reload.
			if emitted && !streamedOver && len(out) > streamed.Len() && strings.HasPrefix(out, streamed.String()) {
				emit(out[streamed.Len():])
			}
			// Every result the model will see clipped owes a complete
			// copy: a tool that spilled its own output says so in
			// res.Spilled and is left alone; anything else over the
			// call's budget gets its spill file written here, at the
			// boundary, so the truncation marker can always name one.
			// The turn's ctx values — not the tool's deadline ctx —
			// drive the I/O, detached from cancellation like the patch
			// write below: a ctx that died between the result and this
			// copy must not leave the recorded result naming nothing.
			// A spill failure logs and moves on: the result is still
			// recorded, just without a ref.
			if d.ToolOutputs != nil && !spilled && len(out) > max(0, call.OutputBudget()) {
				spill, spillErr := d.ToolOutputs.Reserve(context.WithoutCancel(ctx), convID, call.ID())
				if spillErr == nil {
					var werr error
					if w, err := spill.Open(); err != nil {
						werr = err
					} else {
						if _, err := w.Write([]byte(out)); err != nil {
							werr = err
						}
						if err := w.Close(); werr == nil {
							werr = err
						}
					}
					if werr == nil {
						ref := entity.SpillRef(spill.Reference(), 0)
						call.SetSpillRef(ref)
						_ = last.SetToolSpillRef(call.ID(), ref)
					} else {
						spillErr = werr
					}
				}
				if spillErr != nil {
					log := d.Log
					if log == nil {
						log = slog.Default()
					}
					log.Warn("tool output spill failed", "conversation", convID, "tool", call.Name(), "error", spillErr)
				}
			}
			if err := last.SetToolOutput(call.ID(), out); err != nil {
				return apperror.New(500, "tool output lost", err)
			}
			// Attachments land alongside the recorded result.
			if err := last.SetToolOutputAttachments(call.ID(), outAtts); err != nil {
				return apperror.New(500, "tool output lost", err)
			}
			if err := last.SetToolFailed(call.ID(), failed); err != nil {
				return apperror.New(500, "tool outcome lost", err)
			}
			// The terminal outcome is its own event: a frontend must not
			// have to guess success from the output's wording, and an
			// empty result still has to settle the live row.
			call.SetFailed(failed)
			// The media the call produced rides the event, so the owner sees
			// what the model is shown without waiting for the turn to end.
			call.SetOutputAttachments(outAtts)
			if onEvent != nil {
				onEvent(event.NewToolResultEvent(call, failed))
			}
			for _, tc := range last.ToolCalls() {
				if tc.ID() == call.ID() {
					// The result is already computed. A ctx that died between
					// the in-memory record and this patch must not drop
					// it: persistInterrupted skips calls that HasOutput.
					return d.Convs.UpdateToolCallOutput(context.WithoutCancel(ctx), convID, tc)
				}
			}
			return apperror.New(500, "tool output lost", fmt.Errorf("call %s vanished after update", call.ID()))
		}()
		if err != nil {
			if ctx.Err() != nil {
				cause := interruptCause(ctx, err)
				last.SetInterruptCause(cause)
				conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
				_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
				if stampErr := d.persistInterrupted(ctx, convID, last); stampErr != nil {
					return hitMediaLimit, stampErr
				}
				return hitMediaLimit, apperror.New(408, "turn canceled", ctx.Err())
			}
			failConversation(conv, err)
			_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
			return hitMediaLimit, err
		}
		// A tool that reported its result while the turn was canceled has
		// already written it above; the turn still ends canceled — with the
		// captured output in history instead of a marker over it.
		if ctx.Err() != nil {
			cause := interruptCause(ctx, nil)
			last.SetInterruptCause(cause)
			conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
			_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
			if err := d.persistInterrupted(ctx, convID, last); err != nil {
				return hitMediaLimit, err
			}
			return hitMediaLimit, apperror.New(408, "turn canceled", ctx.Err())
		}
	}
	return hitMediaLimit, nil
}

// resolveProvider picks the effective provider/model — job overrides win, then
// the stored binding — and resolves them to live objects: the Provider
// aggregate, the catalog Model, and the wire adapter for the style.
func (d Deps) resolveProvider(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, providerID, modelID string) (
	prov *aggregate.Provider, model entity.Model, svc dservice.TextModelService, err error,
) {
	if providerID == "" {
		providerID = conv.ProviderID()
	}
	if providerID == "" {
		return nil, model, nil, apperror.New(400, "no provider bound", fmt.Errorf("conversation %s has no provider", convID))
	}
	if modelID == "" {
		modelID = conv.ModelID()
	}
	if modelID == "" {
		return nil, model, nil, apperror.New(400, "no model bound", fmt.Errorf("conversation %s has no model", convID))
	}
	prov, err = d.Providers.Load(ctx, providerID)
	if err != nil {
		return nil, model, nil, err // 404 = dangling providerID — the caller picks another
	}
	m, ok := prov.Model(modelID)
	if !ok {
		return nil, model, nil, apperror.NewNotFoundError("model "+modelID, fmt.Errorf("provider %s catalog has no such model", providerID))
	}
	// The effective style is the model's own pin when set, else the
	// provider's — one endpoint may serve models across paradigms.
	style := m.WireStyle(prov.Style())
	svc, ok = driver.TextService(style)
	if !ok {
		// The provider config is fine; the server simply wired no adapter
		// for this style — that's a deployment defect, not a user error.
		return nil, model, nil, apperror.New(500, "no adapter for wire style", fmt.Errorf("style %s unregistered", style))
	}
	return prov, m, svc, nil
}

// interruptCause classifies why a turn was cut, for the room's stored
// interruption record and the partial reply's marker. The context's cause
// names a deliberate stop — a restart, the owner's Stop — while a live
// context that still failed means the stream itself broke. Every seal site
// that records "interrupted" goes through here so the persisted cause and
// the message marker can never disagree.
func interruptCause(ctx context.Context, err error) enum.InterruptCause {
	cause := context.Cause(ctx)
	if cause == nil {
		cause = err
	}
	switch {
	case errors.Is(cause, dservice.ErrServerRestarted):
		return enum.InterruptCauseRestart
	case errors.Is(cause, dservice.ErrInterruptedByUser):
		return enum.InterruptCauseUser
	case errors.Is(cause, context.Canceled), errors.Is(cause, context.DeadlineExceeded):
		return enum.InterruptCauseCallerGone
	case ctx.Err() != nil:
		// Canceled with an unnamed cause — an agent's abort lands here
		// too. Caller-gone is the honest bucket: nobody's verdict cut it,
		// and it must never read as worth an automatic resume.
		return enum.InterruptCauseCallerGone
	case err != nil:
		// The context lived but the call failed — a transport or upstream
		// error cut the stream.
		return enum.InterruptCauseTransient
	default:
		return enum.InterruptCauseCallerGone
	}
}

// stampInterrupted marks origin calls that never received a result, and a
// reply the provider never closed with the interrupted finish — an empty
// finish would read as a complete answer to a later reload. Incomplete
// argument streams are not on the message — adapters omit them before
// appending.
//
// The short marker names its cause (ADR-0004 §7): a restart that cuts a call
// must not blame the owner. Three causes share two lengths — the owner's Stop,
// the restart, and a caller that simply left; the canceled cause reads short
// here and long in a tool result that had output
// (`(canceled after N.Ns — partial output above)`). An agent-canceled call has
// no short form yet: that mechanism is not landed, so a fourth form is not
// invented here.
func stampInterrupted(ctx context.Context, msg *entity.Message) error {
	if msg == nil {
		return nil
	}
	if msg.FinishReason() == "" {
		msg.SetFinishReason(enum.FinishReasonInterrupted)
	}
	cause := context.Cause(ctx)
	marker := ""
	switch {
	case errors.Is(cause, dservice.ErrInterruptedByUser):
		marker = "interrupted by user"
	case errors.Is(cause, dservice.ErrServerRestarted):
		marker = "interrupted by a nusashell restart"
	case errors.Is(cause, context.Canceled):
		// The caller went away — a closed tab, a dropped socket. Nobody
		// decided this, so the marker must not name the owner; it uses the
		// canceled form the tool vocabulary already has.
		marker = "(canceled — the caller went away)"
	case errors.Is(cause, dservice.ErrInterruptedByAgent):
		// Deliberately unnamed: no short form exists for an agent's own
		// per-call abort until that mechanism lands and the ADR names it.
		// The placeholder below says so rather than borrowing the owner's
		// words for a stop the owner never made.
	default:
		// An unrecognized cause must never fall through to a name. This arm
		// exists to keep a future mechanism from silently accusing the owner
		// the day it starts canceling turns.
	}
	if marker == "" {
		marker = "(interrupted — cause not named)"
	}
	for _, tc := range msg.ToolCalls() {
		if tc.Type() != enum.TooltypeOrigin || tc.HasOutput() {
			continue
		}
		if err := msg.SetToolOutput(tc.ID(), marker); err != nil {
			return err
		}
		if err := msg.SetToolFailed(tc.ID(), true); err != nil {
			return err
		}
	}
	return nil
}

// streamedHeadBytes bounds what a streaming tool's live output keeps in
// memory for the "send only the tail" check — the same reasoning as the
// output budget, applied to the turn's own copy.
const streamedHeadBytes = 64 << 10

// interruptedReply is the reply a failed call streamed before it broke:
// the text and reasoning the owner already saw, in arrival order. Tool-call
// parts are dropped — their calls never reached history. Without answer
// text there is nothing for a Retry to replay, so no reply is kept (ok=false).
func interruptedReply(parts []entity.MessagePart) (entity.Message, bool, error) {
	var text strings.Builder
	kept := make([]entity.MessagePart, 0, len(parts))
	for _, p := range parts {
		switch p.Kind {
		case entity.MessagePartText:
			text.WriteString(p.Text)
		case entity.MessagePartToolCall:
			continue
		}
		kept = append(kept, p)
	}
	if text.Len() == 0 {
		return entity.Message{}, false, nil
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, text.String())
	if err != nil {
		return entity.Message{}, false, err
	}
	msg.SetParts(kept)
	msg.SetFinishReason(enum.FinishReasonInterrupted)
	return msg, true, nil
}

// persistInterrupted writes the interrupted marker for calls that are
// already in history with an empty output — a stop during execution.
// The turn ctx is dead by definition here (its cancel is the stop), so
// the writes ride a detached ctx — cancellation must not take the
// cleanup down with it.
func (d Deps) persistInterrupted(ctx context.Context, convID string, msg *entity.Message) error {
	ctx = context.WithoutCancel(ctx)
	if msg == nil {
		return nil
	}
	pending := pendingCalls(*msg)
	if err := stampInterrupted(ctx, msg); err != nil {
		return err
	}
	for _, pc := range pending {
		for _, cur := range msg.ToolCalls() {
			if cur.ID() == pc.ID() {
				if err := d.Convs.UpdateToolCallOutput(ctx, convID, cur); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

// hasMessage reports whether the turn's own view already carries a message id —
// an accepted line folded into more than one step must not land twice.
func hasMessage(conv *aggregate.Conversation, id string) bool {
	if id == "" {
		return false
	}
	for _, m := range conv.Messages() {
		if m.ID() == id {
			return true
		}
	}
	return false
}

// appendWorkspaceContext records the turn's working directory as one
// injection-typed `workspace` call on a system-role message, appended
// right after the editable line it describes — a mid-conversation system
// turn marking harness-injected context, not the system prompt (that
// layer is separate). Adapters emit it as the completed tool_call +
// result pair it records, so the evidence rides at tool-output trust;
// renderers show it as a context line, not a user quote or tool card.
// The empty latency marks it as a stored record, not a measured
// execution.
//
// A pin already sitting in the live tail for the same directories is not
// repeated — re-pinning on every editable line spends tokens without
// telling the model anything new. A different path, or no pin in the live
// tail (e.g. the last one was folded into a compaction checkpoint),
// still records.
func (d Deps) appendWorkspaceContext(ctx context.Context, convID string, conv *aggregate.Conversation, dir string) error {
	// A project's other folders ride the pin: the file tools reach them
	// by absolute path.
	extra := dservice.ExtraFolders(ctx)
	// Newest workspace pin wins: identical → the tail already cites this
	// directory; different or absent → record this turn's.
scan:
	for _, v := range slices.Backward(conv.Messages()) {
		for _, tc := range v.ToolCalls() {
			if tc.Type() != enum.TooltypeInjection || tc.Name() != "workspace" {
				continue
			}
			var prior struct {
				Path    string   `json:"path"`
				Folders []string `json:"folders"`
			}
			if err := json.Unmarshal([]byte(tc.Input()), &prior); err == nil && prior.Path == dir && slices.Equal(prior.Folders, extra) {
				return nil
			}
			break scan // newest pin cites a different directory — re-pin
		}
	}
	shown := dir
	if shown == "" {
		shown = "(unset)"
	}
	raw, err := json.Marshal(struct {
		Path    string   `json:"path"`
		Folders []string `json:"folders,omitempty"`
	}{Path: dir, Folders: extra})
	if err != nil {
		return apperror.New(500, "workspace context marshal failed", err)
	}
	if len(extra) > 0 {
		shown += "; also reachable by absolute path: " + strings.Join(extra, ", ")
	}
	msg, err := entity.NewMessage(enum.RoleSystem, "")
	if err != nil {
		return err
	}
	callID, err := valueobject.NewID("call", "")
	if err != nil {
		return err
	}
	call, err := entity.NewToolCall(callID.String(), "workspace", string(raw), enum.TooltypeInjection)
	if err != nil {
		return err
	}
	call.SetStoredOutput("workspace changed to "+shown, "")
	if err := msg.AddToolCall(call); err != nil {
		return err
	}
	conv.Append(msg)
	_, err = d.Convs.AppendMessage(ctx, convID, msg)
	return err
}

// appendOriginContext records where the turn came from as one
// injection-typed `origin` call on a system-role message, appended before
// the provider call it informs. It stays out of the system prompt so the
// cached prefix never changes with the transport. The record carries the
// structured origin as input and a one-line description as output; an
// origin already sitting in the live tail is not repeated, while a
// different one — or a sealed one after compaction — is.
func (d Deps) appendOriginContext(ctx context.Context, convID string, conv *aggregate.Conversation, origin valueobject.TurnOrigin) error {
	origin, ok := origin.Normalized()
	if !ok {
		return nil
	}
	raw, err := json.Marshal(origin)
	if err != nil {
		return apperror.New(500, "turn origin marshal failed", err)
	}
	input := string(raw)
scan:
	for _, v := range slices.Backward(conv.Messages()) {
		for _, tc := range v.ToolCalls() {
			if tc.Type() != enum.TooltypeInjection || tc.Name() != "origin" {
				continue
			}
			if tc.Input() == input {
				return nil
			}
			break scan // newest origin record names a different place — re-record
		}
	}
	msg, err := entity.NewMessage(enum.RoleSystem, "")
	if err != nil {
		return err
	}
	callID, err := valueobject.NewID("call", "")
	if err != nil {
		return err
	}
	call, err := entity.NewToolCall(callID.String(), "origin", input, enum.TooltypeInjection)
	if err != nil {
		return err
	}
	call.SetStoredOutput("turn origin: "+origin.Description(), "")
	if err := msg.AddToolCall(call); err != nil {
		return err
	}
	conv.Append(msg)
	_, err = d.Convs.AppendMessage(ctx, convID, msg)
	return err
}

// pendingCalls returns the model-originated calls still awaiting output on
// a message — injection entries and already-answered calls are skipped.
func pendingCalls(m entity.Message) []entity.ToolCall {
	var out []entity.ToolCall
	for _, tc := range m.ToolCalls() {
		if tc.Type() == enum.TooltypeOrigin && !tc.HasOutput() {
			out = append(out, tc)
		}
	}
	return out
}
