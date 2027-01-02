package valueobject

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// TurnFact is what one finished turn knows about the binding it ran — or
// meant to run — built by the turn job while it still holds the aggregate,
// and carried to the finished-turn listener by the hub. It exists so the
// listener never has to re-read the room's store projection: by the time a
// turn seals, the stored binding may already belong to a different turn.
//
// AgentID, ProviderID and ModelID name the intended binding — the room's
// binding with this turn's pick applied — never the fallback that answered.
// FallbackProviderID/FallbackModelID are set only for resolution=fallback.
type TurnFact struct {
	Resolution enum.TurnFactResolution `json:"resolution"`
	// Runtime is the room's runtime kind — harness, agent, or studio — as the
	// turn resolved it. The listener asks it instead of reading an empty
	// agent id to decide behaviour.
	Runtime    enum.Runtime `json:"runtime,omitempty"`
	AgentID    string       `json:"agentId,omitempty"`
	ProviderID string       `json:"providerId,omitempty"`
	ModelID    string       `json:"modelId,omitempty"`
	// ComboID is the model combo the room's turns run on, and ComboName how
	// the owner knows it; the ids above are then the member that served.
	ComboID   string `json:"comboId,omitempty"`
	ComboName string `json:"comboName,omitempty"`
	// FallbackProviderID/FallbackModelID name what actually answered when
	// resolution is fallback; they stay empty otherwise.
	FallbackProviderID string `json:"fallbackProviderId,omitempty"`
	FallbackModelID    string `json:"fallbackModelId,omitempty"`
	// BindingSource says whether the intended binding was the room's stored
	// one or a pick this turn carried.
	BindingSource enum.TurnBindingSource `json:"bindingSource,omitempty"`
	// Title is the room's title as loaded.
	Title string `json:"title,omitempty"`
	// Role is the room's role as loaded — owner-facing roles answer the
	// owner, the rest do not. A listener decides from this instead of
	// reading the room again: the finished-turn hook must not touch
	// storage. Empty means a turn that ended before its room was read,
	// which counts as the owner's.
	Role enum.RoomRole `json:"role,omitempty"`
	// LocalOnly marks a room whose project keeps model calls on this
	// machine — or whose project could not be read, which a listener
	// treats the same. A listener that would carry the room's title or
	// content to an unguarded room omits it (ADR-0021 point 5).
	LocalOnly bool `json:"localOnly,omitempty"`
	// FactsLost marks a fact the hub could not take from the job — the turn
	// was already sealed. The listener counts nothing for it.
	FactsLost bool `json:"factsLost,omitempty"`
	// EventName, EventSeverity and EventLineID describe the event line the
	// turn answered; they stay empty for a turn no person or event prompted.
	EventName     string `json:"eventName,omitempty"`
	EventSeverity string `json:"eventSeverity,omitempty"`
	EventLineID   string `json:"eventLineId,omitempty"`
	// ReplyID and ReplyText are the answer's message id and its closing
	// text — what the reply ends with, not the mid-turn narration before
	// its last tool call — set only for an event turn that produced one.
	ReplyID   string `json:"replyId,omitempty"`
	ReplyText string `json:"replyText,omitempty"`
	// AfterText marks a turn that failed after it had already written
	// assistant text — the partial answer stays in history, so the failure
	// surface must not pretend the turn produced nothing.
	AfterText bool `json:"afterText,omitempty"`
	// Channel is the origin and exact assistant reply of a channel turn
	// — internal hand-off data, never a wire frame.
	Channel *ChannelTurnFact `json:"-"`
	// HandoffTurnID, HandoffReportSeq and HandoffReportID mark a side
	// room's handoff turn for the lead's completion record: the turn's own
	// identity and where its report landed, read from the job's aggregate
	// after the report persisted — never re-read from the store later,
	// when another turn may already have advanced the room. Internal
	// hand-off data like Channel, never a wire frame.
	HandoffTurnID    string `json:"-"`
	HandoffReportSeq *int   `json:"-"`
	HandoffReportID  string `json:"-"`
	// ServedModelID is the model the agent reported serving the turn
	// with, captured from its finished reports at dispatch — separate
	// from the intended ModelID the room asked for, which stays untouched.
	// Internal hand-off data like Channel, never a wire frame; the
	// dispatched binding reads it through DispatchedBinding.
	ServedModelID string `json:"-"`
	// DispatchedService is the billing service the dispatched route's
	// provider endpoint belonged to when the turn ran — captured from the
	// resolved provider at dispatch, so an endpoint edited before the
	// terminal cannot reclassify the route that answered. Fallback names
	// the covering provider's service; agent routes carry unknown. Internal
	// hand-off data like ServedModelID, never a wire frame.
	DispatchedService enum.ProviderService `json:"-"`
	// InputID is the durable acceptance this send ran — the queue's own
	// id — set only once the turn reaches dispatch, so a pre-dispatch
	// failure and a deferred acceptance carry none. Internal hand-off
	// data like ServedModelID, never a wire frame; the room-activity
	// terminal names it so the tab that queued the send can match the
	// turn back to its own input.
	InputID string `json:"-"`
}

