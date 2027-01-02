package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ConversationInfo is a lightweight read projection for inspecting a
// conversation without parsing its message history — conversation lists,
// pagination headers, and inspection UIs consume it.
type ConversationInfo struct {
	ID string
	// Generation is the room incarnation's identity; empty only on a
	// projection of a record written before the field existed.
	Generation string
	Title      string
	ProviderID string
	ModelID    string
	// Effort and Upstream are the reasoning effort and aggregator backend
	// the owner picked for the room; empty = the model's / the provider's.
	Effort   string
	Upstream string
	// PersonaID is the persona the room runs; empty = the default one.
	PersonaID string
	// FusionID is the fusion the room leads; empty = none.
	FusionID string
	// ComboID is the model combo the room's turns run on; empty = the bound
	// runtime itself. The binding fields are then the member that served
	// last.
	ComboID string
	// ParkedSessions are the sessions the combo's other agents hold for the
	// room, by agent id.
	ParkedSessions map[string]valueobject.AgentSession
	// Marks is the room's stored role marks as one value: resident, the
	// watch room's resident, the sidekick's lead, and the sandbox mark.
	Marks valueobject.RoomMarks
	// SideDetachedAt is when this side room stopped being its lead's live
	// one; zero means live or not a side room. The lead id stays in the
	// marks so the original lead can read the room until retention ends.
	SideDetachedAt time.Time
	// SidePrepared marks a reserved side room whose first handoff has not
	// landed. Internal control uses it; public projections never expose it.
	SidePrepared bool
	// SideIDs are the live side rooms of a lead by role, once their first
	// handoffs opened them. The application decorates it; storage never
	// holds it.
	SideIDs map[enum.RoomRole]string
	// SideFusionID is the fusion whose side this room runs; empty when the
	// room is no side room or its fusion is gone. The application
	// decorates it; storage never holds it.
	SideFusionID string
	Workspace    string
	// Cwd is the directory the room's tools actually run in — the bound
	// workspace, or the environment driver's default when none is bound.
	// The application resolves it; storage never holds it.
	Cwd         string
	Environment enum.Environment
	// EnvironmentTargetID names the stored execution target the
	// environment binding points at — an SSH target's id. Empty is legal
	// for unbound records; such a room is not eligible for execution.
	EnvironmentTargetID string
	// AgentID names the bound external agent; empty = no agent.
	AgentID string
	// Studio is the media kind a studio room generates; empty = a chat room.
	Studio enum.ModelType
	// StudioOptions are the generation options a studio room sends.
	StudioOptions valueobject.MediaOptions
	// StudioParams are the call-owned generation fields a studio room sends.
	StudioParams valueobject.StudioParams
	// Runtime is the kind of that binding. Readers use its matrix methods.
	// Empty means the caller has not projected it yet; Kind derives it.
	Runtime enum.Runtime
	// ProjectID names the owning project; empty = none.
	ProjectID string
	// AutomationID names the automation whose project-less runs own the
	// room; empty = none.
	AutomationID string
	Pinned       bool
	// MemoryOff keeps memory out of the room.
	MemoryOff bool
	// Label is the room's @handle; empty = none.
	Label string
	// AgentOptions are the owner's picks of the agent's session options,
	// in apply order.
	AgentOptions valueobject.ConfigSelections
	// AgentSession is the bound agent's own handle for the room's session;
	// empty when none was opened.
	AgentSession string
	// Routing is the room's reply routing override; nil = the default.
	Routing   *valueobject.Routing
	Usage     valueobject.Usage
	CreatedAt time.Time
	UpdatedAt time.Time
	// MessageCount is the total logical message count across sealed segments
	// plus the live tail; ActiveCount covers the live tail only — the slice
	// Load returns and the range most UI turns live in.
	MessageCount   int
	ActiveCount    int
	SealedSegments int
	// BindingStatus is the server's health verdict for the stored binding.
	// BindingFallback is the optional projection preview of the configured
	// same-kind role that would cover an interactive send; nil means none.
	BindingStatus   enum.BindingStatus
	BindingFallback *valueobject.BindingFallbackPreview
	// Terminal is the last turn's stored outcome: "completed", "failed",
	// "interrupted", or empty when none was stored. A word outside those
	// three cannot be read. It is room state, not a list lifecycle.
	Terminal string
	// Failure is the public outcome behind a failed terminal; nil otherwise.
	Failure *valueobject.TurnFailure
	// Interruption is the outcome behind an interrupted terminal; nil
	// otherwise. For a stored running it is the restart synthesis — the
	// word means a live turn or one the process died under, and only the
	// caller's liveness check tells them apart.
	Interruption *valueobject.TurnInterruption
	// CompletionHold holds the room's pending completions for the owner: set
	// by a public 4xx/5xx failure, cleared by the owner's own completed turn.
	// It survives a restart and stands independent of the outcome.
	CompletionHold bool
	// AutoContinue is the room's resume pick; inherit when unset.
	AutoContinue enum.AutoContinue
	// ChatLinks are the chats linked to the room, decorated by the
	// application from one link read; storage never holds them. A room with
	// none is a room no chat answers.
	ChatLinks []ChatLinkInfo
	// LocalModels is the project's local-models-only projection (ADR-0021):
	// Only marks a switched-on project; Refused is the gate's text when the
	// room's current runtime fails the static rule. The application fills
	// it; storage never holds it.
	LocalModels LocalModelsInfo
}

