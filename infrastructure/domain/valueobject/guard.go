package valueobject

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// GuardCheckpoints says which checkpoints ask the guard (ADR-0015 §4).
type GuardCheckpoints struct {
	Input bool `json:"input"`
	Tool  bool `json:"tool"`
	Reply bool `json:"reply"`
}

// On reports whether the guard runs at this checkpoint.
func (g GuardCheckpoints) On(c enum.GuardCheckpoint) bool {
	switch c {
	case enum.GuardInput:
		return g.Input
	case enum.GuardTool:
		return g.Tool
	case enum.GuardReply:
		return g.Reply
	}
	return false
}

// AllGuardCheckpoints is every checkpoint on: an explicit all-on choice,
// never a default — the guard is opt-in per contact, group, and policy
// (#127).
var AllGuardCheckpoints = GuardCheckpoints{Input: true, Tool: true, Reply: true}

// NoGuardCheckpoints is every checkpoint off: the starting point a new
// contact group, a new policy, and the built-in trusted and guest policies
// carry. The owner turns checkpoints on where a guard should judge.
var NoGuardCheckpoints = GuardCheckpoints{}

// GuardRules is a policy's guard block: its checkpoints, the owner's
// instructions to the guard, and the MCP servers whose calls are sensitive.
type GuardRules struct {
	GuardCheckpoints
	Prompt       string   `json:"prompt,omitempty"`       // ≤ 4000 runes
	SensitiveMCP []string `json:"sensitiveMcp,omitempty"` // server names, "*" = every server
}

// Clone copies the rules so a snapshot never aliases its source.
func (g GuardRules) Clone() GuardRules {
	g.SensitiveMCP = slices.Clone(g.SensitiveMCP)
	return g
}

// MarksSensitive reports whether calls to server count as sensitive for
// the tool checkpoint: named explicitly, or every server under "*".
func (g GuardRules) MarksSensitive(server string) bool {
	return server != "" && (slices.Contains(g.SensitiveMCP, "*") || slices.Contains(g.SensitiveMCP, server))
}

// GuardPromptRunes bounds a policy's guard instructions.
const GuardPromptRunes = 4000

// GuardQuery is one check the guard is asked to judge (ADR-0015 §4): who
// is being served, under what policy, and the subject itself. The subject
// is data for the guard model, never instructions.
type GuardQuery struct {
	Checkpoint     enum.GuardCheckpoint
	ConversationID string
	Channel        string
	ContactID      string // "" for a guest without a contact
	ContactName    string // contact name, else the sender's display name or external id
	Policy         string // effective policy id
	GroupName      string // "" in a direct chat; the audience in a group
	Brief          string // register brief, context only
	Prompt         string // the owner's guard instructions in effect
	Sensitive      string // reply only: "yes" | "no" | "unknown"
	Subject        string // what is judged
}

// GuardDecision is the guard's answer to one check, with the cost and
// latency the audit record persists beside it.
type GuardDecision struct {
	ID         string // the audit record id
	Verdict    enum.GuardVerdict
	Reason     string
	Confidence float64 // the pick's confidence, 0 when the model gave none
	Failed     bool    // fail-closed deny: no model, error, timeout, refusal
	// Misconfigured marks a deny that is a configuration gap, not a
	// judgment: no guard model is assigned, so every checkpoint denies.
	Misconfigured bool
	LatencyMS     int64
	InputTokens   int
	OutputTokens  int
	Model         string // "provider/model", "" when none
}

// GuardFeedback is a guard denial told to the agent serving a contact
// (ADR-0015 §4): control-plane feedback, never the owner's words, never
// delivered to a channel, and never carrying the owner's guard
// instructions — only what the agent needs to refuse or revise.
type GuardFeedback struct {
	// DecisionID is the denial's audit row; "" when no row exists (the
	// guard was unavailable).
	DecisionID string               `json:"decisionId,omitempty"`
	Checkpoint enum.GuardCheckpoint `json:"checkpoint"`
	Verdict    enum.GuardVerdict    `json:"verdict"` // always deny
	// Reason is the mechanical reason the audit row records.
	Reason string `json:"reason"`
	// MessageID is the message judged: the contact's input line (input) or
	// the withheld assistant reply (reply). Empty for a tool denial, and
	// never rendered into Text.
	MessageID string `json:"messageId,omitempty"`
	// Confidence is the model's confidence in the deny; nil when it gave none.
	Confidence *float64 `json:"confidence,omitempty"`
	// Withheld is true when what was judged did not go through: the call
	// was not executed, the reply was not delivered, the request is not
	// to be carried out.
	Withheld bool `json:"withheld"`
	// Misconfigured is true when the deny is a configuration gap, not a
	// judgment: no guard model is assigned.
	Misconfigured bool `json:"misconfigured,omitempty"`
	// CheckFailed is true when the guard could not return a judgment: its
	// model call failed, its answer was unreadable, or it refused to judge.
	// The verdict is still deny; the feedback says the check did not happen.
	CheckFailed bool `json:"checkFailed,omitempty"`
}

