package job

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// CodeHookBlocked is the error a UserPromptSubmit hook's block ends the turn
// with (ADR-0023 §6): 422, the hook's reason in the public message for the
// owner. A channel contact is told only that the message could not be handled.
const CodeHookBlocked = "hook_blocked"

const (
	// hookStatusAfter is how long the hooks may run before the turn
	// says it is waiting on them.
	hookStatusAfter = time.Second
	// hookToolOutputCap bounds the tool output a PostToolUse hook reads: past
	// it the payload says truncated and carries the head.
	hookToolOutputCap = 256 << 10
	// maxStopHookBlocks is how many times one turn obeys a Stop hook.
	maxStopHookBlocks = 3
	// hookPromptReminder leads the context a UserPromptSubmit hook added.
	hookPromptReminder = "The owner's hook added this for the message above:"
	// hookToolReminder leads the context and block reasons a step's tool
	// hooks added.
	hookToolReminder = "The owner's hook added this about the tool results above:"
	// hookStopReminder leads the reason a Stop hook sent the turn on with.
	hookStopReminder = "The owner's Stop hook asks you to keep going before you finish:"
)

// hookPayload is the event JSON one hook command reads on stdin (ADR-0023 §4).
// Nothing from it is ever put on the command line.
type hookPayload struct {
	HookEventName        string            `json:"hook_event_name"`
	SessionID            string            `json:"session_id"`
	Cwd                  string            `json:"cwd"`
	Machine              string            `json:"machine"`
	Model                string            `json:"model"`
	Prompt               string            `json:"prompt,omitempty"`
	ToolName             string            `json:"tool_name,omitempty"`
	ToolInput            json.RawMessage   `json:"tool_input,omitempty"`
	ToolUseID            string            `json:"tool_use_id,omitempty"`
	ToolResponse         *hookToolResponse `json:"tool_response,omitempty"`
	StopHookActive       *bool             `json:"stop_hook_active,omitempty"`
	LastAssistantMessage string            `json:"last_assistant_message,omitempty"`
}

// hookToolResponse is what a PostToolUse hook reads about the call that ran:
// the recorded output, cut at hookToolOutputCap with truncated saying so.
type hookToolResponse struct {
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
}

// hookNote is one text a step's tool hooks added, in call order: a PreToolUse
// or PostToolUse context, or a PostToolUse block reason.
type hookNote struct {
	Tool string
	Text string
	Post bool
}

// hookTurn is the one snapshot of the hooks a turn runs from (ADR-0023 §2,
// §9): the owner's file and the plugins whose hooks the owner allowed, as
// they stood when the turn started, so an edit applies from the next turn. It
// also carries what only the turn knows — how
// many times a Stop hook already sent it on, and the texts the step's tool
// hooks collected for the one reminder at the end of it.
type hookTurn struct {
	runner  dservice.HookRunner
	log     *slog.Logger
	set     valueobject.HookSet
	convID  string
	dir     string
	machine string
	model   string
	// mu guards what more than one goroutine of a turn touches: an agent
	// turn appends to these from its approval callback and its steer loop,
	// so the context a prompt hook added, the tool texts, and the Stop
	// counters are one lock away from the turn's own goroutine.
	mu sync.Mutex
	// promptContexts is the context a UserPromptSubmit hook added for the
	// message the turn answers; the turn appends it after the message line
	// once its scope is bound, unless it is confined.
	promptContexts []string
	// notes are the step's tool-hook texts in call order.
	notes     []hookNote
	postNotes bool
	// stopBlocks counts the Stop blocks the turn obeyed; stopActive is the
	// stop_hook_active the payload carries from the second Stop run on.
	stopBlocks int
	stopActive bool
}

// heldHookReminder is one hook reminder that still waits for a prompt — an
// agent room holds what a turn did not get to send (ADR-0023 §8): the record
// name appendHookReminder stores it under and its body.
type heldHookReminder struct {
	Name string
	Body string
}

type hookTurnKey struct{}

// hookTurnFrom answers the turn's hook snapshot, nil when the turn has none.
func hookTurnFrom(ctx context.Context) *hookTurn {
	ht, _ := ctx.Value(hookTurnKey{}).(*hookTurn)
	return ht
}

