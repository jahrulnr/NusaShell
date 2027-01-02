package job

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jahrulnr/nusashell/application/transcript"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// runAgentTurn hands the user's message to the room's external agent. The
// agent runs its own tool loop; this turn persists what it produced, routes
// its permission requests through the agent's policy and the owner, and
// tries mid-turn steering; what the agent cannot take becomes a follow-up
// prompt after the current prompt yields at its next safe point or ends.
func (d Deps) runAgentTurn(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, input entity.Message, onEvent event.TurnEventHandler, steers *SteeringInput, origin valueobject.TurnOrigin, model string) error {
	return d.runAgentTurnMode(ctx, convID, conv, driver, input, onEvent, steers, origin, model, false)
}

// agentRoomFolders resolves the room stores this agent turn may read. The
// owner room is first; an ACP fusion lead's prepared or active sidekick
// follows, so its first handoff is already inside the lead session's roots.
func (d Deps) agentRoomFolders(ctx context.Context, conv *aggregate.Conversation) ([]string, error) {
	if d.Convs == nil {
		return nil, nil
	}
	ids := []string{conv.ID()}
	prepared, err := d.prepareSides(ctx, conv)
	if err != nil {
		return nil, err
	}
	ids = append(ids, prepared...)
	folders := make([]string, 0, len(ids))
	for _, id := range ids {
		folder, err := d.Convs.RoomFolder(ctx, id)
		if err != nil {
			return nil, err
		}
		folders = append(folders, folder)
	}
	return folders, nil
}

