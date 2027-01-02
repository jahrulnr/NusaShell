package aggregate

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Edit targets — the application layer maps them to status codes.
var (
	ErrMessageNotFound = errors.New("message not found")
	ErrNotUserMessage  = errors.New("only user messages are editable")
)

// Conversation is the aggregate root for a provider-agnostic LLM
// conversation. It holds dialogue state only; routing concerns such as
// provider style and model are decided per request by the service layer, so
// a single history can be translated to any wire and survive model fallback.
// Slice and map getters share internal storage by design — this is an
// internal domain, not a defensive boundary.
type Conversation struct {
	id         string
	providerID string      // bound provider/account id for resume — strict DDD: aggregate roots reference by id, resolved via Provider repository
	modelID    string      // bound model id on that providerID — Send may still override per request
	effort     enum.Effort // reasoning effort the owner picked for the room; unset = the model's configured effort
	upstream   string      // aggregator backend the owner pinned for the room; "" = the provider decides
	personaID  string      // the persona the owner picked for the room; "" = DefaultPersonaID
	fusionID   string      // the fusion the room leads; "" = the room runs alone
	// comboID is the model combo the room's turns run on; "" = the bound
	// runtime itself. The binding beside it is the member that served last.
	comboID string
	// marks is what the room is for — resident, watch, a fusion side,
	// sandboxed — as one value whose Role is the only derivation.
	// A room holds at most one role; claimMarks is the shared check.
	marks valueobject.RoomMarks
	// sidePrepared marks a side room the lead's worker reserved before the
	// first handoff; storage clears it when that handoff is appended.
	sidePrepared bool
	// retainedSides are a lead's pointers to its newest detached room of
	// each side; empty on side rooms and on leads without one.
	retainedSides map[enum.RoomRole]valueobject.RetainedSide
	systemPrompt  string
	head          string            // committed system head; "" = not yet committed
	announced     map[string]string // section name -> text last announced to the model
	title         string            // optional display title for conversation lists
	workspace     string            // absolute directory the room's tools work in; empty = the delivery's default
	environment   enum.Environment
	// environmentTargetID names the stored execution target the
	// environment binding points at — an SSH target's id. Empty is legal
	// in storage for preexisting or imported unbound records; such a room
	// is not eligible for execution until a target is bound.
	environmentTargetID string
	agentID             string                   // bound external agent; empty = the model runtime
	studio              enum.ModelType           // media kind a studio room generates; empty = a chat room
	studioOptions       valueobject.MediaOptions // the studio room's generation options
	studioParams        valueobject.StudioParams // call-owned generation fields for a studio room
	agentSession        string                   // the agent's own session handle, opaque to the domain
	// agentReadThrough is the last message the bound agent's session has
	// seen, "" when it has seen them all. parkedSessions are the sessions of
	// a combo's other agents, by agent id. Both are used on a combo only.
	agentReadThrough    string
	parkedSessions      map[string]valueobject.AgentSession
	agentOptionsByModel map[string]valueobject.ConfigSelections // session-option picks keyed by ParseAgentModelID base
	agentContext        valueobject.AgentContext                // what the agent last reported about its session's context; belongs to agentSession
	agentTitle          string                                  // the title an agent last gave the room; a title that differs is the owner's
	projectID           string                                  // owning project; empty = none
	automationID        string                                  // automation that owns the room when it has no project; empty = none
	pinned              bool                                    // kept at the top of the owner's list
	memoryOff           bool                                    // the owner keeps memory out of this room
	label               string                                  // short @handle chats use to name the room; "" = none
	// labelBase is the label a room not saved yet asks for — a role label
	// ("automation-daily") in place of the allocator's animal. It is a wish
	// the store satisfies when it writes the room: the store hands out the
	// unique handle, and a room that already exists ignores it. Never
	// persisted, never on the wire.
	labelBase string
	routing   *valueobject.Routing // nil = the server's default routing
	messages  []entity.Message
	tools     []valueobject.ToolSchema
	// toolFamilies is the room's active set of deferred built-in tool
	// families — sorted, deduplicated, sticky for the room's life. Which
	// names are valid families is application policy; the domain only
	// keeps the set.
	toolFamilies []string
	usage        valueobject.Usage
	// terminal is the last turn's stored outcome: "completed", "failed",
	// "interrupted", or "" when none was stored. Any other word cannot be
	// read. It is not a lifecycle — a list derives that from this word
	// together with whether a turn is live.
	terminal string
	// failure is the public outcome behind a failed terminal. It is not a
	// message: a failed turn has no assistant answer to replay.
	failure *valueobject.TurnFailure
	// interruption is the outcome behind an interrupted terminal — why the
	// turn was cut and when. Like failure it is room state, not a message:
	// a turn cut before its reply has no assistant line to carry the cause.
	interruption *valueobject.TurnInterruption
	// continueChain counts the automatic continuations this turn chain has
	// already spent, across every interruption record replacement — the
	// crash-loop budget (ADR-0005 decision 7 as amended). It survives a
	// continuable interruption overwriting the last and resets when the
	// chain breaks: a completed or failed outcome, or a cut the owner or
	// a leaving caller caused.
	continueChain int
	// completionHold holds the room's unread completions for the owner: a
	// turn that failed with a public 4xx/5xx status sets it, and only a
	// completed owner's own turn clears it — a machine turn's success leaves
	// it standing. Independent of the outcome triple: a channel turn that
	// completes writes its own terminal word and keeps the hold.
	completionHold bool
	// autoContinue is the room's pick for resuming an interrupted turn;
	// "" inherits the server default.
	autoContinue enum.AutoContinue
	// promptCacheRejected marks that this turn's provider refused the optional
	// prompt-cache TTL object. It is turn-scoped, not room state: the aggregate
	// is loaded per turn and this field is never persisted, so the next turn
	// starts allowed again. The provider call that met the rejection sets it,
	// and later calls in the same turn omit the object.
	promptCacheRejected bool
	// toolReplayFilter scopes which tool calls the model replay may show —
	// a confined contact's turn hides records its grant does not cover.
	// Turn-scoped like promptCacheRejected: never persisted, never applied
	// to the live history, only to the ModelReplay view.
	toolReplayFilter func(entity.ToolCall) bool
	// messageReplayFilter drops whole messages from the replay window on
	// the same terms: a confined turn must not read canonical announcements
	// its fresh-rendered prompt already covers within its grant. Turn-scoped
	// like toolReplayFilter: the stored history keeps every message.
	messageReplayFilter func(entity.Message) bool
	// speakerBriefs keyed "channel|externalId" names the group members
	// whose owner brief ModelReplay renders beside their first line in
	// the window. Turn-scoped like toolReplayFilter: never persisted,
	// only applied to the replay view's copies.
	speakerBriefs map[string]valueobject.SpeakerNote
	// refusedInputs is what each bound provider/model proved it refuses in
	// this room, keyed "providerID/modelID" → input modalities. A turn's
	// probe learns it when a resend without the media lands; every later
	// turn, fold, and keep-alive encodes the same placeholders, so the
	// prompt-cache prefix stays stable. Persisted in meta — the learning
	// belongs to the room, not the catalog.
	refusedInputs map[string][]enum.Modality
}

// refusedInputsKey scopes one provider/model pair's learned refusals.
func refusedInputsKey(providerID, modelID string) string {
	return providerID + "/" + modelID
}

// RefuseInput records that providerID/modelID refused mod in this room —
// learned by a probe whose resend without mod landed.
func (c *Conversation) RefuseInput(providerID, modelID string, mod enum.Modality) {
	key := refusedInputsKey(providerID, modelID)
	if c.refusedInputs == nil {
		c.refusedInputs = make(map[string][]enum.Modality)
	}
	if !slices.Contains(c.refusedInputs[key], mod) {
		c.refusedInputs[key] = append(c.refusedInputs[key], mod)
	}
}

// RefusedInputs returns the input modalities providerID/modelID refused in
// this room — empty when it refused nothing or was never probed.
func (c *Conversation) RefusedInputs(providerID, modelID string) []enum.Modality {
	return c.refusedInputs[refusedInputsKey(providerID, modelID)]
}

// RefusedInputsMap is the whole learned set, keyed "providerID/modelID" —
// the shape the repository persists in meta.
func (c Conversation) RefusedInputsMap() map[string][]enum.Modality {
	return cloneModalityMap(c.refusedInputs)
}

// RestoreRefusedInputs hydrates the stored learned set — meta decode.
func (c *Conversation) RestoreRefusedInputs(m map[string][]enum.Modality) {
	c.refusedInputs = cloneModalityMap(m)
}

// ModelInRoom is the model as this room may use it: the catalog entry plus
// what this room proved its provider refuses. Every request that encodes
// the room's history — turn, fold, keep-alive — resolves through it so all
// of them see the same refusals.
func (c *Conversation) ModelInRoom(providerID string, model entity.Model) entity.Model {
	return model.RefusingInput(c.RefusedInputs(providerID, model.ID()))
}

func cloneModalityMap(m map[string][]enum.Modality) map[string][]enum.Modality {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string][]enum.Modality, len(m))
	for k, v := range m {
		out[k] = slices.Clone(v)
	}
	return out
}