// bindHooks binds the turn's one hook snapshot on ctx (ADR-0023 §2): the
// file is read here, once, so an edit applies from the next turn. A ctx that
// already carries a snapshot keeps it — send and edit bind before the prompt
// is judged, and runTurn binds for the callers that did not (resume, the
// guard's replacement round, the channel reply rerun). No hooks port or no
// runner binds nothing: hooks simply do not run.
func (d Deps) bindHooks(ctx context.Context, convID, model, dir, machine string) context.Context {
	if hookTurnFrom(ctx) != nil || d.Hooks == nil || d.HookRunner == nil {
		return ctx
	}
	return context.WithValue(ctx, hookTurnKey{}, d.readHooks(ctx, convID, model, dir, machine))
}

// readHooks reads the turn's hook set once — the owner's file composed with
// the plugins the owner allowed (ADR-0023 §9) — and answers the snapshot a
// turn runs from. What runs nothing — a file that cannot be read, a file with
// a problem, a disabled file — is decided by the port's TurnSet; the working
// directory is the thread's folder when that folder is on this machine, else
// the storage folder (§4).
func (d Deps) readHooks(ctx context.Context, convID, model, dir, machine string) *hookTurn {
	ht := &hookTurn{runner: d.HookRunner, log: d.Log, convID: convID, model: model, machine: machine}
	ht.dir = dir
	if machine != "" || ht.dir == "" {
		ht.dir = d.StorageDir
	}
	set, err := d.Hooks.TurnSet(ctx)
	switch {
	case err != nil:
		ht.warn("hooks could not be read; this turn runs none", "conversation", convID, "error", err)
	default:
		ht.set = set
	}
	return ht
}

func (h *hookTurn) warn(msg string, args ...any) {
	if h != nil && h.log != nil {
		h.log.Warn(msg, args...)
	}
}

// runHookEvent runs every hook one event matched, at the same time
// (ADR-0023 §4), and merges their verdicts in file order (ADR-0023 §5). Faces
// a failure to the log with event, command, and cause — never the tool input
// or a secret. The status the owner sees while hooks run is reported only
// once they outlast hookStatusAfter.
func (h *hookTurn) runHookEvent(ctx context.Context, ev enum.HookEvent, payload hookPayload, onEvent event.TurnEventHandler) valueobject.HookDecision {
	if h == nil || h.runner == nil {
		return valueobject.HookDecision{}
	}
	matches := h.set.Match(ev, payload.ToolName)
	if len(matches) == 0 {
		return valueobject.HookDecision{}
	}
	payload.HookEventName = ev.String()
	payload.SessionID = h.convID
	payload.Cwd = h.dir
	payload.Machine = h.machine
	payload.Model = h.model
	raw, err := json.Marshal(payload)
	if err != nil {
		h.warn("hook payload could not be built", "event", ev.String(), "error", err)
		return valueobject.HookDecision{}
	}
	verdicts := make([]valueobject.HookVerdict, len(matches))
	var wg sync.WaitGroup
	for i, m := range matches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := h.runner.Run(ctx, dservice.HookRunRequest{
				Event: ev, Matcher: m.Matcher, Command: m.HookCommand, Payload: raw, Dir: h.dir,
			})
			verdicts[i] = res.Verdict
			if res.Verdict.Outcome == valueobject.HookOutcomeFailed {
				h.warn("a hook failed", "event", ev.String(), "command", m.Command, "cause", res.Verdict.Detail)
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	if onEvent != nil {
		timer := time.NewTimer(hookStatusAfter)
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
			onEvent(event.NewStatusEvent(enum.TurnStatusRunningHooks, 0))
			<-done
		}
	} else {
		<-done
	}
	return valueobject.MergeHookVerdicts(verdicts)
}

// runRawInput is a call's arguments as the payload carries them: the JSON
// object itself, never a quoted string. Invalid JSON (a malformed call the
// argument check already refused) carries none.
func runRawInput(input string) json.RawMessage {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return nil
	}
	return json.RawMessage(trimmed)
}

