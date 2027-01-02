package event

import (
	"encoding/json"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// TurnEvent is a domain event emitted while Send streams a response.
// Each kind carries its own payload; a finished event carries the finish
// reason, its usage, and (for an agent turn) the turn's measured telemetry
// and reported cost.
type TurnEvent struct {
	kind              enum.TurnEventKind
	delta             string
	toolCall          entity.ToolCall
	finishReason      enum.FinishReason
	usage             valueobject.Usage
	telemetry         valueobject.AgentTurnTelemetry
	costUSD           *float64
	err               error
	status            enum.TurnStatus
	wait              time.Duration
	approval          valueobject.ApprovalRequest
	elicitation       valueobject.Elicitation
	elicitationAnswer json.RawMessage
	resolvedBy        string
	agentContext      valueobject.AgentContext
	notice            enum.NoticeSeverity
	title             string
	media             valueobject.Attachment
	toolFailed        bool
	steerAttachments  []valueobject.Attachment
	steerUserType     enum.LLMUserType
	steerRelay        valueobject.Relay
	steerEvent        valueobject.SystemEvent
	steerHandoff      valueobject.Handoff
	steerDispatch     valueobject.Dispatch
	steerChat         valueobject.ChatSource
	// steerRecordID is the stored user line's message id — the key a
	// transcript joins the fold to history; empty when the input has no
	// stored line.
	steerRecordID string
	// steerInputID names the submission the room accepted, not a stored line:
	// the turn.steer requestId the client sent, or the durable acceptance id a
	// relayed input was recorded under. Acks, recalls, and the receipt
	// snapshot correlate by it; it is never a history join key.
	steerInputID string
	// clock is an agent turn's clock word. promptedAt and lastUpdateAt are
	// unix milliseconds; zero means the stamp has not been written.
	clock        string
	promptedAt   int64
	lastUpdateAt int64
	// transcriptPart is the canonical message part this event becomes
	// when it lands in history — the exact bytes finish assembly would
	// append. Process-internal only: the durable journal reads it, no
	// wire shape carries it. hasTranscriptPart distinguishes "no part"
	// from a part that happens to be zero-valued.
	transcriptPart    entity.MessagePart
	hasTranscriptPart bool
	switched          Switched
}

// Switched is a combo's change of member as a running turn reports it.
type Switched struct {
	// RecordID is the stored line's message id; empty when the members that
	// stepped aside are not worth a line.
	RecordID string
	Notice   valueobject.BindingFallbackNotice
	// Cut reports that the member before it left a part of an answer, which
	// the thread keeps.
	Cut bool
}

// NewSwitchedEvent reports that a combo's next member goes on with the turn.
func NewSwitchedEvent(s Switched) TurnEvent {
	return TurnEvent{kind: enum.TurnEventSwitched, switched: s}
}

// Switched is the change of member a switched event reports.
func (e TurnEvent) Switched() Switched { return e.switched }

// NewStatusEvent reports a harness-side wait while no provider output is
// moving. wait is the pause length, zero when the status has no deadline.
func NewStatusEvent(status enum.TurnStatus, wait time.Duration) TurnEvent {
	return TurnEvent{kind: enum.TurnEventStatus, status: status, wait: wait}
}

// NewClockEvent reports an agent turn's clock. promptedAt and lastUpdateAt
// are unix milliseconds; zero means that stamp is absent and must not be
// written as 0.
func NewClockEvent(clock string, promptedAt, lastUpdateAt int64) TurnEvent {
	return TurnEvent{kind: enum.TurnEventClock, clock: clock, promptedAt: promptedAt, lastUpdateAt: lastUpdateAt}
}

func NewDeltaEvent(delta string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventDelta, delta: delta}
}

// NewReasoningEvent carries a provider reasoning chunk separately from the
// assistant's answer text so callers can preserve and display its position.
func NewReasoningEvent(delta string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventReasoning, delta: delta}
}

// NewReasoningSummaryEvent carries a provider-supplied reasoning summary
// separately from the assistant's answer text.
func NewReasoningSummaryEvent(delta string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventReasoningSummary, delta: delta}
}