// MarkPromptCacheRejected records that the provider refused the prompt-cache
// option (the completion TTL object, the messages cache_control), so the rest of this turn sends the request without it.
func (c *Conversation) MarkPromptCacheRejected() { c.promptCacheRejected = true }

// PromptCacheRejected reports whether this turn already had that option
// refused. A new turn loads a fresh aggregate, so it is false again.
func (c *Conversation) PromptCacheRejected() bool { return c.promptCacheRejected }

// SetToolReplayFilter binds the predicate ModelReplay applies to every
// message's tool calls. It is turn-scoped and never persisted: the stored
// history keeps every record, only the replay view is scoped.
func (c *Conversation) SetToolReplayFilter(allow func(entity.ToolCall) bool) {
	c.toolReplayFilter = allow
}

// SetMessageReplayFilter binds the predicate ReplayWindow applies to every
// message before it enters the model's view: false drops the message
// entirely. Turn-scoped like SetToolReplayFilter — never persisted, never
// applied to the live history.
func (c *Conversation) SetMessageReplayFilter(allow func(entity.Message) bool) {
	c.messageReplayFilter = allow
}

// SetSpeakerBriefs binds the group members' briefs ModelReplay renders
// beside each speaker's first line in the window, keyed
// "channel|externalId". It is turn-scoped and never persisted: the
// stored history keeps no brief, only the replay copies carry one.
func (c *Conversation) SetSpeakerBriefs(notes map[string]valueobject.SpeakerNote) {
	c.speakerBriefs = notes
}

// DefaultEnvironment is the execution binding every room starts with —
// local until SetEnvironment rebinds it.
const DefaultEnvironment = enum.EnvironmentLocal

// NewConversation creates the aggregate. An empty id mints a fresh c_<hex>
// — the caller reads it back via ID().
func NewConversation(id string) (*Conversation, error) {
	vo, err := valueobject.NewID("c", id)
	if err != nil {
		return nil, err
	}
	return &Conversation{id: vo.String(), environment: DefaultEnvironment}, nil
}

// Fork returns the aggregate for a copy of this room: a fresh id, the same
// runtime bindings, persona, workspace, environment, project, memory
// setting, and agent session options, and the same title. A room still on its default
// title keeps it, so the copy auto-titles on its first send; any other title
// gains the "(fork)" marker.
//
// The copy drops what belongs to one room rather than to its content — the
// @label, reply routing, pin, the agent's own session handle and context
// report, the title an agent gave the room, approval rules, the saved view,
// and accumulated usage — and starts with no
// history: the repository copies the stored messages in.
func (c Conversation) Fork() (*Conversation, error) {
	fork, err := NewConversation("")
	if err != nil {
		return nil, err
	}
	fork.title = c.title
	if c.title != "" && !c.TitleIsDefault() {
		fork.title = forkTitle(c.title)
	}
	if err := fork.copyBinding(c); err != nil {
		return nil, err
	}
	fork.studioOptions = c.studioOptions
	fork.studioParams = c.studioParams
	fork.effort = c.effort
	fork.upstream = c.upstream
	fork.personaID = c.personaID
	// A fork of a lead runs the same fusion and opens its own side rooms on
	// its first handoffs; a fork of a side room is an ordinary room.
	fork.fusionID = c.fusionID
	// The bound pair lands before the workspace: a changed environment or
	// target clears the stored cwd, and the fork keeps its source's.
	if err := fork.SetEnvironment(c.environment, c.environmentTargetID); err != nil {
		return nil, err
	}
	fork.workspace = c.workspace
	if err := fork.SetProject(c.projectID); err != nil {
		return nil, err
	}
	// The sandbox mark copies with the history: a fork of a sandboxed
	// room reads the same strangers' text, so its turns stay confined too.
	fork.marks.Sandboxed = c.marks.Sandboxed
	fork.memoryOff = c.memoryOff
	fork.autoContinue = c.autoContinue
	fork.toolFamilies = slices.Clone(c.toolFamilies)
	fork.head = c.head
	fork.announced = maps.Clone(c.announced)
	fork.refusedInputs = cloneModalityMap(c.refusedInputs)
	return fork, nil
}

// forkTitle marks a copy's title, keeping the marker inside the display
// bound every title respects.
func forkTitle(source string) string {
	const marker = " (fork)"
	title := titleFrom(source)
	room := maxTitleRunes - len([]rune(marker)) - 1
	if r := []rune(title); len(r) > room {
		title = strings.TrimSpace(string(r[:room])) + "…"
	}
	return title + marker
}

// copyBinding copies one binding onto a fresh room. The kind decides which
// constructor runs. Callers do not.
func (c *Conversation) copyBinding(src Conversation) error {
	c.comboID = src.comboID
	switch src.Runtime() {
	case enum.RuntimeHarness:
		c.SetProviderID(src.providerID)
		c.SetModelID(src.modelID)
		return nil
	case enum.RuntimeStudio:
		if err := c.SetStudio(src.studio); err != nil {
			return err
		}
		c.SetProviderID(src.providerID)
		c.SetModelID(src.modelID)
		return nil
	case enum.RuntimeAgent:
		if err := c.BindAgent(src.agentID); err != nil {
			return err
		}
		c.agentOptionsByModel = cloneAgentOptionsMap(src.agentOptionsByModel)
		return nil
	}
	return fmt.Errorf("unknown runtime %q", src.Runtime())
}

// ErrRoomBound refuses another room's binding on a room that has its own.
var ErrRoomBound = errors.New("this thread already has a model of its own")

// AdoptBinding gives a room that never picked a runtime all that src runs on:
// its runtime and model with the effort, upstream, and session options that
// ride them, and the fusion src leads. It copies the binding whole, so a kind
// copyBinding learns is a kind a room can adopt. Afterwards the two rooms are
// independent.
func (c *Conversation) AdoptBinding(src Conversation) error {
	if !c.Unbound() {
		return ErrRoomBound
	}
	if src.Unbound() {
		return nil
	}
	if err := c.copyBinding(src); err != nil {
		return err
	}
	c.modelID = src.modelID
	c.effort, c.upstream = src.effort, src.upstream
	return c.SetFusion(src.LedFusion())
}

// Append adds a message to the conversation history.
func (c *Conversation) Append(m entity.Message) {
	c.messages = append(c.messages, m)
}

// ApplyReply records one attempt's reply: its usage, the refused cache
// option, and the message when it kept one. It is the one place a
// text-model reply enters a conversation.
func (c *Conversation) ApplyReply(r entity.TextReply) {
	c.AddUsage(r.Usage)
	if r.PromptCacheRejected {
		c.MarkPromptCacheRejected()
	}
	if r.Message != nil {
		c.Append(*r.Message)
	}
}

// Compact replaces messages[:dropBefore] with a summary message — the live
// history becomes [summary] + retained. retained is the caller-supplied
// surviving tail, in order; adapters may have stripped replay artifacts
// that no longer validate against the rewritten prefix. The caller must
// pick a boundary that does not split a tool-call/result pair, which would
// leave orphaned results on the wire. dropBefore is clamped to the history
// bounds.
func (c *Conversation) Compact(summary entity.Message, dropBefore int, retained []entity.Message) {
	if dropBefore < 0 {
		dropBefore = 0
	}
	if dropBefore > len(c.messages) {
		dropBefore = len(c.messages)
	}
	// dropBefore is the boundary. A retained tail that is not exactly the
	// live messages from that index (sanitizers may rewrite optional
	// content, not which messages survive) would drop history with no
	// error. Derive the tail from the aggregate instead.
	live := c.messages[dropBefore:]
	if !sameMessageIDs(live, retained) {
		retained = live
	}
	c.messages = append([]entity.Message{summary}, retained...)
	// The committed head and the section texts it announced describe the
	// pre-fold context: the running turn commits a new head right after its
	// fold, and a fold outside a turn leaves that to the next one.
	c.head, c.announced = "", nil
}

func sameMessageIDs(live, retained []entity.Message) bool {
	if len(live) != len(retained) {
		return false
	}
	for i := range live {
		if live[i].ID() != retained[i].ID() {
			return false
		}
	}
	return true
}

// CanManualCompact reports whether a manual checkpoint can fold history.
// The live tail has to be longer than the messages that stay afterwards.
// A tail that is only a previous checkpoint plus the kept messages is
// still longer than keepTail, so another explicit fold is allowed.
func (c *Conversation) CanManualCompact(keepTail int) bool {
	if !c.Runtime().HarnessOwnsContext() {
		return false
	}
	if keepTail < 0 {
		keepTail = 0
	}
	return len(c.messages) > keepTail
}

// RewriteFrom replaces a user message's text, references, and attachments
// and drops every message after it — the edit-and-regenerate primitive:
// the live history ends at the edited message, so the caller resends the
// turn from that point. Annotations and the line's provenance stay as
// stored: the input carries none of them. Only
// messages the aggregate currently holds are candidates; ids outside it
// report ErrMessageNotFound (sealed archives are the repository's
// concern — see RewriteFrom on the Conversation port).
//
// In an agent room the rewrite also drops the agent's session: the agent
// still remembers the dropped turns, so the next turn opens a fresh
// session that gets this record's recap instead. A rewrite the repository
// does on a sealed segment follows the same rule through ForgetAgentSession.
func (c *Conversation) RewriteFrom(msgID string, in valueobject.UserInput) error {
	i, err := c.editTarget(msgID)
	if err != nil {
		return err
	}
	// The text and its selections must agree before anything mutates —
	// SetReferences validates against the new content.
	if err := valueobject.CheckReferences(in.Text, in.References); err != nil {
		return err
	}
	m := &c.messages[i]
	m.SetContent(in.Text)
	if err := m.SetReferences(in.References); err != nil {
		return err
	}
	m.SetAttachments(in.Attachments)
	dropped := c.messages[i+1:]
	c.messages = c.messages[:i+1]
	// Dead region still aliases the backing array — zero it or every
	// edited-away message stays reachable for the room's lifetime.
	clear(dropped)
	c.ForgetAgentSession()
	return nil
}