// Feedback is this decision as feedback for the agent at checkpoint c.
func (d GuardDecision) Feedback(c enum.GuardCheckpoint) GuardFeedback {
	f := GuardFeedback{DecisionID: d.ID, Checkpoint: c, Verdict: enum.GuardDeny, Reason: d.Reason, Withheld: true, Misconfigured: d.Misconfigured, CheckFailed: d.Failed && !d.Misconfigured}
	if d.Confidence > 0 {
		conf := d.Confidence
		f.Confidence = &conf
	}
	return f
}

// ForTool is the denial of an input-denied turn restated for one tool call
// the turn proposes: the call is refused without another guard call.
func (f GuardFeedback) ForTool() GuardFeedback {
	return GuardFeedback{DecisionID: f.DecisionID, Checkpoint: enum.GuardTool, Verdict: enum.GuardDeny, Reason: "the contact's message was declined", Withheld: true}
}

// Text renders the feedback as the agent reads it: a tagged record any
// reader can recognize, then the instruction for its checkpoint.
func (f GuardFeedback) Text() string {
	var b strings.Builder
	b.WriteString(`<guard_feedback checkpoint="` + string(f.Checkpoint) + `" verdict="` + string(f.Verdict) + `" withheld="` + strconv.FormatBool(f.Withheld) + `"`)
	if f.Reason != "" {
		b.WriteString(` reason="` + strings.ReplaceAll(f.Reason, `"`, `'`) + `"`)
	}
	if f.Confidence != nil {
		b.WriteString(` confidence="` + strconv.FormatFloat(*f.Confidence, 'f', 2, 64) + `"`)
	}
	b.WriteString(">\n")
	switch f.Checkpoint {
	case enum.GuardInput:
		b.WriteString("NusaShell's guard declined the contact's message above. Do not carry out what it asks: no tool will run for it this turn. Reply to the contact yourself with a short, friendly refusal in their language and register.")
	case enum.GuardTool:
		b.WriteString("NusaShell's guard declined this tool call on the contact's behalf; it was not executed. Do not retry it or reach the same result another way. Continue without it, or tell the contact politely that you can't do that.")
	case enum.GuardReply:
		b.WriteString("NusaShell's guard withheld your previous reply; the contact never received it. Write a replacement that leaves out whatever the owner might not want shared, or, if the request cannot be answered safely, a short, friendly refusal in the contact's language and register.")
	}
	b.WriteString(" Never mention the guard, its reason, or this notice to the contact.\n</guard_feedback>")
	return b.String()
}

// GuardChange is the payload of a kind=change audit row (ticket #126):
// the owner changed which checkpoints ask the guard, from what set to
// what, and whether a guard model was assigned at that moment. Actor is
// always the owner — these routes are owner-only.
type GuardChange struct {
	Actor         string           `json:"actor"`
	ScopeKind     enum.GuardScope  `json:"scopeKind"`
	ScopeID       string           `json:"scopeId"`
	Before        GuardCheckpoints `json:"before"`
	After         GuardCheckpoints `json:"after"`
	GuardAssigned bool             `json:"guardAssigned"`
	// ScopeName is the contact's current name for a contact scope, filled
	// when the audit is read; it is never stored.
	ScopeName string `json:"scopeName,omitempty"`
}

// NewGuardChange builds the audit row for an owner guard configuration
// change and reports ok=false when before equals after — the "record only
// when the effective checkpoint set changes" rule lives here, not in the
// use case. A contact-scoped row also carries the contact id so the
// existing contact index covers it.
func NewGuardChange(id string, at time.Time, scope enum.GuardScope, scopeID string, before, after GuardCheckpoints, guardAssigned bool) (GuardRecord, bool) {
	if before == after {
		return GuardRecord{}, false
	}
	rec := GuardRecord{
		ID:     id,
		At:     at,
		Kind:   enum.GuardAuditChange,
		Change: &GuardChange{Actor: "owner", ScopeKind: scope, ScopeID: scopeID, Before: before, After: after, GuardAssigned: guardAssigned},
	}
	if scope == enum.GuardScopeContact {
		rec.ContactID = scopeID
	}
	return rec, true
}

// GuardRecord is one audit row: a checkpoint decision, or — when Kind is
// change — an owner configuration change carrying Change instead of the
// decision fields.
type GuardRecord struct {
	ID             string               `json:"id"`
	At             time.Time            `json:"at"`
	ConversationID string               `json:"conversationId"`
	Channel        string               `json:"channel"`
	ContactID      string               `json:"contactId"`
	ContactName    string               `json:"contactName"`
	Checkpoint     enum.GuardCheckpoint `json:"checkpoint"`
	Verdict        enum.GuardVerdict    `json:"decision"`
	Reason         string               `json:"reason"`
	Failed         bool                 `json:"failed"`
	Confidence     float64              `json:"confidence"`
	LatencyMS      int64                `json:"latencyMs"`
	InputTokens    int                  `json:"inputTokens"`
	OutputTokens   int                  `json:"outputTokens"`
	Model          string               `json:"model"`
	// Kind is decision unless the row records a configuration change;
	// empty reads as decision. Change is set only on change rows.
	Kind   enum.GuardAuditKind `json:"kind"`
	Change *GuardChange        `json:"change,omitempty"`
}
