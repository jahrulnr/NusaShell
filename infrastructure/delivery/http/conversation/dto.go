package conversation

import (
	"encoding/json"
	"slices"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/mediacodec"
	dtransport "github.com/jahrulnr/nusashell/infrastructure/delivery/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The DTOs below are the contract's wire projections — every field is
// explicitly chosen; no domain entity is marshaled. Message parts preserve
// the assistant's text, reasoning, and tool-call order for the owner UI.
// Provider replay artifacts, attachment sha256 pins, and error causes stay
// internal. Tool input/output and attachment uri/name cross as inert text.

// localModelsDTO is the wire shape of drepo.LocalModelsInfo.
type localModelsDTO struct {
	Only    bool   `json:"only"`
	Refused string `json:"refused,omitempty"`
}

type conversationDTO struct {
	ID         string `json:"id"`
	Title      string `json:"title,omitempty"`
	ProviderID string `json:"providerId"`
	ModelID    string `json:"modelId"`
	// Effort and Upstream are the reasoning effort and aggregator backend
	// the owner picked for the room; absent = the model's and the
	// provider's own.
	Effort   string `json:"effort,omitempty"`
	Upstream string `json:"upstream,omitempty"`
	// PersonaID is the persona the room runs; always named, "default"
	// included.
	PersonaID string `json:"personaId"`
	// FusionID is the fusion the room leads; SidekickOf is the lead room a
	// sidekick room works for. Absent = an ordinary room.
	FusionID   string `json:"fusionId,omitempty"`
	SidekickOf string `json:"sidekickOf,omitempty"`
	// WorkerOf is the parent room an ephemeral worker reports its
	// settlement to; WorkerGroup is the spawn set's label. Absent = not a
	// worker.
	WorkerOf    string `json:"workerOf,omitempty"`
	WorkerGroup string `json:"workerGroup,omitempty"`
	// ReviewOf is the skill review scope a review room ran a pass for.
	// Absent = an ordinary room; review rooms never list as threads.
	ReviewOf string `json:"reviewOf,omitempty"`
	// Build is the skill build a builder room exists for (#318): Source is
	// "owner" or the nominating proposal id, Project the reference project
	// whose folders the builder reads. Absent = an ordinary room.
	Build *SkillBuildDTO `json:"build,omitempty"`
	// Sandboxed marks a room whose turns run confined to the project's
	// folders (#395); the mark never comes off. Absent = unconfined.
	Sandboxed bool `json:"sandboxed,omitempty"`
	// SidekickID is a lead's sidekick room, once its first handoff opened it.
	SidekickID string `json:"sidekickId,omitempty"`
	// SidekickFusionID is the fusion whose sidekick side this room runs: the
	// fusion owns its runtime, effort, and options. Absent when the room is
	// no sidekick or its fusion was deleted.
	SidekickFusionID string `json:"sidekickFusionId,omitempty"`
	// Runtime is the kind the server decided. Clients read it. They do
	// not infer a kind from agentId. AgentID is that kind's identifier.
	Runtime enum.Runtime `json:"runtime"`
	AgentID string       `json:"agentId,omitempty"`
	// Studio is the media kind a studio room generates. Options are the
	// capability-checked generation options and params the call-owned request
	// fields; both use the same wire shapes the send contract accepts.
	Studio        string              `json:"studio,omitempty"`
	StudioOptions *mediacodec.Options `json:"studioOptions,omitempty"`
	StudioParams  *mediacodec.Params  `json:"studioParams,omitempty"`
	// BindingStatus is always the server's verdict on the stored binding.
	// BindingFallback is the optional same-kind role preview, never a rebinding.
	BindingStatus   enum.BindingStatus                  `json:"bindingStatus"`
	BindingFallback *valueobject.BindingFallbackPreview `json:"bindingFallback,omitempty"`
	ProjectID       string                              `json:"projectId,omitempty"`
	// AutomationRoom marks a project-less room an automation owns. The
	// server computes it; a client never infers it from a title or origin.
	AutomationRoom bool `json:"automationRoom,omitempty"`
	Pinned         bool `json:"pinned,omitempty"`
	// Resident marks the permanent resident assistant: no delete, no project.
	Resident  bool `json:"resident,omitempty"`
	MemoryOff bool `json:"memoryOff,omitempty"`
	// LocalModels is the project's local-models-only projection
	// (ADR-0021): only marks a switched-on project, refused carries the
	// gate text when the room's runtime cannot serve it.
	LocalModels localModelsDTO `json:"localModels"`
	Label       string         `json:"label,omitempty"`
	// AutoContinue is the room's pick for resuming an interrupted turn:
	// inherit follows the server default, on/off override it.
	AutoContinue string `json:"autoContinue"`
	// Routing is the room's reply routing override; absent = the default.
	Routing   *valueobject.Routing `json:"routing,omitempty"`
	Workspace string               `json:"workspace,omitempty"`
	// Cwd is the directory the room's tools run in — the bound workspace,
	// or the environment driver's default when none is bound. The
	// application resolves it; empty only when no driver answers.
	Cwd         string           `json:"cwd,omitempty"`
	Environment enum.Environment `json:"environment"`
	// EnvironmentTargetID names the stored execution target the
	// environment binding points at — an SSH target's id. Absent on
	// non-SSH rooms and on SSH rooms not yet bound to a target.
	EnvironmentTargetID string                 `json:"environmentTargetId,omitempty"`
	Usage               transport.UsagePayload `json:"usage"`
	CreatedAt           time.Time              `json:"createdAt"`
	UpdatedAt           time.Time              `json:"updatedAt"`
	MessageCount        int                    `json:"messageCount"`
	ActiveCount         int                    `json:"activeCount"`
	SealedSegments      int                    `json:"sealedSegments"`
	CanCompact          *bool                  `json:"canCompact,omitempty"`
	// ActiveTurnID is the hub's in-progress transport turn for this room.
	// Detail and list items set it while a non-terminal turn exists;
	// writes leave it empty so it stays off the wire. It is not
	// persisted conversation state.
	ActiveTurnID   string `json:"activeTurnId,omitempty"`
	ActiveTurnKind string `json:"activeTurnKind,omitempty"`
	// ActiveTurnStartedAt is when the named live turn began — the detail
	// projection's elapsed-time fact for the same activeTurnId. Absent
	// with the turn, and on list items, which never pay the lookup.
	ActiveTurnStartedAt *time.Time `json:"activeTurnStartedAt,omitempty"`
	// Waiting is how many jobs queue behind that turn, read from the
	// worker queue itself. Detail and list items set it, so a tab that
	// never saw a `conversation.queued` frame still opens on the real
	// count; writes leave it empty, like the turn above. Not persisted.
	Waiting int `json:"waiting,omitempty"`
	// TurnActive says work is executing in this room now — a turn, a fold, or a
	// fork. It is not ActiveTurnID: that names a turn a client can watch and
	// stop, while a fold has no stream and still keeps the owner waiting. Absent
	// on an idle room, so the wire shape does not change for one.
	TurnActive bool `json:"turnActive,omitempty"`
	// Compacting says the room's history is being folded right now — the owner's
	// /compact, the idle warm-cache fold, or a fold inside a turn. A fold has no
	// stream, so this is the only signal a viewer gets; the owner's queued
	// messages wait for it. Absent when not folding.
	Compacting bool `json:"compacting,omitempty"`
	// Pending is a pick the room has taken but not applied yet: a turn's
	// runtime and session options are fixed when it starts, so the pick waits
	// for the next one. It is always present on a room projection and on the
	// answers to a pick: null when nothing waits, never a missing field, so a
	// client reads one shape and re-derives no supersede rule of its own.
	Pending *pendingDTO `json:"pending"`
	// AgentOptions are the bound agent's session options in use for this
	// room: the value each one holds for the next turn — the owner's pick
	// where the agent offers it, the agent's own value otherwise. Kept apart
	// from Effort, which is the provider's reasoning effort and stays empty
	// on an agent room. Present only on an agent room whose agent answered,
	// with that answer's status: ready, or empty while a live session has
	// offered nothing yet. Absent on a provider room, and on an agent room
	// whose options cannot be read, which AgentOptionsUnreadable says. Set on
	// the detail projection and writes, not on list items.
	AgentOptions *agentOptionsDTO `json:"agentOptions,omitempty"`
	// AgentOptionsUnreadable is set on an agent room whose options could not be
	// read. The room itself still answers, so an absent agentOptions means
	// unknown on such a room, never "no options".
	AgentOptionsUnreadable bool `json:"agentOptionsUnreadable,omitempty"`
	// PendingUnreadable is set on a list or export row whose waiting pick could
	// not be read. Its pending is then null, which here means unknown, not
	// "nothing waits". A room's own detail fails instead, so the reason shows.
	PendingUnreadable bool `json:"pendingUnreadable,omitempty"`
	// Lifecycle is the thread's state. The server always writes one of the
	// six words. It is not derived from busy. Failure is the stored public
	// outcome behind a failed lifecycle and null on every other state.
	Lifecycle string      `json:"lifecycle"`
	Failure   *failureDTO `json:"failure"`
	// Interruption is the stored outcome behind an interrupted lifecycle —
	// why the turn was cut — and null on every other state.
	Interruption *interruptionDTO `json:"interruption"`
	// Continuing is true while an automatic continuation is outstanding
	// for the room — waiting on a gate or cap, or its Resume running.
	// Omitted otherwise.
	Continuing bool `json:"continuing,omitempty"`
	// Inputs is the durable acceptance queue's state — the waiting count
	// and the held record blocking the FIFO head (ADR-0006). Set on detail
	// and list projections when the composition wires the queue; absent
	// otherwise, and absent when the read fails rather than failing the
	// room.
	Inputs *inputQueueDTO `json:"inputs,omitempty"`
	// AgentClass is written while an agent failure holds the room, and
	// omitted when it does not. Retry is auto during a retry and none
	// once the turn has ended in that class. RetryAt is the unix
	// millisecond time the agent named, and only then. AgentMessage is
	// the agent's words. Runtime stays the kind, beside this quartet.
	AgentClass   string `json:"agentClass,omitempty"`
	Retry        string `json:"retry,omitempty"`
	RetryAt      *int64 `json:"retryAt,omitempty"`
	AgentMessage string `json:"agentMessage,omitempty"`
	// Links are the chats linked to this room, oldest first — the sidebar's
	// Channels section reads them from the row, so a row replaced from a
	// single-room answer keeps its chats. Absent on a room no chat answers.
	Links []linkDTO `json:"links,omitempty"`
}

// linkDTO is one chat linked to a room, in the shape the channel link routes
// serve: the channel, the chat's id there, its optional thread, the stable
// key, the display name, whether it is a group, and when it was linked.
type linkDTO struct {
	Channel string    `json:"channel"`
	ChatID  string    `json:"chatId"`
	Thread  string    `json:"thread,omitempty"`
	Key     string    `json:"key"`
	Display string    `json:"display"`
	Group   bool      `json:"group"`
	Since   time.Time `json:"since"`
}

func toLinks(links []drepo.ChatLinkInfo) []linkDTO {
	if len(links) == 0 {
		return nil
	}
	out := make([]linkDTO, 0, len(links))
	for _, l := range links {
		out = append(out, linkDTO{Channel: l.Channel, ChatID: l.ChatID, Thread: l.Thread, Key: l.Key,
			Display: l.Display, Group: l.Group, Since: l.Since})
	}
	return out
}

// agentOptionsDTO is an agent room's session options as the agent answered: the
// status (ready, or empty) and the options in use. It carries the keys the
// agent-options route answers with, so one reader serves both.
// failureDTO is the owner-visible outcome of a failed turn. It is not an
// assistant reply: the wire carries it beside lifecycle so a reloaded client
// can offer Retry without inventing an answer in history.
type failureDTO struct {
	Status  int       `json:"status"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
	// AfterText marks a failure that landed after the turn had already
	// written assistant text — the partial answer is real but incomplete.
	AfterText bool `json:"afterText,omitempty"`
}

// interruptionDTO is the owner-visible outcome of an interrupted turn —
// the cause the harness recorded, beside lifecycle like failure is.
type interruptionDTO struct {
	Cause string    `json:"cause"`
	At    time.Time `json:"at"`
	// Attempted marks that an automatic resume already ran for this
	// interruption.
	Attempted bool `json:"attempted,omitempty"`
}

type agentOptionsDTO struct {
	Status string           `json:"status"`
	Source string           `json:"source"`
	Data   []agentOptionDTO `json:"data"`
}

// agentOptionDTO is one agent session option in use for the room.
type agentOptionDTO struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// toAgentOptions keeps the options that hold a value the session runs. A
// deferred entry is a stored pick the agent does not offer, so the session
// never runs it; an entry with no current value holds nothing to report.
func toAgentOptions(opts []dservice.AgentOption) []agentOptionDTO {
	out := []agentOptionDTO{}
	for _, o := range opts {
		if o.Deferred != "" || o.Current == "" {
			continue
		}
		out = append(out, agentOptionDTO{ID: o.ID, Name: o.Name, Value: o.Current})
	}
	return out
}

// pendingDTO is one room's waiting pick — the object a 202 answers with and the
// room projection carries, so a tab renders the same thing before and after a
// reload. It is never a claim that the pick is applied.
type pendingDTO struct {
	// One runtime only: an agent pick names the model the agent reports, a
	// provider pick names its catalog entry.
	Runtime    string `json:"runtime,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	Studio     string `json:"studio,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Upstream   string `json:"upstream,omitempty"`
	PersonaID  string `json:"personaId,omitempty"`
	// FusionID is the parked fusion; "" takes the room out of its fusion,
	// absent leaves it as it is.
	FusionID *string `json:"fusionId,omitempty"`
	// Options is an array, sorted by id: a map would reorder between reads and
	// the surface showing it must not flicker.
	Options    []pendingOption `json:"options,omitempty"`
	AcceptedAt time.Time       `json:"acceptedAt"`
}

type pendingOption struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// toPending projects a parked selection. The selection stores an agent's model
// beside the agent id; on the wire both runtimes use modelId.
func toPending(sel drepo.PendingSelection) *pendingDTO {
	out := &pendingDTO{
		Upstream: deref(sel.Upstream), PersonaID: deref(sel.Persona), FusionID: sel.Fusion, AcceptedAt: sel.AcceptedAt,
	}
	if sel.Effort != nil {
		out.Effort = sel.Effort.String()
	}
	if sel.Binding != nil {
		out.Runtime = sel.Binding.Kind().String()
		switch sel.Binding.Kind() {
		case enum.RuntimeHarness:
			out.ProviderID = sel.Binding.ProviderID()
			out.ModelID = sel.Binding.ModelID()
		case enum.RuntimeStudio:
			out.ProviderID = sel.Binding.ProviderID()
			out.ModelID = sel.Binding.ModelID()
			out.Studio = sel.Binding.Studio().String()
		case enum.RuntimeAgent:
			out.AgentID = sel.Binding.AgentID()
			out.ModelID = sel.Binding.AgentModel()
		}
	}
	ids := make([]string, 0, len(sel.Options))
	for id := range sel.Options {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		out.Options = append(out.Options, pendingOption{ID: id, Value: sel.Options[id]})
	}
	return out
}

// personaOf names the default persona when a room stores none.
func personaOf(id string) string {
	if id == "" {
		return aggregate.DefaultPersonaID
	}
	return id
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// SkillBuildDTO is a builder room's marker on the wire (#318); Outcome is
// what its submissions came to (#484), present only on the skill builds
// list.
type SkillBuildDTO struct {
	Source  string                               `json:"source"`
	Project string                               `json:"project,omitempty"`
	Outcome *dtransport.SkillBuildOutcomePayload `json:"outcome,omitempty"`
}

// skillBuildDTO projects the marker; a zero value stays off the wire.
func skillBuildDTO(b valueobject.SkillBuild, o *drepo.SkillBuildOutcome) *SkillBuildDTO {
	if b.IsZero() {
		return nil
	}
	out := &SkillBuildDTO{Source: b.Source, Project: b.Project}
	if o != nil {
		p := dtransport.MarshalSkillBuildOutcome(*o)
		out.Outcome = &p
	}
	return out
}

// autoContinueWord is the room's pick as the wire spells it: only on and
// off override, so anything else — including an unprojected zero — reads
// inherit, the same rule the repository applies to stored meta.
func autoContinueWord(a enum.AutoContinue) string {
	if a == enum.AutoContinueOn || a == enum.AutoContinueOff {
		return a.String()
	}
	return enum.AutoContinueInherit.String()
}

func toConversation(i drepo.ConversationInfo) conversationDTO {
	return conversationDTO{
		ID:                  i.ID,
		Title:               i.Title,
		ProviderID:          i.ProviderID,
		ModelID:             i.ModelID,
		Effort:              i.Effort,
		Upstream:            i.Upstream,
		PersonaID:           personaOf(i.PersonaID),
		FusionID:            i.FusionID,
		SidekickOf:          i.SidekickOf,
		SidekickID:          i.SidekickID,
		SidekickFusionID:    i.SidekickFusionID,
		WorkerOf:            i.WorkerOf,
		WorkerGroup:         i.WorkerGroup,
		ReviewOf:            i.ReviewOf,
		Build:               skillBuildDTO(i.Build, i.BuildOutcome),
		Sandboxed:           i.Sandboxed,
		Runtime:             i.Kind(),
		AgentID:             i.AgentID,
		Studio:              i.Studio.String(),
		StudioOptions:       mediacodec.EncodeOptions(i.StudioOptions),
		StudioParams:        mediacodec.EncodeParams(i.StudioParams),
		BindingStatus:       i.BindingStatus,
		BindingFallback:     i.BindingFallback,
		ProjectID:           i.ProjectID,
		AutomationRoom:      i.AutomationRoom(),
		Pinned:              i.Pinned,
		Resident:            i.Resident,
		MemoryOff:           i.MemoryOff,
		LocalModels:         localModelsDTO{Only: i.LocalModels.Only, Refused: i.LocalModels.Refused},
		Label:               i.Label,
		AutoContinue:        autoContinueWord(i.AutoContinue),
		Routing:             i.Routing,
		Workspace:           i.Workspace,
		Cwd:                 i.Cwd,
		Environment:         i.Environment,
		EnvironmentTargetID: i.EnvironmentTargetID,
		Usage:               transport.MarshalUsage(i.Usage),
		CreatedAt:           i.CreatedAt,
		UpdatedAt:           i.UpdatedAt,
		MessageCount:        i.MessageCount,
		ActiveCount:         i.ActiveCount,
		SealedSegments:      i.SealedSegments,
		// Unknown until applyLifecycle reads the live turn and the terminal.
		// A forgotten call stays unknown, which is never a claim of idle.
		Lifecycle: appconversation.LifecycleUnknown,
		Links:     toLinks(i.ChatLinks),
	}
}

// toolCallDTO is the owner-visible call record — id, name, provenance
// (model-originated vs application-injected), lifecycle status, the exact
// input string the model produced, when the call was
// recorded, the plain result text when one exists, and any
// media the tool produced. Tool I/O intentionally crosses to the local
// owner UI. optionalContent stays internal except the acp.subagent
// family, which history serves as keys. Output and calledAt are
// pointers so absent facts omit the key rather than inventing a
// result or the zero time.
type toolCallDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Description is what the call does, as the domain projects it: one
	// bounded line, never the input and never the output.
	Description string            `json:"description"`
	Type        string            `json:"type"`   // "origin" | "delegated"
	Status      string            `json:"status"` // "pending" | "completed" | "failed"
	Input       string            `json:"input"`
	CalledAt    *time.Time        `json:"calledAt,omitempty"`
	Output      *string           `json:"output,omitempty"`
	Attachments []attachmentDTO   `json:"attachments,omitempty"`
	Keys        map[string]string `json:"keys,omitempty"`
}

func toToolCall(t entity.ToolCall) toolCallDTO {
	d := toolCallDTO{
		ID:          t.ID(),
		Name:        t.Name(),
		Description: t.Activity(),
		Type:        t.Type().String(),
		Status:      "completed",
		Input:       t.Input(),
	}
	if at := t.CallAt(); !at.IsZero() {
		d.CalledAt = &at
	}
	if t.HasOutput() {
		plain := t.Output()
		d.Output = &plain
		if t.Failed() {
			d.Status = "failed"
		}
	} else {
		d.Status = "pending"
	}
	for _, a := range t.OutputAttachments() {
		d.Attachments = append(d.Attachments, toAttachment(a))
	}
	d.Keys = entity.SubagentKeys(t.OptionalContent())
	return d
}

// attachmentDTO projects the stored reference — uri (a `file://` local
// path or remote URL is owner-visible by design on this loopback UI)
// and the optional display name (stored names can carry path-shaped
// data; the client renders them as inert text). The sha256 content pin
// stays internal — it is an adapter integrity check, not content.
type attachmentDTO struct {
	MediaType string `json:"mediaType"`
	Modality  string `json:"modality"`
	URI       string `json:"uri"`
	Name      string `json:"name,omitempty"`
}

func toAttachment(a valueobject.Attachment) attachmentDTO {
	return attachmentDTO{
		MediaType: a.MediaType(),
		Modality:  a.Modality().String(),
		URI:       a.URI(),
		Name:      a.Name(),
	}
}

type messageDTO struct {
	ID       string           `json:"id"`
	Role     string           `json:"role"`
	Content  string           `json:"content"`
	Parts    []messagePartDTO `json:"parts,omitempty"`
	UserType string           `json:"userType,omitempty"`
	// Relay is a relayed prompt's provenance: who asked, and the name it held
	// then. Present beside userType ("relay") and nowhere else — the head is
	// never stored, so a client renders its header from this record.
	Relay *relayDTO `json:"relay,omitempty"`
	// Event is a system event's provenance beside userType ("event"): its
	// source, severity, incident key and title. A client draws the event card
	// from these fields, never from the body text.
	Event *eventDTO `json:"event,omitempty"`
	// Handoff is a fusion lead's brief on a sidekick line, beside userType
	// ("relay"): kind is "first", "next", or "update". Content is the brief
	// alone; the frame a model reads around it is never stored.
	Handoff *handoffDTO `json:"handoff,omitempty"`
	// Dispatch is an automation or board prompt beside userType ("dispatch").
	Dispatch *valueobject.Dispatch `json:"dispatch,omitempty"`
	// Heartbeat marks a heartbeat report copied into the resident thread:
	// the watch room and the run's message id there, so the UI can link
	// the line to its run.
	Heartbeat *heartbeatDTO `json:"heartbeat,omitempty"`
	// Chat is the linked chat that delivered the line: channel, the group
	// sender's name, whether the channel recognized the owner, the message
	// it replies to, and how many attached files did not arrive. Content is
	// what the sender typed.
	Chat *chatDTO `json:"chat,omitempty"`
	// BindingFallback is the durable routing record of a system notice.
	// Clients render the notice from this record, not by parsing content.
	BindingFallback *valueobject.BindingFallbackNotice `json:"bindingFallback,omitempty"`
	// Guard is the guard denial a system line records (ADR-0015 §4): the
	// checkpoint, the mechanical reason, the message judged, and whether it
	// was withheld. Clients draw the line from this record, never from the
	// body text — the body is the feedback a model reads, and it never
	// reaches a contact.
	Guard *valueobject.GuardFeedback `json:"guard,omitempty"`
	// InputID is the client request that submitted the message — a steer's
	// requestId, or the durable acceptance id an ordinary send carries. It is
	// the request/acceptance id, not a join key: a folded input's message id
	// rides a steer part's steerInput. Steer says how the line arrived.
	InputID string `json:"inputId,omitempty"`
	// Steer marks a line a running turn folded from its steering mailbox — a
	// prompt sent mid-turn. The server's own record, so a client never infers
	// it from inputId, which every durable acceptance carries.
	Steer  bool   `json:"steer,omitempty"`
	Finish string `json:"finishReason,omitempty"`
	// Author is which runtime wrote an assistant reply — an agent id or a
	// provider id, and the model it ran on. Present on assistant messages
	// whose author was recorded, absent elsewhere.
	Author *authorDTO `json:"author,omitempty"`
	// TurnStats is what the completed turn measured, kept on the reply
	// that closed it: duration and the estimated answer tokens. Present
	// only on that reply of a completed turn.
	TurnStats *turnStatsDTO `json:"turnStats,omitempty"`
	// NoReply marks a reply whose closing text was a reserved word: the
	// assistant chose to send nothing to the chat.
	NoReply bool `json:"noReply,omitempty"`
	// InterruptCause is why the harness cut this reply; present only on an
	// interrupted assistant message.
	InterruptCause string          `json:"interruptCause,omitempty"`
	ToolCalls      []toolCallDTO   `json:"toolCalls,omitempty"`
	Attachments    []attachmentDTO `json:"attachments,omitempty"`
	References     []referenceDTO  `json:"references,omitempty"`
	Annotations    []annotationDTO `json:"annotations,omitempty"`
	// SentFiles went to a chat with this reply; Receipt is how far the
	// chat confirmed it ("delivered" or "read").
	SentFiles []attachmentDTO `json:"sentFiles,omitempty"`
	Receipt   string          `json:"receipt,omitempty"`
	// DeliveryFailures are the chats that refused this reply: a lost
	// message the room states rather than hides.
	DeliveryFailures []deliveryFailureDTO `json:"deliveryFailures,omitempty"`
	// Feedback is the owner's rating of an assistant reply — the object
	// when rated, null when not. It is present on every assistant message
	// and absent on every other role: a typed nil marshals null, a nil
	// interface omits the key.
	Feedback  any       `json:"feedback,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// authorDTO is the runtime that wrote a reply: an agent's id or a
// provider's id, and the model it ran on. Each part omits when empty.
type authorDTO struct {
	AgentID    string `json:"agentId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
}

// turnStatsDTO is one completed turn's measurement on the reply that
// closed it: outputTokens is what the model generated and modelMs the time
// it had the work, absent when the turn could not measure it.
type turnStatsDTO struct {
	DurationMS   int64 `json:"durationMs"`
	OutputTokens int   `json:"outputTokens"`
	ModelMS      int64 `json:"modelMs,omitempty"`
}

// feedbackDTO is the owner's rating of one reply.
type feedbackDTO struct {
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
	UpdatedAt int64  `json:"updatedAt"`
}

// deliveryFailureDTO is one chat that refused a reply.
type deliveryFailureDTO struct {
	Channel string `json:"channel"`
	Chat    string `json:"chat,omitempty"`
	Reason  string `json:"reason"`
}

// referenceDTO is a selection in the message text; start and end are
// byte offsets into content. url is the browser_tab snapshot the send
// resolved; it stays absent on every other kind.
type referenceDTO struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type messagePartDTO struct {
	Kind       string `json:"kind"`
	Text       string `json:"text,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	// Attachments are the uploads an in-flight steer carried — only on
	// steer parts.
	Attachments []attachmentDTO `json:"attachments,omitempty"`
	// SteerInput is the folded user message's id on a steer part — the
	// join key a reloaded transcript pairs the part with. Empty on
	// parts written before the key existed.
	SteerInput string `json:"steerInput,omitempty"`
}

// toMessage projects one stored line. ratings is the room's feedback map
// keyed by message id — nil where no rating context exists (the import
// fingerprint), which reads every assistant line as unrated.
func toMessage(m entity.Message, ratings map[string]valueobject.MessageFeedback) messageDTO {
	out := messageDTO{
		ID:        m.ID(),
		Role:      m.Role().String(),
		Content:   m.Content(),
		Finish:    m.FinishReason().String(),
		CreatedAt: m.CreatedAt(),
	}
	if m.Role() == enum.RoleAssistant {
		if a := m.Author(); !a.IsZero() {
			out.Author = &authorDTO{AgentID: a.AgentID, ProviderID: a.ProviderID, ModelID: a.ModelID}
		}
		if s := m.TurnStats(); !s.IsZero() {
			out.TurnStats = &turnStatsDTO{DurationMS: s.DurationMS, OutputTokens: s.OutputTokens, ModelMS: s.ModelMS}
		}
		if m.NoReply() {
			out.NoReply = true
		}
		if fb, ok := ratings[m.ID()]; ok {
			out.Feedback = feedbackDTO{
				Verdict:   fb.Verdict().String(),
				Reason:    fb.Reason(),
				UpdatedAt: fb.UpdatedAt().UnixMilli(),
			}
		} else {
			out.Feedback = (*feedbackDTO)(nil)
		}
	}
	if m.InterruptCause() != "" {
		out.InterruptCause = m.InterruptCause().String()
	}
	// userType is only meaningful on user-role messages — it marks real
	// input ("origin") vs synthetic artifacts like compaction checkpoints.
	if m.Role() == enum.RoleUser {
		out.UserType = m.UserType().String()
		out.InputID = m.InputID()
		out.Steer = m.Steer()
		if r := m.Relay(); r.ID != "" {
			out.Relay = &relayDTO{ID: r.ID, Label: r.Label, Title: r.Title}
		}
		if e := m.Event(); e.Set() {
			out.Event = &eventDTO{Key: e.Key, Source: e.Source, Severity: e.Severity.String(), Title: e.Title}
		}
		if h := m.Handoff(); h.Set() {
			out.Handoff = &handoffDTO{Kind: h.Kind.String(), ID: h.ID, Label: h.Label, Title: h.Title}
		}
		if d := m.Dispatch(); d.Set() {
			out.Dispatch = &d
		}
		if c := m.Chat(); c.Set() {
			out.Chat = &chatDTO{Channel: c.Channel, Sender: c.Sender, Owner: c.Owner, Quote: c.Quote, Lost: c.Lost}
		}
		if f, ok := m.BindingFallback(); ok {
			out.BindingFallback = &f
		}
		if g, ok := m.GuardFeedback(); ok {
			out.Guard = &g
		}
	}
	// A heartbeat copy is an assistant line in the resident room; the ref
	// crosses for it and for a user line alike, routine flag included.
	if hb := m.Heartbeat(); hb.Set() {
		out.Heartbeat = &heartbeatDTO{Room: hb.Room, Run: hb.Run, Routine: hb.Routine}
	}
	for _, t := range m.ToolCalls() {
		out.ToolCalls = append(out.ToolCalls, toToolCall(t))
	}
	for _, part := range m.Parts() {
		text := part.Text
		if part.Kind == entity.MessagePartMedia {
			// A file the agent put in its reply is served as any
			// attachment is: without the content pin.
			a, ok := part.Media()
			if !ok {
				continue
			}
			raw, _ := json.Marshal(toAttachment(a))
			text = string(raw)
		}
		partDTO := messagePartDTO{
			Kind:       part.Kind,
			Text:       text,
			ToolCallID: part.ToolCallID,
			SteerInput: part.SteerInput,
		}
		for _, a := range part.SteerAttachments {
			partDTO.Attachments = append(partDTO.Attachments, toAttachment(a))
		}
		out.Parts = append(out.Parts, partDTO)
	}
	for _, a := range m.Attachments() {
		out.Attachments = append(out.Attachments, toAttachment(a))
	}
	for _, a := range m.SentFiles() {
		out.SentFiles = append(out.SentFiles, toAttachment(a))
	}
	out.Receipt = string(m.Receipt())
	for _, f := range m.DeliveryFailures() {
		out.DeliveryFailures = append(out.DeliveryFailures, deliveryFailureDTO{Channel: f.Channel, Chat: f.Chat, Reason: f.Reason})
	}
	for _, an := range m.Annotations() {
		out.Annotations = append(out.Annotations, annotationDTO{Marker: an.Marker, Comment: an.Comment, Screenshot: an.Screenshot, Descriptor: an.Descriptor})
	}
	for _, r := range m.References() {
		out.References = append(out.References, referenceDTO{Kind: r.Kind().String(), ID: r.ID(), Label: r.Label(), URL: r.URL(), Start: r.Start(), End: r.End()})
	}
	return out
}

// annotationDTO is a live-page mark a user message carried.
type annotationDTO struct {
	Marker     int                              `json:"marker"`
	Comment    string                           `json:"comment,omitempty"`
	Screenshot bool                             `json:"screenshot,omitempty"`
	Descriptor valueobject.AnnotationDescriptor `json:"descriptor"`
}

// relayDTO is a relayed prompt's sender. Every field is a string, empty when
// unknown: a title-less room relays with Title "" and the client falls back to
// the id, so no consumer guards a null.
type relayDTO struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Title string `json:"title"`
}

// heartbeatDTO is a heartbeat run's provenance on a copied line: the watch
// room, the run's message id there, and whether the copy is the routine
// acknowledgement — routine is always present once the ref is set, false
// for copies stored before the flag existed.
type heartbeatDTO struct {
	Room    string `json:"room"`
	Run     string `json:"run"`
	Routine bool   `json:"routine"`
}

// handoffDTO is a fusion lead's brief's provenance.
type handoffDTO struct {
	Kind  string `json:"kind"`
	ID    string `json:"id,omitempty"`
	Label string `json:"label,omitempty"`
	Title string `json:"title,omitempty"`
}

// chatDTO is a linked chat's provenance. sender is "" in a private chat.
type chatDTO struct {
	Channel string `json:"channel"`
	Sender  string `json:"sender"`
	Owner   bool   `json:"owner"`
	Quote   string `json:"quote"`
	Lost    int    `json:"lost"`
}

// eventDTO is a system event's provenance. Every field is a string; severity
// is "routine" or "urgent".
type eventDTO struct {
	Key      string `json:"key"`
	Source   string `json:"source"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
}