// editTarget finds the message a rewrite replaces: the user line with that id,
// when the aggregate holds it and it is the owner's own words. RewriteFrom and
// EditCapture both decide through it, so they cannot disagree.
func (c *Conversation) editTarget(msgID string) (int, error) {
	for i := range c.messages {
		if c.messages[i].ID() != msgID {
			continue
		}
		if !c.messages[i].Editable() {
			// Synthetic user-role messages (compaction checkpoints) are
			// not the user's words — editing one would rewrite a system
			// artifact as if the user had said it.
			return 0, ErrNotUserMessage
		}
		return i, nil
	}
	return 0, ErrMessageNotFound
}

// EditCapture reads what RewriteFrom would replace and drop: the target's
// current text and a copy of every message after it. It changes nothing, and ok
// is false wherever RewriteFrom would refuse. The copy is a shallow clone, which
// is enough: RewriteFrom clears its own backing array, so the returned slice is
// the only remaining reference to the dropped messages.
func (c *Conversation) EditCapture(msgID string) (previous string, tail []entity.Message, ok bool) {
	i, err := c.editTarget(msgID)
	if err != nil {
		return "", nil, false
	}
	return c.messages[i].Content(), slices.Clone(c.messages[i+1:]), true
}

// ClearHistory empties the room's dialogue while keeping its identity: the
// messages go, and the agent's session handle and context report go with them
// so the next turn opens a fresh agent-side session. Everything else — title,
// provider or agent binding and its options, workspace, environment, project,
// label, routing, pin, memory setting, and accumulated usage — stays. The
// deferred tool-family set resets with the history: a cleared room starts
// from the lean catalog again. The repository's Clear persists exactly this
// post-state.
func (c *Conversation) ClearHistory() {
	clear(c.messages)
	c.messages = nil
	c.toolFamilies = nil
	c.head, c.announced = "", nil
	c.ForgetAgentSession()
}

// ForgetAgentSession drops the agent's session handle after this record
// stopped matching what the agent remembers (a history rewrite); the next
// agent turn opens a fresh session with a recap.
// A combo's other agents remember the same dropped messages, so their
// sessions go too.
func (c *Conversation) ForgetAgentSession() {
	c.forgetSession()
	c.parkedSessions = nil
}

// forgetSession drops the agent's session handle and with it the context
// report, which described that session and means nothing for the next one.
func (c *Conversation) forgetSession() {
	c.agentSession, c.agentReadThrough = "", ""
	c.agentContext = valueobject.AgentContext{}
}

// Last returns the most recent message, or nil when the history is empty.
// The pointer aliases the live history — it detaches silently once Append
// reallocates the backing array, so callers must re-fetch after appending.
func (c *Conversation) Last() *entity.Message {
	if len(c.messages) == 0 {
		return nil
	}
	return &c.messages[len(c.messages)-1]
}

// AnsweredSinceInput reports whether an assistant message with text follows
// the room's latest input line. The input line is the newest user-role
// message whose type is not system or compaction (origin, relay and event all
// count). Text means non-empty content after TrimSpace, or a text part with
// non-empty text.
func (c *Conversation) AnsweredSinceInput() bool {
	for i, m := range slices.Backward(c.messages) {

		if m.Role() != enum.RoleUser {
			continue
		}
		if t := m.UserType(); t == enum.LLMUserTypeSystem || t == enum.LLMUserTypeCompaction {
			continue
		}
		if m.Reminder() {
			continue
		}
		for _, a := range c.messages[i+1:] {
			if a.Role() != enum.RoleAssistant {
				continue
			}
			if strings.TrimSpace(a.Content()) != "" {
				return true
			}
			for _, p := range a.Parts() {
				if p.Kind == entity.MessagePartText && strings.TrimSpace(p.Text) != "" {
					return true
				}
			}
		}
		return false
	}
	return false
}

// maxTitleRunes bounds a display title.
const maxTitleRunes = 80

// titleFrom collapses a display-title candidate to a label: its first
// line with the whitespace folded, bounded — a title names a thread, so
// it never carries a message body or the header lines one starts with.
func titleFrom(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > maxTitleRunes {
		line = strings.TrimSpace(string(r[:maxTitleRunes-1])) + "…"
	}
	return line
}

// SetTitle records the display title shown in conversation lists — set by
// the application (user rename or auto-generated from the first turn).
// The candidate normalizes to one bounded line.
func (c *Conversation) SetTitle(title string) {
	c.title = titleFrom(title)
}

// TitleIsDefault reports whether the title is still the one a room starts
// with: the first message's head, normalized the way SetTitle stores it.
// A room titled any other way was named by someone — the owner, a title
// model, or an agent.
func (c Conversation) TitleIsDefault() bool {
	for _, m := range c.messages {
		if m.Role() == enum.RoleUser && m.UserType().OwnerInput() {
			return c.title == titleFrom(m.Content())
		}
	}
	return false
}

// AdoptAgentTitle takes the title the bound agent suggests, and reports
// whether the room's title changed. An agent names a room that has not been
// named: its title is still the default, or is the one the agent gave
// before. A title anyone else set stays.
func (c *Conversation) AdoptAgentTitle(title string) bool {
	// An agent's suggestion folds to one line rather than cutting at
	// its first — it means a title, not a message — under the same bound.
	title = strings.Join(strings.Fields(title), " ")
	if r := []rune(title); len(r) > maxTitleRunes {
		title = strings.TrimSpace(string(r[:maxTitleRunes-1])) + "…"
	}
	if !c.Runtime().QueriesAgentSessionOptions() || title == "" || title == c.title {
		return false
	}
	if c.title != "" && !c.TitleIsDefault() && c.title != c.agentTitle {
		return false
	}
	c.title, c.agentTitle = title, title
	return true
}

// AgentTitle is the title an agent last gave the room, "" when none did.
func (c Conversation) AgentTitle() string { return c.agentTitle }

// RestoreAgentTitle records the title an agent gave the room, as stored.
// Hydration only.
func (c *Conversation) RestoreAgentTitle(title string) { c.agentTitle = title }

// SetSystemPrompt records the conversation-level instruction. Adapters map
// it to the provider-specific channel (instructions, system param, or a
// system/developer message).
func (c *Conversation) SetSystemPrompt(prompt string) {
	c.systemPrompt = prompt
}

// CommitHead records the room's committed system head and the text of
// each head section the model has already been told. The texts are
// copied — the caller keeps its map. Only a fold or a cleared history
// discards them; a committed head is never rewritten.
func (c *Conversation) CommitHead(head string, texts map[string]string) {
	c.head = head
	c.announced = maps.Clone(texts)
}

// Head is the committed system head; "" until a turn commits one.
func (c Conversation) Head() string { return c.head }

// HeadCommitted reports whether the room carries a committed system head.
func (c Conversation) HeadCommitted() bool { return c.head != "" }

// Announced maps each head section to the text the model was last told —
// a copy, so a caller cannot mutate the aggregate's.
func (c Conversation) Announced() map[string]string { return maps.Clone(c.announced) }

// Announce records the text last announced to the model for one head
// section.
func (c *Conversation) Announce(section, text string) {
	if c.announced == nil {
		c.announced = make(map[string]string)
	}
	c.announced[section] = text
}

// Unannounce drops one announced baseline without telling the model —
// for keys this binary no longer recognizes.
func (c *Conversation) Unannounce(key string) {
	delete(c.announced, key)
}

// SetTools records this conversation's registered tool catalog — including
// harness-side `ToolPermissionSystem` entries like the workspace record.
// Adapters emit only the `CallableByAgent` subset as the provider's tool
// definition array.
func (c *Conversation) SetTools(tools []valueobject.ToolSchema) {
	c.tools = tools
}

// ActivateToolFamilies adds family names to the room's active deferred
// set — idempotent, kept sorted and deduplicated. It returns the names
// this call newly added, in sorted order. The application validates the
// names against its family table before calling; the domain stores what
// it is given.
func (c *Conversation) ActivateToolFamilies(names ...string) (added []string) {
	for _, name := range names {
		if !slices.Contains(c.toolFamilies, name) {
			c.toolFamilies = append(c.toolFamilies, name)
			added = append(added, name)
		}
	}
	if len(added) > 0 {
		slices.Sort(c.toolFamilies)
		slices.Sort(added)
	}
	return added
}

// ToolFamilies is the room's active deferred-family set — a copy, so a
// caller cannot mutate the aggregate's.
func (c Conversation) ToolFamilies() []string {
	return slices.Clone(c.toolFamilies)
}