func NewToolCallEvent(tc entity.ToolCall) TurnEvent {
	return TurnEvent{kind: enum.TurnEventToolCall, toolCall: tc}
}

// NewToolStartedEvent reports that a call the owner can stop by itself began
// to run. A call announced by NewToolCallEvent may still wait for the calls
// before it, for a check, or for an approval.
func NewToolStartedEvent(call entity.ToolCall) TurnEvent {
	return TurnEvent{kind: enum.TurnEventToolStarted, toolCall: call}
}

// NewToolOutputEvent carries a live chunk from a running tool — a preview
// for the frontend, not the persisted output. The call's id rides in
// ToolCall so parallel calls stay attributable.
func NewToolOutputEvent(call entity.ToolCall, chunk string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventToolOutput, toolCall: call, delta: chunk}
}

// NewToolResultEvent reports a tool call's terminal outcome. The call id
// rides in ToolCall; failed tells the owner-facing frontend whether the
// execution succeeded, independently of the output's own wording.
func NewToolResultEvent(call entity.ToolCall, failed bool) TurnEvent {
	return TurnEvent{kind: enum.TurnEventToolResult, toolCall: call, toolFailed: failed}
}

// NewSteerEvent reports a user steering message folded into the turn —
// emitted at the point it lands in history, so a frontend renders it in
// position rather than at submit time. The text rides in Delta(); any
// uploads it carried ride in SteerAttachments().
func NewSteerEvent(text string, attachments ...valueobject.Attachment) TurnEvent {
	in := valueobject.UserInput{Text: text, Attachments: attachments}
	return TurnEvent{kind: enum.TurnEventSteer, delta: text, steerAttachments: attachments,
		transcriptPart: entity.NewSteerPart(in, ""), hasTranscriptPart: true}
}

// NewInputSteerEvent reports an input folded into the turn that has no line
// of its own in history — the CLI's out-of-band push, or a room that folds
// the prompt without recording it. The submission id is the only identity
// such a fold has: there is nothing to join, so a client draws the live
// bubble as the only copy.
func NewInputSteerEvent(in valueobject.UserInput) TurnEvent {
	ev := TurnEvent{kind: enum.TurnEventSteer, delta: in.Text, steerAttachments: in.Attachments, steerInputID: in.InputID,
		transcriptPart: entity.NewSteerPart(in, ""), hasTranscriptPart: true}
	if in.Chat != nil {
		ev.steerChat = *in.Chat
	}
	return ev
}

// NewSteerRecordEvent reports a steering prompt from the user line the room
// already wrote for it. The line supplies both identities: its own id, which
// a transcript joins the fold position to, and the request/acceptance id it
// was submitted under.
func NewSteerRecordEvent(record entity.Message) TurnEvent {
	in := valueobject.UserInput{
		Text: record.Content(), Attachments: record.Attachments(),
		References: record.References(), Annotations: record.Annotations(),
	}
	return TurnEvent{
		kind: enum.TurnEventSteer, delta: record.Content(), steerAttachments: record.Attachments(),
		steerInputID: record.InputID(), steerRecordID: record.ID(),
		steerUserType: record.UserType(), steerRelay: record.Relay(), steerEvent: record.Event(),
		steerHandoff: record.Handoff(), steerDispatch: record.Dispatch(), steerChat: record.Chat(),
		transcriptPart: entity.NewSteerPart(in, record.ID()), hasTranscriptPart: true,
	}
}

// NewSteerRecalledEvent reports a steering input the turn withdrew before
// folding it: a UserPromptSubmit hook blocked it (ADR-0023 §6). The
// submission id — the client's requestId — rides in SteerInputID, so the
// journaled turn.steer_recalled returns the words to the draft.
func NewSteerRecalledEvent(inputID string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventSteerRecalled, steerInputID: inputID}
}

func NewFinishedEvent(reason enum.FinishReason, usage valueobject.Usage) TurnEvent {
	return TurnEvent{kind: enum.TurnEventFinished, finishReason: reason, usage: usage}
}