// mergeRoomFolders folds room stores into the turn's extra folders. Cleaning
// is the identity rule, first occurrence wins, and the working directory is
// never repeated as an extra root.
func mergeRoomFolders(extra, roomFolders []string, cwd string) []string {
	seen := map[string]bool{filepath.Clean(cwd): true}
	out := make([]string, 0, len(extra)+len(roomFolders))
	for _, folder := range append(append([]string{}, extra...), roomFolders...) {
		clean := filepath.Clean(folder)
		if clean == "." || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

// runAgentTurnMode is the agent turn. follow runs it for a run the room's
// agent started on its own — a background task it launched finished and it
// woke itself: there is no input, so no user line, no steering, no contact
// or always-ask context, and no model pick to normalize or retry.
func (d Deps) runAgentTurnMode(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, input entity.Message, onEvent event.TurnEventHandler, steers *SteeringInput, origin valueobject.TurnOrigin, model string, follow bool) (err error) {
	if d.Agents == nil || d.AgentRuntime == nil {
		return apperror.New(503, "agent runtime unavailable", nil)
	}
	agent, err := d.Agents.Load(ctx, conv.AgentID())
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return apperror.NewCoded(400, "agent_unavailable", "conversation agent unavailable", err)
		}
		return err
	}
	if err := d.reconcileFusion(ctx, conv); err != nil {
		return err
	}
	// A follow attaches to the session the room already runs: the persona,
	// project instructions, contact brief, side picks, and MCP servers a
	// prompt would send are the session's own, not this turn's to restate.
	var persona, projectInstructions, fusionSides string
	if !follow {
		var perr error
		persona, perr = d.RoomPersona(ctx, conv)
		if perr != nil {
			return perr
		}
		projectInstructions, perr = d.ProjectInstructions(ctx, conv)
		if perr != nil {
			return perr
		}
		fusionSides, perr = d.SideNotes(ctx, conv)
		if perr != nil {
			return perr
		}
	}
	// A channel contact's register brief (ADR-0015 §3) rides the prompt as
	// standing context; in a group, the sender's own brief also rides
	// their line. Both are request-time renderings on copies — the stored
	// input keeps neither.
	contactBrief := ""
	if !follow {
		if brief, ok := dservice.ContactBriefFrom(ctx); ok {
			contactBrief = brief.Standing()
			if brief.Group && d.Contacts != nil {
				if chat := input.Chat(); chat.Actor != nil && len(chat.Actor.Identities) > 0 {
					notes, serr := d.Contacts.SpeakerBriefs(ctx, chat.Actor.Identities)
					if serr != nil {
						return serr
					}
					for _, id := range chat.Actor.Identities {
						if note, ok := notes[id.Channel+"|"+id.ExternalID]; ok && note.Brief != "" {
							chat.SpeakerBrief = note.Brief
							input.SetChat(chat)
							break
						}
					}
				}
			}
		}
	}
	// A room that runs a fusion side takes the side's session options; its own
	// picks are not applied. A follow sends no options — the live session
	// already holds them.
	var picks valueobject.ConfigSelections
	if !follow {
		side, hasSide, err := d.RoomSide(ctx, conv)
		if err != nil {
			return err
		}
		picks = conv.AgentOptions()
		if hasSide {
			picks = side.Options()
		}
	}
	// A channel contact's turn runs under the rules admission bound: the
	// approval callback answers from them before the agent's own policy,
	// stored rules, or the owner broker ever see the request.
	rules, scoped := dservice.ContactAccessFrom(ctx)
	restricted := scoped && !rules.Unrestricted()
	if restricted {
		// An ACP agent runs its own tools unseen: the reply checkpoint
		// reads this turn's sensitivity as unknown unless a checked
		// action already marked it touched (ADR-0015 §4).
		if scope := guardScopeFrom(ctx); scope != nil {
			scope.markUnknown()
		}
	}
	// The replay view is per-turn state: refresh it every agent run so a
	// scoped turn's filter never leaks into the owner's next turn and an
	// owner-memory grant restores full replay.
	conv.SetToolReplayFilter(contactReplayFilter(ctx, driver))
	conv.SetMessageReplayFilter(contactMessageFilter(ctx))
	var extra []string
	if !follow {
		if scoped {
			// Admission already resolved and authorized the project's folders;
			// re-running applyProject mid-turn could move the room's binding.
			extra = dservice.ExtraFolders(ctx)
		} else {
			var err error
			extra, err = d.applyProject(ctx, conv)
			if err != nil {
				return err
			}
		}
	}
	var roomFolders []string
	var learned dservice.LearnedSkills
	if !follow && !scoped && !restricted {
		var err error
		roomFolders, err = d.agentRoomFolders(ctx, conv)
		if err != nil {
			return err
		}
		learned, err = d.learnedSkills(ctx, conv, driver)
		if err != nil {
			return err
		}
	}
	dir := TurnWorkspace(conv, driver)
	// The hooks run from one snapshot per turn (ADR-0023 §2, §8, §9):
	// send and edit bind it before the prompt is judged; a resume or the
	// guard's replacement round arrives without one and binds it here. The
	// room's live turn is registered so a relayed MCP call reaches the same
	// snapshot from the relay's own goroutine.
	machine := ""
	if driver != nil {
		machine = driver.Machine()
	}
	ctx = d.bindHooks(ctx, convID, cmp.Or(strings.TrimSpace(model), conv.ModelID()), dir, machine)
	ht := hookTurnFrom(ctx)
	d.HookRooms.setLive(convID, ht)
	defer func() {
		d.HookRooms.clearLive(convID, ht)
		// What this turn added and never got to send waits for the room's
		// next prompt; a confined turn drops it (ADR-0023 §8).
		pending := ht.takePendingReminders()
		if !dservice.ConfinedWorkspace(ctx) {
			d.HookRooms.hold(convID, pending)
		}
	}()
	// The agent's turn marks its run for the page watch's agent-held-port
	// rule, and a qualifying room's watch starts with the same baseline
	// rule provider turns use; it ends with the turn, its tail still
	// catching a server that began listening late.
	if d.AgentPages != nil {
		defer d.AgentPages.NoteAgentRun(conv.AgentID(), convID)()
	}
	ctx, pageWatch := d.startAgentPageWatch(ctx, convID, conv, driver, origin, conv.AgentID())
	defer d.finishAgentPageWatch(convID, conv, pageWatch)
	// relayedTool reports whether a tool name belongs to a server NusaShell
	// relays: those calls come back through the relay, which runs the owner's
	// tool hooks itself (ADR-0023 §8). A follow run knows the names from the
	// room registry, which keeps them from the last prompt.
	relayedTool := func(name string) bool {
		rest, ok := strings.CutPrefix(name, "mcp__")
		if !ok {
			return false
		}
		for _, srv := range d.HookRooms.relayNames(convID) {
			if tail, cut := strings.CutPrefix(rest, srv+"__"); cut && tail != "" {
				return true
			}
		}
		return false
	}
	extra = mergeRoomFolders(extra, roomFolders, dir)
	if learned.Dir != "" {
		extra = mergeRoomFolders(extra, []string{learned.Dir}, dir)
	}
	roots := append([]string{dir}, extra...)
	// The room's identity rides the context for the local-models-only
	// gate, as runTurn binds it for provider turns: the agent runtime's
	// Prompt/Follow admit reads the room's project through it, and the
	// aggregate's own project covers a room not yet persisted.
	ctx = dservice.WithConversationID(ctx, convID)
	ctx = dservice.WithRoomProject(ctx, conv.ProjectID())
	// The runtime calls back from its own goroutines; subscribers expect
	// one ordered stream. The callback only records the events that would
	// write the room — usage, the agent's context report, its title — and
	// forwards every event; the aggregate's one writer, this goroutine,
	// replays the list when Prompt returns. lastUpdate is the last agent
	// update's stamp. While it stays zero the prompt has produced nothing,
	// which is the only stretch a rate limit may retry.
	var mu sync.Mutex
	var lastUpdate int64
	var rateAttempts int
	var reports turnReports
	// stream is the running Prompt/Follow attempt's durable shadow (#302),
	// nil between attempts. While it is set, emit journals every durable
	// transcript event before it may publish — the runtime's stream and
	// the broker callbacks (approvals, elicitations, steer folds) share
	// this one path, so a resolution the owner watches land mid-prompt is
	// durable first. streamCancel cuts only the attempt's context, never
	// the turn's.
	var stream *replyStream
	var streamCtx context.Context
	var streamCancel context.CancelFunc
	// toolHooks tracks the PostToolUse runs for the tools the agent ran itself
	// (ADR-0023 §8): each runs on its own goroutine, never on the event path
	// and never under the turn's mutex, and what it answers is dropped — only
	// each hook's last-run record is left for the owner. The turn waits for
	// them before its Stop hooks run and before it returns.
	var toolHooks sync.WaitGroup
	defer toolHooks.Wait()
	scheduleToolPost := func(tc entity.ToolCall) {
		if ht == nil || relayedTool(tc.Name()) {
			return
		}
		toolHooks.Go(func() {
			ht.toolPostEventFor(ctx, tc.Name(), hookToolInput(tc.Input(), nil), tc.ID(), tc.Output(), nil)
		})
	}
	// emitLocked is the mutex-held body every callback shares: record the
	// events that would write the room, track the last update stamp, then
	// publish.
	emitLocked := func(ev event.TurnEvent) {
		reports.record(ev)
		switch ev.Kind() {
		case enum.TurnEventClock:
			if ev.LastUpdateAt() > 0 {
				lastUpdate = ev.LastUpdateAt()
			}
		case enum.TurnEventToolCall:
			// The call's start is what lets the page watch scan: a long
			// call may print nothing before its server is up.
			if w := agentPageWatchFrom(ctx); w != nil {
				w.Started()
			}
		case enum.TurnEventToolResult:
			// The page watcher reads the result's text off the event path —
			// a local server the call just started is what it looks for.
			// Synchronous: ordered before Finish, and Report is cheap.
			if w := agentPageWatchFrom(ctx); w != nil {
				w.Report(ev.ToolCall().Output())
			}
			// The agent reported the outcome of a tool it ran itself: a call
			// that succeeded runs PostToolUse off this path (ADR-0023 §8).
			if !ev.ToolFailed() {
				scheduleToolPost(ev.ToolCall())
			}
		}
		if onEvent != nil {
			onEvent(ev)
		}
	}
	emit := func(ev event.TurnEvent) {
		mu.Lock()
		defer mu.Unlock()
		if stream != nil && !stream.record(streamCtx, ev) {
			streamCancel()
			return
		}
		emitLocked(ev)
	}
	// attached is the restricted turn's MCP servers under their per-turn
	// aliases; approve answers a request's mcp__<alias>__<tool> name
	// against it. Filled once the server list is known, before Prompt.
	var attached []valueobject.MCPAttachment
	// hookRequestMu guards the one PreToolUse decision a turn gives per
	// non-empty call id: a second request for the same call reuses the first
	// decision and runs nothing (ADR-0023 §8).
	var hookRequestMu sync.Mutex
	hookDecisions := map[string]bool{}
	// hookPermissionRequest judges one permission request with the owner's
	// PreToolUse hooks (ADR-0023 §8): the request's own name — an attached
	// server's per-turn alias replaced with the real server name — and its
	// input made an object. blocked says the hook refused; skip says no hook
	// runs for the request (a relayed server's tool, or an attached bundled
	// one, is judged by the relay when the call arrives). A block's reason is
	// kept as a note and announced once, as the owner's notice.
	hookPermissionRequest := func(actx context.Context, req valueobject.ApprovalRequest) (blocked, skip bool, err error) {
		if ht == nil {
			return false, true, nil
		}
		name := req.Name()
		if at, isAttached := req.Attached(attached); isAttached {
			if rest, cut := strings.CutPrefix(name, "mcp__"+at.Alias+"__"); cut {
				name = "mcp__" + at.Server + "__" + rest
			}
			if restricted && at.Bundled() {
				// A bundled server's call is judged by the relay itself.
				return false, true, nil
			}
		}
		if relayedTool(name) {
			return false, true, nil
		}
		key := req.CallID()
		if key != "" {
			hookRequestMu.Lock()
			prev, ok := hookDecisions[key]
			hookRequestMu.Unlock()
			if ok {
				return prev, false, nil
			}
		}
		decision := ht.toolPreRequest(actx, name, hookToolInput(req.Input(), req.Paths()), key, emit)
		if actx.Err() != nil {
			// The request ended while the hooks ran: nothing is answered, and
			// the caller gets the ctx error.
			return false, false, actx.Err()
		}
		blocked = decision.Block
		if key != "" {
			hookRequestMu.Lock()
			hookDecisions[key] = blocked
			hookRequestMu.Unlock()
		}
		if blocked {
			emit(event.NewNoticeEvent(enum.NoticeWarning, "A hook blocked a tool call", hookBlockedToolText(name, decision.Reason())))
		}
		return blocked, false, nil
	}
	approve := func(actx context.Context, req valueobject.ApprovalRequest) (string, error) {
		if restricted {
			// An input-denied turn already serves a request the guard
			// refused: every permission ask is answered with its own
			// reject option, whatever action it carries — never judged
			// again, never reaching the owner (ADR-0015 §4).
			if scope := guardScopeFrom(ctx); scope != nil && scope.inputDenial() != nil {
				if rej, ok := req.RejectAnswer(); ok {
					return rej.ID, nil
				}
				return "", nil
			}
			ans, err := rules.ApprovalAnswer(req, dir, roots, attached)
			if err != nil {
				return ans, err
			}
			opt, offered := req.Option(ans)
			if ans == "" || !offered || !opt.Choice.Allows() {
				// The policy refused (its reject answer or none): the
				// guard never sees what the policy already denied.
				return ans, nil
			}
			// The guard judges what the policy allowed — an attached
			// external server's call, an Execute or Fetch ask — except an
			// attached bundled call, which the relay judges itself when
			// the real call arrives. A deny is the agent's own permission
			// rejection — never synthetic tool output, since no tool ran
			// here — and the request's reject option is how it is said.
			// With none offered, the ask fails closed on the empty answer.
			at, isAttached := req.Attached(attached)
			judged := req.Action() == enum.ToolActionExecute || req.Action() == enum.ToolActionFetch
			if isAttached {
				judged = !at.Bundled()
			}
			if judged {
				if scope := guardScopeFrom(ctx); scope != nil {
					scope.markTouched()
					title := req.Title()
					if isAttached {
						title = req.Tool()
					}
					if title == "" {
						title = req.Action().String()
					}
					subject := "tool: " + title + " (" + req.Action().String() + ")\narguments: " + req.Input() + "\nrequest: " + scope.requestText()
					if fb := d.guardDecide(actx, scope, scope.query(enum.GuardTool, subject, "")); fb != nil {
						if rej, ok := req.RejectAnswer(); ok {
							return rej.ID, nil
						}
						return "", nil
					}
				}
			}
			// The owner's PreToolUse hooks run after the policy and the guard
			// allowed, and before the request is answered (ADR-0023 §8). A
			// block is the request's own rejection, as the policy's and the
			// guard's refusal is.
			if blocked, skip, herr := hookPermissionRequest(actx, req); herr != nil {
				return "", herr
			} else if !skip && blocked {
				if rej, ok := req.RejectAnswer(); ok {
					return rej.ID, nil
				}
				return "", nil
			}
			return ans, nil
		}
		// The owner's PreToolUse hooks run before the agent's policy, a stored
		// rule, or the owner answers (ADR-0023 §8).
		if blocked, skip, herr := hookPermissionRequest(actx, req); herr != nil {
			return "", herr
		} else if !skip && blocked {
			if rej, ok := req.RejectAnswer(); ok {
				return rej.ID, nil
			}
			return "", nil
		}
		if opt, ok := req.AutoAnswer(agent.Policy()); ok {
			return opt.ID, nil
		}
		// An "always allow" the owner gave in this room answers for them.
		if d.ApprovalRules != nil {
			if ok, err := d.ApprovalRules.Allows(actx, convID, req.Action()); err == nil && ok {
				if opt, ok := req.AllowAnswer(); ok {
					return opt.ID, nil
				}
			}
		}
		if d.Approvals == nil {
			return "", apperror.New(503, "approval broker unavailable", nil)
		}
		optionID, err := d.Approvals.ask(actx, convID, req, emit)
		if err == nil && d.ApprovalRules != nil {
			if opt, ok := req.Option(optionID); ok && opt.Choice == enum.ApprovalAllowAlways {
				if rule, rerr := aggregate.NewApprovalRule("", convID, agent.ID(), req.Action(), time.Now()); rerr == nil {
					_ = d.ApprovalRules.Create(context.WithoutCancel(actx), rule)
				}
			}
		}
		return optionID, err
	}
	// A request reaches the owner only where an answer surface exists;
	// an automation run has none, so its requests decline at once.
	var elicit dservice.Elicitor
	if !restricted && d.Elicitations != nil && origin.Kind != enum.TurnOriginAutomation {
		elicit = func(ectx context.Context, e valueobject.Elicitation) (valueobject.ElicitationAnswer, error) {
			return d.Elicitations.ask(ectx, convID, e, emit)
		}
	}
	var servers []dservice.MCPServer
	var releaseMCP func()
	if !follow && d.MCPServers != nil {
		servers, releaseMCP = d.MCPServers(ctx, convID, conv.FusionID())
		// Computer use is owner rooms with a person present only: a
		// contact-scoped or automation turn's session never gets the
		// server — the agent's own permission prompts cannot stand in
		// for the owner's approval.
		if restricted || origin.Kind == enum.TurnOriginAutomation {
			servers = slices.DeleteFunc(servers, func(s dservice.MCPServer) bool {
				return s.Name == dservice.ComputerMCPServer
			})
		}
		if restricted && len(servers) > 0 {
			// Each server reaches the agent under a name made for this
			// turn, so a permission request's mcp__<alias>__<tool>
			// identifies it without trusting the title an agent chose.
			// The alias fronts the real name: relay child args and env
			// keep it, and only Name — what the agent reports — changes.
			// The callback's slice is cloned, never mutated.
			var nonce [4]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return err
			}
			suffix := hex.EncodeToString(nonce[:])
			clone := slices.Clone(servers)
			attached = make([]valueobject.MCPAttachment, 0, len(clone))
			for i := range clone {
				attached = append(attached, valueobject.MCPAttachment{
					Alias: clone[i].Name + "_" + suffix, Server: clone[i].Name, Transport: clone[i].Transport,
				})
				clone[i].Name = attached[len(attached)-1].Alias
			}
			servers = clone
		}
		// The relayed server names this prompt hands the agent: a permission
		// request for one of their tools is judged by the relay, and a follow
		// run reads the names from the registry (ADR-0023 §8).
		var relays []string
		for _, srv := range servers {
			if srv.Relay {
				relays = append(relays, srv.Name)
			}
		}
		d.HookRooms.setRelays(convID, relays)
	}
	if releaseMCP != nil {
		defer releaseMCP()
	}
	// model is what this turn asks for. Empty keeps the room's stored id.
	// The id goes to the runtime verbatim — a member id, a split id, or a
	// group key the agent's catalog resolves (#285 design B); nothing here
	// splits it into picks, and a stored composite is a valid id, not a
	// binding to repair.
	normalize := func(raw string) string {
		return strings.TrimSpace(raw)
	}
	if stored := normalize(conv.ModelID()); stored != conv.ModelID() {
		conv.SetModelID(stored)
	}
	model = normalize(model)
	// A refusal must not leave the rejected id stored: the next send would
	// die at the same gate and look like a healthy idle room.
	priorModel := conv.ModelID()
	if model != "" {
		conv.SetModelID(model)
	}
	// Admission through the prompt write is preparing, including the
	// session load inside the prompt. The stamp is not startedAt.
	emit(event.NewClockEvent("preparing", 0, 0))
	// An explicit Retry skips the pause once. A later automatic retry
	// of this same turn still waits.
	release := pauseReleased(ctx)
	// A follow that finds no held run did nothing: it gives the room's
	// previous outcome back itself and skips the settle below, which would
	// otherwise read the restored failure as this turn's own.
	settle := true
	defer func() {
		if settle {
			d.settleOutcome(ctx, convID, conv, err)
		}
	}()
	promptInputs := []entity.Message{input}
	// The transcript an agent is told about ends before the prompt. A combo's
	// agent that takes over in the middle of a turn starts from the switch
	// line instead: the work above it is part of what it has to know.
	transcriptEnd := input.ID()
	if line, ok := comboTurnFrom(ctx).handover(convID); ok {
		promptInputs, transcriptEnd = []entity.Message{line, input}, line.ID()
	}
	// A confined turn's replay hides every reminder: it renders and
	// acknowledges no background completions, and no input it carries —
	// however owner-looking — releases the hold for them.
	confined := dservice.ConfinedWorkspace(ctx)
	// Unread background finishes ride the prompt as app context. The closure
	// remembers the records it rendered so the turn can acknowledge those once
	// the conversation saved; a failed attempt or a rate-limit retry clears
	// nothing, and the next prompt reads the same records again.
	var renderedCompletions []dservice.Completion
	claims := newCompletionClaims()
	// The turn is the owner's own carrier when its initiation is the owner's
	// act or an accepted owner steer folds into it; a machine start (a wake,
	// an automatic continue, an agent follow) never is.
	ownerTurn := !follow && ownerCarrierFrom(ctx) && !confined
	var ownerSteered atomic.Bool
	// ownerFollowUp marks the one prompt being assembled: true only when
	// that prompt actually carries a claimed owner steer. Such a prompt
	// spends every fresh pending record — including finishes that landed
	// after the turn-start snapshot — the same privilege an accepted live
	// steer has; every other prompt stays inside the snapshot. It is read
	// and written only on this goroutine, inside Prompt's call.
	var ownerFollowUp bool
	// completionSnapshot holds the occurrence keys pending at the moment the
	// turn first went running: a prompt that is not an owner follow-up may
	// spend only those still pending — a finish that lands later waits for
	// an accepted owner steer or the safe wake, never for a prompt that
	// could still fail.
	var completionSnapshot map[string]bool
	var completions func() string
	if !follow && d.Completions != nil && !confined {
		completions = func() string {
			// Held completions belong to the owner: a prompt of a turn that is
			// neither the owner's own nor carrying the owner's steer reads
			// none of them — the records stay pending for an owner carrier.
			if conv.CompletionHeld() && !ownerTurn && !ownerSteered.Load() {
				return ""
			}
			var pending []dservice.Completion
			if ownerFollowUp {
				pending = claims.fresh(d.Completions.PendingCompletions(convID))
			} else {
				for _, c := range d.Completions.PendingCompletions(convID) {
					if completionSnapshot[c.Key()] {
						pending = append(pending, c)
					}
				}
			}
			if len(pending) == 0 {
				return ""
			}
			renderedCompletions = pending
			claims.reserve(pending)
			return RenderCompletions(pending)
		}
	}
	// A follow run prompts nothing: it attaches to a run the agent started
	// on its own, so no context is taken for it.
	if !follow {
		// A resumed prompt sends the reminder lines stored after its message
		// again, ahead of any hook context waiting now (ADR-0023 §8).
		promptInputs = append(promptInputs, hookResend(ctx)...)
		// The hook context waiting for this prompt — what the room held, this
		// turn's prompt contexts, then its notes — lands after the message
		// (ADR-0023 §8). A slash command goes to the agent alone: nothing is
		// taken and the context waits for the message after it.
		if taken, terr := d.takeHookContext(ctx, convID, conv, ht, hookTurnCommand(input)); terr != nil {
			return terr
		} else {
			promptInputs = append(promptInputs, taken...)
		}
	}
	// How the room's previous turn was cut rides the first prompt the agent
	// answers: a rate-limited attempt keeps it for the retry.
	var cut *valueobject.TurnInterruption
	if i, ok := conv.Interruption(); ok {
		cut = &i
	}
	for {
		if comboTurnFrom(ctx).standby() && agentPaused(agent.ID(), conv.ModelID(), conv.Upstream()) && !release {
			// The limit this agent waits out is known, and another member
			// can answer now.
			settle = false
			return apperror.NewAgentFailure(apperror.AgentClassRateLimited, 429, "", "the agent is waiting out a rate limit", nil, 0)
		}
		if perr := waitAgentPause(ctx, agent.ID(), conv.ModelID(), conv.Upstream(), release); perr != nil {
			ClearAgentHold(convID)
			return perr
		}
		release = false
		// The outcome triple startOutcome is about to overwrite: a follow
		// that finds no held run hands it back untouched.
		prevTerminal := conv.Terminal()
		prevFailure, prevFailed := conv.Failure()
		prevInterruption, prevInterrupted := conv.Interruption()
		prevHold, held := CurrentAgentHold(convID)
		if completionSnapshot == nil && !follow && d.Completions != nil {
			// The job's start capture bounds what this turn may spend: a
			// finish that landed during preflight is not in it. Callers
			// that never passed the gate keep the live read.
			if start, ok := completionStart(ctx); ok {
				completionSnapshot = start
			} else {
				// The turn-start snapshot: taken the moment before the first
				// prompt stores running, so a completion landing inside the
				// running window is never this turn's to spend.
				pending := d.Completions.PendingCompletions(convID)
				completionSnapshot = make(map[string]bool, len(pending))
				for _, c := range pending {
					completionSnapshot[c.Key()] = true
				}
			}
		}
		// Each prompt — a follow-up for steering included — is a turn the
		// agent may die under; it stores running until its outcome lands.
		if perr := d.startOutcome(ctx, conv); perr != nil {
			return perr
		}
		before := len(conv.Messages())
		// Steering that arrives while the agent works goes straight into
		// its turn when the agent takes it; what it does not take stays
		// queued for the follow-up prompt below. Delivery settles the
		// receipt: the agent has consumed the input, and it is written
		// with the reply.
		live, stopLive := context.WithCancel(ctx)
		var steering sync.WaitGroup
		var started func()
		if steers != nil {
			ready := make(chan struct{})
			started = func() { close(ready) }
			steering.Go(func() {
				// Steering is meaningful only once the prompt is on the
				// wire; before that an attempt could not reach a running
				// turn anyway, and a yield could not name its target.
				select {
				case <-live.Done():
					return
				case <-ready:
				}
				// ADR-0006: one claim id owns every durable claim this
				// turn's steer loop makes, so a refused delivery can hand
				// its record back without touching anyone else's.
				steerClaim := ""
				if d.Inputs != nil {
					if id, err := valueobject.NewID("cl", ""); err == nil {
						steerClaim = id.String()
					}
				}
				for {
					select {
					case <-live.Done():
						return
					case <-steers.arrived():
					}
					if live.Err() != nil {
						return
					}
					entries := steers.claim()
					for i := range entries {
						in := entries[i]
						// The durable acceptance is claimed with the
						// mailbox entry; a record the owner withdrew (or
						// another path consumed) is never steered, and its
						// receipt says so instead of staying claimed.
						if in.input.InputID != "" && d.Inputs != nil {
							if _, err := d.Inputs.Claim(ctx, in.input.InputID, steerClaim, time.Now()); err != nil {
								if inputWithdrawn(err) && in.receipt != nil {
									in.receipt.markRecalled()
								}
								continue
							}
						}
						// A steered message is judged when the turn takes it,
						// once (ADR-0023 §6, §8): a blocked entry is never
						// given to the agent, and the entry's judged mark
						// rides a later follow-up claim. A confined turn
						// keeps no context.
						if !in.judged && ht != nil && hookPromptJudged(in.input.UserType()) {
							entries[i].judged = true
							if herr := ht.userPrompt(ctx, in.input.Text, emit); herr != nil {
								d.hookBlockedSteer(ctx, convID, entries[i], herr, emit, false)
								continue
							}
						}
						settle := func() {
							if in.receipt != nil {
								in.receipt.markPersisted()
							}
							if in.input.InputID != "" && d.Inputs != nil {
								if err := d.Inputs.MarkPersisted(ctx, in.input.InputID, time.Now()); err == nil && d.InputQueueChanged != nil {
									d.InputQueueChanged(convID)
								}
							}
						}
						// Only the owner's own words — web input or a
						// verified owner-private channel line — may carry
						// the room's unread finishes as app context on the
						// same request, a separate reminder block, never
						// the owner's words. A channel contact's steer
						// folds in as conversation but does not spend the
						// owner's record. Only records no carrier of this
						// turn already took ride it, and only an accepted
						// delivery reserves the snapshot; a refused steer
						// leaves every record for the prompt or the wake.
						appContext := ""
						var snap *steerCompletionSnapshot
						owner := in.input.OwnerChat(origin.Kind)
						if in.record != nil {
							owner = in.record.OwnerChat()
						}
						// A confined turn is never a completion carrier, so
						// its owner-looking input neither rides the snapshot
						// nor releases the hold.
						carrier := owner && !confined
						if carrier && d.Completions != nil {
							if fresh := claims.fresh(d.Completions.PendingCompletions(convID)); len(fresh) > 0 {
								snap = &steerCompletionSnapshot{
									text:        entity.ReminderText(entity.RecordReminder(CompletionRecord, RenderCompletions(fresh))),
									completions: fresh,
								}
								appContext = snap.text
							}
						}
						delivered := func() {
							settle()
							if carrier {
								// Only a delivery the runtime accepted makes
								// this turn an owner carrier — a refused steer,
								// or one withdrawn before the follow-up could
								// claim it, releases nothing.
								ownerSteered.Store(true)
							}
							if snap != nil {
								claims.accept(*snap)
							}
						}
						if !d.AgentRuntime.Steer(live, convID, in.input, in.record, appContext, delivered) {
							if in.input.InputID != "" && d.Inputs != nil {
								_ = d.Inputs.ReleaseClaim(ctx, in.input.InputID, steerClaim)
							}
							steers.requeue(entries[i:])
							if in.input.Event != nil {
								// A system event never cuts the agent's
								// prompt short: it waits, typed, and is the
								// prompt that follows this one.
								return
							}
							// Leave subsequent input pending behind the
							// first missed steer — a later attempt must not
							// jump the queue — and join this yield before
							// starting another prompt on the session, so a
							// delayed cancel can never target it.
							d.AgentRuntime.Yield(live, convID)
							return
						}
					}
				}
			})
		}
		attempted := conv.ModelID()
		// One durable shadow per Prompt/Follow attempt (#302): the agent's
		// streamed transcript events are journaled — synced — before they
		// may publish, so a hard death mid-prompt never loses what the
		// owner watched. Arming stream under the shared mutex makes emit
		// itself the journaling path for every callback source; a journal
		// refusal suppresses the event and cuts the attempt's own context
		// — the turn's ctx is never canceled for storage.
		rs := newReplyStream(d.Convs, convID, valueobject.Author{AgentID: agent.ID(), ModelID: attempted})
		promptCtx, promptCancel := context.WithCancel(ctx)
		mu.Lock()
		stream, streamCtx, streamCancel = rs, promptCtx, promptCancel
		mu.Unlock()
		var writeHistory func(context.Context) (dservice.ThreadHistory, error)
		if !follow && !scoped && d.ToolOutputs != nil {
			inputID := transcriptEnd
			writeHistory = func(hctx context.Context) (dservice.ThreadHistory, error) {
				return d.writeThreadHistory(hctx, conv, inputID)
			}
		}
		promptStart := time.Now()
		// The input checkpoint's denial rides this prompt only when the
		// prompt is the message it judged — a replacement round after a
		// withheld reply carries no input denial, and repeating it there
		// would refuse a request the agent is answering again.
		var guardFeedback *valueobject.GuardFeedback
		if scope := guardScopeFrom(ctx); scope != nil {
			if fb := scope.inputDenial(); fb != nil && fb.MessageID == input.ID() {
				guardFeedback = fb
			}
		}
		if follow {
			err = d.AgentRuntime.Follow(promptCtx, dservice.AgentFollow{Agent: agent, Conversation: conv, Workspace: dir, Elicit: elicit}, emit, approve)
		} else {
			err = d.AgentRuntime.Prompt(promptCtx, dservice.AgentPrompt{Agent: agent, Conversation: conv, History: writeHistory, Workspace: dir, Inputs: promptInputs, ReadThrough: conv.AgentReadThrough(), Model: attempted, Persona: persona, ProjectInstructions: projectInstructions, FusionSides: fusionSides, ContactBrief: contactBrief, ExtraFolders: extra, RoomFolders: roomFolders, LearnedSkills: learned, MCPServers: servers, Options: agent.SessionOptions(picks), Elicit: elicit, OnStarted: started, Origin: origin, Interrupted: cut, AlwaysAsk: restricted, GuardFeedback: guardFeedback, Completions: completions}, emit, approve)
		}
		promptCancel()
		// The attempt is over: disarm the shadow before the turn's own
		// events resume, so the bottom-of-turn steering announcements —
		// which carry transcript parts — can never journal into a reply
		// that no longer exists.
		mu.Lock()
		stream, streamCtx, streamCancel = nil, nil, nil
		mu.Unlock()
		stopLive()
		steering.Wait()
		// Completions the prompt itself rendered become their own harness
		// reminder line — the durable record of what the turn was shown,
		// so a reopened transcript still carries the report's detail. It
		// persists and acknowledges only on a prompt that returned clean:
		// a failed prompt leaves every record pending for the next turn,
		// and a persistence failure keeps them pending while surfacing
		// the error.
		if err == nil && len(renderedCompletions) > 0 {
			user, uerr := entity.NewUserMessage(valueobject.UserInput{
				Text: entity.ReminderText(entity.RecordReminder(CompletionRecord, RenderCompletions(renderedCompletions))),
			})
			if uerr != nil {
				return uerr
			}
			user.SetUserType(enum.LLMUserTypeHarness)
			user.SetCompletionReceipts(completionReceipts(renderedCompletions))
			user.SetCompletionOnly(true)
			if _, perr := d.Convs.AppendMessage(context.WithoutCancel(ctx), convID, user); perr != nil {
				return perr
			}
			d.Completions.AcknowledgeCompletions(convID, renderedCompletions)
			renderedCompletions = nil
		}
		// Completions an accepted steer carried become their own harness
		// reminder lines — the transcript's record of what the turn was
		// shown mid-turn, never the owner's words. Each acknowledges as its
		// line commits: the agent already received the record on the
		// accepted steer, so a turn that fails afterwards must not
		// redeliver it on Continue, and a persistence failure leaves that
		// snapshot pending while surfacing the error.
		for _, snap := range claims.drain() {
			user, uerr := entity.NewUserMessage(valueobject.UserInput{Text: snap.text})
			if uerr != nil {
				return uerr
			}
			user.SetUserType(enum.LLMUserTypeHarness)
			user.SetCompletionReceipts(completionReceipts(snap.completions))
			user.SetCompletionOnly(true)
			if _, perr := d.Convs.AppendMessage(context.WithoutCancel(ctx), convID, user); perr != nil {
				return perr
			}
			d.Completions.AcknowledgeCompletions(convID, snap.completions)
		}
		mu.Lock()
		pending := reports.drain()
		streamErr := rs.err
		mu.Unlock()
		if follow && err == nil && len(conv.Messages()) == before && !rs.started {
			// The runtime found no held run: it appended nothing, so the
			// turn owes no outcome, no telemetry row, and no fact. Give
			// back the outcome triple startOutcome borrowed and leave —
			// the room reads exactly as it stood.
			switch {
			case prevFailed:
				conv.Fail(prevFailure)
			case prevInterrupted:
				conv.Interrupt(prevInterruption)
			default:
				conv.SetTerminal(prevTerminal)
			}
			_ = d.Convs.SaveOutcome(context.WithoutCancel(ctx), conv)
			if held {
				NoteAgentHold(convID, prevHold)
			}
			settle = false
			return nil
		}
		applied, invalidated := applyTurnReturn(conv, pending, err)
		if err == nil || assistantSince(conv, before) {
			// The agent got the prompt, and what it had missed with it.
			conv.SetAgentReadThrough("")
		}
		// What this attempt measured, for the ledger row, the reply's stats,
		// and the fact's served model: the usage its finished reports
		// carried (the same reports applyTurnReturn just replayed onto the
		// room), the timings beside it, and the last model the agent
		// reported serving with.
		var usage valueobject.Usage
		var telemetry valueobject.AgentTurnTelemetry
		var served string
		for _, ev := range pending {
			if ev.Kind() == enum.TurnEventFinished {
				usage = usage.Add(ev.Usage())
				report := ev.AgentTelemetry()
				report.ModelMS += telemetry.ModelMS
				report.StreamedTokens += telemetry.StreamedTokens
				telemetry = report
				if report.Model != "" {
					served = report.Model
				}
			}
		}
		// The served model names the fact's dispatched binding — captured
		// here on the job goroutine, reports drained, whether or not a call
		// store is wired. A retried attempt's later nonempty report wins.
		if fn := servedModelSinkFrom(ctx); fn != nil {
			fn(served)
		}
		generated, _ := telemetry.GeneratedTokens(usage.OutputTokens())
		// Telemetry: one row per Prompt attempt, before any retry branch
		// can continue the loop — a retried attempt is its own row. Recording
		// never breaks the turn, so a failure is swallowed, and the insert
		// rides WithoutCancel so a canceled turn still records.
		if d.Calls != nil {
			var rawUsage valueobject.RawTokenUsage
			var costUSD float64
			var costSeen bool
			for _, ev := range pending {
				if ev.Kind() == enum.TurnEventFinished {
					report := ev.AgentTelemetry()
					if report.RawUsage != (valueobject.RawTokenUsage{}) {
						rawUsage = report.RawUsage
					}
					if c := ev.CostUSD(); c != nil {
						costUSD += *c
						costSeen = true
					}
				}
			}
			call := valueobject.ModelCall{
				At:             promptStart,
				ConversationID: conv.ID(),
				Runtime:        enum.RuntimeAgent,
				RuntimeID:      agent.ID(),
				Model:          attempted,
				// An agent call has no provider endpoint to classify.
				Service: enum.ServiceUnknown,
				Purpose: enum.CallPurposeTurn,
				// Agent rows keep the catalog estimate: when the agent
				// reports no cost, a public price list may fill it.
				EstimateEligible: true,
				DurationMS:       time.Since(promptStart).Milliseconds(),
			}
			measured := telemetry
			measured.RawUsage = rawUsage
			call.CountAgentPrompt(usage, measured)
			// The model the agent reports it served the turn with names
			// the row; the picked name stands in when it reported none.
			if served != "" {
				call.Model = served
			}
			// The agent's own reported cost, summed over the attempt's
			// finished reports; nil when none carried one.
			if costSeen {
				call.CostUSD = &costUSD
			}
			if err != nil {
				appErr := apperror.As(err)
				call.Failed = true
				call.StatusCode = appErr.StatusCode()
				call.ErrorKind = apperror.TelemetryKind(err)
				call.Error = valueobject.CutErrorMessage(appErr.Error())
			}
			_ = d.Calls.Record(context.WithoutCancel(ctx), call)
		}
		if d.Log != nil {
			d.Log.Debug("agent turn return applied", "conversation", convID, "reports", len(pending),
				"contextUsed", applied.Used(), "contextSize", applied.Size(), "sessionInvalidated", invalidated)
		}
		if streamErr != nil {
			// The journal refused mid-prompt: the storage error ends the
			// attempt before any suffix it streamed can persist, before a
			// retry branch can fire, and before the journal clears. The
			// durable prefix stays for startup recovery. The reports above
			// already replayed under the runtime's real error — ADR-0008
			// ordering is unchanged.
			return streamErr
		}
		// The runtime published transcript events but appended no assistant
		// — the invalid no-message shape. The journal still holds what the
		// owner watched: materialize it as the interrupted reply before the
		// terminal word is read, so the partial is history either way. A
		// nil error becomes the same adapter-contract failure the provider
		// path reports.
		if !assistantSince(conv, before) && rs.started {
			if err == nil {
				err = apperror.New(500, "adapter produced no message", errors.New("agent appended 0 messages"))
			}
			cause := interruptCause(ctx, err)
			jctx := ctx
			if ctx.Err() != nil {
				jctx = context.WithoutCancel(ctx)
			}
			partial, ok, perr := readInterruptedReply(jctx, d.Convs, convID, cause)
			if perr != nil {
				return perr
			}
			if ok {
				conv.Append(partial)
			}
		}
		if !follow && err != nil && modelNotOffered(err) {
			if model != "" && priorModel != model {
				conv.SetModelID(priorModel)
			} else {
				conv.SetModelID("")
			}
			if !assistantSince(conv, before) && !d.comboMovesOn(ctx, err) {
				text := apperror.As(err).Error()
				if attempted != "" {
					text = text + " (" + attempted + ")"
				}
				if msg, merr := entity.NewMessage(enum.RoleAssistant, text); merr == nil {
					conv.Append(msg)
				}
			}
		}
		// A follow runs once: the held run it attached to is consumed by the
		// first call, so a retry could only find nothing and report a
		// completed turn that did no work.
		if class, ok := apperror.AgentClass(err); !follow && ok && class == apperror.AgentClassRateLimited {
			var delay time.Duration
			var delayed interface{ RetryAfter() time.Duration }
			if errors.As(err, &delayed) {
				delay = delayed.RetryAfter()
			}
			wait, retry := rateLimitWait(delay, rateAttempts, lastUpdate != 0)
			pauseAgent(agent.ID(), attempted, conv.Upstream(), wait)
			// A journaled reply already holds what the owner watched —
			// replaying the prompt would double it, so the failure
			// surfaces with the partial instead of retrying.
			if retry && !rs.started && !d.comboMovesOn(ctx, err) {
				rateAttempts++
				hold, _ := HoldFrom(err)
				hold.Retry = "auto"
				if delay == 0 {
					hold.RetryAt = 0
				}
				NoteAgentHold(convID, hold)
				emit(event.NewStatusEvent(enum.TurnStatusRetryWait, wait))
				continue
			}
		}
		// The stored word is what a later list reads. A refusal must say
		// failed, and a stop must say interrupted — neither is a completed turn.
		terminal := turnTerminal(err, conv, before)
		if terminal == "failed" && d.comboMovesOn(ctx, err) {
			// The turn is not over: the next member goes on with it.
			conv.SetTerminal("running")
		} else if terminal == "failed" {
			failConversation(conv, err)
		} else if terminal == "interrupted" {
			cause := interruptCause(ctx, err)
			conv.Interrupt(valueobject.TurnInterruption{Cause: cause, At: time.Now()})
			// The reply the runtime kept is the interrupted assistant
			// message — the last one this turn appended.
			msgs := conv.Messages()
			for i := len(msgs) - 1; i >= before; i-- {
				if msgs[i].Role() == enum.RoleAssistant {
					msgs[i].SetInterruptCause(cause)
					break
				}
			}
		} else {
			conv.Complete(ownerTurn || ownerSteered.Load())
		}
		// The runtime appends the reply even when the turn broke off —
		// partial output is history the owner already watched stream. The
		// step's last assistant append adopts the journal's reserved id
		// through the recorder; every other appended message keeps the
		// ordinary path, so the id is never stamped twice. The journal
		// clears only after the canonical commit and outcome save landed.
		persistCtx := ctx
		if ctx.Err() != nil {
			persistCtx = context.WithoutCancel(ctx)
		}
		added := conv.Messages()[before:]
		stampIdx := -1
		for i := range added {
			if added[i].Role() == enum.RoleAssistant {
				stampIdx = i
			}
		}
		// Only the reply that closed a completed turn carries the turn's
		// measurement — a failed or interrupted turn records none.
		if terminal == "completed" && stampIdx >= 0 {
			stampNoReply(ctx, origin, &added[stampIdx])
			added[stampIdx].SetTurnStats(valueobject.NewTurnStats(time.Since(promptStart), generated, telemetry.ModelMS))
		}
		for i := range added {
			if i == stampIdx {
				if perr := rs.persist(persistCtx, &added[i]); perr != nil {
					return perr
				}
				continue
			}
			if _, perr := d.Convs.AppendMessage(persistCtx, convID, added[i]); perr != nil {
				return perr
			}
		}
		if perr := d.Convs.Save(persistCtx, conv); perr != nil {
			return perr
		}
		if perr := rs.clear(persistCtx); perr != nil {
			return perr
		}
		if err != nil {
			if !d.comboMovesOn(ctx, err) {
				rememberAgentHold(convID, err)
			}
			return err
		}
		ClearAgentHold(convID)
		lastUpdate = 0
		rateAttempts = 0
		cut = nil
		// Stop hooks and the follow-up prompt (ADR-0023 §8). A completed
		// reply runs the owner's Stop hooks once no steered message waits, and
		// a block prompts the agent again with the reason; a message that
		// arrived while the hooks ran goes first. A follow run has no prompt to
		// follow and a confined turn runs none. What the follow-up carries is
		// one sender's run — claimRun detaches only the leading run of
		// same-sender entries — or the Stop reminder alone.
		var stopNext *entity.Message
		stopChecked := false
		for {
			if !stopChecked && !follow && ht != nil && !confined && !steers.waiting() {
				stopChecked = true
				// The tools the agent ran itself finish their PostToolUse
				// hooks first, so a Stop block is the turn's last word.
				toolHooks.Wait()
				if reply := conv.Last(); reply != nil && reply.Role() == enum.RoleAssistant {
					decision, applied := ht.stop(ctx, reply.Content(), true, emit)
					if ctx.Err() != nil {
						// The owner stopped the turn while the hooks ran: the
						// saved reply stays the completed answer.
						return nil
					}
					if applied {
						line, aerr := d.appendHookReminder(ctx, convID, conv, "hook:Stop", hookStopBody(decision.Reason()))
						if aerr != nil {
							return aerr
						}
						stopNext = &line
					}
				}
			}
			var claimed []steeringEntry
			if steers != nil {
				for {
					run := steers.claimRun()
					if len(run) == 0 {
						break
					}
					// ADR-0006: claim each durable acceptance with its mailbox
					// entry; a recalled or consumed record is never delivered.
					// When every entry of the run was withdrawn, the next run is
					// claimed instead — pending input is never stranded behind
					// a dead claim.
					claimed = run[:0]
					if d.Inputs != nil {
						claimID, aerr := valueobject.NewID("cl", "")
						if aerr != nil {
							return aerr
						}
						for _, e := range run {
							if e.input.InputID == "" {
								claimed = append(claimed, e)
								continue
							}
							if _, cerr := d.Inputs.Claim(ctx, e.input.InputID, claimID.String(), time.Now()); cerr != nil {
								if inputWithdrawn(cerr) && e.receipt != nil {
									e.receipt.markRecalled()
								}
								continue
							}
							claimed = append(claimed, e)
						}
					} else {
						claimed = run
					}
					// A steered message the running turn never judged is judged
					// when the follow-up takes it (ADR-0023 §8). A blocked
					// entry is withdrawn — or, with a record, not given to the
					// agent — and the next run is taken instead.
					delivered := claimed[:0]
					for _, e := range claimed {
						if !e.judged && ht != nil && hookPromptJudged(e.input.UserType()) {
							e.judged = true
							if herr := ht.userPrompt(ctx, e.input.Text, emit); herr != nil {
								d.hookBlockedSteer(ctx, convID, e, herr, emit, false)
								continue
							}
						}
						delivered = append(delivered, e)
					}
					claimed = delivered
					if len(claimed) > 0 {
						// An owner steer that missed the live-steering window is
						// still the owner's own words: the follow-up prompt this
						// run becomes is an owner carrier — unless the turn is
						// confined, which is never one. The flag is per-prompt:
						// only a prompt that actually contains the claimed
						// owner input may spend arrivals past the snapshot.
						ownerFollowUp = false
						for _, e := range claimed {
							if !confined && ((e.record != nil && e.record.OwnerChat()) || (e.record == nil && e.input.OwnerChat(origin.Kind))) {
								ownerSteered.Store(true)
								ownerFollowUp = true
							}
						}
						break
					}
				}
			}
			if len(claimed) == 0 {
				if stopNext == nil {
					return nil
				}
				// The Stop hook sent the turn on: the agent is prompted with
				// the reminder just stored, and any context waiting rides
				// after it. A hook reminder is no owner steer — the prompt
				// stays inside the turn-start snapshot.
				input = *stopNext
				promptInputs = []entity.Message{*stopNext}
				ownerFollowUp = false
				if taken, terr := d.takeHookContext(ctx, convID, conv, ht, false); terr != nil {
					return terr
				} else {
					promptInputs = append(promptInputs, taken...)
				}
				break
			}
			// One accepted message is one line, forever. An input the accept
			// path already persisted keeps that line: the follow-up prompts
			// with it instead of writing a second one for the same words.
			var recorded, plain []steeringEntry
			for _, e := range claimed {
				if e.record != nil {
					recorded = append(recorded, e)
				} else {
					plain = append(plain, e)
				}
			}
			next, ferr := followUpMessage(claimed, plain)
			if ferr != nil {
				return ferr
			}
			committed := true
			if next != nil {
				conv.Append(*next)
				committed, ferr = d.Convs.AppendMessage(ctx, convID, *next)
				if ferr != nil {
					return ferr
				}
			}
			for _, in := range claimed {
				if in.receipt != nil && committed {
					in.receipt.markPersisted()
				}
				if committed && in.input.InputID != "" && d.Inputs != nil {
					if merr := d.Inputs.MarkPersisted(ctx, in.input.InputID, time.Now()); merr == nil && d.InputQueueChanged != nil {
						d.InputQueueChanged(convID)
					}
				}
			}
			for _, in := range claimed {
				if in.record != nil {
					emit(event.NewSteerRecordEvent(*in.record))
					continue
				}
				emit(event.NewInputSteerEvent(in.input))
			}
			// Every stored record rides the prompt, in the order it was
			// claimed, and the joined plain line follows when there is one.
			// The last of those is the input the rest of the turn reads
			// (contact, guard scope).
			promptInputs = make([]entity.Message, 0, len(recorded)+1)
			for _, e := range recorded {
				promptInputs = append(promptInputs, *e.record)
			}
			if next != nil {
				promptInputs = append(promptInputs, *next)
			}
			input = promptInputs[len(promptInputs)-1]
			// The hook context waiting for this follow-up prompt lands after
			// its message, and a Stop reminder after that: the message that
			// arrived while the Stop hooks ran goes first.
			if taken, terr := d.takeHookContext(ctx, convID, conv, ht, hookTurnCommand(input)); terr != nil {
				return terr
			} else {
				promptInputs = append(promptInputs, taken...)
			}
			if stopNext != nil {
				promptInputs = append(promptInputs, *stopNext)
			}
			break
		}
	}
}