// userPrompt runs the UserPromptSubmit hooks for one message (ADR-0023 §6).
// A block answers the refusal error the caller ends the turn with; added
// context is kept for the reminder runTurn appends after the message line.
func (h *hookTurn) userPrompt(ctx context.Context, prompt string, onEvent event.TurnEventHandler) error {
	if h == nil {
		return nil
	}
	decision := h.runHookEvent(ctx, enum.HookEventUserPromptSubmit, hookPayload{Prompt: prompt}, onEvent)
	if decision.Block {
		return hookBlockedError(decision.Reason())
	}
	if len(decision.Contexts) > 0 && !dservice.ConfinedWorkspace(ctx) {
		h.mu.Lock()
		// Appended, never replaced: several messages of one turn — a steer
		// and the next send — each add their own context.
		h.promptContexts = append(h.promptContexts, decision.Contexts...)
		h.mu.Unlock()
	}
	return nil
}

// toolPre runs the PreToolUse hooks for one call (ADR-0023 §6). The block is
// the call's own failed result; context the hooks added waits for the step's
// reminder.
func (h *hookTurn) toolPre(ctx context.Context, name, input, useID string, onEvent event.TurnEventHandler) valueobject.HookDecision {
	if h == nil {
		return valueobject.HookDecision{}
	}
	decision := h.toolPreEventFor(ctx, name, runRawInput(input), useID, onEvent)
	if len(decision.Contexts) > 0 && !dservice.ConfinedWorkspace(ctx) {
		h.note(name, strings.Join(decision.Contexts, "\n\n"), false)
	}
	return decision
}

// toolPreEventFor runs the PreToolUse hooks with the tool_input already
// shaped for the payload: the agent's own tools carry an object even when
// the agent sent something else (ADR-0023 §8).
func (h *hookTurn) toolPreEventFor(ctx context.Context, name string, toolInput json.RawMessage, useID string, onEvent event.TurnEventHandler) valueobject.HookDecision {
	if h == nil {
		return valueobject.HookDecision{}
	}
	return h.runHookEvent(ctx, enum.HookEventPreToolUse, hookPayload{
		ToolName: name, ToolInput: toolInput, ToolUseID: useID,
	}, onEvent)
}

// toolPreRequest runs the PreToolUse hooks for one permission request an
// agent raised (ADR-0023 §8): the decision, with the context it added and a
// block's reason kept as notes the agent reads with its next prompt. A
// confined turn keeps nothing.
func (h *hookTurn) toolPreRequest(ctx context.Context, name string, toolInput json.RawMessage, useID string, onEvent event.TurnEventHandler) valueobject.HookDecision {
	if h == nil {
		return valueobject.HookDecision{}
	}
	decision := h.toolPreEventFor(ctx, name, toolInput, useID, onEvent)
	if !dservice.ConfinedWorkspace(ctx) {
		if len(decision.Contexts) > 0 {
			h.note(name, strings.Join(decision.Contexts, "\n\n"), false)
		}
		if decision.Block && decision.Reason() != "" {
			h.note(name, decision.Reason(), false)
		}
	}
	return decision
}

// toolPost runs the PostToolUse hooks for a call that succeeded (ADR-0023
// §6): its output rides the payload, cut at hookToolOutputCap. It cannot undo
// the call — a block's reason and any context reach the model with the step's
// reminder.
func (h *hookTurn) toolPost(ctx context.Context, name, input, useID, output string, onEvent event.TurnEventHandler) valueobject.HookDecision {
	if h == nil {
		return valueobject.HookDecision{}
	}
	decision := h.toolPostEvent(ctx, name, input, useID, output, onEvent)
	if !dservice.ConfinedWorkspace(ctx) {
		if len(decision.Contexts) > 0 {
			h.note(name, strings.Join(decision.Contexts, "\n\n"), true)
		}
		if decision.Block && decision.Reason() != "" {
			h.note(name, decision.Reason(), true)
		}
	}
	return decision
}

// toolPostEvent runs the PostToolUse hooks for one call that succeeded and
// answers the decision without keeping what they added.
func (h *hookTurn) toolPostEvent(ctx context.Context, name, input, useID, output string, onEvent event.TurnEventHandler) valueobject.HookDecision {
	return h.toolPostEventFor(ctx, name, runRawInput(input), useID, output, onEvent)
}