// NewAgentFinishedEvent is NewFinishedEvent for an ACP agent turn: it also
// carries what the session's update stream measured — the wait for the agent's
// first activity and the span its visible answer text arrived over — and the
// turn's agent-reported cost in USD when the agent reports one. Harness
// streams keep NewFinishedEvent; their numbers are the provider's own.
func NewAgentFinishedEvent(reason enum.FinishReason, usage valueobject.Usage, t valueobject.AgentTurnTelemetry, costUSD *float64) TurnEvent {
	return TurnEvent{kind: enum.TurnEventFinished, finishReason: reason, usage: usage, telemetry: t, costUSD: costUSD}
}

func NewErrorEvent(err error) TurnEvent {
	return TurnEvent{kind: enum.TurnEventError, err: err}
}

// NewApprovalEvent asks the owner to decide a permission request the
// running agent raised.
func NewApprovalEvent(req valueobject.ApprovalRequest) TurnEvent {
	return TurnEvent{kind: enum.TurnEventApproval, approval: req}
}

// NewApprovalResolvedEvent reports how an approval request ended. optionID
// is the chosen option, "" when the request was withdrawn unanswered.
func NewApprovalResolvedEvent(req valueobject.ApprovalRequest, optionID string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventApprovalResolved, approval: req, delta: optionID,
		transcriptPart: entity.NewApprovalPart(req, optionID), hasTranscriptPart: true}
}

// NewElicitationEvent asks the owner for input.
func NewElicitationEvent(e valueobject.Elicitation) TurnEvent {
	return TurnEvent{kind: enum.TurnEventElicitation, elicitation: e}
}

// NewElicitationResolvedEvent reports the answer's action ("" withdrawn),
// who resolved it (valueobject.ElicitationAnswer.ResolvedBy), and the
// accepted answer's content — nil for decline, cancel, and machine
// resolutions.
func NewElicitationResolvedEvent(e valueobject.Elicitation, action, resolvedBy string, content json.RawMessage) TurnEvent {
	// The wire marks machine resolutions by action ("expired",
	// "unanswered"); the transcript part records them as the canonical
	// cancel with the same source, matching what the turn's own record
	// path persists.
	canonical := action
	if canonical == "expired" || canonical == "unanswered" {
		canonical = "cancel"
	}
	answer := valueobject.ElicitationAnswer{Action: canonical, ResolvedBy: resolvedBy}
	if canonical == "accept" {
		answer.Content = content
	}
	return TurnEvent{kind: enum.TurnEventElicitationResolved, elicitation: e, delta: action, resolvedBy: resolvedBy, elicitationAnswer: content,
		transcriptPart: entity.NewElicitationPart(e, answer), hasTranscriptPart: true}
}

// Elicitation is the request of an elicitation event.
func (e TurnEvent) Elicitation() valueobject.Elicitation { return e.elicitation }

// ElicitationAnswer is the accepted answer's raw content on an
// elicitation_resolved event; nil when nothing was accepted.
func (e TurnEvent) ElicitationAnswer() json.RawMessage { return e.elicitationAnswer }

// ResolvedBy names who resolved an elicitation: "owner", "lead", or a
// machine resolution ("expired", "unanswered").
func (e TurnEvent) ResolvedBy() string { return e.resolvedBy }

// NewPlanEvent carries an agent's current plan as JSON entries.
func NewPlanEvent(entries string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventPlan, delta: entries,
		transcriptPart: entity.NewPlanPart(entries), hasTranscriptPart: true}
}

// NewContextEvent carries an agent's latest report about its session's
// context window.
func NewContextEvent(a valueobject.AgentContext) TurnEvent {
	return TurnEvent{kind: enum.TurnEventContext, agentContext: a}
}

// NewNoticeEvent tells the owner something about the turn. title may be
// empty; text is the message and rides in Delta().
func NewNoticeEvent(severity enum.NoticeSeverity, title, text string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventNotice, notice: severity, title: title, delta: text}
}