// turnReports is the turn-local mailbox for the events that write the
// room's aggregate. The agent's callback runs on the runtime's own
// goroutines and only records; the job's goroutine drains and replays the
// list when Prompt returns, so the aggregate keeps one writer for the
// whole turn. The turn's mutex guards it — the type takes none of its own.
type turnReports []event.TurnEvent

// record keeps the events that would write the aggregate, in arrival
// order. Callers hold the turn's mutex.
func (r *turnReports) record(ev event.TurnEvent) {
	switch ev.Kind() {
	case enum.TurnEventFinished, enum.TurnEventContext, enum.TurnEventTitle:
		*r = append(*r, ev)
	}
}

// drain hands the recorded events to the owner goroutine and empties the
// mailbox. Callers hold the turn's mutex.
func (r *turnReports) drain() []event.TurnEvent {
	out := *r
	*r = nil
	return out
}

// applyTurnReturn is the one place a Prompt return lands on the aggregate:
// it replays the turn's recorded reports in arrival order on the job's own
// goroutine, then drops the session handle when the agent reported the
// session gone, and answers what it applied — the context that stood after
// the replay, and whether it invalidated. Every Prompt return goes through
// it, before any branch that can skip the turn's end, so a retried attempt
// cannot strand its reports and the replay always precedes the clear.
func applyTurnReturn(conv *aggregate.Conversation, reports []event.TurnEvent, err error) (valueobject.AgentContext, bool) {
	for _, ev := range reports {
		switch ev.Kind() {
		case enum.TurnEventFinished:
			conv.AddUsage(ev.Usage())
		case enum.TurnEventContext:
			conv.ReportAgentContext(ev.AgentContext())
		case enum.TurnEventTitle:
			// An agent names a room nobody has named; the room is saved
			// with the turn.
			conv.AdoptAgentTitle(ev.Delta())
		}
	}
	applied := conv.AgentContext()
	if !errors.Is(err, dservice.ErrAgentSessionLost) {
		return applied, false
	}
	conv.ForgetAgentSession()
	return applied, true
}