// SetProviderID binds the conversation to a provider (provider/account selector) for
// resume. The Provider itself is resolved via its own repository — aggregate
// roots reference each other by id only.
func (c *Conversation) SetProviderID(providerID string) {
	c.providerID = providerID
}

// SetModelID binds the conversation to a model id on its provider for resume.
// Send may still override per request.
func (c *Conversation) SetModelID(modelID string) {
	c.modelID = modelID
}

// Terminal is the last turn's stored outcome. Empty means none was stored.
func (c *Conversation) Terminal() string { return c.terminal }

// SetTerminal records the last turn's outcome. The list reads it back; a
// word it does not know is kept so the list can say the terminal is
// unreadable instead of inventing a completed turn. Anything but a failed
// outcome clears the stored failure, and anything but an interrupted one
// clears the stored interruption. It never touches the completion hold;
// Complete is the transition that releases it.
func (c *Conversation) SetTerminal(v string) {
	c.terminal = v
	if v != "failed" {
		c.failure = nil
	}
	if v != "interrupted" {
		c.interruption = nil
	}
	if v == "completed" {
		c.continueChain = 0
	}
}

// Fail records the turn's failed outcome and the public failure behind it.
func (c *Conversation) Fail(f valueobject.TurnFailure) {
	c.terminal = "failed"
	c.failure = &f
	c.interruption = nil
	c.continueChain = 0
	if f.Status >= 400 && f.Status <= 599 {
		c.completionHold = true
	}
}

// Interrupt records the turn's interrupted outcome and what cut it. The
// two stored outcomes are exclusive: recording one clears the other.
func (c *Conversation) Interrupt(v valueobject.TurnInterruption) {
	c.terminal = "interrupted"
	c.interruption = &v
	c.failure = nil
	if v.Cause == enum.InterruptCauseUser || v.Cause == enum.InterruptCauseCallerGone {
		c.continueChain = 0
	}
}

// Complete records a completed turn. The owner's own turn releases the
// completion hold — the owner's words are the carrier the held finishes
// waited for — while a machine turn's success leaves the hold standing so
// the owner still sees what failed before it.
func (c *Conversation) Complete(owner bool) {
	c.SetTerminal("completed")
	if owner {
		c.completionHold = false
	}
}

// CompletionHeld reports whether the room holds its pending completions for
// the owner — see Complete and Fail for the transitions.
func (c *Conversation) CompletionHeld() bool { return c.completionHold }

// RestoreCompletionHold restores the stored hold on hydration. It is a record
// replay, not a transition: the stored value is written as is.
func (c *Conversation) RestoreCompletionHold(held bool) { c.completionHold = held }

// Failure is the stored outcome behind a failed terminal. ok is false when
// the last outcome was not a failure or none was stored.
func (c *Conversation) Failure() (valueobject.TurnFailure, bool) {
	if c.failure == nil {
		return valueobject.TurnFailure{}, false
	}
	return *c.failure, true
}

// Interruption is the stored outcome behind an interrupted terminal. ok is
// false when the last outcome was not an interruption or none was stored —
// a room interrupted before causes were recorded reads interrupted with no
// record.
func (c *Conversation) Interruption() (valueobject.TurnInterruption, bool) {
	if c.interruption == nil {
		return valueobject.TurnInterruption{}, false
	}
	return *c.interruption, true
}

// ContinueChain is the crash-loop budget already spent on this turn chain —
// how many automatic continuations have run without the chain breaking.
func (c *Conversation) ContinueChain() int { return c.continueChain }

// SetContinueChain restores the stored budget on hydration.
func (c *Conversation) SetContinueChain(n int) { c.continueChain = n }

// SetAutoContinue records the room's pick for resuming an interrupted
// turn; the empty value inherits the server default.
func (c *Conversation) SetAutoContinue(v enum.AutoContinue) error {
	switch v {
	case "", enum.AutoContinueInherit, enum.AutoContinueOn, enum.AutoContinueOff:
		c.autoContinue = v
		return nil
	}
	return fmt.Errorf("autoContinue %q is not a value — inherit, on, or off", v)
}

// AutoContinue is the room's pick, inherit when unset.
func (c Conversation) AutoContinue() enum.AutoContinue {
	if c.autoContinue == "" {
		return enum.AutoContinueInherit
	}
	return c.autoContinue
}

// AutoContinueOn resolves the room's pick against the server default:
// on resumes, off never does, and inherit follows global.
func (c Conversation) AutoContinueOn(global bool) bool {
	switch c.AutoContinue() {
	case enum.AutoContinueOn:
		return true
	case enum.AutoContinueOff:
		return false
	}
	return global
}

// ContinueReason words are the stable machine vocabulary a refused
// eligibility reports — for logs and tests, never for the wire.
const (
	ContinueReasonRuntime        = "runtime"
	ContinueReasonNoInterruption = "no_interruption"
	ContinueReasonAttempted      = "attempted"
	ContinueReasonCause          = "cause"
	ContinueReasonWindow         = "window"
	ContinueReasonPermission     = "permission"
	ContinueReasonTail           = "tail"
	ContinueReasonBudget         = "budget"
)

// ContinueChainLimit is the most automatic continuations one turn chain may
// spend — opencode's durable-attempt shape (ADR-0005 decision 7 as amended):
// a turn that keeps dying is terminalized by refusal instead of burning a
// full context on every boot forever. Manual retries are the owner's and
// never count.
const ContinueChainLimit = 10

// ContinueVerdict says whether the harness may continue an interrupted
// turn by itself, and whether the continuation needs the harness nudge:
// a reply the model could read as finished gets one, a prompt it never
// answered does not.
type ContinueVerdict struct {
	OK     bool
	Nudge  bool
	Reason string
}

// ContinueEligibility is the aggregate's half of the auto-continue
// predicate (ADR-0005 decision 6): the room kind, the stored interruption,
// its cause, the crash-loop budget, the permission resolved against the
// caller's global, and the tail's shape. The gates only the application
// can see — a live worker, a non-empty queue, a bound provider — are the
// engine's. No clock reads here: an unfinished turn is an obligation that
// does not decay, however long the machine stayed off.
func (c *Conversation) ContinueEligibility(globalOn bool) ContinueVerdict {
	no := func(reason string) ContinueVerdict { return ContinueVerdict{Reason: reason} }
	if c.Runtime() != enum.RuntimeHarness {
		return no(ContinueReasonRuntime)
	}
	i, ok := c.Interruption()
	if !ok {
		return no(ContinueReasonNoInterruption)
	}
	if i.Attempted {
		return no(ContinueReasonAttempted)
	}
	if i.Cause != enum.InterruptCauseRestart && i.Cause != enum.InterruptCauseDied && i.Cause != enum.InterruptCauseTransient && i.Cause != enum.InterruptCauseNoAnswer {
		return no(ContinueReasonCause)
	}
	if c.continueChain >= ContinueChainLimit {
		return no(ContinueReasonBudget)
	}
	if !c.AutoContinueOn(globalOn) {
		return no(ContinueReasonPermission)
	}
	msgs := c.Messages()
	// System-role records and harness reminders are provenance chrome —
	// turn-origin notes, context records, head-section announcements —
	// not conversation. A turn cut before its first reply leaves one as
	// the literal tail, so the tail's shape is read beneath them.
	tail := len(msgs) - 1
	for tail >= 0 && (msgs[tail].Role() == enum.RoleSystem || msgs[tail].Reminder()) {
		tail--
	}
	if tail < 0 {
		return no(ContinueReasonTail)
	}
	m := msgs[tail]
	switch {
	case m.Role() == enum.RoleAssistant && m.FinishReason() == enum.FinishReasonInterrupted:
		// An interrupted reply the model could read as finished needs the
		// nudge — unless a tool call it made still waits for its result,
		// which Resume would run again (decision 8 forbids that).
		for _, call := range m.ToolCalls() {
			if call.Type() == enum.TooltypeOrigin && !call.HasOutput() {
				return no(ContinueReasonTail)
			}
		}
		return ContinueVerdict{OK: true, Nudge: true}
	case m.Role() == enum.RoleAssistant && m.FinishReason() == enum.FinishReasonToolCalls:
		// A cut can land after the provider's tool-call step but before the
		// next model call. That tail is resumable only when every origin call
		// already has a terminal output: a missing one is exactly what Resume
		// would execute again, which decision 8 forbids. The model has not
		// answered after the tool evidence it can read, so this tail resumes
		// plain rather than with a nudge.
		origin := 0
		for _, call := range m.ToolCalls() {
			if call.Type() != enum.TooltypeOrigin {
				continue
			}
			origin++
			if !call.HasOutput() {
				return no(ContinueReasonTail)
			}
		}
		if origin == 0 {
			return no(ContinueReasonTail)
		}
		return ContinueVerdict{OK: true}
	case m.Role() == enum.RoleUser && continueTailInput(m.UserType()):
		// A prompt with no reply: the model has nothing to conclude from,
		// so a plain resume is correct.
		return ContinueVerdict{OK: true}
	}
	return no(ContinueReasonTail)
}

// continueTailInput reports whether a user-role tail is a prompt the room
// owes an answer to — the owner's own words, a relayed prompt, or a system
// event. Payload notes (system, compaction) and harness lines are not.
func continueTailInput(t enum.LLMUserType) bool {
	return t.AnswersPrompt()
}

