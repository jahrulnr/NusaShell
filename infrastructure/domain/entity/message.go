package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Message is a single provider-agnostic conversation entry. Tool calls and
// their results are kept on the message that produced them. The id is
// permanent — edit/regenerate features address messages by it, never by
// position (compaction shifts indexes).
type Message struct {
	id       string
	role     enum.Role
	content  string
	userType enum.LLMUserType
	relay    valueobject.Relay       // who relayed this prompt; empty id = not relayed
	event    valueobject.SystemEvent // the system event this line delivers; unset = none
	handoff  valueobject.Handoff     // the fusion lead's brief this line carries; unset = none
	dispatch valueobject.Dispatch    // the automation or board prompt this line carries; unset = none
	// checkpointAnchor is what this checkpoint carries forward by code;
	// unset = none.
	checkpointAnchor valueobject.CheckpointAnchor
	heartbeat        valueobject.HeartbeatRef           // the heartbeat run this assistant line reports; unset = none
	chat             valueobject.ChatSource             // the linked chat that delivered this line; unset = none
	bindingFallback  *valueobject.BindingFallbackNotice // fallback routing provenance; nil = none
	guard            *valueobject.GuardFeedback         // guard denial this line records; nil = none
	finishReason     enum.FinishReason
	// interruptCause is why the harness cut this reply, when it did; unset
	// on every message a turn finished or never started.
	interruptCause  enum.InterruptCause
	parts           []MessagePart
	toolCalls       []ToolCall
	attachments     []valueobject.Attachment
	references      []valueobject.Reference
	annotations     []valueobject.Annotation
	optionalContent map[string]string
	createdAt       time.Time
	// sentFiles and receipt record the reply's trip to a chat: the files
	// that went with it and the furthest receipt. They are for the owner
	// to see, never replayed to a model.
	sentFiles []valueobject.Attachment
	receipt   valueobject.Receipt
	// deliveryFailures are the chats that refused this reply; empty = none.
	deliveryFailures []valueobject.DeliveryFailure
	// inputID is the client request that submitted this message, when the
	// transport issued one — a steer input's requestId, or the durable
	// acceptance id an ordinary send carries (ADR-0006). It is the
	// request/acceptance id, not a join key: a folded input's message id
	// lives on the steer part's SteerInput. It says nothing about how the
	// line arrived: steer says that.
	inputID string
	// steer marks a line a running turn folded from its steering mailbox —
	// a prompt sent mid-turn. It is the server's own record of how the line
	// arrived, so a client never infers it from inputID, which every durable
	// acceptance carries.
	steer bool
	// author is the runtime that wrote an assistant reply; unset = not
	// recorded.
	author valueobject.Author
	// turnStats is what the completed turn measured, kept on the reply
	// that closed it; zero = not recorded.
	turnStats valueobject.TurnStats
	// noReply marks a reply whose closing text was a reserved word: the
	// assistant chose to send nothing, so that text was withheld.
	noReply bool
	// origin is where a user line's words came from — web, channel,
	// automation, conversation, board, or event. "" = unknown, and an
	// unknown origin is never counted as the owner's own chat.
	origin enum.TurnOriginKind
	// completionReceipts are the completion occurrences this line's
	// reminder committed to history — storage metadata the repository's
	// pending reconciliation reads, never replayed to a model or shown as
	// text. Distinct from receipt, the chat delivery record.
	completionReceipts []valueobject.CompletionReceipt
	// completionOnly marks a reminder line whose whole content is the
	// completions record: the occurrences it carries already reached the
	// model, so a resumed prompt must not resend the line as hook context.
	completionOnly bool
}

// MessagePart records the provider-independent order of assistant text,
// reasoning, and tool calls. Tool-call parts refer to the call stored on
// the same message.
type MessagePart struct {
	Kind       string
	Text       string
	ToolCallID string
	// SteerAttachments are the uploads an in-flight steer carried —
	// recorded on the steer part because the folded input lands inside
	// the agent's message, not on its own user record.
	SteerAttachments []valueobject.Attachment
	// SteerContext is the steered input's rendered context — reference
	// and annotation notes — replayed to a model with the steer text but
	// never shown as message text.
	SteerContext string
	// SteerInput identifies the folded user message by its message id —
	// the record the room accepted before the fold, so a reloaded
	// transcript can place this part where the turn took the input and
	// draw it once, with its provenance. Empty when no record id is
	// known: parts written before the key existed, and folds that had
	// no accepted line to name.
	SteerInput string
}

const (
	MessagePartText      = "text"
	MessagePartReasoning = "reasoning"
	MessagePartToolCall  = "tool_call"
	// MessagePartPlan is an agent's plan: Text holds its JSON entries.
	MessagePartPlan = "plan"
	// MessagePartApproval is a permission question and its answer: Text
	// holds JSON {id, callId, title, action, options, optionId}.
	MessagePartApproval = "approval"
	// MessagePartElicitation is an agent's request for input and the
	// owner's action: Text holds JSON {id, mode, message, url, action,
	// resolvedBy}, plus the accepted content for an accept — a question's
	// carries its answerType/options/allowCustom/blocking too.
	MessagePartElicitation = "elicitation"
	// MessagePartSteer is input the owner sent into an agent's running
	// turn, at the point the agent took it: Text is the input.
	MessagePartSteer = "steer"
	// MessagePartMedia is a picture, sound, or file an agent put in its
	// reply, at the point it did: Text holds JSON {uri, mediaType, name}.
	// Like the rest of an agent's work it is for the owner to see, not a
	// model to replay.
	MessagePartMedia = "media"
)

