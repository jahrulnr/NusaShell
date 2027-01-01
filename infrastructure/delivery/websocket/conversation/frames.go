// Package wsconversation is the WebUI's conversation turn boundary over
// WebSocket — the hub, sockets, frame protocol, and event projection for
// docs/api/websocket.md. It serves `turn.send`/`turn.edit` plus
// `turn.cancel`/`turn.watch` turn control.
//
// Secrets never cross: stream frames carry deltas, phase markers, raw
// and summarized reasoning chunks, tool call metadata + input/output
// chunks, and sanitized usage — never key material, optionalContent, or
// error causes. Provider text is untrusted display text, not markup.
package wsconversation

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/mediacodec"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/turninput"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// command is the client→server envelope. Every field is declared so the
// strict decoder can reject extras; per-type handlers validate which
// fields are meaningful for their command.
type command struct {
	Type           string          `json:"type"`
	RequestID      string          `json:"requestId"`
	ConversationID *string         `json:"conversationId"`
	TurnID         string          `json:"turnId"`
	AfterSeq       *int            `json:"afterSeq"`
	Payload        json.RawMessage `json:"payload"`
}

// decodeCommand parses one JSON text frame — a single document (the
// second decode must hit io.EOF; trailing garbage or extra documents
// are rejected), no unknown fields.
func decodeCommand(raw []byte) (command, bool) {
	var cmd command
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cmd); err != nil {
		return command{}, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return command{}, false
	}
	return cmd, true
}

