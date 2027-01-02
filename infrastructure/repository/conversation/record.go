package repoconversation

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// metaRecord is meta.json — conversation-level state plus the counters
// Info serves, so inspection never scans message files.
type metaRecord struct {
	ID string `json:"id"`
	// Generation is the room incarnation's identity (ADR-0006): minted
	// once, preserved by every rewrite, and the scope every durable input
	// record carries so an old input can never run under a reused room id.
	Generation string `json:"generation,omitempty"`
	Title      string `json:"title,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Upstream   string `json:"upstream,omitempty"`
	PersonaID  string `json:"personaId,omitempty"`
	FusionID   string `json:"fusionId,omitempty"`
	// ComboID is the model combo the room runs on; the binding beside it is
	// the member that served last.
	ComboID    string `json:"comboId,omitempty"`
	SidekickOf string `json:"sidekickOf,omitempty"`
	CriticOf   string `json:"criticOf,omitempty"`
	// SideDetachedAt is optional additive state: absent means the room
	// is its lead's live side room (or no side room at all). The pointer
	// keeps a zero time out of records that predate retention. One mark
	// serves every side role: a room has at most one.
	SideDetachedAt *time.Time `json:"sidekickDetachedAt,omitempty"`
	// SidePrepared is optional additive internal state: a reserved
	// side room exists for its lead's runtime but cannot run before its
	// first handoff clears the mark.
	SidePrepared bool `json:"sidekickPrepared,omitempty"`
	// LastRetainedSidekick and LastRetainedCritic are a lead's pointers
	// to its newest detached room of each side role; absent on ordinary
	// rooms and older leads.
	LastRetainedSidekick *retainedSideRecord `json:"lastRetainedSidekick,omitempty"`
	LastRetainedCritic   *retainedSideRecord `json:"lastRetainedCritic,omitempty"`
	WatchOf              string              `json:"watchOf,omitempty"`
	Sandboxed            bool                `json:"sandboxed,omitempty"`
	Workspace            string              `json:"workspace,omitempty"`
	Environment          string              `json:"environment"`
	// EnvironmentTargetID is the bound execution target's id — an SSH
	// target's. Absent on records written before targets existed and on
	// every non-SSH room.
	EnvironmentTargetID string              `json:"environmentTargetId,omitempty"`
	AgentID             string              `json:"agentId,omitempty"`
	Studio              string              `json:"studio,omitempty"`
	StudioOptions       *mediaOptionsRecord `json:"studioOptions,omitempty"`
	StudioParams        *studioParamsRecord `json:"studioParams,omitempty"`
	ProjectID           string              `json:"projectId,omitempty"`
	AutomationID        string              `json:"automationId,omitempty"`
	Pinned              bool                `json:"pinned,omitempty"`
	Resident            bool                `json:"resident,omitempty"`
	MemoryOff           bool                `json:"memoryOff,omitempty"`
	Label               string              `json:"label,omitempty"`
	Routing             *routingRecord      `json:"routing,omitempty"`
	AgentSession        string              `json:"agentSession,omitempty"`
	// AgentReadThrough is the last message the bound agent's session saw,
	// absent when it saw them all; ParkedSessions are the sessions of the
	// combo's other agents, by agent id.
	AgentReadThrough    string                                  `json:"agentReadThrough,omitempty"`
	ParkedSessions      map[string]valueobject.AgentSession     `json:"parkedAgentSessions,omitempty"`
	AgentOptions        valueobject.ConfigSelections            `json:"agentOptions,omitempty"` // legacy; file migration v5 retires it
	AgentOptionsByModel map[string]valueobject.ConfigSelections `json:"agentOptionsByModel,omitempty"`
	AgentContext        *agentContextRecord                     `json:"agentContext,omitempty"`
	AgentTitle          string                                  `json:"agentTitle,omitempty"`
	Tools               []toolSchemaRecord                      `json:"tools,omitempty"`
	// ToolFamilies is the room's active deferred built-in tool families —
	// new data with no migration: absent means none activated.
	ToolFamilies   []string    `json:"toolFamilies,omitempty"`
	Usage          usageRecord `json:"usage"`
	MessageCount   int         `json:"messageCount"`
	ActiveCount    int         `json:"activeCount"`
	SealedSegments int         `json:"sealedSegments"`
	CreatedAt      time.Time   `json:"createdAt"`
	UpdatedAt      time.Time   `json:"updatedAt"`
	// Terminal is the last turn's outcome. Absent on rooms written before
	// the field existed, which is "nothing stored", not a completed turn.
	Terminal string `json:"terminal,omitempty"`
	// Failure is the outcome behind a failed terminal; omitted otherwise.
	Failure *turnFailureRecord `json:"failure,omitempty"`
	// Interruption is the outcome behind an interrupted terminal; omitted
	// otherwise — including rooms interrupted before causes were recorded.
	Interruption *turnInterruptionRecord `json:"interruption,omitempty"`
	// ContinueChain is the crash-loop budget the turn chain already spent —
	// outcome state like the triple itself: it survives an interruption
	// record replacing the last, so it cannot sit inside the record.
	ContinueChain int `json:"continueChain,omitempty"`
	// CompletionHold holds the room's pending completions for the owner: a
	// turn that failed with a public 4xx/5xx status set it, and the owner's
	// own completed turn clears it. Optional additive state; absent means no
	// hold.
	CompletionHold bool `json:"completionHold,omitempty"`
	// AutoContinue is the room's resume pick; absent = inherit the server
	// default, so on/off are the only words ever stored.
	AutoContinue string `json:"autoContinue,omitempty"`
	// Head is the room's committed system head and Announced the text of
	// each head section the model was last told — new optional data, no
	// migration: absent means the next turn builds the head.
	Head      string            `json:"head,omitempty"`
	Announced map[string]string `json:"announced,omitempty"`
	// RefusedInputs is what each bound provider/model proved it refuses in
	// this room, keyed "providerId/modelId" → input modalities — optional
	// additive state a probe learns; records that predate it simply have
	// learned nothing.
	RefusedInputs map[string][]enum.Modality `json:"refusedInputs,omitempty"`
}

type retainedSideRecord struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type turnFailureRecord struct {
	Status  int       `json:"status"`
	Code    string    `json:"code,omitempty"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
	// AfterText marks a failure that landed after the turn had already
	// written assistant text; omitted when it had not.
	AfterText bool `json:"afterText,omitempty"`
}