// MarkContinueAttempted spends the interruption's one automatic attempt and
// counts it against the chain budget: persisted before the continuation
// posts, so a crash can neither run it twice nor dodge the budget — a death
// inside the continued turn is counted by the next boot's read.
func (c *Conversation) MarkContinueAttempted() {
	if c.interruption == nil {
		return
	}
	v := *c.interruption
	v.Attempted = true
	c.interruption = &v
	c.continueChain++
}

// CatchUpDue reports whether the bound agent may have gone on after this side
// lost sight of its last turn: the server died under it, or the connection
// broke. A stop or a planned restart ends the agent's work too.
func (c *Conversation) CatchUpDue() bool {
	i := c.interruption
	return c.agentID != "" && c.agentSession != "" && i != nil &&
		(i.Cause == enum.InterruptCauseDied || i.Cause == enum.InterruptCauseTransient)
}

// MarkCaughtUp records what the agent's history said, so that it is not read
// again for the same interruption.
func (c *Conversation) MarkCaughtUp(v enum.CatchUp) {
	if c.interruption == nil {
		return
	}
	i := *c.interruption
	i.CaughtUp = v
	c.interruption = &i
}

// SetPersona names the persona the room runs. The default one is stored as
// "", so a room never picked a persona and a room that went back to the
// default read the same.
func (c *Conversation) SetPersona(id string) error {
	if id == DefaultPersonaID {
		id = ""
	}
	if id != "" && c.studio != "" {
		return ErrStudioRoom
	}
	if id != "" {
		if err := valueobject.ValidID(id); err != nil {
			return err
		}
	}
	c.personaID = id
	return nil
}

// SetFusion names the fusion the room leads; "" takes the room out of it.
// A side room never leads a fusion of its own: one level of pairing is
// the whole design, and a side handing work further down would hide
// work from the lead that reviews it.
func (c *Conversation) SetFusion(id string) error {
	id = strings.TrimSpace(id)
	if id != "" {
		if c.studio != "" {
			return ErrStudioRoom
		}
		if !c.marks.LeadsFusion() {
			return roleBindingRefusal(c.marks)
		}
		if err := valueobject.ValidID(id); err != nil {
			return err
		}
	}
	c.fusionID = id
	return nil
}

// SetCombo puts the room's turns on a model combo; "" takes the room off it
// and leaves the binding as it is, so the room goes on with the member that
// served last. The agent sessions of the combo's other members go with it.
// A combo owns its members' settings, so the room's own picks go too.
func (c *Conversation) SetCombo(id string) error {
	id = strings.TrimSpace(id)
	if id == c.comboID {
		return nil
	}
	if id != "" {
		if c.studio != "" {
			return ErrStudioRoom
		}
		if err := valueobject.ValidID(id); err != nil {
			return err
		}
		c.effort, c.upstream = "", ""
	}
	c.comboID = id
	c.parkedSessions = nil
	return nil
}

// ComboID is the model combo the room's turns run on; "" = none.
func (c Conversation) ComboID() string { return c.comboID }

// parkSession keeps the bound agent's session while another member of the
// room's combo serves. Off a combo the session is not coming back: the room
// was moved to another runtime on purpose.
func (c *Conversation) parkSession() {
	if c.comboID == "" || c.agentSession == "" {
		return
	}
	read := c.agentReadThrough
	if last := c.Last(); read == "" && last != nil {
		read = last.ID()
	}
	if c.parkedSessions == nil {
		c.parkedSessions = map[string]valueobject.AgentSession{}
	}
	c.parkedSessions[c.agentID] = valueobject.AgentSession{ID: c.agentSession, ReadThrough: read}
}

// KeepParkedSessions drops the parked sessions of agents that cannot serve the
// room's combo again: one it ran before it was put on the combo, or a member
// taken off it since.
func (c *Conversation) KeepParkedSessions(member func(agentID string) bool) {
	maps.DeleteFunc(c.parkedSessions, func(agentID string, _ valueobject.AgentSession) bool { return !member(agentID) })
}

// AgentReadThrough is the last message the bound agent's session has seen;
// "" when the session has seen them all, or there is none.
func (c Conversation) AgentReadThrough() string { return c.agentReadThrough }

// SetAgentReadThrough records how far the bound agent's session has read.
func (c *Conversation) SetAgentReadThrough(messageID string) { c.agentReadThrough = messageID }

// ParkedSessions are the sessions of the combo's agents that are not serving
// at the moment, by agent id.
func (c Conversation) ParkedSessions() map[string]valueobject.AgentSession {
	return maps.Clone(c.parkedSessions)
}

// RestoreParkedSessions hydrates the stored sessions.
func (c *Conversation) RestoreParkedSessions(m map[string]valueobject.AgentSession) {
	c.parkedSessions = maps.Clone(m)
}

// HoldsAgentSession reports whether the room still uses an agent's session,
// now or for a later turn of its combo.
func (c Conversation) HoldsAgentSession(agentID, session string) bool {
	return (agentID == c.agentID && session == c.agentSession) || c.parkedSessions[agentID].ID == session
}

// FusionID is the fusion the room leads; "" = none.
func (c Conversation) FusionID() string { return c.fusionID }

// LedFusion is the fusion the room leads, or "" when its marks keep it
// from leading one: a side room's stored fusion id names its lead's fusion,
// never its own.
func (c Conversation) LedFusion() string {
	if c.marks.LeadsFusion() {
		return c.fusionID
	}
	return ""
}

// ErrSideLeads refuses a fusion on a side room.
var ErrSideLeads = errors.New("a thread that works for a fusion lead cannot lead a fusion")

// errSideNeedsLead refuses a side room that names no lead, or itself.
var errSideNeedsLead = errors.New("a fusion side needs a lead thread other than itself")

// SetSideOf marks the room as the lead leadID's persistent side of role. It
// is set once, when the room is opened, and never changes: a side room
// belongs to exactly one lead.
func (c *Conversation) SetSideOf(role enum.RoomRole, leadID string) error {
	leadID = strings.TrimSpace(leadID)
	if leadID == "" || !role.WorksForLead() {
		return errSideNeedsLead
	}
	return c.ClaimMarks(valueobject.SideMarks(role, leadID))
}

// MarkSidePrepared reserves this side room before its first brief. The room
// exists so its lead can reach its files, but it is not a runnable
// conversation until the first handoff lands.
func (c *Conversation) MarkSidePrepared() error {
	if !c.Role().WorksForLead() {
		return errors.New("only a fusion side's thread can be prepared")
	}
	c.sidePrepared = true
	return nil
}

// SidePrepared reports whether the room still waits for its first brief.
func (c Conversation) SidePrepared() bool { return c.sidePrepared }

// SetRetainedSide records the newest detached room of the side role this
// lead may still read until expiresAt. It is a pointer for the lead's
// standing context only — it neither reopens nor copies the detached room.
func (c *Conversation) SetRetainedSide(role enum.RoomRole, id string, expiresAt time.Time) error {
	if !role.WorksForLead() {
		return errors.New("only a fusion side's thread is retained for its lead")
	}
	retained, err := valueobject.NewRetainedSide(id, expiresAt)
	if err != nil {
		return err
	}
	c.retainedSides = maps.Clone(c.retainedSides)
	if c.retainedSides == nil {
		c.retainedSides = map[enum.RoomRole]valueobject.RetainedSide{}
	}
	c.retainedSides[role] = retained
	return nil
}

// RetainedSide is the newest detached room of the side role this lead may
// still read; zero when none is recorded.
func (c Conversation) RetainedSide(role enum.RoomRole) valueobject.RetainedSide {
	return c.retainedSides[role]
}

// SetWatchOf marks the room as the heartbeat watch room of the resident
// room residentID. It is set once, when the resident's Ensure opens the
// room, and never changes.
func (c *Conversation) SetWatchOf(residentID string) error {
	residentID = strings.TrimSpace(residentID)
	if residentID == "" {
		// Clearing demotes a duplicate the resident's Ensure found; the
		// link otherwise never changes.
		c.marks.WatchOf = ""
		return nil
	}
	next := c.marks
	next.WatchOf = residentID
	return c.ClaimMarks(next)
}

// ErrRoomSandboxed refuses a move that would take a marked room off the
// runtime, fusion, or project its confinement was bound to (#395).
var ErrRoomSandboxed = errors.New("a sandboxed room keeps its runtime, fusion, and project")

// SetSandboxed marks the room as sandbox-confined (#395): every later
// turn — the automation's retries, resumes, and continuations, and what
// the owner writes there by hand — runs inside the project's folders.
// It is set once, when the room is created, and never removed, because
// the room keeps the strangers' text its first turns read. A room that is
// already another role refuses.
func (c *Conversation) SetSandboxed() error {
	next := c.marks
	next.Sandboxed = true
	return c.ClaimMarks(next)
}

// ErrRoomHasRole refuses a second role on a room: one room does one job.
var ErrRoomHasRole = errors.New("this thread already has a job of its own in NusaShell and cannot take another")

// roleBindingRefusal names why a room with these marks cannot take the
// binding a fusion lead or an agent runtime asks for: the sandbox mark
// keeps its runtime, and a side room works for its lead, never for a
// fusion of its own.
func roleBindingRefusal(marks valueobject.RoomMarks) error {
	if marks.Sandboxed {
		return ErrRoomSandboxed
	}
	return ErrSideLeads
}

