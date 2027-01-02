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
	"sync"
	"time"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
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

// pacePoll is how often a running pause re-reads conversation.slow_down.
var pacePoll = 500 * time.Millisecond

// pace holds a turn before a model call for the longer of floor and the live
// conversation.slow_down. The setting is re-read while the pause runs, so a
// saved change lengthens, shortens, or ends it, and the new time left is
// announced under status. No pause at all announces nothing.
func (d Deps) pace(ctx context.Context, status enum.TurnStatus, floor time.Duration, onEvent event.TurnEventHandler) error {
	started := time.Now()
	var announced time.Duration
	for {
		slowDown := time.Duration(d.Config.SlowDown)
		if d.SlowDown != nil {
			slowDown = d.SlowDown()
		}
		wait := max(floor, slowDown)
		if wait != announced && onEvent != nil {
			left := wait
			if announced > 0 {
				left = max(wait-time.Since(started), 0)
			}
			onEvent(event.NewStatusEvent(status, left))
		}
		announced = wait
		remaining := wait - time.Since(started)
		if remaining <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return apperror.New(408, "turn canceled", ctx.Err())
		case <-time.After(min(remaining, pacePoll)):
		}
	}
}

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
	// A scoped room's rules bind before the first ContactAccessFrom
	// read: the confined rules, the builder marker, and the exec sandbox
	// all ride this ctx from here on. A marked room that cannot be
	// confined is refused here, before any provider call.
	ctx, err = d.bindRoomPolicy(ctx, conv)
	if err != nil {
		return err
	}
	accessRules, accessScoped := dservice.ContactAccessFrom(ctx)
	confined := accessScoped && !accessRules.Unrestricted()
	// A confined contact never inherits the driver's home fallback: when
	// the resolved root is outside its grant the turn works with no
	// directory at all, and file tools refuse rather than reach it.
	if confined && !accessRules.AllowsFolder(dir) {
		dir = ""
	}
	ctx = dservice.WithMachine(dservice.WithWorkspaceDir(ctx, dir), driver.Machine())
	// The room's own model id is updated only after the turn, so the head
	// reads the model this turn really calls from here.
	ctx = dservice.WithModelID(ctx, model.ID())
	ctx = dservice.WithConversationID(ctx, convID)
	// The owner's lifecycle hooks run from one snapshot per turn (ADR-0023
	// §2). Send and edit bind it before the prompt is judged, so the same
	// snapshot serves the prompt and the turn; a resume or a replacement
	// round arrives without one and binds it here.
	ctx = d.bindHooks(ctx, convID, model.ID(), dir, driver.Machine())
	// A qualifying turn's page watch starts here, its baseline read before
	// the first tool call can start a server; it ends with the turn, its
	// tail still catching a server that began listening late.
	ctx, pageWatch := d.startAgentPageWatch(ctx, convID, conv, driver, origin, "")
	defer d.finishAgentPageWatch(convID, conv, pageWatch)
	// Provider-capable tools resolve their backend per turn from the bound
	// provider — the provider id is the provider identity users name. A nil
	// provider (hand-built deps) binds nothing and tools run provider-free.
	// The bearer token resolves once per turn: an account sign-in refreshes
	// here, before the first call, and every leg of the turn shares it.
	var bearerToken, bearerAccountID string
	if prov != nil {
		bearer, err := d.credential(ctx, prov)
		if err != nil {
			return err
		}
		bearerToken = bearer.Token
		bearerAccountID = bearer.AccountID
		ctx = dservice.WithWebProvider(ctx, dservice.WebProviderOf(prov, model.ID(), bearer.Token, bearerAccountID))
	}
	ccfg.Normalize()
	// The wire model is the catalog entry as this room may use it: plus
	// the input modalities this room already proved the provider refuses,
	// so every request — this turn's sends, a fold, a keep-alive ping —
	// encodes the same placeholders and the cache prefix stays stable.
	// The tools bound below read the same model through the context: a
	// file tool attaches what it can read and reads it for the model when
	// it cannot — the model never has to know its own capability, and a
	// turn that declares none keeps the old attach-and-let-the-encoder-
	// degrade behaviour.
	providerID := ""
	if prov != nil {
		providerID = prov.ID()
	}
	wireModel := conv.ModelInRoom(providerID, model.ApplyUnknownContextDefaults())
	ctx = dservice.WithModelInputs(ctx, wireModel)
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
	hasCritic := d.FusionHasCritic(ctx, conv)
	toolSet := roomToolSchemas(ctx, conv, driver, d.SummaryTool, hasCritic)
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
	conv.SetMessageReplayFilter(contactMessageFilter(ctx))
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
	// The system prompt is the room's committed head — base template,
	// persona, project instructions, skills catalog, workspace binding —
	// plus this turn's standing brief, never persisted: it is applied to
	// the live aggregate every turn, after any parked pick, so a template
	// upgrade or a persona switch reaches the room on its next turn. A
	// prompt the caller already set is kept. A channel contact's register
	// brief (ADR-0015 §3) joins it for this turn only — rendered at request
	// time, never stored with the room, and never part of the head.
	// It is a closure because a fold runs it again: a fold drops the
	// committed head with the history it folds.
	ownPrompt := conv.SystemPrompt() == ""
	syncPrompt := func() error {
		if !ownPrompt {
			return nil
		}
		if err := d.syncSystemHead(ctx, conv, driver, origin); err != nil {
			return err
		}
		if brief, ok := dservice.ContactBriefFrom(ctx); ok {
			if standing := brief.Standing(); standing != "" {
				conv.SetSystemPrompt(conv.SystemPrompt() + "\n\n" + standing)
			}
		}
		return nil
	}
	if err := syncPrompt(); err != nil {
		return err
	}
	// A long turn can fill the window more than once, so it may fold
	// again — but only over history it added since the last fold: a fat
	// tail that still overflows right after folding is the provider's
	// call, and refolding it would summarize the previous checkpoint at
	// full cost for nothing. foldedAt is the history length the last fold
	// left; maxFolds bounds the summaries one turn pays for.
	const maxFolds = 8
	folds, foldedAt := 0, 0
	// lastRequestMessages/lastRequestTools remember the last provider call
	// that ended cleanly: its request prefix is the only one a keep-alive
	// ping may resend. A failed or canceled call, and every fold — which
	// rewrites the prefix — zero it.
	var lastRequestMessages int
	var lastRequestTools []valueobject.ToolSchema
	canFold := func() bool {
		return folds < maxFolds && conv.CanManualCompact(ccfg.CompactKeepTail) &&
			(folds == 0 || len(conv.Messages()) >= foldedAt+max(ccfg.CompactKeepTail, 1))
	}
	// Set by the media gate below when a tool's image output had to be
	// withheld for the serving's per-request cap — the fold that frees
	// the count happens at the next step or turn end. A history that
	// arrives already over the cap — user attachments are not withheld
	// like tool output — asks for the same fold.
	hitMediaLimit := false
	fold := func(m entity.Model) error {
		if err := d.compact(ctx, convID, conv, driver, prov, m, svc, ccfg.CompactKeepTail, onEvent); err != nil {
			return err
		}
		// The fold already costs this room its cached prefix, so the new head
		// is committed now. Left to the next turn, it would change the system
		// prompt under the steps after the fold and miss the cache again.
		if err := syncPrompt(); err != nil {
			return err
		}
		folds++
		foldedAt = len(conv.Messages())
		// The fold answered the limit. Left set, it would fold again as soon
		// as the tail grew, at full price for nothing.
		hitMediaLimit = false
		// A fold rewrites the prefix, so the request it just sent may not
		// be repeated: no keep-alive ping survives it.
		lastRequestMessages = 0
		return nil
	}
	if limit := model.MaxImages(); limit > 0 && conv.MediaCount(enum.ModalityImage) > limit {
		hitMediaLimit = true
	}
	// The reply that closes a completed turn carries what the whole turn
	// measured: turnStart is the turn's start, modelMS the time its model
	// requests took, and outputTokens what they generated. Counters rather
	// than a slice index, because compaction shifts indexes.
	turnStart := time.Now()
	var modelMS int64
	outputTokens := 0
	// The first provider boundary may spend only finishes that were already
	// pending when the turn went running: one landing in the window before
	// the first call stays durable for the wake a successful end triggers or
	// the owner's next input, so a call that can still fail never consumes it.
	// The turn is the owner's own carrier when its initiation is the owner's
	// act (ownerCarrierFrom) — a machine start never is, and neither is a
	// confined turn, whose replay hides every reminder: it would release a
	// hold without ever showing the owner the records. Held completions
	// belong to the owner: a turn that is not the owner's own reads none of
	// them, and only an owner carrier's success releases the hold.
	ownerTurn := ownerCarrierFrom(ctx) && !confined
	completionSnapshot := map[string]bool{}
	if d.Completions != nil && (!conv.CompletionHeld() || ownerTurn) {
		// The job's start capture bounds what this turn may spend: a finish
		// that landed during preflight is not in it. Callers that never
		// passed the gate — internal or direct runs — keep the live read.
		if start, ok := completionStart(ctx); ok {
			completionSnapshot = start
		} else {
			for _, c := range d.Completions.PendingCompletions(convID) {
				completionSnapshot[c.Key()] = true
			}
		}
	}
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
	// usageBefore snapshots the room's counters before the turn's first
	// model call; cacheExpiresAt tracks the last call's start plus the
	// cache lifetime it declared — providers count the lifetime from the
	// request, not its end. The deferred block reports a warm prompt
	// cache on every outcome — success, failure, or cancel.
	usageBefore := conv.Usage()
	var cacheExpiresAt time.Time
	defer func() {
		if d.CacheWarm == nil || cacheExpiresAt.IsZero() {
			return
		}
		after := conv.Usage()
		delta := (after.CacheReadTokens() - usageBefore.CacheReadTokens()) +
			(after.CacheWriteTokens() - usageBefore.CacheWriteTokens())
		if delta <= 0 || conv.EstimatedTokens() < ccfg.IdleCompactMinTokens {
			return
		}
		warm := WarmCache{
			ExpiresAt: cacheExpiresAt,
			Foldable:  ccfg.IdleCompact == "on" && conv.CanManualCompact(ccfg.CompactKeepTail),
		}
		// A ping resends the last call's request under a small output cap:
		// it needs a call that ended cleanly, a provider pair that still
		// resolves, an adapter that can repeat the request cheaply, and a
		// rate card where the reads pay for themselves.
		if ccfg.CacheKeepAlive == "on" && lastRequestMessages > 0 && prov != nil && d.Providers != nil {
			if pinger, ok := svc.(dservice.CachePinger); ok && pinger.CanPingCache(prov, wireModel) {
				if pings := wireModel.CachePings(); pings > 0 {
					warm.Ping = d.cachePing(ctx, convID, conv.RequestCopy(lastRequestMessages, lastRequestTools), driver, prov, wireModel, svc)
					warm.MaxPings = pings
				}
			}
		}
		if !warm.Foldable && warm.Ping == nil {
			return
		}
		d.CacheWarm(convID, warm)
	}()
	// What the room held for this prompt — a page note whose watch
	// finished after the last turn — lands before the first model call.
	if err := d.takeHeldReminders(ctx, convID, conv); err != nil {
		return err
	}
	// The context a UserPromptSubmit hook added for this message lands after
	// the message line, before the first model call (ADR-0023 §7). A
	// confined turn shows its model no harness reminder, so the snapshot
	// drops it there.
	if name, body, ok := hookTurnFrom(ctx).promptHookReminder(ctx); ok {
		if _, err := d.appendHookReminder(ctx, convID, conv, name, body); err != nil {
			return err
		}
	}
	// Pending completions are spent at the first provider boundary — only
	// the occurrences the turn-start snapshot saw still pending, unless an
	// accepted owner steer folds there and carries everything pending —
	// and at any later boundary that folds one. Nowhere else: a finish
	// that lands mid-turn stays durable through the steps that follow, so
	// a call that can still fail never consumes it.
	firstBoundary := true
	ownerCarried := ownerTurn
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
			// The step's tool-hook texts land as one reminder after its
			// results, before the next model call (ADR-0023 §6, §7).
			if perr := d.flushToolHookNote(ctx, convID, conv, hookTurnFrom(ctx)); perr != nil {
				return perr
			}
			continue
		}
		// The owner's pacing (conversation.slow_down) is taken before the
		// boundary folds below, so a steer or an answer that arrives during
		// the pause still rides this call.
		if err := d.pace(ctx, enum.TurnStatusSlowDown, 0, onEvent); err != nil {
			return err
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
		// ownerSteerFolded marks this boundary as one that took the owner's
		// own words: only then may it also spend pending completions.
		ownerSteerFolded := false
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
				ht := hookTurnFrom(ctx)
				if ht != nil && hookPromptJudged(input.input.UserType()) {
					// A steered message is judged when the turn takes it, by
					// the same rule a message sent into the room is
					// (ADR-0023 §6). A line another room already recorded
					// stays in the room and the block ends the turn; an
					// ordinary steer is withdrawn — the turn goes on, the
					// words return to the owner's draft, and the owner is
					// told why.
					if herr := ht.userPrompt(ctx, input.input.Text, onEvent); herr != nil {
						if d.hookBlockedSteer(ctx, convID, input, herr, onEvent, true) {
							return herr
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
						if input.record.OwnerChat() {
							ownerSteerFolded = true
							if !confined {
								ownerCarried = true
							}
						}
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
					if name, body, ok := ht.promptHookReminder(ctx); ok {
						if _, err := d.appendHookReminder(ctx, convID, conv, name, body); err != nil {
							return err
						}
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
				if input.input.OwnerChat(origin.Kind) {
					ownerSteerFolded = true
					if !confined {
						ownerCarried = true
					}
				}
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
					onEvent(event.NewSteerRecordEvent(user))
				}
				if name, body, ok := ht.promptHookReminder(ctx); ok {
					if _, err := d.appendHookReminder(ctx, convID, conv, name, body); err != nil {
						return err
					}
				}
			}
		}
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
		}
		// Standing context is canonical room state: the committed head
		// carries every section, and one syncContext pass at the step
		// boundary diffs them all — section changes, removals, the turn's
		// origin, the worker note, pending completions — into a single
		// harness reminder.
		// It belongs to unconfined turns only: a confined contact's replay
		// hides every reminder line, so writing one would move an
		// announced baseline — or spend a completion — its audience never
		// saw; its fresh per-turn prompt already carries the sections its
		// grant allows plus the origin.
		if !dservice.ConfinedWorkspace(ctx) {
			var completions []dservice.Completion
			if d.Completions != nil && (firstBoundary || ownerSteerFolded) {
				pending := d.Completions.PendingCompletions(convID)
				if ownerSteerFolded {
					completions = pending
				} else {
					for _, c := range pending {
						if completionSnapshot[c.Key()] {
							completions = append(completions, c)
						}
					}
				}
			}
			if err := d.syncContext(ctx, convID, conv, driver, origin, completions); err != nil {
				return err
			}
			firstBoundary = false
		}
		author := valueobject.Author{ModelID: model.ID()}
		if prov != nil {
			author.ProviderID = prov.ID()
		}
		before := len(conv.Messages())
		// One durable shadow per provider step (#302): every
		// client-visible transcript event is journaled — synced — before
		// it may publish, so a hard death mid-stream never loses what the
		// owner watched. Each Send attempt gets a child ctx so a journal
		// failure can cut that call promptly; it is a child of the turn
		// ctx, so the parent's cancellation classification is unchanged.
		// The recorder itself spans the step: a retried attempt only runs
		// when nothing durable was journaled, so the journal can only
		// ever hold one attempt's output.
		rs := newReplyStream(d.Convs, convID, author)
		var streamCtx context.Context
		var streamCancel context.CancelFunc
		var parts []entity.MessagePart
		captureEvent := func(ev event.TurnEvent) {
			if !rs.record(streamCtx, ev) {
				streamCancel()
				return
			}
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
			case enum.TurnEventMedia:
				parts = append(parts, entity.NewMediaPart(ev.Media()))
			}
			if onEvent != nil {
				onEvent(ev)
			}
		}
		// Provider call — one attempt plus bounded retries for
		// transient upstream failures (rate limit, 5xx, transport).
		// Retry is safe only before the attempt made anything client-visible
		// durable: once the journal has started, watched output can no longer
		// be discarded and regenerated, so the failure path preserves that
		// partial instead. Before the first durable piece the old anti-
		// duplication rule still stands: the loop persists only the successful
		// attempt, and the client drops a failed pre-output segment when it
		// sees retry_wait. A client cancel, a non-transient status, or a
		// call that already appended a message also ends the retries.
		var added []entity.Message
		var err error
		var canceled bool
		// The cap holds on every wire leg, user attachments included —
		// they enter history uncounted by the tool gate, so a history
		// still over the limit after its fold chance must not send at
		// all rather than leak the excess upstream.
		if limit := model.MaxImages(); limit > 0 && conv.MediaCount(enum.ModalityImage) > limit {
			return apperror.NewCoded(400, codeImageLimit, "image limit", fmt.Errorf(
				"conversation carries %d images but model %q accepts at most %d per request — compact the conversation to seal earlier images",
				conv.MediaCount(enum.ModalityImage), model.ID(), limit))
		}
		offlineBudget := offlineCap
		// sendOnce runs one provider call for the step: fresh stream
		// context and output capture, the cache-clock re-arm, and the
		// usage accounting a clean call earns. The media-refusal probes
		// below reuse it with a model that refuses the probed modalities;
		// the journal-error latch stays with the caller.
		sendOnce := func(m entity.Model) error {
			// Output capture resets per attempt: a retried call rebuilds
			// parts from its own stream, so nothing the failed attempt
			// showed can splice into the answer this one commits.
			parts = nil
			streamCtx, streamCancel = context.WithCancel(ctx)
			// With another member behind it, a hosted model gets a bounded
			// time for its first word (ADR-0028).
			var heard func(error) error
			streamCtx, heard = d.boundFirstWord(streamCtx, streamCancel, prov)
			// The cache lifetime counts from the request's start, so the
			// stamp is taken before the call, not after it returns.
			callStarted := time.Now()
			reply, e := svc.Send(valueobject.WithCallPurpose(streamCtx, enum.CallPurposeTurn), conv, prov, bearerToken, bearerAccountID, m, captureEvent)
			// The stream is over — journal writes already rode their own
			// detached ctx, so the child can die with the call.
			streamCancel()
			e = heard(e)
			// One place records what the attempt answered, beside an error
			// too: a refused or canceled reply was billed all the same.
			conv.ApplyReply(reply)
			// Every attempt re-arms the idle fold's clock: the last call's
			// start plus the cache lifetime it declared is what stays warm.
			endpoint := ""
			if prov != nil {
				endpoint = prov.Endpoint()
			}
			cacheExpiresAt = callStarted.Add(m.PromptCacheLifetime(reply.CacheTTL, endpoint, conv.PromptCacheRejected()))
			added = conv.Messages()[before:]
			if e == nil {
				// A failed attempt counts neither its time nor its tokens. A
				// provider that reports no usage leaves the streamed bytes.
				modelMS += time.Since(callStarted).Milliseconds()
				generated := reply.Usage.OutputTokens()
				if generated <= 0 {
					bytes := 0
					for _, p := range parts {
						bytes += len(p.Text)
					}
					for i := range added {
						if len(parts) == 0 {
							bytes += len(added[i].Content())
						}
						for _, tc := range added[i].ToolCalls() {
							bytes += len(tc.Input())
						}
					}
					generated = bytes / 4
				}
				outputTokens += generated
			}
			return e
		}
		// sendWithRetries runs the bounded transient-retry loop for one
		// model: rate limits, 5xx, and transport failures wait out
		// sendRetryBackoff while the offline wait covers a dead network.
		// It returns the call's error and cancel classification, plus an
		// abort error for the exits that must leave the turn at once —
		// a journal refusal or a dead context — exactly as the inline
		// loop's returns did. The media-refusal probes below reuse it
		// with a model that refuses the probed modalities, so a transient
		// probe failure rides the same retry path.
		sendWithRetries := func(m entity.Model) (err error, canceled bool, abort error) {
			for attempt := 0; ; {
				err = sendOnce(m)
				if rs.err != nil {
					// The journal refused mid-stream: the latch wins over
					// whatever the adapter returned. Any suffix it appended
					// is uncommitted — no domain rollback exists, so it
					// stays in memory only and the storage error ends the
					// turn before AppendMessage, Save, or tool execution.
					// The durable journal prefix remains for startup
					// recovery; it is deliberately not cleared here.
					return nil, false, rs.err
				}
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
				// Only an attempt that produced no durable reply may retry:
				// the client still discards that empty segment on retry_wait.
				// Once output has journaled, the durable shadow already holds
				// what the owner watched, so replaying the call would double it;
				// the failure surfaces with the partial instead. A message the
				// call already appended blocks the retry the same way.
				if !transient || len(added) > 0 || rs.started {
					break
				}
				turn := comboTurnFrom(ctx)
				// A provider that cannot be reached while the host itself is
				// offline is a wait, not a provider failure to burn retries on.
				// Streamed output excludes the probe: once upstream answered,
				// the failure is the provider's even when the network then drops.
				networkFailure := !callError.IsUpstream() && status >= 502 && status <= 504
				dnsFailure := callError.Code() == "dns_timeout" || callError.Code() == "dns_failure"
				if (networkFailure || dnsFailure) && !rs.started && d.Network != nil {
					endpoint := ""
					if prov != nil {
						endpoint = prov.Endpoint()
					}
					online := d.Network.Online(ctx, endpoint)
					if dnsFailure {
						online = d.Network.EndpointResolves(ctx, endpoint)
					}
					if !online && turn.localStandby() {
						// Everything hosted is out of reach, and a member on
						// this computer is not: it answers instead of a wait.
						err = apperror.NewCoded(503, "offline", "no internet connection", err)
						break
					}
					if !online {
						if onEvent != nil {
							onEvent(event.NewStatusEvent(enum.TurnStatusOffline, 0))
						}
						started := time.Now()
						for {
							spent := time.Since(started)
							if ctx.Err() != nil {
								return nil, false, apperror.New(408, "turn canceled", ctx.Err())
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
								return nil, false, apperror.New(408, "turn canceled", ctx.Err())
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
				// A member with others behind it does not wait out a limit or
				// ask a silent provider again; a server error gets one quick
				// second try.
				if d.comboMovesOn(ctx, err) && (attempt > 0 || status < 500 || status == 504 || strings.HasSuffix(callError.Code(), "timeout")) {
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
				// for quiet, not a stalled stream. A retry is a model call too,
				// so the owner's pacing is a floor under it.
				if err := d.pace(ctx, enum.TurnStatusRetryWait, wait, onEvent); err != nil {
					return nil, false, err
				}
				attempt++
			}
			return err, canceled, nil
		}
		err, canceled, abort := sendWithRetries(wireModel)
		if abort != nil {
			return abort
		}
		// A provider that refuses the request over its media answers a
		// client-error status before anything was sent back: resend
		// without one refused modality at a time — newest attachment
		// first — and the send that lands proves what it would not take.
		// The room learns the refusal, so this turn's later steps, the
		// next turn, folds, and keep-alive pings all encode the same
		// placeholders. A probe is a normal send — no backoff — and a
		// transient failure inside one still rides the retry path with
		// the probe model in place.
		if err != nil && !canceled && len(added) == 0 && !rs.started && apperror.ContentRefusalStatus(apperror.As(err).StatusCode()) {
			original := err
			modelID := model.ID()
			for _, set := range mediaProbeSets(conv.ModelReplay(), wireModel) {
				if ctx.Err() != nil || canceled || len(added) > 0 || rs.started {
					break
				}
				probeModel := wireModel.RefusingInput(set)
				perr, pcanceled, pabort := sendWithRetries(probeModel)
				if pabort != nil {
					return pabort
				}
				canceled = pcanceled
				if perr == nil {
					for _, mod := range set {
						conv.RefuseInput(providerID, modelID, mod)
					}
					wireModel = probeModel
					ctx = dservice.WithModelInputs(ctx, wireModel)
					if d.Log != nil {
						d.Log.Info("provider refused media inputs; resending without them",
							"conversation", convID, "provider", providerID, "model", modelID,
							"modalities", set)
					}
					// The learning is room state: persist it now, so a
					// crash before the step commits cannot send the
					// refused media again. Meta carries it; messages
					// are untouched by Save.
					if serr := d.Convs.Save(context.WithoutCancel(ctx), conv); serr != nil {
						return serr
					}
					err = nil
					canceled = false
					break
				}
				err = perr
				// A probe that got anything back — a message appended or
				// the stream opened — or one whose failure is not a
				// content refusal proves nothing about the media: no
				// further set is worth a request.
				if len(added) > 0 || rs.started || !apperror.ContentRefusalStatus(apperror.As(perr).StatusCode()) {
					break
				}
			}
			// Every probe failed the same way the original did — nothing
			// appended, nothing streamed — so the turn surfaces the
			// refusal the original request met, not the last probe's,
			// and learns nothing: the next turn probes again. Any other
			// probe outcome is the error the turn reports.
			if err != nil && !canceled && len(added) == 0 && !rs.started && apperror.ContentRefusalStatus(apperror.As(err).StatusCode()) {
				err = original
			}
		}
		// The last cleanly ended call leaves the request a keep-alive ping
		// may resend; a failed or canceled one leaves nothing worth
		// repeating.
		if err == nil {
			lastRequestMessages = before
			lastRequestTools = conv.Tools()
		} else {
			lastRequestMessages = 0
		}
		// A canceled stream may already have appended the text and
		// reasoning that arrived, plus tool calls whose argument deltas
		// finished. Persist that partial message and mark those calls
		// interrupted instead of dropping the turn from history.
		if err != nil && !canceled && apperror.As(err).StatusCode() == 413 && len(added) == 0 && len(parts) == 0 && !rs.started && canFold() {
			// The provider says overflow even though our estimate
			// disagreed — believe the provider once: compact and retry.
			// The fold-and-retry needs a call that left nothing behind:
			// an appended message or streamed segments mean this attempt
			// is the turn's outcome, and the failure surfaces instead
			// (or becomes the interrupted reply the resume path builds on).
			if err := fold(wireModel); err != nil {
				return err
			}
			continue
		}
		if err != nil && !canceled {
			// A cancel landing mid-body-read can surface as an upstream
			// error from the adapter — normalize before it misroutes. A
			// cancel that lands after the stream but before this
			// classification still owes the journaled partial its
			// commit: storage rides a detached ctx so the dead turn ctx
			// cannot drop what the owner watched.
			if ctx.Err() != nil {
				if rs.started {
					cause := interruptCause(ctx, err)
					if perr := d.persistStreamPartial(context.WithoutCancel(ctx), convID, conv, rs, cause, nil); perr != nil {
						return perr
					}
				}
				return apperror.New(408, "turn canceled", ctx.Err())
			}
			// The failed call committed nothing, but the owner already
			// watched its stream in. The journal holds that output as an
			// interrupted reply — stable id, honest call stamps — so the
			// failure does not erase it, and a Retry (turn.resume)
			// continues from it instead of regenerating from scratch.
			if len(added) == 0 && rs.started {
				cause := interruptCause(ctx, err)
				if perr := d.persistStreamPartial(ctx, convID, conv, rs, cause, nil); perr != nil {
					return perr
				}
			}
			if d.comboMovesOn(ctx, err) {
				// The turn is not over: the next member goes on with it.
				_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
				return err
			}
			if conv.Terminal() != "interrupted" {
				failConversation(conv, err)
				_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
			}
			return err
		}
		if canceled && len(added) == 0 {
			if ctx.Err() != nil {
				// The reply the owner watched stream is still history:
				// keep it as an interrupted message before the turn
				// reports the cancel, sealed with the cause that cut
				// it. A restart that erased the partial would make the
				// owner's last screen a lie.
				cause := interruptCause(ctx, err)
				jctx := context.WithoutCancel(ctx)
				if rs.started {
					if perr := d.persistStreamPartial(jctx, convID, conv, rs, cause, nil); perr != nil {
						return perr
					}
				} else {
					conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
					_ = d.Convs.Save(jctx, conv)
				}
				return apperror.New(408, "turn canceled", ctx.Err())
			}
			// The adapter surfaced the cancel itself — a non-upstream
			// 408 — while the turn ctx still lives. Same graceful-cancel
			// outcome: the journaled partial commits, then the error.
			if rs.started {
				cause := interruptCause(ctx, err)
				if perr := d.persistStreamPartial(ctx, convID, conv, rs, cause, nil); perr != nil {
					return perr
				}
			}
			return err
		}
		// The port contract is one assistant append per call — verify it
		// instead of trusting conv.Last(), so a misbehaving adapter can't
		// duplicate the user line or silently drop output.
		if len(added) == 0 {
			adapterErr := apperror.New(500, "adapter produced no message", fmt.Errorf("service appended 0 messages"))
			if rs.started {
				// The owner watched a reply stream in but the adapter
				// committed nothing — the journal's ordered partial is
				// still history; keep it, then fail the turn honestly.
				if perr := d.persistStreamPartial(ctx, convID, conv, rs, interruptCause(ctx, adapterErr), adapterErr); perr != nil {
					return perr
				}
			}
			return adapterErr
		}
		if len(parts) > 0 {
			conv.Last().SetParts(parts)
		}
		for i := range added {
			if added[i].Role() == enum.RoleAssistant {
				added[i].SetAuthor(author)
			}
		}
		// The owner's Stop hooks run when the model has finished with no call
		// left, before the reply is recorded as the turn's last (ADR-0023
		// §6). A block sends the reason back and the turn goes on; the owner
		// pressing stop while the hooks run kills them and commits the
		// finished reply as the completed turn's answer.
		stopBlocked, stopCanceled, stopReason := false, false, ""
		if err == nil && !canceled && ctx.Err() == nil {
			if reply := conv.Last(); reply != nil && reply.Role() == enum.RoleAssistant &&
				len(pendingCalls(*reply)) == 0 && reply.FinishReason() != enum.FinishReasonToolCalls {
				if ht := hookTurnFrom(ctx); ht != nil && !dservice.ConfinedWorkspace(ctx) {
					decision, applied := ht.stop(ctx, reply.Content(), step < ccfg.MaxTurnStep-1, onEvent)
					if ctx.Err() != nil {
						stopCanceled = true
					} else if applied {
						stopBlocked, stopReason = true, decision.Reason()
					}
				}
			}
		}
		persistCtx := ctx
		if stopCanceled {
			// The model had already finished; the owner stopped the hooks,
			// not the reply. It commits as the turn's answer.
			persistCtx = context.WithoutCancel(ctx)
			conv.Complete(ownerCarried)
		} else if canceled || ctx.Err() != nil {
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
		} else if stopBlocked {
			// A Stop hook asked the model to keep going: the reply is not the
			// turn's last, so it carries no measurement and the room is not
			// finished yet.
			conv.SetTerminal("running")
		} else {
			conv.Complete(ownerCarried)
		}
		// The step's reply — its last assistant append — adopts the
		// journal's reserved id through the recorder, so the canonical
		// commit reconciles by identity. Every other appended message
		// keeps the ordinary path; the id is never stamped twice.
		stampIdx := -1
		for i := range added {
			if added[i].Role() == enum.RoleAssistant {
				stampIdx = i
			}
		}
		for i := range added {
			if i == stampIdx {
				// Only the reply that closed a completed turn carries the
				// turn's measurement — an interrupted or failed turn, and a
				// step that still owes tool output, records none.
				if conv.Terminal() == "completed" && len(pendingCalls(added[stampIdx])) == 0 {
					stampNoReply(ctx, origin, &added[i])
					added[i].SetTurnStats(valueobject.NewTurnStats(time.Since(turnStart), outputTokens, modelMS))
				}
				if err := rs.persist(persistCtx, &added[i]); err != nil {
					return err
				}
				continue
			}
			if _, err := d.Convs.AppendMessage(persistCtx, convID, added[i]); err != nil {
				return err
			}
		}
		// Meta (usage counters) travels with each step — a crash mid-loop
		// leaves messages and accounting consistent.
		if err := d.Convs.Save(persistCtx, conv); err != nil {
			return err
		}
		// Canonical commit landed — the journal's work is done until the
		// next step's recorder begins a new one. This runs before any
		// tool execution, compaction, or next step.
		if err := rs.clear(persistCtx); err != nil {
			return err
		}
		if stopCanceled {
			// The finished reply is committed as the turn's answer; the stop
			// that arrived while the Stop hooks ran ends nothing else.
			return nil
		}
		if canceled || ctx.Err() != nil {
			// The partial reply is already persisted. A canceled caller
			// must not read success or continue into tool execution.
			if ctx.Err() != nil {
				return apperror.New(408, "turn canceled", ctx.Err())
			}
			return err
		}
		if stopBlocked {
			// The Stop hook's reason goes back as the turn's one reminder,
			// and the next step calls the model again (ADR-0023 §6). The
			// end-of-turn media fold waits for a real end.
			if _, err := d.appendHookReminder(persistCtx, convID, conv, "hook:Stop", hookStopBody(stopReason)); err != nil {
				return err
			}
			continue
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
				if !d.comboMovesOn(ctx, err) {
					failConversation(conv, err)
				}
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
		// The step's tool-hook texts land as one reminder after its results,
		// before the next model call (ADR-0023 §6, §7).
		if perr := d.flushToolHookNote(ctx, convID, conv, hookTurnFrom(ctx)); perr != nil {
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
	// A new attempt supersedes what held the room, whichever runtime runs it.
	ClearAgentHold(conv.ID())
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
	if d.comboMovesOn(ctx, err) {
		return
	}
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

// roomOutcome is the settled outcome triple captured at one moment —
// settlePreflightOutcome compares it across a job to tell a turn that
// recorded its own verdict from a preflight refusal that recorded none.
type roomOutcome struct {
	terminal     string
	failure      valueobject.TurnFailure
	hasFailure   bool
	interruption valueobject.TurnInterruption
	hasInterrupt bool
}

func outcomeOf(conv *aggregate.Conversation) roomOutcome {
	o := roomOutcome{terminal: conv.Terminal()}
	o.failure, o.hasFailure = conv.Failure()
	o.interruption, o.hasInterrupt = conv.Interruption()
	return o
}

// same reports whether the room still carries exactly the captured
// outcome — a turn that ran rewrites the triple, so an unchanged read
// means no turn settled during the job.
func (o roomOutcome) same(conv *aggregate.Conversation) bool {
	f, fok := conv.Failure()
	i, iok := conv.Interruption()
	return o.terminal == conv.Terminal() && o.hasFailure == fok && (!fok || o.failure == f) &&
		o.hasInterrupt == iok && (!iok || o.interruption == i)
}

// settlePreflightOutcome records the failure outcome an accepted turn
// owes the room when it dies before any turn started — a runtime,
// environment, or provider refusal carrying a public 4xx/5xx. The
// completion wake gate reads the durable outcome, so an unrecorded
// refusal would let a wake spend a turn nobody asked for. skip covers a
// turn that already settled its own outcome and a prompt the owner's
// hooks deliberately refused; cancellations and non-public errors record
// nothing. A refused contact sender is not the room's failure at all —
// the send's acceptance defer recalls that sender's record — and no
// preflight failure bulk-holds the room's other waiting inputs: the
// failed head is the send defer's to settle.
func (d Deps) settlePreflightOutcome(ctx context.Context, conv *aggregate.Conversation, err error, skip bool) {
	if err == nil || skip || conv == nil {
		return
	}
	if interruptedTurn(err) || ctx.Err() != nil {
		return
	}
	if apperror.As(err).Code() == appcontact.CodeSenderRefused {
		return
	}
	if status := apperror.As(err).StatusCode(); status < 400 || status > 599 {
		return
	}
	failConversation(conv, err)
	_ = d.Convs.SaveOutcome(context.WithoutCancel(ctx), conv)
}

// holdInputsForOutcome holds the room generation's waiting inputs when the
// turn's settled outcome is failed or interrupted by the owner — never on
// restart, transient, no-answer, or caller-gone interruptions, which
// ADR-0005's continuation owns. A storage failure only logs: the turn's
// own outcome is already honest, and the next idle's hold evaluation still
// applies.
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
	// A permitted channel turn's file tools may read the room's own
	// uploads through this reader; every other turn gets nil and the
	// ordinary path policy. It is bound per tool execution below, never
	// on the turn's context.
	roomReader := d.roomAttachmentReader(ctx, conv)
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
		//
		// The call's streamed preview is journaled before it may
		// publish (#302): a hard death mid-tool leaves recoverable
		// evidence on this message's pending call instead of a blank
		// row. One recorder and one execution child context per call;
		// pmu serializes the recorder, the streamed-prefix bookkeeping,
		// and publication so executor callbacks stay ordered and never
		// touch the aggregate. The parent ctx still owns outcome
		// classification — only the storage latch reads tr.err.
		tr := newToolReplyStream(d.Convs, convID, *last, call.ID())
		execCtx, execCancel := context.WithCancel(ctx)
		// What the call settled on, for the PostToolUse hooks that run
		// after its result is recorded and published (ADR-0023 §6): the
		// recorded output and whether the call failed, plus the tool that
		// ran. It stays unset for a call no executor ran (a harness-owned
		// call, a refusal), and names an mcp_call wrapper's target.
		var settledOut string
		var settledFailed bool
		var ranTool hookTarget
		var pmu sync.Mutex
		err := func() (retErr error) {
			defer func() {
				pmu.Lock()
				if tr.err != nil {
					retErr = tr.err
				}
				pmu.Unlock()
			}()
			var out string
			failed := false
			spilled := false
			var outAtts []valueobject.Attachment
			// A call naming a deferred built-in member whose family the
			// room has not activated is the activation itself: the family
			// joins the room's set and persists, the arguments validate
			// against the member's own schema, and a valid call rebuilds
			// the tool set so the normal dispatch below runs it. A
			// refused validation is the call's own result — nothing
			// executes.
			var directInvalid string
			if fam := deferredFamily(call.Name(), conv.Role()); fam != "" && !slices.Contains(conv.ToolFamilies(), fam) {
				if schema, ok := builtinMemberSchema(call.Name(), driver); ok && roomAdmitsTool(conv, schema, d.FusionHasCritic(ctx, conv)) && restrictedToolAllowed(ctx, schema) {
					if added := conv.ActivateToolFamilies(fam); len(added) > 0 {
						if err := d.Convs.Save(context.WithoutCancel(ctx), conv); err != nil {
							return err
						}
					}
					if verr := schema.ValidateArguments(json.RawMessage(call.Input())); verr != nil {
						directInvalid = fmt.Sprintf("error: invalid %s input: %v", call.Name(), verr)
					} else {
						conv.SetTools(roomToolSchemas(ctx, conv, driver, d.SummaryTool, d.FusionHasCritic(ctx, conv)).wire)
					}
				}
			}
			permitted := false
			var callSchema valueobject.ToolSchema
			for _, s := range conv.Tools() {
				if s.Name() == call.Name() && s.CallableByAgent() && restrictedToolAllowed(ctx, s) {
					permitted = true
					callSchema = s
					break
				}
			}
			// Live chunks flow to the frontend scoped by call id. On a
			// healthy finish they remain a preview and only the Execute
			// result lands in canonical output; the journal is crash
			// evidence, not a second result. What the client already saw
			// is kept as a bounded head, so the settled tail can be sent
			// as the rest instead of a second copy — and a command that
			// streams a hundred megabytes does not sit in this turn's
			// memory twice.
			emitted := false
			streamedOver := false
			var streamed strings.Builder
			emit := func(chunk string) {
				pmu.Lock()
				defer pmu.Unlock()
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
				if onEvent == nil {
					return
				}
				ev := event.NewToolOutputEvent(call, chunk)
				// The preview is durable before it may publish: with no
				// subscriber there is nothing to journal, an empty
				// chunk carries nothing, and a journal refusal
				// suppresses this chunk and every later one while
				// cutting the executor's own context.
				if chunk != "" && !tr.record(execCtx, ev) {
					execCancel()
					return
				}
				onEvent(ev)
			}
			tool, registered := driver.Tool(call.Name())
			// The registered executor's own schema is the last word: an
			// extra MCP tool hot-swapped after the turn's catalog was
			// filtered still answers to its server's grant.
			execDenied := registered && !restrictedToolAllowed(ctx, tool.Schema())
			// The arguments answer to the same schema the room declared —
			// checked only for a call the policy gate already admitted, so
			// a refused name leaks no schema detail. A malformed call is
			// its own failed result recorded before the guard is ever
			// consulted: a sensitive call with bad arguments never spends
			// a guard round on input that cannot run.
			var invalidArgs string
			if permitted && !execDenied {
				if verr := callSchema.ValidateArguments(json.RawMessage(call.Input())); verr != nil {
					invalidArgs = fmt.Sprintf("error: invalid %s input: %v", call.Name(), verr)
				}
			}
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
			if permitted && !execDenied && invalidArgs == "" {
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
			case directInvalid != "":
				// The direct-call branch already ran the family
				// activation; a schema refusal is the call's result.
				out, failed = directInvalid, true
			case !permitted || execDenied:
				out, failed = "error: tool not permitted", true
			case summaryName != "" && call.Name() == summaryName:
				// Offered on the wire so the fold's request is
				// byte-identical to the turn's, but only the fold
				// executes it — the refusal is the call's result,
				// whatever its arguments.
				out, failed = "error: the summary tool is only available during compaction", true
			case invalidArgs != "":
				out, failed = invalidArgs, true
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
				out, outAtts, failed, ranTool, aerr = d.mcpCall(execCtx, driver, call, emit, onEvent, origin)
				if aerr != nil {
					return aerr
				}
			case call.Name() == toolLoadTool:
				// Harness-owned family loader: activates the room's
				// deferred built-in families on the aggregate — never
				// an executor.
				var aerr error
				out, failed, aerr = d.toolLoad(ctx, convID, conv, driver, call)
				if aerr != nil {
					return aerr
				}
				if !failed {
					// A successful load may have grown the active set:
					// rebuild the room's call surface so the next
					// provider request of this same turn carries the
					// new declarations — the same roomToolSchemas the
					// turn's first build and the fold use, so tools[]
					// stays a pure function of (policy, active set).
					conv.SetTools(roomToolSchemas(ctx, conv, driver, d.SummaryTool, d.FusionHasCritic(ctx, conv)).wire)
				}
			case !registered:
				out, failed = "error: unknown tool "+call.Name(), true
			default:
				// The owner's PreToolUse hooks run after the policy, the
				// argument check, and the guard, and before an approval is
				// asked or anything executes (ADR-0023 §6). A block is the
				// call's own failed result, as a guard denial is, and the
				// turn goes on.
				if ht := hookTurnFrom(ctx); ht != nil {
					decision := ht.toolPre(ctx, call.Name(), call.Input(), call.ID(), onEvent)
					// A stop that landed while the hooks ran left them
					// without an answer: the tool must not run on it.
					if ctx.Err() != nil {
						return apperror.New(408, "turn canceled", ctx.Err())
					}
					if decision.Block {
						out, failed = hookPreBlockedText(decision.Reason()), true
						break
					}
				}
				// The computer-use server's tools answer to their own
				// gates — owner-rooms access, then the owner's approval —
				// before the seam deadline and executor run; a refused
				// call records the gate's text instead.
				gateOut, gateFailed, proceed, gateErr := d.computerGate(ctx, onEvent, origin, tool.Schema(), call.ID(), call.Input())
				if gateErr != nil {
					return gateErr
				}
				if !proceed {
					out, failed = gateOut, gateFailed
					break
				}
				// The seam deadline caps any tool this turn runs but the
				// one wait the domain exempts — a call that hits it is
				// recorded as its own timed-out outcome and the turn
				// continues; only the parent ctx dying takes the cancel
				// path below.
				deadlineCtx, deadlineStop := execCtx, context.CancelFunc(func() {})
				if !dservice.Unbounded(call.Name()) {
					deadlineCtx, deadlineStop = context.WithTimeout(execCtx, toolCallDeadline)
				}
				// A command the owner can stop by itself says so the moment it
				// runs; the stop ends the call, never the turn.
				if dservice.StoppableByOwner(call.Name()) && d.RunningCalls != nil {
					callCtx, done := d.RunningCalls.start(deadlineCtx, convID, call.ID())
					stop := deadlineStop
					deadlineCtx, deadlineStop = callCtx, func() { done(); stop() }
					if onEvent != nil {
						onEvent(event.NewToolStartedEvent(call))
					}
				}
				// The page watch learns a call began before it runs — a
				// long call can print nothing, and its server still counts.
				if w := agentPageWatchFrom(ctx); w != nil {
					w.Started()
				}
				// The recover boundary for a tool's own bug: a panic becomes
				// the call's failed result — the model reads an honest error
				// and the turn continues — while the stack goes to the log,
				// never into the output the owner and model see.
				res, err := func() (res dservice.ToolResult, err error) {
					defer func() {
						if r := recover(); r != nil {
							serverlog.ReportPanic("job.Deps.finishPending", r)
							log := d.Log
							if log == nil {
								log = slog.Default()
							}
							log.Error("tool panicked", "conversation", convID, "tool", call.Name(), "panic", r, "stack", string(debug.Stack()))
							err = apperror.New(500, "the tool hit an internal bug (panic); the stack trace is in the server log", fmt.Errorf("panic: %v", r))
						}
					}()
					callCtx := deadlineCtx
					if roomReader != nil {
						callCtx = dservice.WithRoomAttachmentReader(callCtx, roomReader)
					}
					return tool.Execute(callCtx, call, emit)
				}()
				deadlineStop()
				ranTool = hookTarget{Name: call.Name(), Input: call.Input()}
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
			// Every preview write is complete now. A journal refusal at
			// any point — including the settled tail emitted above — is
			// the call's outcome before canonical settlement: the result
			// never settles canonical, the terminal event never publishes,
			// and the durable prefix stays for boot recovery.
			pmu.Lock()
			jerr := tr.err
			pmu.Unlock()
			if jerr != nil {
				return jerr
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
			for _, tc := range last.ToolCalls() {
				if tc.ID() == call.ID() {
					// Canonical patch first: the recorded result is
					// history before the terminal event may claim it
					// settled — and the event publishes only after the
					// journal cleared, so a client never sees a settled
					// row whose preview evidence could still be lost. A
					// ctx that died between the in-memory record and
					// this patch must not drop it: the write rides
					// detached, and persistInterrupted skips calls
					// that HasOutput.
					if uerr := d.Convs.UpdateToolCallOutput(context.WithoutCancel(ctx), convID, tc); uerr != nil {
						return uerr
					}
					pmu.Lock()
					jerr := tr.err
					pmu.Unlock()
					if jerr != nil {
						return jerr
					}
					if cerr := tr.clear(context.WithoutCancel(ctx)); cerr != nil {
						return cerr
					}
					if onEvent != nil {
						onEvent(event.NewToolResultEvent(call, failed))
					}
					settledOut, settledFailed = out, failed
					return nil
				}
			}
			return apperror.New(500, "tool output lost", fmt.Errorf("call %s vanished after update", call.ID()))
		}()
		execCancel()
		if err != nil {
			pmu.Lock()
			jerr := tr.err
			pmu.Unlock()
			if jerr != nil {
				// The storage latch is the call's outcome — it must
				// never be masked by the shared ctx.Err() branches,
				// and no later pending call may execute.
				failConversation(conv, jerr)
				_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
				return hitMediaLimit, jerr
			}
			if ctx.Err() != nil {
				// A cancel inside the executor with a started journal
				// owes the preview its evidence: patch the canonical
				// call from the journal and reflect it on the
				// in-memory message before persistInterrupted would
				// stamp this call with a blank marker over it.
				pmu.Lock()
				started := tr.started
				pmu.Unlock()
				if started {
					if perr := d.preserveToolPreview(ctx, convID, last, call.ID(), tr); perr != nil {
						failConversation(conv, perr)
						_ = d.Convs.Save(context.WithoutCancel(ctx), conv)
						return hitMediaLimit, perr
					}
				}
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
		// The page watcher reads every tool result's text — a local server
		// the call just started is what it looks for.
		if w := agentPageWatchFrom(ctx); w != nil {
			w.Report(settledOut)
		}
		// The owner's PostToolUse hooks run after a call that succeeded,
		// after its result is recorded and published (ADR-0023 §6). They
		// cannot undo the call: a block's reason and any context wait for
		// the one reminder the step appends before the next model call.
		if ranTool.Name != "" && !settledFailed {
			if ht := hookTurnFrom(ctx); ht != nil {
				ht.toolPost(ctx, ranTool.Name, ranTool.Input, call.ID(), settledOut, onEvent)
			}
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
	// The room's project rides the context for the local-models-only gate:
	// every caller — turn, fold, generate — resolves through here, so the
	// declaration is bound once. A first turn resolves before the send job
	// persists the room, so the aggregate's own project binds beside the
	// id for the gate's stored read to union with. A call with no room
	// declares nothing: the caller that knows its content is none says so
	// itself, and anything else is refused as undeclared while a project
	// is switched on.
	if convID != "" {
		ctx = dservice.WithConversationID(ctx, convID)
		ctx = dservice.WithRoomProject(ctx, conv.ProjectID())
	}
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
	// The gate refuses here — after the pair is known, before credentials
	// resolve and before the adapter is touched — so a switched-on room
	// never sends its content to a cloud pair, and the wrapped adapter's
	// own check stays as the backstop for paths that skip this one.
	if d.LocalGate != nil {
		if err := d.LocalGate.Admit(ctx, prov, m); err != nil {
			return nil, model, nil, err
		}
	}
	return prov, m, svc, nil
}

// interruptCause classifies why a turn was cut, for the room's stored
// interruption record and the partial reply's marker. The context's cause
// names a deliberate stop — a restart, the owner's Stop — while a live
// context that still failed means the stream itself broke, unless the
// failure is the reply contract refusing a settled reply with no
// deliverable answer: that is no-answer, not a broken stream. Every seal
// site that records "interrupted" goes through here so the persisted
// cause and the message marker can never disagree.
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
		// The context lived but the call failed. A reply the contract
		// refused for carrying no deliverable answer settled — nothing
		// broke — so it is not the transport failure transient names;
		// every other error is a stream that failed.
		if apperror.As(err).Code() == coretext.ErrCodeNoAnswer {
			return enum.InterruptCauseNoAnswer
		}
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

// persistStreamPartial commits the step journal's interrupted projection
// as the turn's canonical partial reply: the message keeps the head's
// reserved id, author, and start time with every journaled call closed
// honestly, appended on the turn owner beside the recorded outcome —
// interruption by default, failure when the caller passes one (the
// adapter-contract violation). Persisted through the recorder so the
// idempotent commit reconciles by identity, saved, then the journal
// clears: canonical first, evidence second. A journal that projects to
// nothing reports ok inside readInterruptedReply and this is a no-op.
func (d Deps) persistStreamPartial(ctx context.Context, convID string, conv *aggregate.Conversation, rs *replyStream, cause enum.InterruptCause, fail error) error {
	partial, ok, err := readInterruptedReply(ctx, d.Convs, convID, cause)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	conv.Append(partial)
	if fail != nil {
		failConversation(conv, fail)
	} else {
		conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
	}
	if err := rs.persist(ctx, &partial); err != nil {
		return err
	}
	if err := d.Convs.Save(ctx, conv); err != nil {
		return err
	}
	return rs.clear(ctx)
}

// persistInterrupted writes the interrupted marker for calls that are
// already in history with an empty output — a stop during execution.
// The turn ctx is dead by definition here (its cancel is the stop), so
// the writes ride a detached ctx — cancellation must not take the
// cleanup down with it.
func (d Deps) persistInterrupted(ctx context.Context, convID string, msg *entity.Message) error {
	if msg == nil {
		return nil
	}
	pending := pendingCalls(*msg)
	if err := stampInterrupted(ctx, msg); err != nil {
		return err
	}
	// Storage must outlive the cancel that made this stamp; the marker above
	// reads the live cause first because WithoutCancel erases it by design.
	ctx = context.WithoutCancel(ctx)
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

// preserveToolPreview commits a canceled call's journaled preview as its
// canonical failed evidence before the turn's cancel stamping runs:
// recoverToolStream patches the stored call, the in-memory message
// reflects the returned call so persistInterrupted skips it, and the
// journal clears only after the patch landed. A storage failure here is
// the caller's to surface — the journal stays for boot recovery.
func (d Deps) preserveToolPreview(ctx context.Context, convID string, last *entity.Message, callID string, tr *replyStream) error {
	jctx := context.WithoutCancel(ctx)
	head, pieces, err := d.Convs.ReadReplyStream(jctx, convID)
	if err != nil {
		return err
	}
	if len(pieces) == 0 {
		return tr.clear(jctx)
	}
	call, err := recoverToolStream(jctx, d.Convs, convID, head, pieces, interruptCause(ctx, nil))
	if err != nil {
		return err
	}
	if err := last.SetToolOutput(callID, call.Output()); err != nil {
		return err
	}
	if err := last.SetToolFailed(callID, call.Failed()); err != nil {
		return err
	}
	return tr.clear(jctx)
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