type turnInterruptionRecord struct {
	Cause string    `json:"cause"`
	At    time.Time `json:"at"`
	// Attempted marks that an automatic resume already ran for this
	// interruption; omitted until one has.
	Attempted bool `json:"attempted,omitempty"`
	// CaughtUp is what the agent's own history said about the cut turn;
	// omitted until it was read.
	CaughtUp string `json:"caughtUp,omitempty"`
}

// mediaOptionsRecord stores a studio room's generation options in the same
// shape a model's saved options use.
type mediaOptionsRecord struct {
	Endpoint        string                    `json:"endpoint,omitempty"`
	Options         map[string]any            `json:"options,omitempty"`
	ProviderOptions map[string]map[string]any `json:"providerOptions,omitempty"`
}

// studioParamsRecord stores the call-owned generation fields separately
// from capability-checked media options.
type studioParamsRecord struct {
	AspectRatio   string `json:"aspectRatio,omitempty"`
	Size          string `json:"size,omitempty"`
	Resolution    string `json:"resolution,omitempty"`
	Count         int    `json:"count,omitempty"`
	Duration      int    `json:"duration,omitempty"`
	GenerateAudio *bool  `json:"generateAudio,omitempty"`
}

// marks projects the record's role marks onto the domain value.
func (m metaRecord) marks() valueobject.RoomMarks {
	return valueobject.RoomMarks{
		Resident:   m.Resident,
		WatchOf:    m.WatchOf,
		SidekickOf: m.SidekickOf,
		CriticOf:   m.CriticOf,
		Sandboxed:  m.Sandboxed,
	}
}

func agentOptionsFromMeta(meta metaRecord) valueobject.ConfigSelections {
	if len(meta.AgentOptionsByModel) == 0 {
		return nil
	}
	base, _ := valueobject.ParseAgentModelID(meta.ModelID)
	if picks, ok := meta.AgentOptionsByModel[base]; ok {
		return slices.Clone(picks)
	}
	return nil
}

type routingRecord struct {
	ReplyToOrigin   bool `json:"replyToOrigin"`
	MirrorFinal     bool `json:"mirrorFinal"`
	NotifyApprovals bool `json:"notifyApprovals"`
}

// metaFor projects the aggregate onto its record. Record-level fields —
// counters and timestamps — come from storage, so the caller sets them: Save
// preserves what is stored, Clear zeroes the counters, and Fork copies the
// source's.
func metaFor(conv *aggregate.Conversation) metaRecord {
	m := metaRecord{
		ID:                  conv.ID(),
		Title:               conv.Title(),
		ProviderID:          conv.ProviderID(),
		ModelID:             conv.ModelID(),
		Effort:              conv.Effort().String(),
		Upstream:            conv.Upstream(),
		PersonaID:           personaRecord(conv.PersonaID()),
		FusionID:            conv.FusionID(),
		ComboID:             conv.ComboID(),
		SidekickOf:          conv.Marks().SidekickOf,
		CriticOf:            conv.Marks().CriticOf,
		SidePrepared:        conv.SidePrepared(),
		WatchOf:             conv.Marks().WatchOf,
		Sandboxed:           conv.Marks().Sandboxed,
		Workspace:           conv.Workspace(),
		Environment:         conv.Environment().String(),
		EnvironmentTargetID: conv.EnvironmentTargetID(),
		AgentID:             conv.AgentID(),
		Studio:              conv.Studio().String(),
		ProjectID:           conv.ProjectID(),
		AutomationID:        conv.AutomationID(),
		Pinned:              conv.Pinned(),
		Resident:            conv.Marks().Resident,
		MemoryOff:           conv.MemoryOff(),
		Label:               conv.Label(),
		AgentSession:        conv.AgentSession(),
		AgentReadThrough:    conv.AgentReadThrough(),
		ParkedSessions:      conv.ParkedSessions(),
		AgentOptionsByModel: conv.AgentOptionsByModel(),
		AgentTitle:          conv.AgentTitle(),
		Usage:               encodeUsage(conv.Usage()),
		Terminal:            conv.Terminal(),
		Head:                conv.Head(),
		Announced:           conv.Announced(),
		RefusedInputs:       conv.RefusedInputsMap(),
		// SystemPrompt is deliberately absent: the prompt ships embedded in
		// the binary, so it is applied in memory, never persisted.
	}
	for _, role := range enum.SideRoles() {
		if retained := conv.RetainedSide(role); retained.IsZero() {
			continue
		} else if role == enum.RoomSidekick {
			m.LastRetainedSidekick = &retainedSideRecord{ID: retained.ID(), ExpiresAt: retained.ExpiresAt()}
		} else {
			m.LastRetainedCritic = &retainedSideRecord{ID: retained.ID(), ExpiresAt: retained.ExpiresAt()}
		}
	}
	if f, ok := conv.Failure(); ok {
		m.Failure = &turnFailureRecord{Status: f.Status, Code: f.Code, Message: f.Message, At: f.At, AfterText: f.AfterText}
	}
	if i, ok := conv.Interruption(); ok {
		m.Interruption = &turnInterruptionRecord{Cause: i.Cause.String(), At: i.At, Attempted: i.Attempted, CaughtUp: i.CaughtUp.String()}
	}
	m.ContinueChain = conv.ContinueChain()
	m.CompletionHold = conv.CompletionHeld()
	if v := conv.AutoContinue(); v != enum.AutoContinueInherit {
		m.AutoContinue = v.String()
	}
	if o := conv.StudioOptions(); !o.IsZero() {
		m.StudioOptions = &mediaOptionsRecord{Endpoint: o.Endpoint(), Options: o.Values(), ProviderOptions: o.ProviderOptions()}
	}
	if p := conv.StudioParams(); !p.IsZero() {
		m.StudioParams = &studioParamsRecord{
			AspectRatio: p.AspectRatio(), Size: p.Size(), Resolution: p.Resolution(),
			Count: p.Count(), Duration: p.Duration(), GenerateAudio: p.GenerateAudio(),
		}
	}
	if a := conv.AgentContext(); !a.IsZero() {
		amount, currency, _ := a.Cost()
		m.AgentContext = &agentContextRecord{Used: a.Used(), Size: a.Size(), CostAmount: amount, CostCurrency: currency}
	}
	if r := conv.Routing(); r != nil {
		m.Routing = &routingRecord{ReplyToOrigin: r.ReplyToOrigin, MirrorFinal: r.MirrorFinal, NotifyApprovals: r.NotifyApprovals}
	}
	for _, t := range conv.Tools() {
		m.Tools = append(m.Tools, encodeToolSchema(t))
	}
	m.ToolFamilies = conv.ToolFamilies()
	return m
}