// toolPostEventFor is toolPostEvent with the tool_input already shaped for
// the payload.
func (h *hookTurn) toolPostEventFor(ctx context.Context, name string, toolInput json.RawMessage, useID, output string, onEvent event.TurnEventHandler) valueobject.HookDecision {
	if h == nil {
		return valueobject.HookDecision{}
	}
	text, truncated := cutHookOutput(output, hookToolOutputCap)
	return h.runHookEvent(ctx, enum.HookEventPostToolUse, hookPayload{
		ToolName: name, ToolInput: toolInput, ToolUseID: useID,
		ToolResponse: &hookToolResponse{Output: text, Truncated: truncated},
	}, onEvent)
}

func (h *hookTurn) note(tool, text string, post bool) {
	h.mu.Lock()
	h.notes = append(h.notes, hookNote{Tool: tool, Text: text, Post: post})
	if post {
		h.postNotes = true
	}
	h.mu.Unlock()
}

// stop runs the Stop hooks for a reply that finished the model's work
// (ADR-0023 §6). applied is true when the turn may go on: at most
// maxStopHookBlocks blocks per turn, and never on the turn's last step.
// stop_hook_active is true from the second Stop run of the turn on.
func (h *hookTurn) stop(ctx context.Context, lastAssistant string, canContinue bool, onEvent event.TurnEventHandler) (decision valueobject.HookDecision, applied bool) {
	if h == nil {
		return valueobject.HookDecision{}, false
	}
	h.mu.Lock()
	active := h.stopActive
	h.mu.Unlock()
	decision = h.runHookEvent(ctx, enum.HookEventStop, hookPayload{
		StopHookActive: &active, LastAssistantMessage: lastAssistant,
	}, onEvent)
	h.mu.Lock()
	h.stopActive = true
	applied = decision.Block && canContinue && h.stopBlocks < maxStopHookBlocks
	if applied {
		h.stopBlocks++
	}
	h.mu.Unlock()
	return decision, applied
}

// toolHookReminder is the one reminder a step's tool hooks collected: the
// record name it is stored under and its body. ok is false when the step
// collected nothing.
func (h *hookTurn) toolHookReminder() (name, body string, ok bool) {
	if h == nil {
		return "", "", false
	}
	h.mu.Lock()
	if len(h.notes) == 0 {
		h.mu.Unlock()
		return "", "", false
	}
	notes, post := h.notes, h.postNotes
	h.notes, h.postNotes = nil, false
	h.mu.Unlock()
	name = "hook:PreToolUse"
	if post {
		name = "hook:PostToolUse"
	}
	return name, formatToolHookBody(notes), true
}

// formatToolHookBody renders one step's tool-hook texts: the shared lead
// sentence and one "<tool name>: <text>" entry per note, blank-line
// separated.
func formatToolHookBody(notes []hookNote) string {
	var b strings.Builder
	for i, n := range notes {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(n.Tool)
		b.WriteString(": ")
		b.WriteString(n.Text)
	}
	return hookToolReminder + "\n\n" + b.String()
}

// takePromptReminder answers the context the UserPromptSubmit hooks added
// and clears it, so the reminder lands once.
func (h *hookTurn) takePromptReminder() (name, body string, ok bool) {
	if h == nil {
		return "", "", false
	}
	h.mu.Lock()
	contexts := h.promptContexts
	h.promptContexts = nil
	h.mu.Unlock()
	if len(contexts) == 0 {
		return "", "", false
	}
	return "hook:UserPromptSubmit", hookPromptReminder + "\n\n" + strings.Join(contexts, "\n\n"), true
}

// promptHookReminder is takePromptReminder for the API turn: a confined turn
// shows its model no harness reminder, so there the context is dropped
// (ADR-0023 §7).
func (h *hookTurn) promptHookReminder(ctx context.Context) (name, body string, ok bool) {
	name, body, ok = h.takePromptReminder()
	if !ok || dservice.ConfinedWorkspace(ctx) {
		return "", "", false
	}
	return name, body, true
}

// takePendingReminders answers everything this turn added that still waits
// for a prompt — its prompt contexts, then its notes — as records ready for
// appendHookReminder, and clears them so nothing is kept twice.
func (h *hookTurn) takePendingReminders() []heldHookReminder {
	var out []heldHookReminder
	if name, body, ok := h.takePromptReminder(); ok {
		out = append(out, heldHookReminder{Name: name, Body: body})
	}
	if name, body, ok := h.toolHookReminder(); ok {
		out = append(out, heldHookReminder{Name: name, Body: body})
	}
	return out
}