// LocalModelsInfo is a room's local-models-only projection: whether its
// project keeps model calls on this machine, and — when the room's current
// runtime cannot serve that — the refusal text the composer shows.
type LocalModelsInfo struct {
	Only    bool
	Refused string
}

// RetainedSideFor reports whether this projection is the detached side
// room leadID may still read at now. The detach timestamp is the sole
// authority: expiry is enforced here even when the periodic sweep has not
// removed the files yet.
func (i ConversationInfo) RetainedSideFor(leadID string, now time.Time) bool {
	return i.WorksFor(leadID) && !i.SideDetachedAt.IsZero() &&
		now.Before(valueobject.SideRetentionDeadline(i.SideDetachedAt))
}

// Listed reports whether the room shows among the owner's threads. Owner
// and resident rooms always do; a watch or sidekick room lists only once
// its parent is gone — and a sidekick that was never briefed, or already
// detached, never lists: it is the lead's private worker, not a thread.
func (i ConversationInfo) Listed(exists func(id string) bool) bool {
	if i.SidePrepared || !i.SideDetachedAt.IsZero() {
		return false
	}
	parent := i.Marks.Parent()
	return i.Role().Listed(parent != "" && exists(parent))
}

// FeedsMemory reports whether the room's turns may feed memory: the room
// must not have memory off, and its marks must allow it — a sandboxed room
// keeps strangers' text out.
func (i ConversationInfo) FeedsMemory() bool {
	return !i.MemoryOff && i.Marks.FeedsMemory()
}

// LedFusion is the fusion the room leads, or "" when its marks keep it
// from leading one — a sidekick's stored fusion id is never its own.
func (i ConversationInfo) LedFusion() string {
	if i.Marks.LeadsFusion() {
		return i.FusionID
	}
	return ""
}

// WorksFor reports whether the room belongs to leadID's fusion as one of
// its side rooms, detached or not.
func (i ConversationInfo) WorksFor(leadID string) bool {
	return leadID != "" && i.Role().WorksForLead() && i.Marks.Parent() == leadID
}

// ActiveSide reports whether the room is a side room still answering its
// lead — detached side rooms are retained for reading, not working.
func (i ConversationInfo) ActiveSide() bool {
	return i.Role().WorksForLead() && i.SideDetachedAt.IsZero()
}