// claimMarks is the one check every role mark passes through: a room
// holds at most one role, the role must fit the room's runtime, fusion,
// and environment, and a role with its own workspace leaves any project.
func (c *Conversation) claimMarks(next valueobject.RoomMarks) error {
	if next == c.marks {
		return nil
	}
	if next.Conflict() || c.marks != (valueobject.RoomMarks{}) {
		return ErrRoomHasRole
	}
	if !next.RunsOn(c.Runtime()) {
		if c.Runtime() == enum.RuntimeStudio {
			return ErrStudioRoom
		}
		return roleBindingRefusal(next)
	}
	if c.fusionID != "" && !next.LeadsFusion() {
		return roleBindingRefusal(next)
	}
	if c.environment != enum.EnvironmentLocal && next.LocalOnly() {
		return ErrRoomNeedsLocal
	}
	c.marks = next
	if next.Role().OwnWorkspace() {
		c.projectID = ""
	}
	return nil
}

// checkMarkLinks validates the role-link ids the way the setters
// always have: a link names another room and a well-formed id.
func (c *Conversation) checkMarkLinks(marks valueobject.RoomMarks) error {
	for _, lead := range []string{marks.SidekickOf, marks.CriticOf} {
		if lead == "" {
			continue
		}
		if lead == c.id {
			return errSideNeedsLead
		}
		if err := valueobject.ValidID(lead); err != nil {
			return err
		}
	}
	if marks.WatchOf != "" {
		if marks.WatchOf == c.id {
			return errors.New("a watch room needs a resident thread other than itself")
		}
		if err := valueobject.ValidID(marks.WatchOf); err != nil {
			return err
		}
	}
	return nil
}

// ClaimMarks is the one check every role mark passes through, exported for
// the send path that opens a room already marked: the link ids are checked
// the way the setters and RestoreMarks check them, then claimMarks decides
// the role fits the room's runtime, fusion, and environment.
func (c *Conversation) ClaimMarks(marks valueobject.RoomMarks) error {
	if err := c.checkMarkLinks(marks); err != nil {
		return err
	}
	return c.claimMarks(marks)
}

// RestoreMarks hydrates the stored marks. It validates the link ids
// the way the setters do; a sandboxed record still runs claimMarks, so a
// record that contradicts itself fails to open. Any other stored
// combination — two roles on one room — opens as written: released
// records are not re-judged.
func (c *Conversation) RestoreMarks(m valueobject.RoomMarks) error {
	if err := c.checkMarkLinks(m); err != nil {
		return err
	}
	if m.Sandboxed {
		return c.claimMarks(m)
	}
	c.marks = m
	return nil
}

// Marks is what the room is for, as stored.
func (c Conversation) Marks() valueobject.RoomMarks { return c.marks }

// Role is what the room is for — the only derivation callers ask.
func (c Conversation) Role() enum.RoomRole { return c.marks.Role() }

// PersonaID is the persona the room runs.
func (c Conversation) PersonaID() string {
	if c.personaID == "" {
		return DefaultPersonaID
	}
	return c.personaID
}

// SetEffort stores the reasoning effort the owner picked for the room, so a
// turn started anywhere — another browser, a chat, an automation — runs with
// it. Default and the empty effort both mean "the model's configured effort"
// and are stored as empty.
func (c *Conversation) SetEffort(e enum.Effort) {
	if e.IsUnset() {
		e = ""
	}
	c.effort = e
}

// SetUpstream stores the aggregator backend the owner pinned for the room;
// empty lets the provider decide.
func (c *Conversation) SetUpstream(name string) {
	c.upstream = name
}

// SetWorkspace binds the conversation to the path its tools work in within
// the selected environment — file tools confine to it, exec runs there.
// Like the provider binding it persists with the room; empty defers to the
// selected driver's default workspace.
func (c *Conversation) SetWorkspace(dir string) {
	c.workspace = dir
}

// ErrAgentNeedsLocal is the binding rule that an agent runs only in the
// local environment. A provider route has no such limit.
var ErrAgentNeedsLocal = errors.New("agents run only in the local environment")

// ErrRoomNeedsLocal keeps the rooms NusaShell runs for itself on this
// machine: a sandboxed room is confined by this machine's kernel, and the
// resident assistant's folder is its own.
var ErrRoomNeedsLocal = errors.New("this room runs only on this machine")

// ErrProjectNeedsLocal keeps SSH threads out of projects: a project is a set
// of folders here, and they mean nothing on another machine.
var ErrProjectNeedsLocal = errors.New("a project thread works in the project's folders on this computer; a thread on an SSH machine cannot be in a project")

// SetEnvironment binds this room to one execution environment and, for SSH
// and Docker, the stored machine or container it runs in. A registered
// driver is checked by the application before work starts; the domain only
// validates the known identity. The local environment has no target; an
// empty one elsewhere is legal in storage for preexisting or imported
// unbound records, which are not eligible for execution until a target is
// bound. A changed pair clears the bound workspace — a cwd
// chosen for one environment or target means nothing under another.
func (c *Conversation) SetEnvironment(environment enum.Environment, targetID string) error {
	if _, ok := enum.ParseEnvironment(environment.String()); !ok {
		return fmt.Errorf("unknown environment %q", environment)
	}
	if targetID != "" {
		if !environment.HasTarget() {
			return errors.New("only an SSH machine or a container is an environment target")
		}
		if err := valueobject.ValidID(targetID); err != nil {
			return fmt.Errorf("environment target id: %w", err)
		}
	}
	if environment != enum.EnvironmentLocal && c.marks.LocalOnly() {
		return ErrRoomNeedsLocal
	}
	if !environment.InProject() && c.projectID != "" {
		return ErrProjectNeedsLocal
	}
	if environment != c.environment || targetID != c.environmentTargetID {
		c.workspace = ""
	}
	c.environment, c.environmentTargetID = environment, targetID
	return nil
}

// BindAgent hands this room's turns to an external agent. The room may
// switch runtime at any point: the agent's session handle belongs to the
// agent that issued it, so a change of agent drops it and the next turn
// opens a fresh agent-side session. The provider binding no longer applies;
// modelID is reused for the agent's own model choice.
func (c *Conversation) BindAgent(agentID string) error {
	if c.studio != "" {
		return ErrStudioRoom
	}
	if agentID != "" && !c.marks.RunsOn(enum.RuntimeAgent) {
		return roleBindingRefusal(c.marks)
	}
	if err := valueobject.ValidID(agentID); err != nil {
		return fmt.Errorf("agent id: %w", err)
	}
	if !c.environment.RunsAgents() {
		return ErrAgentNeedsLocal
	}
	if agentID == c.agentID {
		return nil
	}
	c.parkSession()
	c.agentID = agentID
	c.forgetSession()
	if parked, ok := c.parkedSessions[agentID]; ok {
		c.agentSession, c.agentReadThrough = parked.ID, parked.ReadThrough
		delete(c.parkedSessions, agentID)
	}
	c.agentOptionsByModel = nil
	// The provider binding goes with what only a provider call can honour:
	// its model, and the two picks that ride it — effort and upstream. An
	// agent picks its own model and reasoning, so a room that kept them
	// would show a value nothing applies and hand it back on a later unbind.
	c.providerID, c.modelID = "", ""
	c.effort, c.upstream = "", ""
	return nil
}

// UnbindAgent returns the room to the model runtime. The agent's session
// handle is dropped: turns that run elsewhere are turns that agent never
// saw, so resuming its old session later would hide them from it. On a combo
// it is parked with the last message the agent saw, and the agent is told
// what it missed when it serves again.
func (c *Conversation) UnbindAgent() {
	if !c.Runtime().QueriesAgentSessionOptions() {
		return
	}
	c.parkSession()
	c.agentID = ""
	c.forgetSession()
	c.agentOptionsByModel = nil
	c.providerID, c.modelID = "", ""
}

// SetAgentOption records the owner's pick for one of the bound agent's
// session options; an empty value returns it to the agent's default. The
// runtime applies picks before each turn. Option ids and values are the
// agent's own.
func (c *Conversation) SetAgentOption(id, value string) error {
	if !c.Runtime().QueriesAgentSessionOptions() {
		return fmt.Errorf("agent options need a room bound to an agent")
	}
	id = strings.TrimSpace(id)
	if value != "" {
		if err := (valueobject.ConfigSelection{ID: id, Value: value}).Valid(); err != nil {
			return err
		}
	} else if id == "" {
		return fmt.Errorf("invalid agent option")
	}
	key := c.agentOptionsModelKey()
	list := c.agentOptionsForKey(key)
	if value == "" {
		list = slices.DeleteFunc(list, func(s valueobject.ConfigSelection) bool { return s.ID == id })
		c.setAgentOptionsForKey(key, list)
		return nil
	}
	// A pick for an id already stored keeps its place in the apply order;
	// a new one appends — agent defaults first, room picks after.
	if i := slices.IndexFunc(list, func(s valueobject.ConfigSelection) bool { return s.ID == id }); i >= 0 {
		list[i].Value = value
	} else {
		list = append(list, valueobject.ConfigSelection{ID: id, Value: value})
	}
	c.setAgentOptionsForKey(key, list)
	return nil
}