func decodeStrict(raw []byte, v any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

// The send/steer/queue payload shapes live in delivery/turninput — the
// one parser REST's POST /inputs shares. Aliases keep the command
// handlers' names.
type (
	sendPayload         = turninput.SendPayload
	messageInputPayload = turninput.MessageInputPayload
)

// editPayload carries the whole replacement body turn.send's input
// fields name — text, references, kept file attachments, new uploads —
// plus the same optional per-turn selections as sendPayload: a rewrite
// re-runs the turn under the picker's current choice, not necessarily
// the binding the prior turn used. "" keeps the stored binding;
// environment never crosses on an edit. Annotations are not part of an edit
// — they stay with the message as stored.
type editPayload struct {
	MessageID       string                       `json:"messageId"`
	Content         string                       `json:"content"`
	References      []turninput.ReferencePayload `json:"references,omitempty"`
	KeepAttachments *[]int                       `json:"keepAttachments,omitempty"`
	Uploads         []string                     `json:"uploads,omitempty"`
	ProviderID      string                       `json:"providerId,omitempty"`
	ModelID         string                       `json:"modelId,omitempty"`
	Effort          string                       `json:"effort,omitempty"`
	Upstream        string                       `json:"upstream,omitempty"`
	Workspace       string                       `json:"workspace,omitempty"`
	StudioOptions   *mediacodec.Options          `json:"studioOptions,omitempty"`
	StudioParams    *mediacodec.Params           `json:"studioParams,omitempty"`
}

// resumePayload carries the same optional per-turn selections as
// editPayload — a retry continues under the picker's current choice
// without rewriting history. "" keeps the stored binding; environment
// never crosses on a resume.
type resumePayload struct {
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Upstream   string `json:"upstream,omitempty"`
	Workspace  string `json:"workspace,omitempty"`
}

// serverFrame is the server→client envelope. requestId rides command
// replies and the turn's opened/terminal frames — stream frames
// attribute by turnId + seq and carry no requestId.
type serverFrame struct {
	Type           string `json:"type"`
	RequestID      string `json:"requestId,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	TurnID         string `json:"turnId,omitempty"`
	Seq            *int   `json:"seq,omitempty"`
	Payload        any    `json:"payload,omitempty"`
	Code           string `json:"code,omitempty"`
	Message        string `json:"message,omitempty"`
}

// errorFrame is the command rejection that belongs to no turn — the
// requestId echoes when it could be parsed.
func errorFrame(requestID, code, message string) serverFrame {
	return serverFrame{Type: "error", RequestID: requestID, Code: code, Message: message}
}

// cancelAckFrame confirms a turn.cancel was accepted — it answers the
// cancel command (its requestId), not the turn's stream.
func cancelAckFrame(requestID, convID, turnID string) serverFrame {
	return serverFrame{
		Type:           "turn.cancel_ack",
		RequestID:      requestID,
		ConversationID: convID,
		TurnID:         turnID,
	}
}

// openedPayload is the turn.opened body: the server's wall-clock for
// when the turn was admitted, so a watcher's working timer survives a
// reattach and never restarts on reload.
type openedPayload struct {
	StartedAt int64 `json:"startedAt"` // unix milliseconds
	// Steerable is written on every opened frame. False is a declared no,
	// never an omitted field: a missing value is what an older peer looks
	// like, and the client treats that as unknown.
	Steerable bool `json:"steerable"`
	// Clock is preparing on an agent turn's admission. Provider turns
	// omit it. It is never a zero or a null.
	Clock string `json:"clock,omitempty"`
}

// resyncPayload is the turn.resync_required body. Turn is "active"
// while the turn still runs, the terminal verdict "completed"/"failed"
// for a retained finished turn (with the stored terminal body replayed
// under terminal), and "unknown" for an evicted or never-seen id — the
// client reconciles submitted steering against the snapshot and against
// history, and never auto-resends an unknown outcome.
type resyncPayload struct {
	Turn      string `json:"turn"`
	StartedAt int64  `json:"startedAt,omitempty"` // unix milliseconds
	// Steerable repeats the opened declaration on an active snapshot.
	// It is always written: false stays on the wire.
	Steerable bool                `json:"steerable"`
	Steering  []steerStatePayload `json:"steering,omitempty"`
	Terminal  *terminalPayload    `json:"terminal,omitempty"`
	// Parts is the turn's bounded live snapshot — ordered segment-shaped
	// records a gapped watcher renders while live frames continue to
	// arrive. Dropped counts the bytes the document's bound had to release
	// that the record does not hold — content already persisted is in
	// history, so releasing it is not partial recovery and is not counted.
	// Phase names what the turn reported doing last.
	Parts   []*livePart   `json:"parts,omitempty"`
	Dropped int           `json:"dropped,omitempty"`
	Phase   *phasePayload `json:"phase,omitempty"`
	// Clock, PromptedAt, and LastUpdateAt are the agent turn's active
	// snapshot. Absent means the stamp was never written. Zero and null
	// are not written. Provider turns omit them.
	Clock        string `json:"clock,omitempty"`
	PromptedAt   *int64 `json:"promptedAt,omitempty"`
	LastUpdateAt *int64 `json:"lastUpdateAt,omitempty"`
}

// resyncFrame answers a turn.watch that can't be satisfied from the
// bounded journal — the client re-reads persisted state over HTTP.
func resyncFrame(requestID, convID, turnID string, payload resyncPayload) serverFrame {
	return serverFrame{
		Type:           "turn.resync_required",
		RequestID:      requestID,
		ConversationID: convID,
		TurnID:         turnID,
		Payload:        payload,
	}
}

// queuedPayload is the conversation.queued body: how many messages wait in the
// room. It is a room-level notice, not a turn frame — no seq, no journal — so
// the count a tab sees is the current one.
// queuedPayload is the conversation.queued body: the room's worker
// depth beside the durable queue's own projection — the same
// {waiting, held?} the room DTO carries, so a tab renders one truth.
type queuedPayload struct {
	Waiting int            `json:"waiting"`
	Inputs  *inputsPayload `json:"inputs,omitempty"`
}

// inputsPayload mirrors the REST queue projection: open waiting count
// and the held record blocking strict FIFO.
type inputsPayload struct {
	Waiting int               `json:"waiting"`
	Held    *heldInputPayload `json:"held,omitempty"`
}

// heldInputPayload is the held head as the room DTO renders it.
type heldInputPayload struct {
	InputID      string                   `json:"inputId"`
	Status       string                   `json:"status"`
	Text         string                   `json:"text"`
	Origin       string                   `json:"origin,omitempty"`
	TargetTurnID string                   `json:"targetTurnId,omitempty"`
	AcceptedAt   time.Time                `json:"acceptedAt"`
	HeldAt       *time.Time               `json:"heldAt,omitempty"`
	HoldReason   string                   `json:"holdReason,omitempty"`
	UserType     string                   `json:"userType,omitempty"`
	Relay        *valueobject.Relay       `json:"relay,omitempty"`
	Event        *valueobject.SystemEvent `json:"event,omitempty"`
	Handoff      *valueobject.Handoff     `json:"handoff,omitempty"`
	Dispatch     *valueobject.Dispatch    `json:"dispatch,omitempty"`
	Chat         *valueobject.ChatSource  `json:"chat,omitempty"`
}

func heldInputFrame(rec entity.AcceptedInput) *heldInputPayload {
	out := &heldInputPayload{
		InputID:      rec.InputID(),
		Status:       rec.Status().String(),
		Text:         rec.Text(),
		Origin:       rec.Origin(),
		TargetTurnID: rec.TargetTurnID(),
		AcceptedAt:   rec.AcceptedAt(),
	}
	if held := rec.HeldAt(); !held.IsZero() {
		at := held
		out.HeldAt = &at
	}
	if reason := rec.HoldReason(); reason != "" {
		out.HoldReason = reason.String()
	}
	p := appjob.ProvenanceFromPayload(rec.Payload())
	out.UserType, out.Relay, out.Event, out.Handoff, out.Dispatch, out.Chat = p.UserType, p.Relay, p.Event, p.Handoff, p.Dispatch, p.Chat
	return out
}

// queuedFrame announces a room's waiting count and durable queue state;
// conversationId rides the envelope so one broadcast serves every room's
// tab.
func queuedFrame(convID string, waiting int, inputs *inputsPayload) serverFrame {
	return serverFrame{
		Type:           "conversation.queued",
		ConversationID: convID,
		Payload:        queuedPayload{Waiting: waiting, Inputs: inputs},
	}
}

// activityPayload is the conversation.activity body — the room-level
// notice that a transport turn opened or reached its terminal. state
// mirrors the edge ("opened", or the terminal verdict "completed"/
// "failed"); kind is the command that opened the turn; requestId is
// the opening command's own correlation id so the issuing tab
// recognizes its notice — opaque to every other tab.
type activityPayload struct {
	State string `json:"state"`
	Kind  string `json:"kind"`
	// Origin says where the turn came from — web, channel, automation,
	// conversation, completion — so a surface marks a machine turn without
	// parsing anything. Kind says what command opened it; the two are different
	// facts, and a relayed send is kind "send" with origin "conversation".
	Origin string `json:"origin,omitempty"`
	// RequestID is present only when a socket command opened the turn: a tab
	// matches its own pending bubble by it. A queue or machine turn carries an
	// empty one, so no tab can claim it.
	RequestID string `json:"requestId"`
	// StartedAt is the server's admission wall-clock in unix milliseconds —
	// the same value turn.opened carries, so a tab that adopts the turn
	// from this notice (before or without a watch replay) times the work
	// from when it actually started, never from when the tab noticed.
	StartedAt int64 `json:"startedAt"`
	// InputID and Binding ride a send's terminal activity only: the
	// durable acceptance the drained turn ran and the route that
	// actually answered — the same validated binding the terminal frame
	// carries. A tab that queued the send and left matches its own
	// tracked input id here; a turn.queued acceptance, an opened edge,
	// and a failure before dispatch omit both.
	InputID string                    `json:"inputId,omitempty"`
	Binding *dispatchedBindingPayload `json:"binding,omitempty"`
}

// activityFrame projects a turn's open/terminal edge into the
// room-level notice broadcast to every socket. It is unsequenced and
// unjournaled — room state, not turn stream data — so a turn.watch
// replay must never reproduce it. The frame carries no top-level
// requestId: it answers no command.
func activityFrame(t *turn, state string) serverFrame {
	p := activityPayload{
		State:     state,
		Kind:      t.kind.String(),
		Origin:    t.origin.Kind.String(),
		RequestID: t.requestID,
		StartedAt: t.startedAt.UnixMilli(),
	}
	// A send's terminal activity names the durable input it ran and the
	// dispatched route, so the tab that queued the message records the
	// same recent the terminal frame would have — even when it never
	// watched the drained turn. Only a real dispatch qualifies: the
	// fact's binding resolves and its input id is nonempty.
	if t.kind == turnSend && (state == "completed" || state == "failed") && t.fact.InputID != "" {
		if b, ok := t.fact.DispatchedBinding(); ok {
			binding := dispatchedBindingOf(b)
			p.Binding = &binding
			p.InputID = t.fact.InputID
		}
	}
	return serverFrame{
		Type:           "conversation.activity",
		ConversationID: t.conversationID,
		TurnID:         t.id,
		Payload:        p,
	}
}

type phasePayload struct {
	Phase string `json:"phase"`
	// RetryAfterMs is the pause length of a retry_wait or slow_down phase.
	// Phases with no pause omit it.
	RetryAfterMs int64 `json:"retryAfterMs,omitempty"`
	// Clock is set when phase is "clock": preparing, waiting, or working.
	// PromptedAt rides with it once the prompt has been written.
	Clock      string `json:"clock,omitempty"`
	PromptedAt *int64 `json:"promptedAt,omitempty"`
}

// reasoningPayload is one bounded chunk of provider reasoning text.
type reasoningPayload struct {
	Text string `json:"text"`
}

type toolCallPayload struct {
	CallID string `json:"callId"`
	Name   string `json:"name"`
	// Description is what the call does, as the domain projects it: one
	// bounded line the client renders as the row's detail.
	Description string            `json:"description"`
	Keys        map[string]string `json:"keys,omitempty"`
}

type toolInputPayload struct {
	CallID string `json:"callId"`
	Text   string `json:"text"`
}

// toolStartedPayload says one call began to run and the owner can stop it by
// itself, with the turn going on.
type toolStartedPayload struct {
	CallID string `json:"callId"`
}

type toolOutputPayload struct {
	CallID string `json:"callId"`
	Text   string `json:"text"`
}

// toolResultPayload settles one live tool row. It is separate from the
// output chunks so an empty or silent result still has an outcome.
type toolResultPayload struct {
	CallID string `json:"callId"`
	Failed bool   `json:"failed"`
	// Attachments are the media the call produced — what read_media or a
	// browser screenshot showed the model. References only: the client
	// fetches a file through the files API.
	Attachments []attachmentPayload `json:"attachments,omitempty"`
}

// attachmentPayload is one media reference, as the history API serves it.
type attachmentPayload struct {
	MediaType string `json:"mediaType"`
	Modality  string `json:"modality"`
	URI       string `json:"uri"`
	Name      string `json:"name,omitempty"`
}

// steerPayload is one bounded chunk of a user steering line folded into
// the running turn — the text landed in history as an ordinary user
// message. InputId is the submission — the turn.steer requestId, or the
// durable acceptance id a relayed input was recorded under; absent for
// receipt-free input such as the CLI's. RecordId is the stored user
// line's message id — the transcript's join key — absent when the fold
// has no stored line. Final marks the last chunk of one input so
// identical consecutive inputs never concatenate into one render
// segment.
type steerPayload struct {
	Text     string `json:"text"`
	InputID  string `json:"inputId,omitempty"`
	RecordID string `json:"recordId,omitempty"`
	Final    bool   `json:"final"`
	// steerOrigin is the line's provenance — sent on the first chunk only.
	steerOrigin
	// Attachments are the uploads the steered input carried — sent on
	// the first chunk only, with the provenance.
	Attachments []attachmentPayload `json:"attachments,omitempty"`
}

// steerOrigin is the provenance a steered line carries: the same records its
// history row holds — userType, and a relay, system event, lead's handoff, or
// linked chat — so a client draws the live bubble from data, never the text.
type steerOrigin struct {
	UserType string                   `json:"userType,omitempty"`
	Relay    *valueobject.Relay       `json:"relay,omitempty"`
	Event    *valueobject.SystemEvent `json:"event,omitempty"`
	Handoff  *valueobject.Handoff     `json:"handoff,omitempty"`
	Dispatch *valueobject.Dispatch    `json:"dispatch,omitempty"`
	Chat     *valueobject.ChatSource  `json:"chat,omitempty"`
}

// steerRecallCommandPayload is the turn.steer_recall request body — the
// inputId is the requestId that originally submitted the input.
type steerRecallCommandPayload struct {
	InputID string `json:"inputId"`
}

// steerInputPayload is the journal payload for turn.steer_ack and
// turn.steer_recalled — the inputId is the turn.steer requestId.
// Disposition rides only the direct post-terminal ack: "queued" when the
// durable record still waits on the room, "persisted" when its line
// already committed. A live ack omits it — the journaled frame is the
// record.
type steerInputPayload struct {
	InputID     string `json:"inputId"`
	Disposition string `json:"disposition,omitempty"`
}

// steerStatePayload is one submitted input's receipt state — the bounded
// snapshot carried by turn.completed, turn.failed, and
// turn.resync_required. Content never re-crosses: the browser owns it.
type steerStatePayload struct {
	InputID string `json:"inputId"`
	State   string `json:"state"`
}

type stepFinishedPayload struct {
	FinishReason string `json:"finishReason"`
	Usage        any    `json:"usage"`
}

// terminalPayload is the completed/failed body — ResyncRequired is
// always true because live frames never carry persisted ids.
// UserMessagePersisted is a *bool: send terminals always carry it, edit
// terminals omit it (a rewrite never appends a user line). Steering is
// the bounded terminal receipt snapshot for send turns — every input
// submitted, with its state: persisted, claimed (drained but
// unconsumed), pending (never drained), or recalled.
type terminalPayload struct {
	Status               int    `json:"status,omitempty"`
	Code                 string `json:"code,omitempty"`
	Message              string `json:"message,omitempty"`
	UserMessagePersisted *bool  `json:"userMessagePersisted,omitempty"`
	// AfterText marks a failed turn that had already written assistant
	// text: the partial answer stays in history, so the card says it is
	// incomplete rather than offering an empty retry. Set only on
	// turn.failed; never on interrupted or shutdown terminals.
	AfterText      bool                `json:"afterText,omitempty"`
	Steering       []steerStatePayload `json:"steering,omitempty"`
	ResyncRequired bool                `json:"resyncRequired"`
	// AgentClass, Retry, RetryAt, and AgentMessage are the hold. They are
	// omitted when the agent is not holding the room. RetryAt is present
	// only when the agent named a delay. PromptedAt and LastUpdateAt are
	// omitted when they were never written, never as 0 or null.
	AgentClass   string `json:"agentClass,omitempty"`
	Retry        string `json:"retry,omitempty"`
	RetryAt      *int64 `json:"retryAt,omitempty"`
	AgentMessage string `json:"agentMessage,omitempty"`
	PromptedAt   *int64 `json:"promptedAt,omitempty"`
	LastUpdateAt *int64 `json:"lastUpdateAt,omitempty"`
	// Queued and InputID mark a turn.queued terminal: the send's durable
	// acceptance stayed in the queue — held, or behind older records —
	// and no turn ran. The input delivers through the drain.
	Queued  bool   `json:"queued,omitempty"`
	InputID string `json:"inputId,omitempty"`
	// Binding is the turn's validated dispatched route — the provider/model
	// or agent/model that actually ran, fallback included — so a client
	// records which binding answered rather than re-deriving it. Present
	// only on turnSend terminals whose fact reached dispatch; a queued
	// acceptance, a pre-dispatch failure, and edit/resume terminals omit
	// it. Built from the domain fact, never request data.
	Binding *dispatchedBindingPayload `json:"binding,omitempty"`
}

// dispatchedBindingPayload is the wire shape of a turn's dispatched
// route: the runtime kind plus the ids that name it. An agent route names
// agentId and its reported model; a provider route names providerId and
// modelId. The value comes from valueobject.RuntimeBinding, already
// validated — this type only renames its fields for the wire.
type dispatchedBindingPayload struct {
	Runtime    string `json:"runtime"`
	ProviderID string `json:"providerId,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	ModelID    string `json:"modelId"`
	// Service is the billing service the route's provider endpoint
	// belonged to at dispatch — openai_api, chatgpt_plan, other, or
	// unknown for an agent route — captured when the turn ran so a later
	// endpoint edit cannot reclassify it. Always present.
	Service string `json:"service"`
}

// dispatchedBindingOf renders a domain binding for the terminal frame.
// An agent binding keeps its model on AgentModel — ModelID is empty for
// that kind by construction.
func dispatchedBindingOf(b valueobject.RuntimeBinding) dispatchedBindingPayload {
	p := dispatchedBindingPayload{Runtime: b.Kind().String(), Service: b.Service().String()}
	if b.Kind() == enum.RuntimeAgent {
		p.AgentID = b.AgentID()
		p.ModelID = b.AgentModel()
	} else {
		p.ProviderID = b.ProviderID()
		p.ModelID = b.ModelID()
	}
	return p
}

// marshalFrame serializes a frame and enforces the outbound size cap —
// a single frame can never exceed maxFrameBytes regardless of how large
// provider-originated strings grow. ok=false means oversized/unencodable.
func marshalFrame(f serverFrame) ([]byte, bool) {
	raw, err := json.Marshal(f)
	if err != nil || len(raw) > maxFrameBytes {
		return nil, false
	}
	return raw, true
}

// approvalOptionPayload is one answer a permission request offers.
type approvalOptionPayload struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Choice string `json:"choice"`
}