// CompletionWakeHeld reports whether the room holds its pending completions for
// the owner (ConversationInfo.CompletionHold). While it stands, no automatic
// wake runs and a turn that is not the owner's own leaves the records pending;
// the owner's own turn carries them and releases the hold when it completes.
func (i ConversationInfo) CompletionWakeHeld() bool { return i.CompletionHold }

// ChatLinkInfo is one chat linked to a room, as a room projection carries
// it: the channel and its chat id, the optional thread inside it, the stable
// key, the display name, whether it is a group, and when the link was made.
type ChatLinkInfo struct {
	Channel string
	ChatID  string
	Thread  string
	Key     string
	Display string
	Group   bool
	Since   time.Time
}

// AutomationRoom reports whether the room belongs to the owner's
// automation group. A project move takes precedence over the marker.
func (i ConversationInfo) AutomationRoom() bool {
	return valueobject.AutomationRoom(i.AutomationID, i.ProjectID)
}

// Role is what the room is for, derived from its marks.
func (i ConversationInfo) Role() enum.RoomRole { return i.Marks.Role() }

// HostWorkspace is the bound folder when it is on this machine.
func (i ConversationInfo) HostWorkspace() string {
	if i.Environment != "" && i.Environment != enum.EnvironmentLocal {
		return ""
	}
	return i.Workspace
}

// Unrouted reports a room that has nothing to run on yet: no combo, no agent,
// and no provider.
func (i ConversationInfo) Unrouted() bool {
	return i.ComboID == "" && i.Kind().UsesProviderRoute() && i.ProviderID == ""
}

// Route is what another room has to be given to run as this one does: an
// agent and its model, or a provider and a model. A combo is given as one.
func (i ConversationInfo) Route() (agentID, providerID, modelID string) {
	if i.ComboID != "" {
		return "", valueobject.ComboProviderID, i.ComboID
	}
	return i.AgentID, i.ProviderID, i.ModelID
}

// Kind is the room's runtime. A projection that already carries one wins,
// so an active turn can answer with the kind it is running. Otherwise the
// stored agent id is the only derivation.
func (i ConversationInfo) Kind() enum.Runtime {
	if i.Runtime != "" {
		return i.Runtime
	}
	return enum.RuntimeOfBinding(i.AgentID, i.Studio)
}

// PendingSelection is a room's runtime pick and session-option picks waiting for
// the room's next turn: a selection is never applied mid-turn (a turn's runtime
// is fixed when it starts), so the pick waits in its own file beside the record
// and the next turn applies it before anything else runs. A turn's own Save
// rewrites the whole record, which is why this cannot be a field there.
//
// One selection per room, last pick wins per field: a new runtime replaces the
// other runtime's fields (an agent pick clears the provider pair and the
// reverse), effort and upstream replace their own value, and options merge by
// id — a later pick for the same option wins.
type PendingSelection struct {
	// Binding is the parked runtime, or nil when the pick does not change it.
	// At most one. Effort, upstream, and options ride beside it.
	Binding  *valueobject.RuntimeBinding `json:"-"`
	Effort   *enum.Effort                `json:"effort,omitempty"`
	Upstream *string                     `json:"upstream,omitempty"`
	// Persona is the parked persona id; "" returns the room to the default.
	Persona *string `json:"persona,omitempty"`
	// Fusion is the parked fusion id; "" takes the room out of its fusion.
	Fusion  *string           `json:"fusion,omitempty"`
	Options map[string]string `json:"options,omitempty"`
	// AcceptedAt is when the owner's latest pick was taken — the answer a 202
	// carries, and what a surface shows a returning owner.
	AcceptedAt time.Time `json:"acceptedAt"`
}

// AgentID is the parked agent, empty when the pick is not an agent target.
func (s PendingSelection) AgentID() string {
	if s.Binding == nil {
		return ""
	}
	return s.Binding.AgentID()
}