// agentContextRecord is the agent's last report about its session's context.
type agentContextRecord struct {
	Used         int     `json:"used"`
	Size         int     `json:"size"`
	CostAmount   float64 `json:"costAmount,omitempty"`
	CostCurrency string  `json:"costCurrency,omitempty"`
}

type usageRecord struct {
	InputTokens      int `json:"inputTokens"`
	CacheReadTokens  int `json:"cacheReadTokens"`
	CacheWriteTokens int `json:"cacheWriteTokens"`
	OutputTokens     int `json:"outputTokens"`
}

type toolSchemaRecord struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Enabled     bool            `json:"enabled"`
	Permission  string          `json:"permission,omitempty"`
}

// jsonl line envelope: messages, the replies being written, patches, and the
// finishes of background work share one stream per file so appends stay O(1)
// and ordering is literal.
type lineRecord struct {
	Type string `json:"type"` // one of the line* constants
	// Data is the message a line carries — only a message line has one.
	// Patches (a tool output, a delivery receipt) point at a stored message
	// by id, so they carry no envelope; writing a zero one would put an
	// empty message into every patch line (B-010). Old files that carry the
	// empty envelope still parse: the readers never look at Data for a patch.
	Data      *messageRecord     `json:"data,omitempty"`
	CallID    string             `json:"callId,omitempty"`
	MessageID string             `json:"messageId,omitempty"` // the message a patch or a stream line belongs to
	Part      *messagePartRecord `json:"part,omitempty"`      // a message_part patch's payload, or a reply_stream piece
	Receipt   string             `json:"receipt,omitempty"`
	// Stream opens a reply_stream; Call and Result are its other pieces, and
	// Output beside CallID is a chunk of that call's output.
	Stream *streamHeadRecord `json:"stream,omitempty"`
	Call   *toolCallRecord   `json:"call,omitempty"`
	Result *bool             `json:"result,omitempty"`
	// PreviewBytes says how much of a tool_output the call's tool_stream lines
	// already hold; Output is what comes after that.
	PreviewBytes  int    `json:"previewBytes,omitempty"`
	Output        string `json:"output,omitempty"`
	OutputLatency string `json:"outputLatency,omitempty"`
	// SpillRef rides the patch so a result the turn boundary spilled keeps
	// naming its complete copy after a reload.
	SpillRef    string             `json:"spillRef,omitempty"`
	Failed      bool               `json:"failed,omitempty"`
	Attachments []attachmentRecord `json:"attachments,omitempty"`
	// Completion is a completion line's finish, and Receipts the finishes a
	// completion_read line says the room has read.
	Completion *valueobject.Completion         `json:"completion,omitempty"`
	Receipts   []valueobject.CompletionReceipt `json:"receipts,omitempty"`
}

// streamHeadRecord is what the first line of a reply_stream knows about the
// reply beside its id.
type streamHeadRecord struct {
	Author    authorRecord `json:"author"`
	CreatedAt time.Time    `json:"createdAt"`
}

// streamedRecord says what a message line leaves to the reply_stream lines
// before it: the first Content bytes of its content and its first Parts parts,
// the last of which goes on with Tail.
type streamedRecord struct {
	Content int    `json:"content,omitempty"`
	Parts   int    `json:"parts,omitempty"`
	Tail    string `json:"tail,omitempty"`
}