// writeThreadHistory brings the room's history folder up to the message
// before inputID. The live messages are at hand, so a thread that only went on
// reads nothing from the store.
func (d Deps) writeThreadHistory(ctx context.Context, conv *aggregate.Conversation, inputID string) (dservice.ThreadHistory, error) {
	before := func(msgs []entity.Message) []entity.Message {
		if i := slices.IndexFunc(msgs, func(m entity.Message) bool { return m.ID() == inputID }); i >= 0 {
			return msgs[:i]
		}
		return msgs
	}
	whole := func() ([]entity.Message, error) {
		all, err := d.Convs.LoadAt(ctx, conv.ID(), 0, 0)
		return before(all), err
	}
	info, err := d.Convs.Info(ctx, conv.ID())
	if err != nil {
		return dservice.ThreadHistory{}, err
	}
	live, base := conv.Messages(), info.MessageCount-info.ActiveCount
	if len(live) != info.ActiveCount {
		// The store holds lines this copy of the room does not: count there.
		if live, err = d.Convs.LoadAt(ctx, conv.ID(), base, 0); err != nil {
			return dservice.ThreadHistory{}, err
		}
	}
	live = before(live)
	if base == 0 && len(live) == 0 {
		return dservice.ThreadHistory{}, nil
	}
	dir, err := d.ToolOutputs.History(ctx, conv.ID())
	if err != nil {
		return dservice.ThreadHistory{}, err
	}
	if err := transcript.SyncHistory(dir, transcript.Thread{ID: conv.ID(), Title: conv.Title(), Base: base, Live: live, Whole: whole}); err != nil {
		return dservice.ThreadHistory{}, err
	}
	seqs := make(map[string]int, len(live))
	for i, m := range live {
		seqs[m.ID()] = base + i
	}
	return dservice.ThreadHistory{Dir: dir.Path(), Seqs: seqs}, nil
}