// AgentOptions are the active model's picks of the agent's session options,
// in apply order.
func (c Conversation) AgentOptions() valueobject.ConfigSelections {
	return slices.Clone(c.agentOptionsForKey(c.agentOptionsModelKey()))
}

// AgentOptionsByModel is a copy of every model's stored session-option picks.
func (c Conversation) AgentOptionsByModel() map[string]valueobject.ConfigSelections {
	return cloneAgentOptionsMap(c.agentOptionsByModel)
}

func (c *Conversation) agentOptionsModelKey() string {
	base, _ := valueobject.ParseAgentModelID(c.modelID)
	return base
}

func (c *Conversation) agentOptionsForKey(key string) valueobject.ConfigSelections {
	if len(c.agentOptionsByModel) == 0 {
		return nil
	}
	return slices.Clone(c.agentOptionsByModel[key])
}

func (c *Conversation) setAgentOptionsForKey(key string, list valueobject.ConfigSelections) {
	if len(list) == 0 {
		if len(c.agentOptionsByModel) == 0 {
			return
		}
		delete(c.agentOptionsByModel, key)
		if len(c.agentOptionsByModel) == 0 {
			c.agentOptionsByModel = nil
		}
		return
	}
	if c.agentOptionsByModel == nil {
		c.agentOptionsByModel = make(map[string]valueobject.ConfigSelections)
	}
	c.agentOptionsByModel[key] = list
}

// RestoreAgentOptionsByModel replaces every stored session-option bucket — hydration after BindAgent and SetModelID.
func (c *Conversation) RestoreAgentOptionsByModel(m map[string]valueobject.ConfigSelections) {
	c.agentOptionsByModel = cloneAgentOptionsMap(m)
}

func cloneAgentOptionsMap(m map[string]valueobject.ConfigSelections) map[string]valueobject.ConfigSelections {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]valueobject.ConfigSelections, len(m))
	for k, v := range m {
		out[k] = slices.Clone(v)
	}
	return out
}

// SetProject moves the room into a project, or out of any with "". While in
// a project the room works in the project's folders rather than its own
// workspace binding.
func (c *Conversation) SetProject(projectID string) error {
	if c.marks.Sandboxed && projectID != c.projectID {
		return ErrRoomSandboxed
	}
	if projectID != "" && c.Role().OwnWorkspace() {
		return ErrResidentNoProject
	}
	if projectID != "" {
		if !c.environment.InProject() {
			return ErrProjectNeedsLocal
		}
		if err := valueobject.ValidID(projectID); err != nil {
			return fmt.Errorf("project id: %w", err)
		}
	}
	c.projectID = projectID
	return nil
}

// SetAutomationID records the automation whose project-less runs own this
// room. The id is durable provenance; a later project move decides listing,
// it does not erase the marker.
func (c *Conversation) SetAutomationID(id string) error {
	if err := valueobject.ValidID(id); err != nil {
		return fmt.Errorf("automation id: %w", err)
	}
	c.automationID = id
	return nil
}

// SetLabel sets the room's handle. The label must already be normalized and
// valid; uniqueness across rooms is checked by whoever assigns it. "" clears.
func (c *Conversation) SetLabel(label string) error {
	if label != "" && !valueobject.ValidLabel(label) {
		return fmt.Errorf("invalid label %q: use 1–%d of a–z, 0–9 and inner hyphens", label, valueobject.RoomLabelMax)
	}
	c.label = label
	return nil
}

// SetLabelBase asks the store for a label when the room is first saved: a
// role label naming what opened the room ("automation-daily") instead of
// an animal, numbered when another room already holds it. It is a wish for
// a room not saved yet — a room that already exists keeps its handle.
// Never persisted.
func (c *Conversation) SetLabelBase(base string) error {
	if base != "" && !valueobject.ValidLabel(base) {
		return fmt.Errorf("invalid label base %q: use 1–%d of a–z, 0–9 and inner hyphens", base, valueobject.RoomLabelMax)
	}
	c.labelBase = base
	return nil
}

// LabelBase is the label the room asks for when it is first saved; "" takes
// an animal from the allocator.
func (c Conversation) LabelBase() string { return c.labelBase }

// SetRouting overrides where replies go; nil returns to the default.
func (c *Conversation) SetRouting(r *valueobject.Routing) {
	if r == nil {
		c.routing = nil
		return
	}
	v := *r
	c.routing = &v
}

// RoutingOr returns the room's routing, or def when it has no override.
func (c Conversation) RoutingOr(def valueobject.Routing) valueobject.Routing {
	if c.routing != nil {
		return *c.routing
	}
	return def
}

// ErrResidentNoProject refuses moving the resident assistant into a project:
// it works in its own workspace, not in a project's folders.
var ErrResidentNoProject = errors.New("the resident assistant works in its own workspace and cannot join a project")

// SetResident marks the room as the installation's resident assistant. A
// resident room leaves any project it was in; clearing the mark is always
// allowed.
func (c *Conversation) SetResident(resident bool) error {
	if !resident {
		c.marks.Resident = false
		return nil
	}
	next := c.marks
	next.Resident = true
	return c.ClaimMarks(next)
}

// SetPinned keeps the room at the top of the owner's list.
func (c *Conversation) SetPinned(pinned bool) { c.pinned = pinned }

// SetMemoryOff keeps memory out of the room: it reads no memory, saves
// none, and its history is not read for suggestions.
func (c *Conversation) SetMemoryOff(off bool) { c.memoryOff = off }

// SetAgentSession records the bound agent's session handle so a later turn
// continues the same agent-side context. Hydration restores it as stored. A
// different handle is a different session, so the context report goes.
func (c *Conversation) SetAgentSession(session string) {
	if session != c.agentSession {
		c.agentContext, c.agentReadThrough = valueobject.AgentContext{}, ""
	}
	c.agentSession = session
}

// ReportAgentContext keeps the latest account the bound agent gave of its
// session's context. It replaces the previous report; a room with no agent
// has no such session, so the report is ignored — and a report that arrives
// while the room holds no session is ignored the same way, because a context
// belongs to a session.
func (c *Conversation) ReportAgentContext(a valueobject.AgentContext) {
	if c.agentSession != "" && c.Runtime().QueriesAgentSessionOptions() {
		c.agentContext = a
	}
}

// AgentContext is the agent's latest report about its session's context;
// the zero value until it reports one.
func (c Conversation) AgentContext() valueobject.AgentContext { return c.agentContext }

// ReplayWindow returns the messages a fresh replay covers — the watch
// room's latest run, quiet heartbeats skipped, the tool-replay filter and
// speaker briefs applied — before any runtime-specific folding. The live
// history is untouched.
//
// A quiet heartbeat is a heartbeat event, the work it did, and the quiet
// reply, with no other user-role message inside: it told nobody anything,
// so replaying it only teaches the model that every check ends quiet and
// pushes the owner's own words toward the next fold. The record stays —
// the UI shows it, and the next heartbeat's snapshot names its time. A
// heartbeat that reported anything, or that an owner message joined, is
// kept whole.
func (c Conversation) ReplayWindow() []entity.Message {
	start := 0
	if c.Role() == enum.RoomWatch {
		// The watch room replays one run: the latest heartbeat event line
		// and everything after it. Earlier runs stay stored for the owner
		// to inspect, but they are never replayed — each heartbeat starts
		// with fresh context.
		for k, m := range slices.Backward(c.messages) {

			if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeEvent && m.Event().Source == valueobject.EventSourceHeartbeat {
				start = k
				break
			}
		}
	}
	out := make([]entity.Message, 0, len(c.messages)-start)
	briefed := map[string]bool{}
	for i := start; i < len(c.messages); i++ {
		if end := c.quietHeartbeatEnd(i); end > i {
			i = end
			continue
		}
		m := c.messages[i]
		// A routine heartbeat copy is the owner's UI fold, not dialogue:
		// the model never replays it.
		if m.Heartbeat().IsRoutine() {
			continue
		}
		if c.messageReplayFilter != nil && !c.messageReplayFilter(m) {
			continue
		}
		if c.toolReplayFilter != nil {
			m = m.WithoutToolCalls(c.toolReplayFilter)
		}
		// A group member's brief rides their first line of this window
		// only, on this copy — the stored message never carries it, and
		// the window's first line is where the model learns who is
		// speaking. Deterministic per window, so the prompt cache holds.
		if len(c.speakerBriefs) > 0 && m.Role() == enum.RoleUser {
			if chat := m.Chat(); chat.Set() && chat.Actor != nil {
				for _, id := range chat.Actor.Identities {
					note, ok := c.speakerBriefs[id.Channel+"|"+id.ExternalID]
					if ok && !briefed[note.ContactID] {
						briefed[note.ContactID] = true
						chat.SpeakerBrief = note.Brief
						m.SetChat(chat)
					}
					if ok {
						break
					}
				}
			}
		}
		out = append(out, m)
	}
	return out
}

// ModelReplay is ReplayWindow folded for a model runtime: see
// entity.Message.AsModelReplay.
func (c Conversation) ModelReplay() []entity.Message {
	window := c.ReplayWindow()
	for i, m := range window {
		window[i] = m.AsModelReplay()
	}
	return window
}