type messageRecord struct {
	ID      string `json:"id"`
	Role    string `json:"role"`
	Content string `json:"content"`
	// Streamed marks a reply that was written while it streamed. Hydration
	// resolves it, so no reader past the line stream sees one.
	Streamed *streamedRecord `json:"streamed,omitempty"`
	UserType string          `json:"userType,omitempty"`
	// Relay is a relayed prompt's provenance: who asked. Its own record, never
	// text inside Content — the head is rendered at request time.
	Relay *relayRecord `json:"relay,omitempty"`
	// Event is a system event's provenance on a line the harness delivered to
	// the resident assistant. Its own record, never text inside Content.
	Event *eventRecord `json:"event,omitempty"`
	// Heartbeat marks a heartbeat report copied into the resident room:
	// the watch room and the run's message id there.
	Heartbeat *heartbeatRecord `json:"heartbeat,omitempty"`
	// Handoff is a fusion lead's brief on a sidekick line. Its own record,
	// never the brief's frame inside Content.
	Handoff *handoffRecord `json:"handoff,omitempty"`
	// Dispatch is an automation or board prompt's provenance.
	Dispatch *valueobject.Dispatch `json:"dispatch,omitempty"`
	// CheckpointAnchor is what a compaction checkpoint carries forward by
	// code — the requests and plan the next fold reads without a summary's
	// paraphrase. Its own record, never text inside Content.
	CheckpointAnchor *checkpointAnchorRecord `json:"checkpointAnchor,omitempty"`
	// Chat is the linked chat that delivered the line: sender, owner, quote.
	// Its own record, never text inside Content.
	Chat *chatRecord `json:"chat,omitempty"`
	// BindingFallback is the routing provenance of one fallback notice. Its
	// own record, never text inside Content.
	BindingFallback *bindingFallbackRecord `json:"bindingFallback,omitempty"`
	// Guard is the guard denial a system line records (ADR-0015 §4): which
	// checkpoint, why, the message judged, and whether it was withheld. Its
	// own record, never text inside Content.
	Guard *valueobject.GuardFeedback `json:"guard,omitempty"`
	// InputID names the client request that submitted the message — a steer's
	// requestId, or the durable acceptance id an ordinary send carries. It is
	// the request/acceptance id, not a join key; Steer says how the line
	// arrived. Absent on records written before the field existed.
	InputID string `json:"inputId,omitempty"`
	// Origin is where a user line's words came from — web, channel,
	// automation, conversation, board, or event. Absent on records
	// written before the field existed; those load as "" — unknown,
	// never the owner's own chat. An unrecognized stored value also
	// loads as "" rather than failing the record.
	Origin string `json:"origin,omitempty"`
	// CompletionReceipts are the completion occurrences this line's
	// reminder committed — storage metadata the pending reconciliation
	// reads, never content. Absent on every other message and on records
	// written before the field existed.
	CompletionReceipts []valueobject.CompletionReceipt `json:"completionReceipts,omitempty"`
	// CompletionOnly marks a reminder line whose whole content is the
	// completions record — the occurrences it committed already reached the
	// model, so a resumed prompt does not resend it. Absent on every other
	// message and on records written before the field existed.
	CompletionOnly bool `json:"completionOnly,omitempty"`
	// Steer marks a line a running turn folded from its steering mailbox.
	// Absent on every other message, and on records written before the field
	// existed — those render as ordinary messages, which is what the server
	// can honestly say about them.
	Steer  bool          `json:"steer,omitempty"`
	Author *authorRecord `json:"author,omitempty"`
	// TurnStats is what the completed turn measured, kept on the reply
	// that closed it. Absent on every other message and on records
	// written before the field existed — those load as not recorded.
	TurnStats *turnStatsRecord `json:"turnStats,omitempty"`
	// NoReply marks a reply whose closing text was a reserved word: the
	// assistant chose to send nothing to the chat.
	NoReply      bool   `json:"noReply,omitempty"`
	FinishReason string `json:"finishReason,omitempty"`
	// InterruptCause is why the harness cut this reply; present only on an
	// interrupted assistant message.
	InterruptCause  string              `json:"interruptCause,omitempty"`
	Parts           []messagePartRecord `json:"parts,omitempty"`
	CreatedAt       time.Time           `json:"createdAt"`
	ToolCalls       []toolCallRecord    `json:"toolCalls,omitempty"`
	Attachments     []attachmentRecord  `json:"attachments,omitempty"`
	References      []referenceRecord   `json:"references,omitempty"`
	Annotations     []annotationRecord  `json:"annotations,omitempty"`
	OptionalContent map[string]string   `json:"optionalContent,omitempty"`
	SentFiles       []attachmentRecord  `json:"sentFiles,omitempty"`
	Receipt         string              `json:"receipt,omitempty"`
	// DeliveryFailures are the chats that refused this reply: a lost
	// message the room states rather than hides.
	DeliveryFailures []deliveryFailureRecord `json:"deliveryFailures,omitempty"`
}