// AgentModel is the model the parked agent reports.
func (s PendingSelection) AgentModel() string {
	if s.Binding == nil {
		return ""
	}
	return s.Binding.AgentModel()
}

// ProviderID is the parked provider route.
func (s PendingSelection) ProviderID() string {
	if s.Binding == nil {
		return ""
	}
	return s.Binding.ProviderID()
}

// ModelID is the parked provider model.
func (s PendingSelection) ModelID() string {
	if s.Binding == nil {
		return ""
	}
	return s.Binding.ModelID()
}

// pendingWire is the file shape. The binding is one target, stored as the
// identifiers the file already used, and rebuilt through the constructors.
type pendingWire struct {
	AgentID    string            `json:"agentId,omitempty"`
	AgentModel string            `json:"agentModel,omitempty"`
	ProviderID string            `json:"providerId,omitempty"`
	ModelID    string            `json:"modelId,omitempty"`
	Studio     string            `json:"studio,omitempty"`
	Effort     *enum.Effort      `json:"effort,omitempty"`
	Upstream   *string           `json:"upstream,omitempty"`
	Persona    *string           `json:"persona,omitempty"`
	Fusion     *string           `json:"fusion,omitempty"`
	Options    map[string]string `json:"options,omitempty"`
	AcceptedAt time.Time         `json:"acceptedAt"`
}

func (s PendingSelection) MarshalJSON() ([]byte, error) {
	w := pendingWire{Effort: s.Effort, Upstream: s.Upstream, Persona: s.Persona, Fusion: s.Fusion, Options: s.Options, AcceptedAt: s.AcceptedAt}
	if s.Binding != nil {
		w.AgentID = s.Binding.AgentID()
		w.AgentModel = s.Binding.AgentModel()
		w.ProviderID = s.Binding.ProviderID()
		w.ModelID = s.Binding.ModelID()
		w.Studio = s.Binding.Studio().String()
	}
	return json.Marshal(w)
}

func (s *PendingSelection) UnmarshalJSON(raw []byte) error {
	var w pendingWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	s.Effort, s.Upstream, s.Persona, s.Fusion, s.Options, s.AcceptedAt = w.Effort, w.Upstream, w.Persona, w.Fusion, w.Options, w.AcceptedAt
	s.Binding = nil
	switch {
	case w.AgentID != "" && (w.ProviderID != "" || w.ModelID != "" || w.Studio != ""): // binding-constructor
		return errors.New("a parked pick names an agent and a provider")
	case w.AgentID != "": // binding-constructor
		b, err := valueobject.NewAgentBinding(w.AgentID, w.AgentModel)
		if err != nil {
			return err
		}
		s.Binding = &b
	case w.Studio != "":
		b, err := valueobject.NewStudioBinding(w.ProviderID, w.ModelID, enum.ModelType(w.Studio))
		if err != nil {
			return err
		}
		s.Binding = &b
	case w.ProviderID != "" || w.ModelID != "": // binding-constructor
		b, err := valueobject.NewHarnessBinding(w.ProviderID, w.ModelID)
		if err != nil {
			return err
		}
		s.Binding = &b
	}
	return nil
}

// Empty reports that no pick survives in the selection — the one definition
// of emptiness, so a store dropping superseded fields and any future reader
// never disagree about what "nothing parked" means. AcceptedAt is metadata,
// not a pick: a generation stamp alone does not make a selection non-empty.
func (s PendingSelection) Empty() bool {
	return (s.Binding == nil || s.Binding.IsZero()) &&
		s.Effort == nil && s.Upstream == nil && s.Persona == nil && s.Fusion == nil && len(s.Options) == 0
}

// Covered names which parked fields an explicit idle pick supersedes: the
// fields it just applied, never anything else — a pick that covers only the
// runtime must leave parked options waiting with their notice intact.
type Covered struct {
	Runtime  bool
	Effort   bool
	Upstream bool
	Persona  bool
	Fusion   bool
	Options  []string
}