// modelNotOffered is the identity of a model pick the agent would not take:
// the pre-wire refusal of an id it never advertised (400) and its own refusal
// of the wire change (502). Either way the room must not keep the binding —
// the next send would die at the same gate.
func modelNotOffered(err error) bool {
	return errors.Is(err, dservice.ErrAgentModelRefused)
}

// assistantSince reports whether the turn already appended an assistant line.
func assistantSince(conv *aggregate.Conversation, before int) bool {
	for _, m := range conv.Messages()[before:] {
		if m.Role() == enum.RoleAssistant {
			return true
		}
	}
	return false
}

// turnTerminal is the word a list reads after this prompt. A stop or a
// restart is interrupted. Any other error is failed. A prompt that
// returned is completed, unless the reply it kept was itself cut short.
func turnTerminal(err error, conv *aggregate.Conversation, before int) string {
	if interruptedTurn(err) {
		return "interrupted"
	}
	if err != nil {
		return "failed"
	}
	if assistantInterrupted(conv, before) {
		return "interrupted"
	}
	return "completed"
}

func interruptedTurn(err error) bool {
	if err == nil {
		return false
	}
	ae := apperror.As(err)
	if ae.IsUpstream() {
		return false
	}
	if ae.StatusCode() == 408 {
		return true
	}
	return errors.Is(err, dservice.ErrInterruptedByUser) || errors.Is(err, dservice.ErrServerRestarted) || errors.Is(err, context.Canceled)
}