// ChannelTurnFact is the origin and exact assistant reply of a channel
// turn.
type ChannelTurnFact struct {
	Source  ChatSource
	Access  AccessRules
	Routing Routing
	ReplyID string
	// ReplyText is the closing text without reserved words, "" when nothing
	// is left.
	ReplyText  string
	ReplyMedia []Attachment
	// Declined marks a reply the guard refused to send (ADR-0015 §4):
	// the channel answers with the decline instead of the reply.
	Declined bool
}

// Silent reports a turn that answered with nothing to send: the reply was a
// reserved word alone and brought no file.
func (f ChannelTurnFact) Silent() bool {
	return f.ReplyID != "" && !f.Declined && f.ReplyText == "" && len(f.ReplyMedia) == 0
}

// OwnerFacing reports whether the room the turn ran in is one of the owner's
// own. A turn that ended before its room was read counts as the owner's, so
// its failure is never hidden. It reads the role the job loaded with the
// room, so a finished-turn listener decides without touching storage.
func (f TurnFact) OwnerFacing() bool {
	return f.Role == "" || f.Role.OwnerFacing()
}

// DispatchedBinding is the route the turn actually ran, for surfaces that
// record which binding answered. It reports false unless the turn reached
// dispatch — resolved or fallback, facts intact — and names a nonempty
// model: a refused or pre-dispatch turn has no dispatched route to record.
// A fallback answers with the fallback route that covered, never the
// intended binding it replaced. A studio room's media model rides the
// harness kind: picker and telemetry already read it as a provider route.
// An agent binding carries the model the agent reported serving with; the
// intended pick stands in when it reported none, and an agent that named
// neither has no dispatched model and reports false.
func (f TurnFact) DispatchedBinding() (RuntimeBinding, bool) {
	if f.FactsLost {
		return RuntimeBinding{}, false
	}
	switch f.Resolution {
	case enum.TurnFactFallback:
		if f.ModelID == "" {
			return RuntimeBinding{}, false
		}
		b, err := NewHarnessBinding(f.FallbackProviderID, f.FallbackModelID)
		if err != nil {
			return RuntimeBinding{}, false
		}
		b.service = f.DispatchedService
		return b, true
	case enum.TurnFactResolved:
		switch f.Runtime {
		case enum.RuntimeHarness, enum.RuntimeStudio:
			if f.ModelID == "" {
				return RuntimeBinding{}, false
			}
			b, err := NewHarnessBinding(f.ProviderID, f.ModelID)
			if err != nil {
				return RuntimeBinding{}, false
			}
			b.service = f.DispatchedService
			return b, true
		case enum.RuntimeAgent:
			model := f.ServedModelID
			if model == "" {
				model = f.ModelID
			}
			if model == "" {
				return RuntimeBinding{}, false
			}
			b, err := NewAgentBinding(f.AgentID, model)
			if err != nil {
				return RuntimeBinding{}, false
			}
			// An agent route has no provider endpoint to classify.
			b.service = enum.ServiceUnknown
			return b, true
		}
	}
	return RuntimeBinding{}, false
}