// Conversation is the conversation store port. Ordering contract: Save
// creates/upserts the record and must precede AppendMessage. A missing
// convID is not found, reported with a stable error identity, distinct from
// corruption or I/O failures.
type Conversation interface {
	// Save upserts the conversation-level record: id, providerID/modelID binding,
	// title, system prompt, tools catalog, accumulated usage, and the room's
	// label. Messages are persisted per turn via AppendMessage. The bound
	// provider is a separate aggregate — resolved via the Provider repository
	// by ProviderID().
	//
	// Save owns the label invariant: a new room with no label is given the
	// first one no other room holds, and a label another room already holds is
	// refused as a conflict — both decided under the lock that writes the record, so
	// concurrent creations and renames cannot end up sharing a handle. The
	// aggregate's label is updated to the label stored.
	Save(ctx context.Context, conv *aggregate.Conversation) error

	// SaveOutcome writes only the conversation's turn outcome — its terminal
	// word and the failure behind a failed one — leaving the rest of the
	// stored record as it is. A turn records running when it starts without
	// committing the binding or selection it is still trying.
	SaveOutcome(ctx context.Context, conv *aggregate.Conversation) error

	// AppendMessage appends one message (a turn) to the stored history. The
	// bool reports whether the message line committed even if a later metadata
	// projection update fails.
	AppendMessage(ctx context.Context, convID string, msg entity.Message) (persisted bool, err error)

	// UpdateToolCallOutput patches the stored output of a previously
	// appended tool call — a call is persisted pending execution, and its
	// raw output, fixed latency, and any media references it
	// produced arrive later. Each call is an independent patch: concurrent
	// completions of parallel tool calls are safe by construction
	// (implementations append patch records rather than rewriting stored
	// lines), and a crash mid-batch leaves the remaining calls honestly
	// pending instead of losing every result. callID resolves globally
	// across segments: a call compacted before its output arrived is still
	// patched correctly.
	UpdateToolCallOutput(ctx context.Context, convID string, call entity.ToolCall) error

	// RecordDelivery records a reply's trip to a chat on message msgID:
	// files that went with it and a receipt (see Message.RecordDelivery).
	// Append-only like UpdateToolCallOutput; a message that is gone from
	// the live history ignores it.
	RecordDelivery(ctx context.Context, convID, msgID string, files []valueobject.Attachment, receipt valueobject.Receipt) error

	// RecordDeliveryFailure notes on message msgID a chat that refused the
	// reply (see Message.RecordDeliveryFailure). A message that is gone
	// from the live history reports not found.
	RecordDeliveryFailure(ctx context.Context, convID, msgID string, failure valueobject.DeliveryFailure) error

	// AppendMessagePart appends one part to a stored message — the same
	// append-only patch shape as UpdateToolCallOutput: an independent
	// record the reader folds onto its target by message id, so
	// concurrent appends stay safe and no stored line is rewritten. The
	// patch binds at its position in the stream: it reaches a target
	// stored before it — live or sealed — and stays inert for one edited
	// away or not yet appended. It moves no message counter; the patch
	// is not a message.
	AppendMessagePart(ctx context.Context, convID, msgID string, part entity.MessagePart) error

	// Compact seals messages[:dropBefore] into the next numbered archive
	// segment and restarts the live history as [summary] + retained —
	// mirroring Conversation.Compact, which the caller must apply to the
	// aggregate as well. retained must be exactly the live tail
	// (dropBefore onward) in order, with any replay artifacts the provider
	// no longer accepts stripped from optionalContent. Callers must not
	// split a tool-call/result pair at the boundary.
	Compact(ctx context.Context, convID string, summary entity.Message, dropBefore int, retained []entity.Message) error

	// RewriteFrom is the edit primitive — the persistence counterpart of
	// Conversation.RewriteFrom. It locates a user message anywhere in
	// history, rewrites its text, references, and attachments from in,
	// and discards every message recorded after it. A target in the live
	// tail truncates active.jsonl. A target in a sealed segment promotes
	// that segment — plus every earlier one — back into active.jsonl so
	// the model regains the full context of that era; later segments and
	// the old active tail are deleted. Not found when the id is nowhere in
	// history, invalid when it belongs to a non-user message.
	RewriteFrom(ctx context.Context, convID, msgID string, in valueobject.UserInput) error

	// SavePendingSelection parks the room's runtime and session-option picks
	// for its next turn, merging with whatever already waits there: the last
	// pick wins per field, and a new runtime replaces the other one's fields.
	// It must not be applied to the record now — the turn already running owns
	// that save, and the pick would be lost or halfway applied.
	SavePendingSelection(ctx context.Context, convID string, sel PendingSelection) error

	// PendingSelection reads what waits, reporting false when nothing does.
	PendingSelection(ctx context.Context, convID string) (PendingSelection, bool, error)

	// ClearPendingSelection drops the pick a turn consumed and saved, identified
	// by the acceptedAt it applied. A newer pick that arrived while that turn ran
	// is left alone: it has not been applied yet, and removing the file would lose
	// it silently.
	ClearPendingSelection(ctx context.Context, convID string, acceptedAt time.Time) error
	// SupersedePendingSelection drops only the pending fields an explicit idle
	// pick just applied, so a parked older generation never folds over the
	// newer value at the next turn. Fields the pick does not cover stay parked.
	SupersedePendingSelection(ctx context.Context, convID string, cover Covered) error

	// SaveCompletions parks the asynchronous finishes a room has not read yet
	// beside its record, merging with what already waits. A known occurrence
	// never parks again. The write is atomic and survives the process that reported it —
	// a restart between the exit and the turn that reads it must not lose it
	// silently. The bool reports whether the finish was recorded now (false for
	// a repeat), so the caller wakes only for news.
	SaveCompletions(ctx context.Context, convID string, list []valueobject.Completion) (bool, error)

	// PendingCompletions reads the finishes the room has not read, oldest first.
	PendingCompletions(ctx context.Context, convID string) ([]valueobject.Completion, error)

	// AcknowledgeCompletions records which occurrences a turn received. They
	// stop waiting and stay known even when acknowledgement beats publication.
	AcknowledgeCompletions(ctx context.Context, convID string, list []valueobject.Completion) error

	// DropCompletions removes a deleted room's pending list with the room: no
	// record outlives the room it belonged to.
	DropCompletions(ctx context.Context, convID string) error

	// Info returns the lightweight projection for one conversation.
	Info(ctx context.Context, convID string) (ConversationInfo, error)

	// RoomGeneration returns the room incarnation's identity — the value
	// every durable input record is scoped to (ADR-0006). A room whose
	// record predates the field gets one minted and persisted on first
	// ask; the answer is stable for the life of the room directory.
	RoomGeneration(ctx context.Context, convID string) (string, error)

	// SideRoom returns the live side room of role stored for leadID, or
	// false when its first handoff has not opened one. The lookup is
	// indexed per role; it must not scan every room, and a stale index
	// entry is dropped when its room no longer exists, no longer works
	// for this lead, or is detached.
	SideRoom(ctx context.Context, leadID string, role enum.RoomRole) (ConversationInfo, bool, error)

	// DetachSide marks id, currently leadID's live side room of role, as
	// detached at the supplied time. The room's files stay intact; only
	// the metadata mark and reverse-index retirement change. A repeated
	// detach of the same room never moves the first timestamp.
	DetachSide(ctx context.Context, id, leadID string, role enum.RoomRole, at time.Time) error

	// List returns infos for all stored conversations, newest activity
	// first — backs the conversation list UI.
	List(ctx context.Context) ([]ConversationInfo, error)

	// UpdatedSince returns the ids of conversations whose record shows an
	// update at or after since, newest activity first. It reads the same
	// metadata the list does — never a history file — so a caller scanning
	// for recently active rooms does not parse every thread.
	UpdatedSince(ctx context.Context, since time.Time) ([]string, error)

	// Load rebuilds the conversation's LIVE context: providerID/modelID bindings
	// plus the active segment — the messages the model actually sees. Sealed
	// archive segments stay on disk; LoadAt reaches them. The Provider and
	// Model objects are resolved separately — repositories may span
	// multiple aggregates.
	Load(ctx context.Context, convID string) (*aggregate.Conversation, error)

	// LoadAt returns messages[start:end] over the global logical history —
	// sealed segments first, then the live tail — in append order. Indexes
	// clamp to bounds; a negative start counts from the end
	// (LoadAt(id, -10, 0) reads the latest 10), and end <= 0 reads through
	// the most recent message.
	LoadAt(ctx context.Context, convID string, start, end int) ([]entity.Message, error)

	// RoomFolder returns the absolute local folder holding this room's
	// journal and tool-output store. The id is validated before it becomes
	// a path segment; the method does not create or inspect the folder.
	RoomFolder(ctx context.Context, id string) (string, error)

	// Delete removes the whole conversation and its owned files, including
	// tool output, while leaving other conversations untouched.
	Delete(ctx context.Context, convID string) error

	// Clear empties the room's stored dialogue — the live tail, every sealed
	// segment, and the conversation-owned tool output — and rewrites meta
	// from conv, the caller's post-state: identity kept, counters zero, and
	// the agent session dropped (see Conversation.ClearHistory). conv carries
	// the same id; the messages it holds are not written.
	Clear(ctx context.Context, conv *aggregate.Conversation) error

	// Fork copies srcID's logical history — sealed segments plus the live
	// tail, with the message attachments and tool-output files they
	// reference — into a new room described by dst, which supplies the new id
	// and its bindings. The copy is published only once it is complete, so
	// Info, List, and Load never find a half-copied thread. The source is
	// read, never modified.
	Fork(ctx context.Context, srcID string, dst *aggregate.Conversation) error

	// ReplyStreams is the per-room reply journal (#302): the durable shadow
	// of an in-flight assistant reply, committed to canonical history by
	// PersistStreamMessage and cleared once it lands.
	ReplyStreams
}