// appendHookReminder appends one hook reminder to history (ADR-0023 §7): one
// harness user line wrapping the record the model reads. It only ever goes at
// the end, so the sent prefix stays as it was.
func (d Deps) appendHookReminder(ctx context.Context, convID string, conv *aggregate.Conversation, name, body string) (entity.Message, error) {
	user, err := entity.NewUserMessage(valueobject.UserInput{Text: entity.ReminderText(entity.RecordReminder(name, body))})
	if err != nil {
		return entity.Message{}, err
	}
	user.SetUserType(enum.LLMUserTypeHarness)
	conv.Append(user)
	if _, err := d.Convs.AppendMessage(ctx, convID, user); err != nil {
		return entity.Message{}, err
	}
	return user, nil
}

// flushToolHookNote appends the step's one tool-hook reminder, if its hooks
// added anything (ADR-0023 §6, §7), and any page notes the turn's watcher
// earned — each its own appended reminder, so nothing already sent is
// edited. A confined turn shows its model no harness reminder, so there
// the texts are dropped.
func (d Deps) flushToolHookNote(ctx context.Context, convID string, conv *aggregate.Conversation, ht *hookTurn) error {
	if err := d.drainAgentPageNotes(ctx, convID, conv); err != nil {
		return err
	}
	name, body, ok := ht.toolHookReminder()
	if !ok || dservice.ConfinedWorkspace(ctx) {
		return nil
	}
	_, err := d.appendHookReminder(ctx, convID, conv, name, body)
	return err
}

// hookPromptJudged reports whether one user line is a message the
// UserPromptSubmit hook judges (ADR-0023 §6): a message someone wrote — the
// owner, a contact, an automation, another thread. A system payload, a
// system event, and a harness line are not.
func hookPromptJudged(t enum.LLMUserType) bool {
	switch t {
	case "", enum.LLMUserTypeOrigin, enum.LLMUserTypeRelay, enum.LLMUserTypeDispatch:
		return true
	}
	return false
}

// hookTarget is the tool an executor ran for one call, as the tool events see
// it: its own wire name and arguments, also when mcp_call reached it
// (ADR-0023 §3). The zero value means no executor ran.
type hookTarget struct {
	Name  string
	Input string
}

// hookBlockedError is the refusal a UserPromptSubmit block ends the turn
// with: 422 hook_blocked, the reason in the message for the owner.
func hookBlockedError(reason string) error {
	msg := "A hook blocked this message."
	if r := strings.TrimSpace(reason); r != "" {
		msg = "A hook blocked this message: " + r
	}
	return apperror.NewCoded(422, CodeHookBlocked, msg, nil)
}

// hookPreBlockedText is the call's own failed result when a PreToolUse hook
// blocked it (ADR-0023 §6): the reason, when the hook gave one.
func hookPreBlockedText(reason string) string {
	if r := strings.TrimSpace(reason); r != "" {
		return "error: a PreToolUse hook blocked this call: " + r
	}
	return "error: a PreToolUse hook blocked this call"
}