// approvalPayload is a permission request the running agent waits on.
// The owner answers it over HTTP; input is inert display text.
type approvalPayload struct {
	ID      string                  `json:"id"`
	CallID  string                  `json:"callId,omitempty"`
	Title   string                  `json:"title"`
	Input   string                  `json:"input,omitempty"`
	Action  string                  `json:"action"`
	Options []approvalOptionPayload `json:"options"`
}

// elicitationOptionPayload is one offered answer of a question
// elicitation.
type elicitationOptionPayload struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// elicitationPayload is a request for input the running agent waits on:
// a form (schema), a URL to visit, or a structured question (answerType,
// options, allowCustom, blocking). The owner answers it over HTTP.
type elicitationPayload struct {
	ID          string                     `json:"id"`
	Mode        string                     `json:"mode"`
	Message     string                     `json:"message,omitempty"`
	Schema      json.RawMessage            `json:"schema,omitempty"`
	URL         string                     `json:"url,omitempty"`
	AnswerType  string                     `json:"answerType,omitempty"`
	Options     []elicitationOptionPayload `json:"options,omitempty"`
	AllowCustom *bool                      `json:"allowCustom,omitempty"`
	Blocking    *bool                      `json:"blocking,omitempty"`
	ExpiresAt   *time.Time                 `json:"expiresAt,omitempty"`
}

// elicitationResolvedPayload closes a request: action is the answer
// (accept, decline, cancel), "" when it was withdrawn; by names who
// resolved it — "owner", "lead" (a fusion lead answering its sidekick), or
// the machine resolution "expired" / "unanswered". content is the accepted
// answer's raw JSON, present only for an accept.
type elicitationResolvedPayload struct {
	ID      string          `json:"id"`
	Action  string          `json:"action"`
	By      string          `json:"by,omitempty"`
	Content json.RawMessage `json:"content,omitempty"`
}

// approvalResolvedPayload closes a request: optionId is the chosen answer,
// "" when the request was withdrawn unanswered.
type approvalResolvedPayload struct {
	ID       string `json:"id"`
	OptionID string `json:"optionId"`
}