// RepairAction selects how RepairOrphan resolves an uncommitted sealed
// segment: discard it as a duplicate of the live tail, or commit it as
// recovered history.
type RepairAction string

const (
	RepairDiscardDuplicate RepairAction = "discard-duplicate"
	RepairCommit           RepairAction = "commit"
)

func (a RepairAction) String() string { return string(a) }

// ConversationRepairer is the offline recovery port for the conversation
// store — separate from Conversation on purpose: repair rewrites storage
// invariants that runtime operations assume hold, so jobs and brokers
// holding Conversation must never see the verb. Only operator tooling
// obtains it, and only while no other process uses the store.
type ConversationRepairer interface {
	// RepairOrphan reconciles the one extra sealed segment an interrupted
	// Compact can leave between publishing the segment and its metadata
	// counter: RepairDiscardDuplicate removes a segment whose messages
	// still lead the live tail; RepairCommit publishes a unique one and
	// recomputes the stored counters. Callers stop the application first.
	RepairOrphan(ctx context.Context, convID string, action RepairAction) error

	// RepairRewrite finishes a sealed-history edit interrupted mid-commit:
	// the durable payload the edit staged is validated, published over the
	// live tail, and the parked and numbered leftovers removed before the
	// counters are recalculated. Rolling forward is the only direction —
	// the merged stream already carries the surviving copy of the parked
	// eras. Callers stop the application first.
	RepairRewrite(ctx context.Context, convID string) error
}