// cutHookOutput bounds a tool output for the PostToolUse payload at limit
// bytes on a rune boundary, so the JSON stays valid UTF-8.
func cutHookOutput(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// hookToolInput is the tool_input object a tool event carries (ADR-0023 §8):
// the input itself when it is a JSON object, else {"path": <first path>,
// "input": <the raw input as a string>} — path omitted when none is known.
func hookToolInput(input string, paths []string) json.RawMessage {
	trimmed := strings.TrimSpace(input)
	if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	fallback := struct {
		Path  string `json:"path,omitempty"`
		Input string `json:"input"`
	}{Input: input}
	for _, p := range paths {
		if p = strings.TrimSpace(p); p != "" {
			fallback.Path = p
			break
		}
	}
	raw, err := json.Marshal(fallback)
	if err != nil {
		return nil
	}
	return raw
}

// emitHookBlockedNotice tells the owner a steered message was refused: the
// notice carries the hook's reason, and the steer recall the same block
// emits returns the words to the draft.
func emitHookBlockedNotice(onEvent event.TurnEventHandler, herr error) {
	if onEvent == nil {
		return
	}
	onEvent(event.NewNoticeEvent(enum.NoticeWarning, "Message not sent", herr.Error()))
}

// hookBlockedSteer settles one steered entry a UserPromptSubmit hook refused
// (ADR-0023 §6, §8) and answers whether the turn must end with herr.
//
// An entry with no record is withdrawn: its receipt and its durable
// acceptance go to recalled, the chat that sent it hears the refusal, and the
// owner gets the notice — with the steer recall, the words return to the
// draft. An entry whose line another room already recorded stays in the room:
// an API turn ends with the error (endOnRecord); an agent turn does not give
// the line to the agent — its receipt and durable acceptance are marked
// persisted and the notice goes out — and the turn goes on.
func (d Deps) hookBlockedSteer(ctx context.Context, convID string, e steeringEntry, herr error, onEvent event.TurnEventHandler, endOnRecord bool) (end bool) {
	if e.record != nil {
		if endOnRecord {
			return true
		}
		if e.receipt != nil {
			e.receipt.markPersisted()
		}
		if e.input.InputID != "" && d.Inputs != nil {
			if err := d.Inputs.MarkPersisted(ctx, e.input.InputID, time.Now()); err == nil && d.InputQueueChanged != nil {
				d.InputQueueChanged(convID)
			}
		}
		emitHookBlockedNotice(onEvent, herr)
		return false
	}
	if e.receipt != nil {
		e.receipt.markRecalled()
	}
	if e.input.InputID != "" && d.Inputs != nil {
		if rerr := d.Inputs.RecallClaimed(context.WithoutCancel(ctx), e.input.InputID, time.Now()); rerr != nil && d.Log != nil {
			d.Log.Warn("a blocked steer could not leave the queue", "conversation", convID, "error", rerr)
		}
	}
	if d.InputQueueChanged != nil {
		d.InputQueueChanged(convID)
	}
	if e.input.Chat != nil && d.ChannelRefused != nil {
		d.ChannelRefused(*e.input.Chat)
	}
	if onEvent != nil {
		onEvent(event.NewSteerRecalledEvent(e.input.InputID))
	}
	emitHookBlockedNotice(onEvent, herr)
	return false
}

// relayedHook answers the snapshot one relayed MCP call's hooks run from
// (ADR-0023 §8): the room's live turn when one runs — its snapshot, kept for
// the whole turn — else a fresh read of the owner's file for this call alone,
// with the room's workspace as directory.
func (d Deps) relayedHook(ctx, turn context.Context, convID string) *hookTurn {
	// The grant's scope carries the turn's own context: its snapshot is the
	// live turn's (an owner token has none — turn is nil). The bound request
	// and a registry lookup answer next.
	if turn != nil {
		if ht := hookTurnFrom(turn); ht != nil {
			return ht
		}
	}
	if ht := d.HookRooms.liveTurn(convID); ht != nil {
		return ht
	}
	if ht := hookTurnFrom(ctx); ht != nil {
		return ht
	}
	if d.Hooks == nil || d.HookRunner == nil {
		return nil
	}
	dir, model := "", ""
	if d.Convs != nil {
		if conv, err := d.Convs.Load(ctx, convID); err == nil {
			dir, model = conv.Workspace(), conv.ModelID()
		}
	}
	return d.readHooks(ctx, convID, model, dir, "")
}

// RelayedToolHooks runs the owner's tool hooks around one relayed MCP call
// (ADR-0023 §8): the tools an agent reaches through NusaShell's own MCP
// servers pass here, on the HTTP relay's own goroutine. A non-empty refusal
// is the call's failed result and nothing runs; after is called once with the
// call's output and answers what the hooks add to that same result, "" for
// nothing. Nil runs no hooks.
func (d Deps) RelayedToolHooks(ctx, turn context.Context, convID, server, tool string, args json.RawMessage) (refusal string, after func(output string, failed bool) string) {
	ht := d.relayedHook(ctx, turn, convID)
	if ht == nil {
		return "", nil
	}
	name := "mcp__" + server + "__" + tool
	input := runRawInput(string(args))
	confined := dservice.ConfinedWorkspace(ctx) || (turn != nil && dservice.ConfinedWorkspace(turn))
	decision := ht.toolPreEventFor(ctx, name, input, "", nil)
	if decision.Block {
		return hookPreBlockedText(decision.Reason()), nil
	}
	pre := ""
	if len(decision.Contexts) > 0 && !confined {
		pre = strings.Join(decision.Contexts, "\n\n")
	}
	return "", func(output string, failed bool) string {
		var notes []hookNote
		if pre != "" {
			notes = append(notes, hookNote{Tool: name, Text: pre})
		}
		// A failed call runs no PostToolUse hooks; what the pre hooks added
		// still comes back with it.
		if !failed {
			post := ht.toolPostEventFor(ctx, name, input, "", output, nil)
			if !confined {
				if len(post.Contexts) > 0 {
					notes = append(notes, hookNote{Tool: name, Text: strings.Join(post.Contexts, "\n\n"), Post: true})
				}
				if post.Block && post.Reason() != "" {
					notes = append(notes, hookNote{Tool: name, Text: post.Reason(), Post: true})
				}
			}
		}
		if len(notes) == 0 {
			return ""
		}
		record := "hook:PreToolUse"
		for _, n := range notes {
			if n.Post {
				record = "hook:PostToolUse"
			}
		}
		return entity.ReminderText(entity.RecordReminder(record, formatToolHookBody(notes)))
	}
}

// hookTurnCommand reports whether a message reaches the agent as a slash
// command — the agent would take it as a command, not as a message, so the
// hook context waits for the message after it (ADR-0023 §8). It reads the
// message the same way the runtime's prompt rendering does.
func hookTurnCommand(m entity.Message) bool {
	return dservice.AgentPromptCommand(valueobject.UserInput{
		Text:        m.ModelText(),
		References:  m.References(),
		Attachments: m.Attachments(),
		Annotations: m.Annotations(),
	})
}

// takeHookContext appends one stored harness reminder per kind for an agent
// prompt (ADR-0023 §8): what the room held, then this turn's prompt contexts,
// then its notes. It answers the lines it stored, which the prompt sends
// after the message. A slash command takes nothing — the context waits for the
// message after it — and a confined turn drops what it added itself.
func (d Deps) takeHookContext(ctx context.Context, convID string, conv *aggregate.Conversation, ht *hookTurn, command bool) ([]entity.Message, error) {
	if dservice.ConfinedWorkspace(ctx) {
		// A confined turn shows its model no harness reminder: what it added
		// is dropped, and what the room holds waits for a turn that may read it.
		ht.takePendingReminders()
		return nil, nil
	}
	if command {
		// The context waits for the message after the slash command.
		return nil, nil
	}
	items := append(d.HookRooms.takeHeld(convID), ht.takePendingReminders()...)
	// The page watch's notes ride the same path: each becomes one stored
	// harness reminder before the prompt.
	if w := agentPageWatchFrom(ctx); w != nil {
		for _, body := range w.TakeNotes() {
			items = append(items, heldHookReminder{Name: agentPageReminderName, Body: body})
		}
	}
	if len(items) == 0 {
		return nil, nil
	}
	out := make([]entity.Message, 0, len(items))
	for _, it := range items {
		msg, err := d.appendHookReminder(ctx, convID, conv, it.Name, it.Body)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, nil
}

// hookStopBody is the Stop reminder's body: the lead sentence and the hook's
// reason, when it gave one.
func hookStopBody(reason string) string {
	if r := strings.TrimSpace(reason); r != "" {
		return hookStopReminder + "\n\n" + r
	}
	return hookStopReminder
}

// hookBlockedToolText is the notice of a tool call a PreToolUse hook blocked
// at a permission request (ADR-0023 §8): the tool name and the hook's reason,
// the tool name alone when the hook gave none.
func hookBlockedToolText(name, reason string) string {
	if r := strings.TrimSpace(reason); r != "" {
		return name + ": " + r
	}
	return name
}

// hookResendKey carries the hook reminder lines a resumed message carries
// again after it: the lines are already stored, so the prompt reuses them and
// writes none (ADR-0023 §8).
type hookResendKey struct{}

// withHookResend binds the stored reminder lines a resumed prompt sends again
// after its message.
func withHookResend(ctx context.Context, lines []entity.Message) context.Context {
	if len(lines) == 0 {
		return ctx
	}
	return context.WithValue(ctx, hookResendKey{}, lines)
}

// hookResend answers the stored reminder lines a resumed prompt sends again.
func hookResend(ctx context.Context) []entity.Message {
	lines, _ := ctx.Value(hookResendKey{}).([]entity.Message)
	return lines
}