func assistantInterrupted(conv *aggregate.Conversation, before int) bool {
	for _, m := range conv.Messages()[before:] {
		if m.Role() == enum.RoleAssistant && m.FinishReason() == enum.FinishReasonInterrupted {
			return true
		}
	}
	return false
}

// followUpMessage answers the line a follow-up writes, nil when everything the
// turn could not deliver already has one. Only inputs without a record join it —
// a relayed prompt is never written twice.
func followUpMessage(_, plain []steeringEntry) (*entity.Message, error) {
	if len(plain) == 0 {
		return nil, nil
	}
	next, err := joinedInput(plain)
	if err != nil {
		return nil, err
	}
	// The follow-up carries input the running turn accepted as steering: the
	// line says so, exactly as a folded steer does.
	next.SetSteer(true)
	return &next, nil
}

// joinedInput folds inputs into one user message: texts concatenate with the
// established separator while each input's reference spans shift by the prefix
// ahead of it, and uploads and marks merge in order. A join of one keeps its
// submitting request id; a join of several has no single submitter, so it
// carries none.
func joinedInput(entries []steeringEntry) (entity.Message, error) {
	var text strings.Builder
	var nextIn valueobject.UserInput
	for i, e := range entries {
		if i > 0 {
			text.WriteString("\n\n")
		}
		offset := text.Len()
		text.WriteString(e.input.Text)
		for _, ref := range e.input.References {
			nextIn.References = append(nextIn.References, ref.Shifted(offset))
		}
		nextIn.Attachments = append(nextIn.Attachments, e.input.Attachments...)
		nextIn.Annotations = append(nextIn.Annotations, e.input.Annotations...)
	}
	nextIn.Text = text.String()
	// A join never crosses senders (claimRun), so the first entry's chat
	// source names them all; the line's origin is the entries' common one,
	// "" when they differ.
	nextIn.Chat = entries[0].input.Chat
	nextIn.Origin = entries[0].input.Origin
	for _, e := range entries[1:] {
		if e.input.Origin != nextIn.Origin {
			nextIn.Origin = ""
			break
		}
	}
	if len(entries) == 1 {
		nextIn.InputID = entries[0].input.InputID
	}
	return entity.NewUserMessage(nextIn)
}

// retireAgentSession removes the agent-side session a room no longer uses:
// the one it had before an edit rewound it, or before it moved to another
// agent or back to a provider. It runs after the turn, so the new session
// exists first, and it leaves alone the session the room holds now — an agent
// that hands back the id it already had has reused it, and deleting that would
// delete the new session. Removing a session can mean starting the agent, so
// it runs in the background and a failure costs nothing but a stale entry in
// the agent's own history.
func (d Deps) retireAgentSession(convID, agentID, sessionID string, conv *aggregate.Conversation) {
	if d.AgentRuntime == nil || d.Agents == nil || agentID == "" || sessionID == "" {
		return
	}
	if conv.HoldsAgentSession(agentID, sessionID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if agent, err := d.Agents.Load(ctx, agentID); err == nil {
			d.AgentRuntime.Discard(ctx, agent, convID, sessionID)
		}
	}()
}