// NewTitleEvent carries the title an agent suggests for the room; it rides
// in Delta().
func NewTitleEvent(title string) TurnEvent {
	return TurnEvent{kind: enum.TurnEventTitle, delta: title}
}

// NewMediaEvent carries a file the agent put in its reply.
func NewMediaEvent(a valueobject.Attachment) TurnEvent {
	return TurnEvent{kind: enum.TurnEventMedia, media: a,
		transcriptPart: entity.NewMediaPart(a), hasTranscriptPart: true}
}

// NoticeSeverity and NoticeTitle describe a notice event.
func (e TurnEvent) NoticeSeverity() enum.NoticeSeverity { return e.notice }
func (e TurnEvent) NoticeTitle() string                 { return e.title }

// Media is the attachment of a media event.
func (e TurnEvent) Media() valueobject.Attachment { return e.media }

// AgentContext is the report of a context event.
func (e TurnEvent) AgentContext() valueobject.AgentContext { return e.agentContext }

func (e TurnEvent) Kind() enum.TurnEventKind { return e.kind }
func (e TurnEvent) Delta() string            { return e.delta }

// TranscriptPart is the canonical message part this event becomes in
// history, when it carries one — media, plan, and the resolved
// interaction and steer folds. ok is false for control and request
// events, which never become transcript data. Process-internal: the
// durable journal reads it; no wire shape carries it.
func (e TurnEvent) TranscriptPart() (entity.MessagePart, bool) {
	return e.transcriptPart, e.hasTranscriptPart
}

// SteerAttachments lists the uploads a steering input carried; empty
// for any other event or a text-only steer.
func (e TurnEvent) SteerAttachments() []valueobject.Attachment {
	return e.steerAttachments
}

// SteerRecordID names the stored user line a folded prompt joined history
// as; empty when the fold has no stored line.
func (e TurnEvent) SteerRecordID() string { return e.steerRecordID }

// SteerInputID names the submission the room accepted for a folded steer —
// the turn.steer requestId or the durable acceptance id; empty for
// receipt-free input such as the CLI's.
func (e TurnEvent) SteerInputID() string                { return e.steerInputID }
func (e TurnEvent) SteerUserType() enum.LLMUserType     { return e.steerUserType }
func (e TurnEvent) SteerRelay() valueobject.Relay       { return e.steerRelay }
func (e TurnEvent) SteerEvent() valueobject.SystemEvent { return e.steerEvent }
func (e TurnEvent) SteerHandoff() valueobject.Handoff   { return e.steerHandoff }
func (e TurnEvent) SteerDispatch() valueobject.Dispatch { return e.steerDispatch }
func (e TurnEvent) SteerChat() valueobject.ChatSource   { return e.steerChat }
func (e TurnEvent) ToolCall() entity.ToolCall           { return e.toolCall }
func (e TurnEvent) ToolFailed() bool                    { return e.toolFailed }
func (e TurnEvent) FinishReason() enum.FinishReason     { return e.finishReason }
func (e TurnEvent) Usage() valueobject.Usage            { return e.usage }
func (e TurnEvent) AgentTelemetry() valueobject.AgentTurnTelemetry {
	return e.telemetry
}

// CostUSD is an agent finished event's turn cost in USD, as the agent
// reported it; nil when the agent reports no cost, and on any other event.
func (e TurnEvent) CostUSD() *float64       { return e.costUSD }
func (e TurnEvent) Err() error              { return e.err }
func (e TurnEvent) Status() enum.TurnStatus { return e.status }
func (e TurnEvent) Wait() time.Duration     { return e.wait }
func (e TurnEvent) Clock() string           { return e.clock }
func (e TurnEvent) PromptedAt() int64       { return e.promptedAt }
func (e TurnEvent) LastUpdateAt() int64     { return e.lastUpdateAt }
func (e TurnEvent) Approval() valueobject.ApprovalRequest {
	return e.approval
}

// TurnEventHandler consumes the events of one turn — one Send call.
// Slow handlers apply backpressure on the read loop; implementations
// must not invoke it concurrently.
type TurnEventHandler func(TurnEvent)