// RequestCopy is the room as one earlier model call sent it: its first n
// messages and that call's tool list, under the same system prompt, replay
// filters, and speaker briefs. A send on the copy appends to the copy alone,
// so the room's history and usage never see it.
func (c *Conversation) RequestCopy(n int, tools []valueobject.ToolSchema) *Conversation {
	request := *c
	request.messages = slices.Clone(c.messages[:n])
	request.tools = tools
	return &request
}

// quietHeartbeatEnd is the index of the quiet reply that closes a quiet
// heartbeat starting at i, or i when no such heartbeat starts there. It is
// the one definition ReplayWindow and EstimatedTokens skip by.
func (c Conversation) quietHeartbeatEnd(i int) int {
	m := c.messages[i]
	if m.Role() != enum.RoleUser || m.UserType() != enum.LLMUserTypeEvent || m.Event().Source != valueobject.EventSourceHeartbeat {
		return i
	}
	j := i + 1
	for j < len(c.messages) && c.messages[j].Role() == enum.RoleAssistant {
		j++
	}
	if j > i+1 && valueobject.IsQuietReply(c.messages[j-1].Content()) {
		return j - 1
	}
	return i
}

// Runtime reports who runs this room's turns. The kind is derived in one
// place; callers read the matrix instead of the identifier.
func (c Conversation) Runtime() enum.Runtime {
	return enum.RuntimeOfBinding(c.agentID, c.studio)
}

// Unbound reports a room that has not picked its runtime yet: the state a
// first binding fills from the caller's pick. The identifiers are read
// together because no single one answers it — an unbound room and a
// provider-bound one report the same runtime kind. A room that leads a
// fusion is already bound: the fusion names its lead.
func (c Conversation) Unbound() bool {
	return c.agentID == "" && c.providerID == "" && c.modelID == "" && c.studio == "" && c.fusionID == "" && c.comboID == ""
}

// ErrStudioRoom refuses chat-room bindings and personas on a studio room:
// its turns call one media model directly, so no agent, fusion, side room
// role, or non-default persona can own them.
var ErrStudioRoom = errors.New("a studio room generates media directly and cannot use chat-room bindings")

// SetStudio marks the room as a media studio of kind. The choice is made
// before the first message, while the room has no generated history whose
// meaning would change. Only image, video, speech, and music are studios.
func (c *Conversation) SetStudio(kind enum.ModelType) error {
	switch kind {
	case enum.ModelTypeImage, enum.ModelTypeVideo, enum.ModelTypeSpeech, enum.ModelTypeMusic:
	default:
		return fmt.Errorf("studio kind must be image, video, speech, or music, got %q", kind)
	}
	if len(c.messages) > 0 {
		return errors.New("a studio can only be chosen before the room's first message")
	}
	if c.agentID != "" || c.fusionID != "" || c.personaID != "" || !c.marks.RunsOn(enum.RuntimeStudio) {
		return ErrStudioRoom
	}
	c.studio = kind
	return nil
}

// Studio is the media kind this room generates; empty means a chat room.
func (c Conversation) Studio() enum.ModelType { return c.studio }

// SetStudioOptions replaces the generation options this studio room sends.
func (c *Conversation) SetStudioOptions(o valueobject.MediaOptions) error {
	if c.studio == "" {
		return errors.New("studio options need a studio room")
	}
	c.studioOptions = o
	return nil
}

// StudioOptions are the generation options this studio room sends.
func (c Conversation) StudioOptions() valueobject.MediaOptions { return c.studioOptions }

// SetStudioParams replaces the call-owned generation fields this studio room
// sends. They stay apart from capability-checked MediaOptions.
func (c *Conversation) SetStudioParams(p valueobject.StudioParams) error {
	if c.studio == "" {
		return errors.New("studio params need a studio room")
	}
	c.studioParams = p
	return nil
}

// StudioParams are the call-owned generation fields this studio room sends.
func (c Conversation) StudioParams() valueobject.StudioParams { return c.studioParams }

// AddUsage accumulates the token accounting reported for one request —
// providers report per call, the conversation tracks the running total.
func (c *Conversation) AddUsage(u valueobject.Usage) {
	c.usage = c.usage.Add(u)
}

// EstimatedTokens approximates the conversation's context size in tokens
// using a chars/4 heuristic over everything adapters replay onto the wire:
// system prompt, agent-offered tool schemas, message content,
// optionalContent values (signatures, reasoning content, thinking payloads),
// and tool call input/output.
// Attachments — message-level and tool-produced alike — are billed by
// providers via media tokenization (image tiles, audio/video duration),
// not characters — each contributes a flat attachmentTokenEstimate
// regardless of URI form. The figure is sized for an image as the wire sends
// it, at most 2048 px on the long side: a 16:9 frame at that size costs about
// 3000 tokens (width × height / 750, the rule providers publish), so a lower
// figure left a thread that had loaded a few dozen frames looking far
// smaller than it was.
// Per-model tokenizers differ so no exact count exists — use this for
// budgeting/compaction decisions only; Usage() holds the provider-reported
// truth for billing.
const attachmentTokenEstimate = 3000

func (c *Conversation) EstimatedTokens() int {
	chars := len(c.systemPrompt)
	for _, t := range c.tools {
		if !t.CallableByAgent() {
			continue
		}
		chars += len(t.Name()) + len(t.Description()) + len(t.Parameters())
	}
	flat := 0
	// What the model is sent, not what is stored: a quiet heartbeat costs
	// no context, so it never forces a fold.
	for i := 0; i < len(c.messages); i++ {
		if end := c.quietHeartbeatEnd(i); end > i {
			i = end
			continue
		}
		m := c.messages[i]
		// A routine heartbeat copy costs the model nothing: it is not
		// replayed, so it never forces a fold.
		if m.Heartbeat().IsRoutine() {
			continue
		}
		chars += len(m.Content())
		flat += len(m.Attachments()) * attachmentTokenEstimate
		for _, v := range m.OptionalContent() {
			chars += len(v)
		}
		for _, tc := range m.ToolCalls() {
			chars += len(tc.Input()) + tc.OutputWithUntrustedTagLen()
			flat += len(tc.OutputAttachments()) * attachmentTokenEstimate
		}
	}
	return chars/4 + flat
}

// NeedCompaction reports whether the estimated context size has reached
// budget — the caller derives it via model.CompactionBudgetTokens so
// headroom stays reserved for the reply and a model switch is reflected
// immediately. Budget <= 0 fails open: compaction is a budgeting concern,
// never a hard gate.
func (c *Conversation) NeedCompaction(budget int) bool {
	return budget > 0 && c.EstimatedTokens() >= budget
}

// MediaCount reports how many live attachments carry the modality —
// user-side and tool-produced alike. Every replayed request re-sends
// them, so the count is what a per-request media limit checks against.
// It counts what the history holds, not what the wire will emit —
// adapters may degrade some references at encode time, so the real
// request can carry fewer; the gate errs on the conservative side.
func (c *Conversation) MediaCount(mod enum.Modality) int {
	n := 0
	for _, m := range c.messages {
		for _, a := range m.Attachments() {
			if a.Modality() == mod {
				n++
			}
		}
		for _, tc := range m.ToolCalls() {
			for _, a := range tc.OutputAttachments() {
				if a.Modality() == mod {
					n++
				}
			}
		}
	}
	return n
}

func (c Conversation) ID() string                    { return c.id }
func (c Conversation) ProviderID() string            { return c.providerID }
func (c Conversation) ModelID() string               { return c.modelID }
func (c Conversation) Effort() enum.Effort           { return c.effort }
func (c Conversation) Upstream() string              { return c.upstream }
func (c Conversation) Workspace() string             { return c.workspace }
func (c Conversation) Environment() enum.Environment { return c.environment }
func (c Conversation) EnvironmentTargetID() string   { return c.environmentTargetID }

// HostWorkspace is the bound folder when it is on this machine: a path
// chosen on another machine names nothing here.
func (c Conversation) HostWorkspace() string {
	if c.environment != enum.EnvironmentLocal {
		return ""
	}
	return c.workspace
}

func (c Conversation) AgentID() string      { return c.agentID }
func (c Conversation) AgentSession() string { return c.agentSession }
func (c Conversation) ProjectID() string    { return c.projectID }
func (c Conversation) AutomationID() string { return c.automationID }

// IsAutomationRoom reports whether this room belongs to the owner's
// automation group. A later project move takes precedence; the marker stays
// as provenance.
func (c Conversation) IsAutomationRoom() bool {
	return valueobject.AutomationRoom(c.automationID, c.projectID)
}
func (c Conversation) Pinned() bool    { return c.pinned }
func (c Conversation) MemoryOff() bool { return c.memoryOff }
func (c Conversation) Label() string   { return c.label }
func (c Conversation) Routing() *valueobject.Routing {
	if c.routing == nil {
		return nil
	}
	v := *c.routing
	return &v
}
func (c Conversation) SystemPrompt() string            { return c.systemPrompt }
func (c Conversation) Title() string                   { return c.title }
func (c Conversation) Messages() []entity.Message      { return c.messages }
func (c Conversation) Tools() []valueobject.ToolSchema { return c.tools }
func (c Conversation) Usage() valueobject.Usage        { return c.usage }