// authorRecord is the runtime that wrote a reply.
type authorRecord struct {
	AgentID    string `json:"agentId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
}

// turnStatsRecord is one completed turn's measurement on the reply that
// closed it. A reply stored before outputTokens and modelMs existed keeps
// only its duration: the older counts measured something else.
type turnStatsRecord struct {
	DurationMS   int64 `json:"durationMs"`
	OutputTokens int   `json:"outputTokens,omitempty"`
	ModelMS      int64 `json:"modelMs,omitempty"`
}

type referenceRecord struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
	// URL and Live are the browser_tab send-time resolution; Skills is the
	// ticket send-time resolution. All stay absent on every other kind and
	// on references written before the fields existed, so their records
	// keep their old bytes.
	URL    string   `json:"url,omitempty"`
	Live   bool     `json:"live,omitempty"`
	Skills []string `json:"skills,omitempty"`
	Start  int      `json:"start"`
	End    int      `json:"end"`
}

type annotationRecord struct {
	Marker     int                              `json:"marker"`
	Comment    string                           `json:"comment,omitempty"`
	Screenshot bool                             `json:"screenshot,omitempty"`
	Descriptor valueobject.AnnotationDescriptor `json:"descriptor"`
}

type messagePartRecord struct {
	Kind             string             `json:"kind"`
	Text             string             `json:"text,omitempty"`
	ToolCallID       string             `json:"toolCallId,omitempty"`
	SteerAttachments []attachmentRecord `json:"steerAttachments,omitempty"`
	SteerContext     string             `json:"steerContext,omitempty"`
	// SteerInput is the folded user message's id — the join key a
	// reloaded transcript pairs this part with. Absent on parts written
	// before the field existed.
	SteerInput string `json:"steerInput,omitempty"`
}

// encodeMessagePart is the one record shape a message part takes — inside
// a message envelope and inside a message_part patch line alike.
func encodeMessagePart(part entity.MessagePart) messagePartRecord {
	return messagePartRecord{
		Kind:             part.Kind,
		Text:             part.Text,
		ToolCallID:       part.ToolCallID,
		SteerAttachments: encodeAttachments(part.SteerAttachments),
		SteerContext:     part.SteerContext,
		SteerInput:       part.SteerInput,
	}
}

// decodeMessagePart hydrates one stored part; steer attachments go through
// the same validation the envelope path uses.
func decodeMessagePart(rec messagePartRecord) (entity.MessagePart, error) {
	atts, err := decodeAttachments(rec.SteerAttachments)
	if err != nil {
		return entity.MessagePart{}, err
	}
	return entity.MessagePart{
		Kind:             rec.Kind,
		Text:             rec.Text,
		ToolCallID:       rec.ToolCallID,
		SteerAttachments: atts,
		SteerContext:     rec.SteerContext,
		SteerInput:       rec.SteerInput,
	}, nil
}

type toolCallRecord struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Title is the label an external agent gave a delegated call — additive,
	// display only, and absent on every record written before it existed.
	Title string `json:"title,omitempty"`
	// Kind is the ACP kind that call reported (read, edit, execute, …) — the
	// same kind of additive, display-only field.
	Kind  string `json:"kind,omitempty"`
	Input string `json:"input"`
	// StreamedInput and StreamedOutput say what a streamed reply's line leaves
	// to its reply_stream: the whole input, and the output's first bytes.
	StreamedInput  bool   `json:"streamedInput,omitempty"`
	StreamedOutput int    `json:"streamedOutput,omitempty"`
	Output         string `json:"output,omitempty"`
	OutputSet      bool   `json:"outputSet,omitempty"`
	Failed         bool   `json:"failed,omitempty"`
	OutputLatency  string `json:"outputLatency,omitempty"`
	OutputBudget   int    `json:"outputBudget,omitempty"`
	// SpillRef is the marker suffix naming where an oversized result's
	// complete output was written — absent on calls that never spilled.
	SpillRef          string             `json:"spillRef,omitempty"`
	OutputAttachments []attachmentRecord `json:"outputAttachments,omitempty"`
	Type              string             `json:"type,omitempty"`
	CallAt            time.Time          `json:"callAt"`
	OptionalContent   map[string]string  `json:"optionalContent,omitempty"`
}

type attachmentRecord struct {
	URI       string `json:"uri"`
	MediaType string `json:"mediaType"`
	Name      string `json:"name,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// deliveryFailureRecord is one chat that refused a reply.
type deliveryFailureRecord struct {
	Channel string `json:"channel"`
	Chat    string `json:"chat,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// messageEnvelope is the envelope a message line carries — the one line type
// that repeats the message; a patch line names its target by id instead.
func messageEnvelope(m entity.Message) *messageRecord {
	rec := encodeMessage(m)
	return &rec
}

func encodeMessage(m entity.Message) messageRecord {
	r := messageRecord{
		ID:               m.ID(),
		Role:             m.Role().String(),
		Content:          m.Content(),
		UserType:         m.UserType().String(),
		Relay:            relayOf(m.Relay()),
		Event:            eventOf(m.Event()),
		Handoff:          handoffOf(m.Handoff()),
		Dispatch:         dispatchOf(m.Dispatch()),
		CheckpointAnchor: checkpointAnchorOf(m.CheckpointAnchor()),
		Heartbeat:        heartbeatOf(m.Heartbeat()),
		Chat:             chatOf(m.Chat()),
		BindingFallback:  bindingFallbackOf(m),
		Guard:            guardFeedbackOf(m),
		InputID:          m.InputID(),
		Origin:           m.Origin().String(),
		Steer:            m.Steer(),
		FinishReason:     m.FinishReason().String(),
		InterruptCause:   m.InterruptCause().String(),
		CreatedAt:        m.CreatedAt(),
		OptionalContent:  m.OptionalContent(),
	}
	r.CompletionReceipts = m.CompletionReceipts()
	r.CompletionOnly = m.CompletionOnly()
	if a := m.Author(); !a.IsZero() {
		r.Author = &authorRecord{AgentID: a.AgentID, ProviderID: a.ProviderID, ModelID: a.ModelID}
	}
	if s := m.TurnStats(); !s.IsZero() {
		r.TurnStats = &turnStatsRecord{DurationMS: s.DurationMS, OutputTokens: s.OutputTokens, ModelMS: s.ModelMS}
	}
	if m.NoReply() {
		r.NoReply = true
	}
	for _, part := range m.Parts() {
		r.Parts = append(r.Parts, encodeMessagePart(part))
	}
	for _, tc := range m.ToolCalls() {
		r.ToolCalls = append(r.ToolCalls, encodeToolCall(tc))
	}
	for _, a := range m.Attachments() {
		r.Attachments = append(r.Attachments, attachmentRecord{
			URI:       a.URI(),
			MediaType: a.MediaType(),
			Name:      a.Name(),
			SHA256:    a.SHA256(),
		})
	}
	r.References = encodeReferences(m.References())
	for _, an := range m.Annotations() {
		r.Annotations = append(r.Annotations, annotationRecord{Marker: an.Marker, Comment: an.Comment, Screenshot: an.Screenshot, Descriptor: an.Descriptor})
	}
	r.SentFiles = encodeAttachments(m.SentFiles())
	r.Receipt = string(m.Receipt())
	for _, f := range m.DeliveryFailures() {
		r.DeliveryFailures = append(r.DeliveryFailures, deliveryFailureRecord{Channel: f.Channel, Chat: f.Chat, Reason: f.Reason})
	}
	return r
}

// encodeToolCall is the one record shape a tool call takes — inside a
// message envelope and inside a reply-stream piece alike.
func encodeToolCall(tc entity.ToolCall) toolCallRecord {
	rec := toolCallRecord{
		ID:              tc.ID(),
		Name:            tc.Name(),
		Title:           tc.Title(),
		Kind:            tc.Kind(),
		Input:           tc.Input(),
		Output:          tc.Output(),
		OutputSet:       tc.HasOutput(),
		Failed:          tc.Failed(),
		OutputLatency:   tc.OutputLatency(),
		OutputBudget:    tc.OutputBudget(),
		SpillRef:        tc.SpillRef(),
		Type:            tc.Type().String(),
		CallAt:          tc.CallAt(),
		OptionalContent: tc.OptionalContent(),
	}
	for _, a := range tc.OutputAttachments() {
		rec.OutputAttachments = append(rec.OutputAttachments, attachmentRecord{
			URI:       a.URI(),
			MediaType: a.MediaType(),
			Name:      a.Name(),
			SHA256:    a.SHA256(),
		})
	}
	return rec
}

func encodeReferences(refs []valueobject.Reference) []referenceRecord {
	var out []referenceRecord
	for _, ref := range refs {
		out = append(out, referenceRecord{
			Kind: ref.Kind().String(), ID: ref.ID(), Label: ref.Label(), URL: ref.URL(), Live: ref.Live(), Skills: ref.Skills(), Start: ref.Start(), End: ref.End(),
		})
	}
	return out
}

func encodeAttachments(atts []valueobject.Attachment) []attachmentRecord {
	var out []attachmentRecord
	for _, a := range atts {
		out = append(out, attachmentRecord{URI: a.URI(), MediaType: a.MediaType(), Name: a.Name(), SHA256: a.SHA256()})
	}
	return out
}

func decodeAttachments(recs []attachmentRecord) ([]valueobject.Attachment, error) {
	var out []valueobject.Attachment
	for _, a := range recs {
		att, err := valueobject.NewAttachment(a.URI, a.MediaType)
		if err != nil {
			return nil, err
		}
		att.SetName(a.Name)
		att.SetSHA256(a.SHA256)
		out = append(out, att)
	}
	return out, nil
}

// decodeMessage hydrates an entity.Message via the public constructor +
// setters — no reconstitute seam. Stored enum strings are validated strictly:
// unknown values mean corrupt or forward-incompatible data.
func decodeMessage(r messageRecord) (entity.Message, error) {
	role, ok := enum.ParseRole(r.Role)
	if !ok {
		return entity.Message{}, fmt.Errorf("unknown role %q", r.Role)
	}
	if r.ID == "" {
		return entity.Message{}, fmt.Errorf("message record missing id")
	}
	m, err := entity.NewMessage(role, r.Content)
	if err != nil {
		return entity.Message{}, err
	}
	m.SetID(r.ID)
	m.SetInputID(r.InputID)
	if k, ok := enum.ParseTurnOriginKind(r.Origin); ok {
		m.SetOrigin(k)
	}
	m.SetSteer(r.Steer)
	m.SetCompletionReceipts(r.CompletionReceipts)
	m.SetCompletionOnly(r.CompletionOnly)
	if a := r.Author; a != nil {
		m.SetAuthor(valueobject.Author{AgentID: a.AgentID, ProviderID: a.ProviderID, ModelID: a.ModelID})
	}
	if s := r.TurnStats; s != nil {
		m.SetTurnStats(valueobject.TurnStats{DurationMS: s.DurationMS, OutputTokens: s.OutputTokens, ModelMS: s.ModelMS})
	}
	if r.NoReply {
		m.SetNoReply(true)
	}
	if r.UserType != "" {
		ut, ok := enum.ParseLLMUserType(r.UserType)
		if !ok {
			return entity.Message{}, fmt.Errorf("unknown userType %q", r.UserType)
		}
		m.SetUserType(ut)
	}
	if r.Relay != nil {
		relay := valueobject.NewRelay(r.Relay.ID, r.Relay.Label, r.Relay.Title)
		relay.Resident = r.Relay.Resident
		m.SetRelay(relay)
	}
	if r.Event != nil {
		m.SetEvent(valueobject.NewSystemEvent(r.Event.Key, r.Event.Source, enum.EventSeverity(r.Event.Severity), r.Event.Title))
	}
	if r.Heartbeat != nil {
		m.SetHeartbeat(valueobject.HeartbeatRef{Room: r.Heartbeat.Room, Run: r.Heartbeat.Run, Routine: r.Heartbeat.Routine})
	}
	if r.Handoff != nil {
		kind, ok := enum.ParseHandoffKind(r.Handoff.Kind)
		if !ok {
			return entity.Message{}, fmt.Errorf("unknown handoff kind %q", r.Handoff.Kind)
		}
		handoff := valueobject.NewHandoff(kind, r.Handoff.ID, r.Handoff.Label, r.Handoff.Title)
		if r.Handoff.Checkpoint != "" {
			checkpoint, ok := enum.ParseCheckpoint(r.Handoff.Checkpoint)
			if !ok {
				return entity.Message{}, fmt.Errorf("unknown handoff checkpoint %q", r.Handoff.Checkpoint)
			}
			handoff = handoff.ForReview(checkpoint)
		}
		m.SetHandoff(handoff)
	}
	if r.Dispatch != nil {
		if r.Dispatch.Source != valueobject.DispatchSourceAutomation && r.Dispatch.Source != valueobject.DispatchSourceBoard {
			return entity.Message{}, fmt.Errorf("unknown dispatch source %q", r.Dispatch.Source)
		}
		d, ok := valueobject.NormalizeDispatch(*r.Dispatch)
		if !ok {
			return entity.Message{}, fmt.Errorf("unknown dispatch source %q", r.Dispatch.Source)
		}
		m.SetDispatch(d)
	}
	if r.CheckpointAnchor != nil {
		anchor := valueobject.CheckpointAnchor{
			Requests: r.CheckpointAnchor.Requests,
			Omitted:  r.CheckpointAnchor.Omitted,
		}
		for _, s := range r.CheckpointAnchor.Plan {
			anchor.Plan = append(anchor.Plan, valueobject.PlanStep{Step: s.Step, Status: s.Status})
		}
		m.SetCheckpointAnchor(anchor)
	}
	if r.Chat != nil {
		source := valueobject.NewChatSource(r.Chat.Channel, r.Chat.Sender, r.Chat.Owner, r.Chat.Quote, r.Chat.Lost)
		source.Actor = r.Chat.Actor
		m.SetChat(source)
	}
	if r.Guard != nil {
		if _, ok := enum.ParseGuardCheckpoint(string(r.Guard.Checkpoint)); !ok {
			return entity.Message{}, fmt.Errorf("unknown guard checkpoint %q", r.Guard.Checkpoint)
		}
		if r.Guard.Verdict != enum.GuardDeny {
			return entity.Message{}, fmt.Errorf("unknown guard verdict %q", r.Guard.Verdict)
		}
		m.SetGuardFeedback(*r.Guard)
	}
	if r.BindingFallback != nil && r.BindingFallback.Combo != nil {
		if err := r.BindingFallback.Combo.Validate(); err != nil {
			return entity.Message{}, fmt.Errorf("bindingFallback: %w", err)
		}
		m.SetBindingFallback(valueobject.BindingFallbackNotice{
			From:  valueobject.BindingEndpoint(r.BindingFallback.From),
			To:    valueobject.BindingEndpoint(r.BindingFallback.To),
			Combo: r.BindingFallback.Combo,
		})
	} else if r.BindingFallback != nil {
		reason, ok := enum.ParseBindingStatus(r.BindingFallback.Reason)
		if !ok || (reason != enum.BindingMissingProvider && reason != enum.BindingMissingModel) {
			return entity.Message{}, fmt.Errorf("unknown bindingFallback reason %q", r.BindingFallback.Reason)
		}
		if r.BindingFallback.Role != "threads" && r.BindingFallback.Role != "chat" {
			return entity.Message{}, fmt.Errorf("unknown bindingFallback role %q", r.BindingFallback.Role)
		}
		m.SetBindingFallback(valueobject.BindingFallbackNotice{
			Reason: reason,
			Role:   r.BindingFallback.Role,
			From:   valueobject.BindingEndpoint{AgentID: r.BindingFallback.From.AgentID, ProviderID: r.BindingFallback.From.ProviderID, ModelID: r.BindingFallback.From.ModelID},
			To:     valueobject.BindingEndpoint{AgentID: r.BindingFallback.To.AgentID, ProviderID: r.BindingFallback.To.ProviderID, ModelID: r.BindingFallback.To.ModelID},
		})
	}
	if r.FinishReason != "" {
		fr, ok := enum.ParseFinishReason(r.FinishReason)
		if !ok {
			return entity.Message{}, fmt.Errorf("unknown finishReason %q", r.FinishReason)
		}
		m.SetFinishReason(fr)
	}
	if r.InterruptCause != "" {
		ic, ok := enum.ParseInterruptCause(r.InterruptCause)
		if !ok {
			return entity.Message{}, fmt.Errorf("unknown interruptCause %q", r.InterruptCause)
		}
		m.SetInterruptCause(ic)
	}
	m.SetCreatedAt(r.CreatedAt)
	for _, a := range r.Attachments {
		att, err := valueobject.NewAttachment(a.URI, a.MediaType)
		if err != nil {
			return entity.Message{}, fmt.Errorf("attachment: %w", err)
		}
		att.SetName(a.Name)
		att.SetSHA256(a.SHA256)
		m.AddAttachment(att)
	}
	if len(r.SentFiles) > 0 || r.Receipt != "" {
		sent, err := decodeAttachments(r.SentFiles)
		if err != nil {
			return entity.Message{}, fmt.Errorf("sent file: %w", err)
		}
		receipt, err := valueobject.ParseReceipt(r.Receipt)
		if err != nil {
			return entity.Message{}, err
		}
		m.RecordDelivery(sent, receipt)
	}
	for _, f := range r.DeliveryFailures {
		if f.Channel == "" || f.Reason == "" {
			return entity.Message{}, fmt.Errorf("delivery failure with no channel/reason")
		}
		m.RecordDeliveryFailure(valueobject.DeliveryFailure{Channel: f.Channel, Chat: f.Chat, Reason: f.Reason})
	}
	if len(r.References) > 0 {
		refs := make([]valueobject.Reference, 0, len(r.References))
		for _, rec := range r.References {
			ref, err := valueobject.NewReference(rec.Kind, rec.ID, rec.Label, rec.URL, rec.Start, rec.End)
			if err != nil {
				return entity.Message{}, fmt.Errorf("reference: %w", err)
			}
			if ref.Kind() == enum.ReferenceBrowserTab {
				ref = ref.WithBrowserTab(rec.URL, rec.Live)
			}
			ref = ref.WithSkills(rec.Skills)
			refs = append(refs, ref)
		}
		if err := m.SetReferences(refs); err != nil {
			return entity.Message{}, fmt.Errorf("references: %w", err)
		}
	}
	if len(r.Annotations) > 0 {
		anns := make([]valueobject.Annotation, 0, len(r.Annotations))
		for _, rec := range r.Annotations {
			if _, ok := enum.ParseAnnotationKind(rec.Descriptor.Kind.String()); !ok {
				return entity.Message{}, fmt.Errorf("unknown annotation kind %q", rec.Descriptor.Kind)
			}
			anns = append(anns, valueobject.Annotation{Marker: rec.Marker, Comment: rec.Comment, Screenshot: rec.Screenshot, Descriptor: rec.Descriptor})
		}
		m.SetAnnotations(anns)
	}
	parts := make([]entity.MessagePart, 0, len(r.Parts))
	for _, rec := range r.Parts {
		part, err := decodeMessagePart(rec)
		if err != nil {
			return entity.Message{}, err
		}
		parts = append(parts, part)
	}
	m.SetParts(parts)
	for _, t := range r.ToolCalls {
		tc, err := decodeToolCall(t)
		if err != nil {
			return entity.Message{}, err
		}
		if err := m.AddToolCall(tc); err != nil {
			return entity.Message{}, err
		}
	}
	for k, v := range r.OptionalContent {
		m.SetOptionalContent(k, v)
	}
	return m, nil
}

func decodeToolCall(r toolCallRecord) (entity.ToolCall, error) {
	var tt enum.Tooltype
	if r.Type != "" {
		parsed, ok := enum.ParseTooltype(r.Type)
		if !ok {
			return entity.ToolCall{}, fmt.Errorf("unknown tooltype %q", r.Type)
		}
		tt = parsed
	}
	tc, err := entity.NewToolCall(r.ID, r.Name, r.Input, tt)
	if err != nil {
		return entity.ToolCall{}, fmt.Errorf("toolCall %q: %w", r.ID, err)
	}
	tc.SetCallAt(r.CallAt)
	tc.SetTitle(r.Title)
	tc.SetKind(r.Kind)
	tc.SetFailed(r.Failed)
	if r.OutputBudget > 0 {
		tc.SetOutputBudget(r.OutputBudget)
	}
	if r.SpillRef != "" {
		tc.SetSpillRef(r.SpillRef)
	}
	if r.OutputSet {
		tc.SetStoredOutput(r.Output, r.OutputLatency)
	}
	var atts []valueobject.Attachment
	for _, a := range r.OutputAttachments {
		att, err := valueobject.NewAttachment(a.URI, a.MediaType)
		if err != nil {
			return entity.ToolCall{}, fmt.Errorf("toolCall %q attachment: %w", r.ID, err)
		}
		att.SetName(a.Name)
		att.SetSHA256(a.SHA256)
		atts = append(atts, att)
	}
	tc.SetOutputAttachments(atts)
	for k, v := range r.OptionalContent {
		tc.SetOptionalContent(k, v)
	}
	return tc, nil
}

func decodeUsage(r usageRecord) (valueobject.Usage, error) {
	return valueobject.NewUsage(r.InputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.OutputTokens)
}

// mustUsage is decodeUsage for records we wrote ourselves — counters were
// validated at write time.
func mustUsage(r usageRecord) valueobject.Usage {
	u, _ := decodeUsage(r)
	return u
}

func encodeUsage(u valueobject.Usage) usageRecord {
	return usageRecord{
		InputTokens:      u.InputTokens(),
		CacheReadTokens:  u.CacheReadTokens(),
		CacheWriteTokens: u.CacheWriteTokens(),
		OutputTokens:     u.OutputTokens(),
	}
}

func encodeToolSchema(s valueobject.ToolSchema) toolSchemaRecord {
	return toolSchemaRecord{
		Name:        s.Name(),
		Description: s.Description(),
		Parameters:  s.Parameters(),
		Enabled:     s.Enabled(),
		Permission:  s.Permission().String(),
	}
}

func decodeToolSchema(r toolSchemaRecord) (valueobject.ToolSchema, error) {
	var perm enum.ToolPermission
	if r.Permission != "" {
		parsed, ok := enum.ParseToolPermission(r.Permission)
		if !ok {
			return valueobject.ToolSchema{}, fmt.Errorf("unknown permission %q", r.Permission)
		}
		perm = parsed
	}
	return valueobject.NewToolSchema(r.Name, r.Description, r.Parameters, r.Enabled, perm)
}

func decodeRouting(r *routingRecord) *valueobject.Routing {
	if r == nil {
		return nil
	}
	return &valueobject.Routing{ReplyToOrigin: r.ReplyToOrigin, MirrorFinal: r.MirrorFinal, NotifyApprovals: r.NotifyApprovals}
}

// personaRecord stores the default persona as absence, the form a room that
// never picked one already has.
func personaRecord(id string) string {
	if id == aggregate.DefaultPersonaID {
		return ""
	}
	return id
}