// NewMediaPart records a file an agent put in its reply.
func NewMediaPart(a valueobject.Attachment) MessagePart {
	raw, _ := json.Marshal(mediaPartRecord{URI: a.URI(), MediaType: a.MediaType(), Name: a.Name(), SHA256: a.SHA256()})
	return MessagePart{Kind: MessagePartMedia, Text: string(raw)}
}

type mediaPartRecord struct {
	URI       string `json:"uri"`
	MediaType string `json:"mediaType"`
	Name      string `json:"name,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// elicitationPartRecord is the persisted shape of an elicitation part:
// the request's identity and outcome, the accepted answer's content, and
// a question's answer contract.
type elicitationPartRecord struct {
	ID          string                    `json:"id"`
	Mode        string                    `json:"mode"`
	Message     string                    `json:"message"`
	URL         string                    `json:"url"`
	Action      string                    `json:"action"`
	ResolvedBy  string                    `json:"resolvedBy"`
	Content     json.RawMessage           `json:"content,omitempty"`
	AnswerType  string                    `json:"answerType,omitempty"`
	Options     []elicitationOptionRecord `json:"options,omitempty"`
	AllowCustom *bool                     `json:"allowCustom,omitempty"`
	Blocking    *bool                     `json:"blocking,omitempty"`
}

type elicitationOptionRecord struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// NewElicitationPart records an agent's request for input and its
// resolution as one assistant-message part. An accept keeps its content —
// what the owner chose is part of the transcript; decline, cancel, and
// machine resolutions carry none.
func NewElicitationPart(e valueobject.Elicitation, a valueobject.ElicitationAnswer) MessagePart {
	rec := elicitationPartRecord{
		ID: e.ID(), Mode: e.Mode(), Message: e.Message(), URL: e.URL(),
		Action: a.Action, ResolvedBy: a.ResolvedBy,
	}
	if a.Action == "accept" && len(a.Content) > 0 && string(a.Content) != "null" && json.Valid(a.Content) {
		rec.Content = a.Content
	}
	if e.Mode() == "question" {
		rec.AnswerType = e.AnswerType().String()
		for _, o := range e.Options() {
			rec.Options = append(rec.Options, elicitationOptionRecord{ID: o.ID(), Label: o.Label(), Description: o.Description()})
		}
		allowCustom, blocking := e.AllowCustom(), e.Blocking()
		rec.AllowCustom, rec.Blocking = &allowCustom, &blocking
	}
	raw, _ := json.Marshal(rec)
	return MessagePart{Kind: MessagePartElicitation, Text: string(raw)}
}

// NewApprovalPart records a permission question and its answer — optionID
// is the chosen option, "" when the request was withdrawn unanswered — as
// one assistant-message part. The JSON shape is the transcript contract:
// {id, callId, title, action, input, options, optionId} with the input
// bounded at 2000 bytes.
func NewApprovalPart(req valueobject.ApprovalRequest, optionID string) MessagePart {
	type option struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Choice string `json:"choice"`
	}
	opts := []option{}
	for _, o := range req.Options() {
		opts = append(opts, option{ID: o.ID, Name: o.Name, Choice: o.Choice.String()})
	}
	input := req.Input()
	if len(input) > 2000 {
		input = strings.ToValidUTF8(input[:2000], "") + "…"
	}
	raw, _ := json.Marshal(map[string]any{"id": req.ID(), "callId": req.CallID(), "title": req.Title(), "action": req.Action().String(),
		"input": input, "options": opts, "optionId": optionID})
	return MessagePart{Kind: MessagePartApproval, Text: string(raw)}
}

// NewPlanPart records an agent's current plan: Text holds its JSON entries.
func NewPlanPart(entries string) MessagePart {
	return MessagePart{Kind: MessagePartPlan, Text: entries}
}

// NewSteerPart records input folded into a running turn at the point the
// turn took it: the text and uploads it carried, its rendered reference
// and annotation context (replayed to a model, never shown as text), and
// the stored user line's message id as the join key — "" when the fold
// has no stored line.
func NewSteerPart(input valueobject.UserInput, steerRecordID string) MessagePart {
	return MessagePart{
		Kind:             MessagePartSteer,
		Text:             input.Text,
		SteerAttachments: input.Attachments,
		SteerContext:     strings.TrimSpace(valueobject.ReferenceNote(input.References) + "\n\n" + valueobject.AnnotationNote(input.Annotations)),
		SteerInput:       steerRecordID,
	}
}

// Media reads the file a media part records; ok is false for any other
// part or a record that no longer reads.
func (p MessagePart) Media() (valueobject.Attachment, bool) {
	if p.Kind != MessagePartMedia {
		return valueobject.Attachment{}, false
	}
	var r mediaPartRecord
	if json.Unmarshal([]byte(p.Text), &r) != nil {
		return valueobject.Attachment{}, false
	}
	a, err := valueobject.NewAttachment(r.URI, r.MediaType)
	if err != nil {
		return valueobject.Attachment{}, false
	}
	a.SetName(r.Name)
	a.SetSHA256(r.SHA256)
	return a, true
}

// Media lists the files an agent put in the reply, in order.
func (m Message) Media() []valueobject.Attachment {
	var out []valueobject.Attachment
	for _, p := range m.parts {
		if a, ok := p.Media(); ok {
			out = append(out, a)
		}
	}
	return out
}

func NewMessage(role enum.Role, content string) (Message, error) {
	id, _ := valueobject.NewID("m", "") // minted ids are valid by construction
	msg := Message{id: id.String(), role: role, content: content, createdAt: time.Now()}
	return msg, msg.validate()
}

// NewUserMessage builds a user message from one unified input — text
// plus the selections, uploads, and page marks it carries — so send,
// queued follow-up, and in-flight steer folds attach them identically.
func NewUserMessage(in valueobject.UserInput) (Message, error) {
	m, err := NewMessage(enum.RoleUser, in.Text)
	if err != nil {
		return Message{}, err
	}
	if err := m.SetReferences(in.References); err != nil {
		return Message{}, err
	}
	for _, a := range in.Attachments {
		m.AddAttachment(a)
	}
	m.SetAnnotations(in.Annotations)
	if in.Relay != nil {
		m.SetRelay(*in.Relay)
	}
	if in.Event != nil {
		m.SetEvent(*in.Event)
	}
	if in.Handoff != nil {
		m.SetHandoff(*in.Handoff)
	}
	if in.Dispatch != nil {
		m.SetDispatch(*in.Dispatch)
	}
	if in.Chat != nil {
		m.SetChat(*in.Chat)
	}
	m.SetUserType(in.UserType())
	if in.NeedsSenderRecord() {
		return Message{}, errors.New("a prompt from a thread, an automation, or the board needs its sender record")
	}
	// The request/acceptance id rides into the stored line, "" when the
	// transport issued none. It is provenance, not a join key.
	m.SetInputID(in.InputID)
	m.SetOrigin(in.Origin)
	return m, nil
}

func (m Message) validate() error {
	if _, ok := enum.ParseRole(m.role.String()); !ok {
		return fmt.Errorf("role %q is invalid", m.role)
	}
	return nil
}

func (m Message) ID() string      { return m.id }
func (m Message) Role() enum.Role { return m.role }
func (m Message) Content() string { return m.content }

// ModelText is the text a model reads for one user message: the frame its
// provenance record asks for — a relay's head naming who asked, a system
// event's head, a lead's handoff wrapped in its brief tags, a chat's sender
// and quote — rendered here at request build. The frame is never stored, so
// the body in history stays exactly what the sender wrote.
//
// It answers the message's own content for everything else — and callers use it
// for both the emptiness check and the body, so a relayed message whose body is
// empty is still a message with a head.
func (m Message) ModelText() string {
	if d := m.Dispatch(); d.Set() {
		return d.Head() + m.Content()
	}
	if h := m.Handoff(); h.Set() {
		return h.Head() + m.Content() + h.Tail()
	}
	if m.UserType() == enum.LLMUserTypeRelay && m.Relay().ID == "" {
		return m.Relay().Head() + m.Content()
	}
	if r := m.Relay(); r.ID != "" {
		return r.Head() + m.Content()
	}
	if e := m.Event(); e.Set() {
		return e.Head() + m.Content()
	}
	if c := m.Chat(); c.Set() {
		return c.Head() + m.Content()
	}
	return m.Content()
}

// Editable reports whether the message may be rewritten — real user
// input only. Synthetic user-role artifacts (compaction checkpoints
// carry userType=system) are not the user's words; rewriting one would
// forge user intent.
func (m Message) Editable() bool {
	return EditableMessage(m.role, m.userType, m.chat.Set())
}

// EditableMessage is the same rule on the storage tuple — wire records
// (repository rewrite) hold role/userType before hydration. Only the
// owner's own words in this room are rewritable, not system payloads,
// relay or harness lines, or channel input.
func EditableMessage(role enum.Role, userType enum.LLMUserType, channelInput bool) bool {
	return role == enum.RoleUser && userType.OwnerInput() && !channelInput
}

// Rateable reports whether the owner can rate this line: an assistant
// reply with text, except one whose closing text was withheld.
func (m Message) Rateable() bool {
	return m.role == enum.RoleAssistant && strings.TrimSpace(m.content) != "" && !m.noReply
}

// SetContent replaces the message text — the edit primitive. Only the
// aggregate decides which messages may be rewritten (user-role only).
// Selections spanned the old text, so they go with it.
func (m *Message) SetContent(v string) {
	m.content = v
	m.references = nil
}

// SetReferences records the selections the owner made in the text.
func (m *Message) SetReferences(refs []valueobject.Reference) error {
	if err := valueobject.CheckReferences(m.content, refs); err != nil {
		return err
	}
	m.references = refs
	return nil
}

func (m Message) References() []valueobject.Reference { return m.references }

// SetAnnotations records the marks the owner made on the live page for
// this message, in the order their screenshots are attached.
func (m *Message) SetAnnotations(anns []valueobject.Annotation) { m.annotations = anns }

func (m Message) Annotations() []valueobject.Annotation { return m.annotations }

// SetCompletionReceipts records the completion occurrences this line's
// reminder committed to history. The slice is cloned: the caller's and the
// message's copies never share storage.
func (m *Message) SetCompletionReceipts(receipts []valueobject.CompletionReceipt) {
	m.completionReceipts = slices.Clone(receipts)
}

// CompletionReceipts answers the occurrences this line committed, detached
// from the message's own slice.
func (m Message) CompletionReceipts() []valueobject.CompletionReceipt {
	return slices.Clone(m.completionReceipts)
}

// SetCompletionOnly marks whether this line's whole reminder content is the
// completions record — written only where the line is built, never inferred
// from its text.
func (m *Message) SetCompletionOnly(v bool) { m.completionOnly = v }

// CompletionOnly reports the mark SetCompletionOnly wrote.
func (m Message) CompletionOnly() bool { return m.completionOnly }

func (m Message) UserType() enum.LLMUserType     { return m.userType }
func (m Message) Relay() valueobject.Relay       { return m.relay }
func (m Message) Event() valueobject.SystemEvent { return m.event }
func (m Message) Handoff() valueobject.Handoff   { return m.handoff }
func (m Message) Dispatch() valueobject.Dispatch { return m.dispatch }
func (m Message) CheckpointAnchor() valueobject.CheckpointAnchor {
	return m.checkpointAnchor
}
func (m Message) Chat() valueobject.ChatSource    { return m.chat }
func (m Message) Origin() enum.TurnOriginKind     { return m.origin }
func (m Message) FinishReason() enum.FinishReason { return m.finishReason }

// BindingFallback is the durable routing provenance of a system notice, false
// when the line is not one. The returned copy cannot mutate the message.
func (m Message) BindingFallback() (valueobject.BindingFallbackNotice, bool) {
	if m.bindingFallback == nil {
		return valueobject.BindingFallbackNotice{}, false
	}
	return *m.bindingFallback, true
}

// GuardFeedback is the guard denial this system line records, false when the
// line is not one. The returned copy cannot mutate the message.
func (m Message) GuardFeedback() (valueobject.GuardFeedback, bool) {
	if m.guard == nil {
		return valueobject.GuardFeedback{}, false
	}
	return *m.guard, true
}

func (m Message) Parts() []MessagePart { return m.parts }

// Closing is the text a message ends with: its text parts after the last part
// that is not text or reasoning, joined with a blank line. Those boundary parts
// are a tool call, a plan, an approval, an elicitation, a steer (input folded
// into the turn), and a media file; reasoning is never a boundary and never
// counts as closing text. A message with no parts closes with its whole
// content. A message whose last boundary has no text after it closes with its
// last non-empty text part, so a turn that ended on a tool call still answers
// what it last said.
func (m Message) Closing() string {
	if len(m.parts) == 0 {
		return m.content
	}
	start := 0
	for i, p := range m.parts {
		if p.Kind != MessagePartText && p.Kind != MessagePartReasoning {
			start = i + 1
		}
	}
	var tail []string
	for _, p := range m.parts[start:] {
		if p.Kind == MessagePartText && strings.TrimSpace(p.Text) != "" {
			tail = append(tail, p.Text)
		}
	}
	if len(tail) > 0 {
		return strings.TrimSpace(strings.Join(tail, "\n\n"))
	}
	for _, p := range slices.Backward(m.parts) {
		if p.Kind == MessagePartText && strings.TrimSpace(p.Text) != "" {
			return strings.TrimSpace(p.Text)
		}
	}
	return ""
}
func (m Message) ToolCalls() []ToolCall              { return m.toolCalls }
func (m Message) OptionalContent() map[string]string { return m.optionalContent }

// clone returns a copy whose optionalContent map is detached from the
// receiver — sanitizers edit provider replay artifacts without mutating
// the stored history they were handed.
// WithoutImages returns a copy that carries no image, the owner's and the
// tools' alike; what was written about them stays.
func (m Message) WithoutImages() Message {
	isImage := func(a valueobject.Attachment) bool { return a.Modality() == enum.ModalityImage }
	out := m.clone()
	out.attachments = slices.DeleteFunc(slices.Clone(m.attachments), isImage)
	out.toolCalls = slices.Clone(m.toolCalls)
	for i := range out.toolCalls {
		out.toolCalls[i].SetOutputAttachments(slices.DeleteFunc(slices.Clone(out.toolCalls[i].OutputAttachments()), isImage))
	}
	return out
}

func (m Message) clone() Message {
	out := m
	if m.optionalContent != nil {
		out.optionalContent = make(map[string]string, len(m.optionalContent))
		maps.Copy(out.optionalContent, m.optionalContent)
	}
	return out
}

// WithToolOutputBudget returns a copy whose tool calls each show the model
// at most n bytes of output (a smaller budget a call already has stays).
// The stored output is untouched; the receiver is unchanged.
func (m Message) WithToolOutputBudget(n int) Message {
	if len(m.toolCalls) == 0 {
		return m
	}
	out := m.clone()
	out.toolCalls = slices.Clone(m.toolCalls)
	for i := range out.toolCalls {
		if out.toolCalls[i].outputBudget > n {
			out.toolCalls[i].SetOutputBudget(n)
		}
	}
	return out
}

// WithOptionalContent returns a copy carrying one provider replay artifact.
// The receiver is unchanged.
func (m Message) WithOptionalContent(key, value string) Message {
	out := m.clone()
	out.SetOptionalContent(key, value)
	return out
}

// WithoutOptionalContent returns a copy with the named provider replay
// artifacts removed. The receiver is unchanged.
func (m Message) WithoutOptionalContent(keys ...string) Message {
	out := m.clone()
	for _, key := range keys {
		delete(out.optionalContent, key)
	}
	return out
}

// SetOptionalContent stores a provider-specific replay artifact under an
// adapter-namespaced key (e.g. "gemini.thought_signature",
// "deepseek.reasoning_content"). Values are plain strings — adapters owning a
// key parse back non-string values; payloads needing structure get a
// dedicated field instead. The domain never interprets them.
func (m *Message) SetOptionalContent(key, value string) {
	if m.optionalContent == nil {
		m.optionalContent = map[string]string{}
	}
	m.optionalContent[key] = value
}

// SetUserType records the provenance of a user-role message: real user input
// vs a system payload such as compaction output.
func (m *Message) SetUserType(t enum.LLMUserType) {
	m.userType = t
}

// SetRelay records who relayed this prompt. The body stays exactly what the
// sender wrote: the head another model reads is rendered from this record when a
// request is built, never stored as text.
func (m *Message) SetRelay(r valueobject.Relay) {
	m.relay = r
}

// SetEvent records the system event this line delivers. The body stays the
// event's detail; the head a model reads is rendered from this record.
func (m *Message) SetEvent(e valueobject.SystemEvent) {
	m.event = e
}

// SetHeartbeat marks the message as a heartbeat run's report copied into
// the resident room.
func (m *Message) SetHeartbeat(h valueobject.HeartbeatRef) {
	m.heartbeat = h
}

// Heartbeat is the heartbeat run this line reports; unset for any other.
func (m Message) Heartbeat() valueobject.HeartbeatRef { return m.heartbeat }

// SetHandoff records the fusion lead's brief this line carries. The body is
// the brief; the frame a model reads around it is rendered from this record.
func (m *Message) SetHandoff(h valueobject.Handoff) {
	m.handoff = h
}

// SetDispatch records the automation or board prompt this line carries.
func (m *Message) SetDispatch(d valueobject.Dispatch) {
	m.dispatch = d
}

// SetCheckpointAnchor records what this checkpoint carries forward by code —
// the requests the room was given and the last open plan, copied fold after
// fold without passing through the model's summary.
func (m *Message) SetCheckpointAnchor(a valueobject.CheckpointAnchor) {
	m.checkpointAnchor = a
}

// SetChat records the linked chat that delivered this line. The body is what
// the sender typed; the head a model reads is rendered from this record.
func (m *Message) SetChat(c valueobject.ChatSource) {
	m.chat = c
}

// SetOrigin records where this line's words came from. It is set at birth
// from the input and survives an edit; a stored record without one loads
// as "" — unknown, never the owner's own chat.
func (m *Message) SetOrigin(k enum.TurnOriginKind) {
	m.origin = k
}

// OwnerChat reports whether this line is the owner's own chat — the words
// memory reads as "the owner speaking". It is an allow-list, the same rule
// valueobject.OwnerChat applies to an input's provenance: a user-role
// owner-input line counts only when its origin says the words came from the
// owner's web UI (with no chat source) or from a channel chat the owner sent
// privately (not a group, not a contact). Every other origin — automation,
// conversation, board, event, a channel group or contact, or an unknown ""
// — is not counted.
func (m Message) OwnerChat() bool {
	if m.role != enum.RoleUser || !m.userType.OwnerInput() {
		return false
	}
	return valueobject.OwnerChat(m.origin, &m.chat)
}

// Speaker names who wrote the message for a reader of the thread: the
// runtime and model behind a reply, when recorded, and for a user line what
// From answers, with the owner's own lines as "User".
func (m Message) Speaker() string {
	if m.role == enum.RoleAssistant {
		if by := m.author.Label(); by != "" {
			return "Assistant (" + by + ")"
		}
		return "Assistant"
	}
	from := m.From()
	if from == "" || from == "owner" {
		return "User"
	}
	r := []rune(from)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// From names who sent this user line, in one line a reader can show.
// The owner in the app is "owner". Every other sender is named from the
// record the line carries.
func (m Message) From() string {
	if m.role != enum.RoleUser {
		return ""
	}
	switch m.userType {
	case enum.LLMUserTypeSystem, enum.LLMUserTypeCompaction, enum.LLMUserTypeHarness:
		return "NusaShell"
	case enum.LLMUserTypeEvent:
		if m.event.Source != "" && m.event.Title != "" {
			return "event " + m.event.Source + ": " + m.event.Title
		}
		if m.event.Title != "" {
			return "event " + m.event.Title
		}
		return "event"
	case enum.LLMUserTypeDispatch:
		return dispatchFrom(m.dispatch)
	case enum.LLMUserTypeRelay:
		if m.handoff.Set() {
			return handoffFrom(m.handoff)
		}
		return relayFrom(m.relay)
	}
	if m.chat.Set() {
		return chatFrom(m.chat)
	}
	return "owner"
}

func chatFrom(c valueobject.ChatSource) string {
	channel := c.Channel
	switch c.Channel {
	case "whatsapp":
		channel = "WhatsApp"
	case "telegram":
		channel = "Telegram"
	}
	who := strings.TrimSpace(c.Sender)
	if c.Owner {
		who = "owner"
	} else if who == "" {
		who = "someone"
	}
	if channel == "" {
		return who
	}
	return who + " on " + channel
}

func relayFrom(r valueobject.Relay) string {
	if r.ID == "" {
		return "another thread"
	}
	if r.Resident {
		return "NusaBoss (" + r.ID + ")"
	}
	name := r.Display()
	return "thread " + name + " (" + r.ID + ")"
}

func handoffFrom(h valueobject.Handoff) string {
	if h.ID == "" {
		return "fusion lead"
	}
	return "fusion lead " + valueobject.Relay{ID: h.ID, Label: h.Label, Title: h.Title}.Display() + " (" + h.ID + ")"
}

func dispatchFrom(d valueobject.Dispatch) string {
	switch d.Source {
	case valueobject.DispatchSourceAutomation:
		switch {
		case d.Name != "" && d.ID != "":
			return `automation "` + d.Name + `" (` + d.ID + `)`
		case d.Name != "":
			return `automation "` + d.Name + `"`
		case d.ID != "":
			return "automation (" + d.ID + ")"
		}
		return "automation"
	case valueobject.DispatchSourceBoard:
		out := "board ticket"
		if d.Ref != "" {
			out += " " + d.Ref
		}
		if d.Name != "" {
			out += ` "` + d.Name + `"`
		}
		if by := d.AssignedBy(); by != "" {
			out += ", assigned by " + by
		}
		return out
	}
	return "dispatch"
}

// SetBindingFallback records why this system line exists: the configured role
// one turn used while the room's stored binding stayed untouched.
func (m *Message) SetBindingFallback(f valueobject.BindingFallbackNotice) {
	m.bindingFallback = &f
}

// SetGuardFeedback records the guard denial this system line carries (ADR-0015
// §4): the body is the rendered feedback a model reads, this record is what a
// client draws. It is control-plane feedback, never the owner's words.
func (m *Message) SetGuardFeedback(f valueobject.GuardFeedback) {
	m.guard = &f
}

// SetFinishReason records the normalized reason the model ended this turn.
func (m *Message) SetFinishReason(r enum.FinishReason) {
	m.finishReason = r
}

// InterruptCause is why the harness cut this reply; unset when the turn
// was not interrupted.
func (m Message) InterruptCause() enum.InterruptCause { return m.interruptCause }

// SetInterruptCause records why the harness cut this reply — the partial
// answer a stopped or broken turn leaves behind.
func (m *Message) SetInterruptCause(c enum.InterruptCause) {
	m.interruptCause = c
}

// SetParts records the ordered assistant response content.
func (m *Message) SetParts(parts []MessagePart) {
	m.parts = parts
}

func (m Message) CreatedAt() time.Time { return m.createdAt }

// SetCreatedAt restores the persisted timestamp. Repository hydration only.
func (m *Message) SetCreatedAt(t time.Time) { m.createdAt = t }

// SetID restores the persisted id. Repository hydration only — ids are
// generated at construction, never reassigned.
func (m *Message) SetID(id string) { m.id = id }

// SetInputID records the id of the client request that submitted this
// message — a steer's requestId, or the durable acceptance id an ordinary send
// carries. It is the request/acceptance id, not a join key — a folded
// input's message id lives on the steer part's SteerInput — and it says
// nothing about how the line arrived. The id travels no further than the
// stored record and the owner-facing history projection; a model replay
// never sees it.
func (m *Message) SetInputID(id string) { m.inputID = id }

// SetSteer records that a running turn folded this line from its steering
// mailbox — a prompt sent mid-turn. Only the fold sets it: an ordinary send,
// an edit, and a queued input are turns of their own, never steers.
func (m *Message) SetSteer(steer bool) { m.steer = steer }

// Steer reports whether this line arrived as mid-turn steering input.
func (m Message) Steer() bool { return m.steer }

// SetAuthor records which runtime wrote this reply. The body stays what
// the model produced; readers that show the thread to another runtime
// render the label from this record.
func (m *Message) SetAuthor(a valueobject.Author) { m.author = a }

// Author is who wrote this reply, zero when not recorded.
func (m Message) Author() valueobject.Author { return m.author }

// SetTurnStats records what the turn that closed with this reply
// measured. Repository hydration and the turn's own stamp only.
func (m *Message) SetTurnStats(s valueobject.TurnStats) { m.turnStats = s }

// TurnStats is the completed turn's measurement; zero when not recorded.
func (m Message) TurnStats() valueobject.TurnStats { return m.turnStats }

// SetNoReply records that this reply's closing text was withheld by the
// assistant's own choice.
func (m *Message) SetNoReply(v bool) { m.noReply = v }

// NoReply reports whether this reply's closing text was withheld by the
// assistant's own choice.
func (m Message) NoReply() bool { return m.noReply }

// InputID is the submitting request's or acceptance id, "" when the
// message carries none.
func (m Message) InputID() string { return m.inputID }

// AddToolCall records a call on the message. The provider-issued id is
// the only correlation key between a call and its output, so it must be
// unique within the message: a duplicate makes SetToolOutput target the
// first entry twice and leaves the second call permanently unresolved.
func (m *Message) AddToolCall(t ToolCall) error {
	for _, existing := range m.toolCalls {
		if existing.ID() == t.ID() {
			return fmt.Errorf("duplicate tool call id %q", t.ID())
		}
	}
	m.toolCalls = append(m.toolCalls, t)
	return nil
}

// AddAttachment attaches a non-text content reference (image, audio,
// video, file) to the message.
func (m *Message) AddAttachment(a valueobject.Attachment) {
	m.attachments = append(m.attachments, a)
}

// SetAttachments replaces the stored attachments — the edit primitive's
// file half. Order is meaningful: kept files, then new uploads, then the
// annotation screenshots the message already carried.
func (m *Message) SetAttachments(atts []valueobject.Attachment) {
	m.attachments = atts
}

func (m Message) Attachments() []valueobject.Attachment { return m.attachments }

// FileAttachments are the attachments an edit may keep or drop: every
// stored attachment except the annotation screenshots, which input
// resolution appends last and an edit carries over untouched. The count
// of screenshot annotations is the tail length — the same rule the
// rewrite applies on the storage record.
func (m Message) FileAttachments() []valueobject.Attachment {
	shots := 0
	for _, a := range m.annotations {
		if a.Screenshot {
			shots++
		}
	}
	if shots > len(m.attachments) {
		shots = len(m.attachments)
	}
	return m.attachments[:len(m.attachments)-shots]
}

// SentFiles are the files this reply took to a chat.
func (m Message) SentFiles() []valueobject.Attachment { return m.sentFiles }

// Receipt is the furthest receipt a chat reported for this reply.
func (m Message) Receipt() valueobject.Receipt { return m.receipt }

// DeliveryFailures are the chats that refused this reply, in the order they
// failed. The returned slice cannot mutate the message.
func (m Message) DeliveryFailures() []valueobject.DeliveryFailure {
	return slices.Clone(m.deliveryFailures)
}

// RecordDelivery adds files that went to a chat with this reply (a file
// already recorded by digest or URI is not repeated) and raises the
// receipt; a receipt never goes back from read to delivered.
func (m *Message) RecordDelivery(files []valueobject.Attachment, receipt valueobject.Receipt) {
	for _, f := range files {
		dup := false
		for _, have := range m.sentFiles {
			if have.URI() == f.URI() || (f.SHA256() != "" && have.SHA256() == f.SHA256() && have.Name() == f.Name()) {
				dup = true
				break
			}
		}
		if !dup {
			m.sentFiles = append(m.sentFiles, f)
		}
	}
	if receipt.After(m.receipt) {
		m.receipt = receipt
	}
}

// RecordDeliveryFailure notes a chat that refused this reply. A later
// failure for the same channel and chat replaces the earlier reason.
func (m *Message) RecordDeliveryFailure(f valueobject.DeliveryFailure) {
	for i, have := range m.deliveryFailures {
		if have.Channel == f.Channel && have.Chat == f.Chat {
			m.deliveryFailures[i] = f
			return
		}
	}
	m.deliveryFailures = append(m.deliveryFailures, f)
}

// SetToolOutput records the result of a previously added tool call, matching
// it by the provider-issued call id.
func (m *Message) SetToolOutput(id, output string) error {
	for i := range m.toolCalls {
		if m.toolCalls[i].ID() == id {
			m.toolCalls[i].SetOutput(output)
			return nil
		}
	}
	return errors.New("tool call not found: " + id)
}

// SetToolFailed records the terminal verdict of a tool call, matching it
// by the provider-issued call id.
func (m *Message) SetToolFailed(id string, failed bool) error {
	for i := range m.toolCalls {
		if m.toolCalls[i].ID() == id {
			m.toolCalls[i].SetFailed(failed)
			return nil
		}
	}
	return errors.New("tool call not found: " + id)
}

// SetToolOutputAttachments records media references produced by a tool
// call, matching it by the provider-issued call id. References carry no
// envelope — runtime and hydration use this same setter.
func (m *Message) SetToolOutputAttachments(id string, atts []valueobject.Attachment) error {
	for i := range m.toolCalls {
		if m.toolCalls[i].ID() == id {
			m.toolCalls[i].SetOutputAttachments(atts)
			return nil
		}
	}
	return errors.New("tool call not found: " + id)
}

// SetToolSpillRef records where a spilled tool result's complete output
// lives, matching it by the provider-issued call id. The turn boundary sets
// it when it writes the copy; repository hydration restores it.
func (m *Message) SetToolSpillRef(id, ref string) error {
	for i := range m.toolCalls {
		if m.toolCalls[i].ID() == id {
			m.toolCalls[i].SetSpillRef(ref)
			return nil
		}
	}
	return errors.New("tool call not found: " + id)
}

// SetStoredToolOutput restores a persisted raw tool output and latency.
// Repository hydration and patch application only.
func (m *Message) SetStoredToolOutput(id, output, latency string) error {
	for i := range m.toolCalls {
		if m.toolCalls[i].ID() == id {
			m.toolCalls[i].SetStoredOutput(output, latency)
			return nil
		}
	}
	return errors.New("tool call not found: " + id)
}

// delegatedReplayOutput bounds each delegated call's output when it is
// folded into text for a model that did not run it.
const delegatedReplayOutput = 2000

// SelectionNote spells out the owner's selections and live-page marks;
// "" when there are none.
func (m Message) SelectionNote() string {
	return strings.TrimSpace(valueobject.ReferenceNote(m.references) + "\n\n" + valueobject.AnnotationNote(m.annotations))
}

// AsModelReplay returns the message as a model runtime should replay it:
// tool calls an external agent ran are not this model's calls, so they
// are folded into the reply text as a record of what happened instead of
// being replayed as calls the model would have to have issued. Input the
// owner steered into the agent's turn is folded the same way, and the
// owner's selections and live-page marks are spelled out after their
// text. A reply an external agent wrote is not this model's earlier
// output either: it opens with its author, so the model reads it as
// another runtime's work rather than reasoning of its own to defend. A
// message with none of these is returned unchanged.
func (m Message) AsModelReplay() Message {
	delegated := map[string]ToolCall{}
	for _, tc := range m.toolCalls {
		if tc.ttype == enum.TooltypeDelegated {
			delegated[tc.id] = tc
		}
	}
	steered := slices.ContainsFunc(m.parts, func(p MessagePart) bool { return p.Kind == MessagePartSteer })
	selected := m.SelectionNote()
	byAgent := ""
	if m.role == enum.RoleAssistant && m.author.Runtime().ReplaysAsAnothersWork() {
		byAgent = "[written by the agent " + m.author.Label() + ", not by you]"
	}
	if len(delegated) == 0 && !steered && selected == "" && byAgent == "" {
		return m
	}
	render := func(tc ToolCall) string {
		out := tc.output
		if len(out) > delegatedReplayOutput {
			out = out[:delegatedReplayOutput] + "…"
		}
		// The machine name keeps the call's identity; the title an agent gave
		// it rides beside it. Neither is the activity description — a model
		// replaying another runtime's work reads what the call was, not a
		// display summary of it.
		label := tc.name
		if tc.title != "" && tc.title != tc.name {
			label += " (" + tc.title + ")"
		}
		text := "[agent tool: " + label + "]"
		if tc.input != "" && tc.input != "{}" {
			text += "\ninput: " + tc.input
		}
		if out != "" {
			text += "\noutput: " + out
		}
		return text
	}
	out := m.clone()
	out.toolCalls = nil
	for _, tc := range m.toolCalls {
		if _, ok := delegated[tc.id]; !ok {
			out.toolCalls = append(out.toolCalls, tc)
		}
	}
	var notes []string
	if byAgent != "" {
		notes = append(notes, byAgent)
	}
	if len(m.parts) > 0 {
		out.parts = make([]MessagePart, 0, len(m.parts)+1)
		if byAgent != "" {
			out.parts = append(out.parts, MessagePart{Kind: MessagePartText, Text: byAgent + "\n"})
		}
		for _, p := range m.parts {
			if tc, ok := delegated[p.ToolCallID]; ok && p.Kind == MessagePartToolCall {
				notes = append(notes, render(tc))
				out.parts = append(out.parts, MessagePart{Kind: MessagePartText, Text: "\n" + render(tc) + "\n"})
				continue
			}
			if p.Kind == MessagePartSteer {
				note := "[the user, mid-turn]: " + p.Text
				if p.SteerContext != "" {
					note += "\n\n" + p.SteerContext
				}
				notes = append(notes, note)
				out.parts = append(out.parts, MessagePart{Kind: MessagePartText, Text: "\n" + note + "\n"})
				continue
			}
			out.parts = append(out.parts, p)
		}
	} else {
		for _, tc := range m.toolCalls {
			if _, ok := delegated[tc.id]; ok {
				notes = append(notes, render(tc))
			}
		}
	}
	prefix := strings.Join(notes, "\n\n")
	switch {
	case prefix == "":
	case out.content == "":
		out.content = prefix
	default:
		out.content = prefix + "\n\n" + out.content
	}
	if selected != "" {
		out.content = strings.TrimSpace(out.content + "\n\n" + selected)
	}
	return out
}

// WithoutToolCalls returns the message with the tool calls keep rejects
// removed, and the tool-call parts that named them — a replay view scoped
// to what this turn may see. The receiver is unchanged; a message with no
// rejected call returns as-is.
func (m Message) WithoutToolCalls(keep func(ToolCall) bool) Message {
	if len(m.toolCalls) == 0 {
		return m
	}
	dropped := map[string]bool{}
	calls := make([]ToolCall, 0, len(m.toolCalls))
	for _, tc := range m.toolCalls {
		if keep != nil && !keep(tc) {
			dropped[tc.id] = true
			continue
		}
		calls = append(calls, tc)
	}
	if len(dropped) == 0 {
		return m
	}
	out := m.clone()
	out.toolCalls = calls
	if len(out.parts) > 0 {
		parts := make([]MessagePart, 0, len(out.parts))
		for _, p := range out.parts {
			if p.Kind == MessagePartToolCall && dropped[p.ToolCallID] {
				continue
			}
			parts = append(parts, p)
		}
		out.parts = parts
	}
	return out
}
