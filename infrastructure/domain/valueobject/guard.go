package valueobject

import (
	"slices"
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

// AllGuardCheckpoints is every checkpoint on: the default for non-owner
// policies and groups.
var AllGuardCheckpoints = GuardCheckpoints{Input: true, Tool: true, Reply: true}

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
	ID           string // the audit record id
	Verdict      enum.GuardVerdict
	Reason       string
	Confidence   float64 // the pick's confidence, 0 when the model gave none
	Failed       bool    // fail-closed escalate: no model, error, timeout, refusal
	LatencyMS    int64
	InputTokens  int
	OutputTokens int
	Model        string // "provider/model", "" when none
}

// GuardRecord is one audit row: a decision and the owner's later answer
// to it when it escalated (Resolution "" until then).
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
	Resolution     enum.GuardResolution `json:"resolution"`
}
